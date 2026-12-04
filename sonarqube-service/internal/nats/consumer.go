package nats

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"sonarqube-service/internal/telemetry"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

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

type CommandHandler interface {
	HandleCommand(ctx context.Context, cmd *WorkflowCommand) (*ServiceResponse, error)
}

type Responder struct {
	js nats.JetStreamContext
}

var consumerTracer = otel.Tracer("sonarqube-service/nats-consumer")

type natsHeaderCarrier struct {
	header nats.Header
}

func (c natsHeaderCarrier) Get(key string) string {
	if c.header == nil {
		return ""
	}
	return c.header.Get(key)
}

func (c natsHeaderCarrier) Set(key, value string) {
	if c.header == nil {
		return
	}
	c.header.Set(key, value)
}

func (c natsHeaderCarrier) Keys() []string {
	if c.header == nil {
		return nil
	}
	keys := make([]string, 0, len(c.header))
	for key := range c.header {
		keys = append(keys, key)
	}
	return keys
}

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

func (c *Consumer) Start(ctx context.Context) error {
	// Существующий durable не примет опции подписки — приводим его явно.
	if err := c.reconcileConsumer(); err != nil {
		return err
	}

	sub, err := c.js.QueueSubscribe(c.subject, c.queueGroup, c.handleMessage,
		nats.AckWait(commandAckWait), nats.MaxDeliver(commandMaxDeliver))
	if err != nil {
		return fmt.Errorf("failed to subscribe: %w", err)
	}

	log.Printf("Subscribed to %s with queue group %s", c.subject, c.queueGroup)
	close(c.ready)

	<-ctx.Done()

	if err := sub.Unsubscribe(); err != nil {
		log.Printf("Warning: failed to unsubscribe: %v", err)
	}

	return nil
}

func (c *Consumer) handleMessage(msg *nats.Msg) {
	start := time.Now()
	telemetry.IncInFlight()
	defer telemetry.DecInFlight()

	baseCtx := context.Background()
	payloadSize := 0
	if msg != nil {
		payloadSize = len(msg.Data)
		baseCtx = otel.GetTextMapPropagator().Extract(baseCtx, natsHeaderCarrier{header: msg.Header})
		if sid := strings.TrimSpace(msg.Header.Get("X-Session-Id")); sid != "" {
			baseCtx = context.WithValue(baseCtx, "session_id", sid)
		}
		if opID := strings.TrimSpace(msg.Header.Get("X-Operation-Id")); opID != "" {
			baseCtx = context.WithValue(baseCtx, "operation_id", opID)
		}
	}

	ctx, cancel := context.WithTimeout(baseCtx, commandTimeout)
	defer cancel()
	ctx, span := consumerTracer.Start(
		ctx,
		"messaging.consume",
		trace.WithAttributes(
			attribute.String("messaging.system", "nats"),
			attribute.String("messaging.destination", c.subject),
			attribute.Int("messaging.message_payload_size_bytes", payloadSize),
		),
	)
	defer span.End()

	var cmd WorkflowCommand
	if err := json.Unmarshal(msg.Data, &cmd); err != nil {
		log.Printf("event=command_unmarshal_failed error=%q payload_size=%d", err.Error(), len(msg.Data))
		span.RecordError(err)
		span.SetStatus(codes.Error, "command unmarshal failed")
		telemetry.ObserveCommand("unknown", "error", "invalid_command", time.Since(start).Seconds())
		c.sendErrorResponse(&cmd, "invalid_command", err.Error())
		if ackErr := msg.Ack(); ackErr != nil {
			log.Printf("event=command_ack_failed error=%q", ackErr.Error())
			span.RecordError(ackErr)
		}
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

	operation := strings.TrimSpace(cmd.Operation)
	if operation == "" {
		operation = "unknown"
	}
	span.SetAttributes(
		attribute.String("workflow.command_id", cmd.CommandID),
		attribute.String("workflow.instance_id", cmd.InstanceID),
		attribute.String("workflow.token_id", cmd.TokenID),
		attribute.String("workflow.node_id", cmd.NodeID),
		attribute.String("workflow.operation", operation),
	)

	log.Printf(
		"event=command_received command_id=%s instance_id=%s token_id=%s node_id=%s command_type=%s operation=%s",
		cmd.CommandID,
		cmd.InstanceID,
		cmd.TokenID,
		cmd.NodeID,
		cmd.CommandType,
		operation,
	)

	response, err := c.handler.HandleCommand(ctx, &cmd)
	if err != nil {
		log.Printf(
			"event=command_handler_failed command_id=%s instance_id=%s token_id=%s node_id=%s operation=%s error=%q",
			cmd.CommandID,
			cmd.InstanceID,
			cmd.TokenID,
			cmd.NodeID,
			operation,
			err.Error(),
		)
		span.RecordError(err)
		span.SetStatus(codes.Error, "command handler failed")
		telemetry.ObserveCommand(operation, "error", "handler_error", time.Since(start).Seconds())
		c.sendErrorResponse(&cmd, "handler_error", err.Error())
		if ackErr := msg.Ack(); ackErr != nil {
			log.Printf(
				"event=command_ack_failed command_id=%s instance_id=%s operation=%s error=%q",
				cmd.CommandID,
				cmd.InstanceID,
				operation,
				ackErr.Error(),
			)
			span.RecordError(ackErr)
		}
		return
	}

	// Запоминаем результат: повторная доставка не должна выполнить действие заново.
	c.guard.remember(cmd.CommandID, response)

	if response == nil {
		log.Printf(
			"event=command_handler_failed command_id=%s instance_id=%s token_id=%s node_id=%s operation=%s error=%q",
			cmd.CommandID,
			cmd.InstanceID,
			cmd.TokenID,
			cmd.NodeID,
			operation,
			"nil response from handler",
		)
		span.SetStatus(codes.Error, "nil response from handler")
		telemetry.ObserveCommand(operation, "error", "nil_response", time.Since(start).Seconds())
		c.sendErrorResponse(&cmd, "nil_response", "handler returned nil response")
		if ackErr := msg.Ack(); ackErr != nil {
			log.Printf(
				"event=command_ack_failed command_id=%s instance_id=%s operation=%s error=%q",
				cmd.CommandID,
				cmd.InstanceID,
				operation,
				ackErr.Error(),
			)
			span.RecordError(ackErr)
		}
		return
	}

	status := string(response.Status)
	errorCode := response.ErrorCode
	if status == "" {
		status = "unknown"
	}
	if errorCode == "" {
		errorCode = "none"
	}
	telemetry.ObserveCommand(operation, status, errorCode, time.Since(start).Seconds())

	if err := c.responder.SendResponse(ctx, response); err != nil {
		log.Printf(
			"event=response_publish_failed command_id=%s instance_id=%s token_id=%s node_id=%s operation=%s status=%s error_code=%s error=%q",
			cmd.CommandID,
			cmd.InstanceID,
			cmd.TokenID,
			cmd.NodeID,
			operation,
			status,
			errorCode,
			err.Error(),
		)
		span.RecordError(err)
		span.SetStatus(codes.Error, "failed to publish response")
		telemetry.ObserveResponse("publish_error", "publish_error")
	} else {
		telemetry.ObserveResponse(status, errorCode)
		span.SetAttributes(
			attribute.String("workflow.response_status", status),
			attribute.String("workflow.error_code", errorCode),
		)
	}

	if ackErr := msg.Ack(); ackErr != nil {
		log.Printf(
			"event=command_ack_failed command_id=%s instance_id=%s token_id=%s node_id=%s operation=%s error=%q",
			cmd.CommandID,
			cmd.InstanceID,
			cmd.TokenID,
			cmd.NodeID,
			operation,
			ackErr.Error(),
		)
		span.RecordError(ackErr)
		span.SetStatus(codes.Error, "failed to ack command")
		return
	}

	if response.Status == ResponseStatusError {
		span.SetStatus(codes.Error, strings.TrimSpace(response.ErrorMessage))
		return
	}
	span.SetStatus(codes.Ok, "command processed")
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
		log.Printf(
			"event=response_publish_failed command_id=%s instance_id=%s token_id=%s node_id=%s status=error error_code=%s error=%q",
			cmd.CommandID,
			cmd.InstanceID,
			cmd.TokenID,
			cmd.NodeID,
			errorCode,
			err.Error(),
		)
		telemetry.ObserveResponse("publish_error", "publish_error")
		return
	}

	telemetry.ObserveResponse(string(response.Status), response.ErrorCode)
}

func (r *Responder) SendResponse(ctx context.Context, resp *ServiceResponse) error {
	subject := fmt.Sprintf("wf.resp.%s", resp.InstanceID)

	data, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal response: %w", err)
	}

	headers := nats.Header{}
	otel.GetTextMapPropagator().Inject(ctx, natsHeaderCarrier{header: headers})
	if v, ok := ctx.Value("session_id").(string); ok && strings.TrimSpace(v) != "" {
		headers.Set("X-Session-Id", strings.TrimSpace(v))
	}
	if v, ok := ctx.Value("operation_id").(string); ok && strings.TrimSpace(v) != "" {
		headers.Set("X-Operation-Id", strings.TrimSpace(v))
	}

	message := &nats.Msg{
		Subject: subject,
		Header:  headers,
		Data:    data,
	}

	_, err = r.js.PublishMsg(message)
	if err != nil {
		return fmt.Errorf("failed to publish response: %w", err)
	}

	log.Printf(
		"event=response_published command_id=%s instance_id=%s token_id=%s node_id=%s subject=%s status=%s error_code=%s",
		resp.CommandID,
		resp.InstanceID,
		resp.TokenID,
		resp.NodeID,
		subject,
		resp.Status,
		resp.ErrorCode,
	)
	return nil
}

func (c *Consumer) Close() {
	if c.conn != nil {
		c.conn.Close()
	}
}

func (c *Consumer) IsConnected() bool {
	return c.conn != nil && c.conn.IsConnected()
}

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
