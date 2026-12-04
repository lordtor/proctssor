package nats

import (
	"strings"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/lordtor/workflow-sdk/otel"
	"github.com/nats-io/nats.go"
)

// Consumer handles receiving and processing commands from NATS
type Consumer struct {
	guard      *deliveryGuard
	conn       *nats.Conn
	js         nats.JetStreamContext
	subject    string
	queueGroup string
	handler    CommandHandler
	responder  *Responder
	ready      chan struct{}
	errChan    chan error
}

// CommandHandler handles incoming workflow commands
type CommandHandler interface {
	HandleCommand(ctx context.Context, cmd *WorkflowCommand) (*ServiceResponse, error)
}

// Responder sends responses back to NATS
type Responder struct {
	js nats.JetStreamContext
}

// NewConsumer creates a new NATS consumer
func NewConsumer(url, subject, queueGroup string, handler CommandHandler) (*Consumer, error) {
	conn, err := nats.Connect(url,
		nats.ReconnectWait(2*time.Second),
		nats.MaxReconnects(60),
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			log.Printf("NATS disconnected: %v", err)
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			log.Printf("NATS reconnected to %s", nc.ConnectedUrl())
		}),
		nats.ClosedHandler(func(nc *nats.Conn) {
			log.Printf("NATS connection closed: %v", nc.LastError())
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to NATS: %w", err)
	}

	js, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to get JetStream context: %w", err)
	}

	return &Consumer{
		conn:       conn,
		js:         js,
		subject:    subject,
		queueGroup: queueGroup,
		handler:    handler,
		responder:  &Responder{js: js},
		guard:      newDeliveryGuard(),
		ready:      make(chan struct{}),
		errChan:    make(chan error, 1),
	}, nil
}

// Start starts consuming messages
func (c *Consumer) Start(ctx context.Context) error {
	// Существующий durable не примет опции подписки — приводим его явно.
	if err := c.reconcileConsumer(); err != nil {
		return err
	}

	// Subscribe to the subject
	sub, err := c.js.QueueSubscribe(c.subject, c.queueGroup, c.handleMessage,
		nats.AckWait(commandAckWait), nats.MaxDeliver(commandMaxDeliver))
	if err != nil {
		return fmt.Errorf("failed to subscribe: %w", err)
	}

	log.Printf("Subscribed to %s with queue group %s", c.subject, c.queueGroup)
	close(c.ready)

	// Wait for context cancellation
	<-ctx.Done()

	// Unsubscribe and close
	if err := sub.Unsubscribe(); err != nil {
		log.Printf("Warning: failed to unsubscribe: %v", err)
	}

	return nil
}

func (c *Consumer) handleMessage(msg *nats.Msg) {
	ctx := otel.ExtractNatsTraceContext(context.Background(), msg)
	if sid := strings.TrimSpace(msg.Header.Get("X-Session-Id")); sid != "" {
		ctx = context.WithValue(ctx, "session_id", sid)
	}
	if opID := strings.TrimSpace(msg.Header.Get("X-Operation-Id")); opID != "" {
		ctx = context.WithValue(ctx, "operation_id", opID)
	}

	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	var cmd WorkflowCommand
	if err := json.Unmarshal(msg.Data, &cmd); err != nil {
		log.Printf("Failed to unmarshal command: %v", err)
		// Send error response
		c.sendErrorResponse(&cmd, "invalid_command", err.Error())
		msg.Ack()
		return
	}
	// Движок уже перестал ждать эту команду — выполнять её нельзя: он мог уйти
	// по ветке компенсации, и объект, который мы создадим, окажется ничьим.
	if commandExpired(&cmd) {
		c.sendErrorResponse(&cmd, "command_expired", "command expired before it was processed")
		msg.Ack()
		return
	}

	// Повторная доставка той же команды не должна выполнять действие заново:
	// половина из них создаёт объекты. Отвечаем сохранённым результатом.
	if previous, ok := c.guard.seen(cmd.CommandID); ok {
		_ = c.responder.SendResponse(ctx, previous)
		msg.Ack()
		return
	}

	log.Printf("Received command: %s (type: %s, operation: %s)", cmd.CommandID, cmd.CommandType, cmd.Operation)

	// Handle the command
	response, err := c.handler.HandleCommand(ctx, &cmd)
	if err != nil {
		log.Printf("Failed to handle command: %v", err)
		c.sendErrorResponse(&cmd, "handler_error", err.Error())
		msg.Ack()
		return
	}

	// Запоминаем результат: повторная доставка не должна выполнить действие заново.
	c.guard.remember(cmd.CommandID, response)

	// Send response back to engine
	if err := c.responder.SendResponse(ctx, response); err != nil {
		log.Printf("Failed to send response: %v", err)
	}

	msg.Ack()
}

func (c *Consumer) sendErrorResponse(cmd *WorkflowCommand, errorCode, errorMessage string) {
	response := &ServiceResponse{
		CommandID:    cmd.CommandID,
		InstanceID:   cmd.InstanceID,
		TokenID:      cmd.TokenID,
		NodeID:       cmd.NodeID,
		Status:       ResponseStatusError,
		ErrorCode:    errorCode,
		ErrorMessage: errorMessage,
		ProcessedAt:  time.Now(),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := c.responder.SendResponse(ctx, response); err != nil {
		log.Printf("Failed to send error response: %v", err)
	}
}

// SendResponse sends a service response back to the engine
func (r *Responder) SendResponse(ctx context.Context, resp *ServiceResponse) error {
	// Subject for response: wf.resp.{instance_id}
	subject := fmt.Sprintf("wf.resp.%s", resp.InstanceID)

	data, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal response: %w", err)
	}

	hdr := nats.Header{}
	if v, ok := ctx.Value("session_id").(string); ok && strings.TrimSpace(v) != "" {
		hdr.Set("X-Session-Id", strings.TrimSpace(v))
	}
	if v, ok := ctx.Value("operation_id").(string); ok && strings.TrimSpace(v) != "" {
		hdr.Set("X-Operation-Id", strings.TrimSpace(v))
	}
	_, err = r.js.PublishMsg(&nats.Msg{Subject: subject, Header: hdr, Data: data})
	if err != nil {
		return fmt.Errorf("failed to publish response: %w", err)
	}

	log.Printf("Sent response for command %s: status=%s", resp.CommandID, resp.Status)
	return nil
}

// Close closes the consumer connection
func (c *Consumer) Close() {
	if c.conn != nil {
		c.conn.Close()
	}
}

// IsConnected returns whether the consumer is connected
func (c *Consumer) IsConnected() bool {
	return c.conn != nil && c.conn.IsConnected()
}

// Ready returns a channel that is closed when the consumer has successfully subscribed
func (c *Consumer) Ready() <-chan struct{} {
	return c.ready
}

// reconcileConsumer приводит уже существующего durable-консьюмера к нужным
// параметрам доставки.
//
// Опции QueueSubscribe применяются только при СОЗДАНИИ консьюмера. Если durable
// с этим именем уже есть — а он есть в любом окружении, где сервис хоть раз
// запускался, — JetStream их молча игнорирует, и AckWait остаётся прежним.
// Проверено на стенде: чистый том даёт 1m0s, а консьюмер, приведённый к прежним
// 30s, после рестарта возвращается к 1m0s только с этой сверкой.
func (c *Consumer) reconcileConsumer() error {
	stream, err := c.js.StreamNameBySubject(c.subject)
	if err != nil {
		// Стрима может не быть при первом старте — тогда и консьюмера нет,
		// и подписка создаст его с нужными параметрами.
		return nil
	}

	info, err := c.js.ConsumerInfo(stream, c.queueGroup)
	if err != nil || info == nil {
		return nil
	}
	if info.Config.AckWait == commandAckWait && info.Config.MaxDeliver == commandMaxDeliver {
		return nil
	}

	cfg := info.Config
	cfg.AckWait = commandAckWait
	cfg.MaxDeliver = commandMaxDeliver
	if _, err := c.js.UpdateConsumer(stream, &cfg); err != nil {
		// Не повод не стартовать: сервис продолжит работать на прежних параметрах,
		// но об этом должно быть видно в логе.
		log.Printf("event=consumer_reconcile_failed stream=%s consumer=%s ack_wait=%s error=%q",
			stream, c.queueGroup, info.Config.AckWait, err.Error())
		return nil
	}

	log.Printf("event=consumer_reconciled stream=%s consumer=%s ack_wait=%s->%s max_deliver=%d->%d",
		stream, c.queueGroup, info.Config.AckWait, commandAckWait,
		info.Config.MaxDeliver, commandMaxDeliver)
	return nil
}
