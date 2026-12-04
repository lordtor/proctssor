package nats

import (
	"sync"
	"time"
)

// JetStream доставляет команды повторно, и до сих пор сервисы этим не управляли:
// подписка создавалась без опций, то есть с серверными дефолтами — AckWait 30 секунд
// и без ограничения на число доставок. Проверено на живом стенде: все durable
// воркеров на WORKFLOW_CMD сидят ровно на этих значениях.
//
// Из этого следовало, что действие, не уложившееся в тридцать секунд, выполнялось
// заново — и так бесконечно. Половина действий не идемпотентна: create_project,
// create_group_access_token, create_issue создают объект при каждом вызове.
const (
	// commandAckWait даёт обработчику закончить, прежде чем NATS сочтёт команду
	// потерянной. Заведомо больше его собственного бюджета.
	commandAckWait = 2 * commandTimeout

	// commandMaxDeliver оставляет запас на честный сбой — упавший процесс должен
	// получить команду снова, — но не даёт молотить одно и то же без конца.
	commandMaxDeliver = 3

	// commandTimeout — бюджет одного выполнения.
	commandTimeout = 30 * time.Second

	// resultTTL — как долго помним результат, чтобы ответить на повтор, не выполняя
	// действие второй раз. Переживает окно AckWait с запасом.
	resultTTL = 10 * time.Minute
)

// deliveryGuard отсекает повторное выполнение уже обработанной команды.
//
// Хранится в памяти: у этих сервисов нет своего состояния, а окно, которое нужно
// закрыть, — это повторная доставка одной команды, а не история за сутки. После
// рестарта память пуста, но там и AckWait начинается заново.
type deliveryGuard struct {
	mu      sync.Mutex
	results map[string]guardedResult
}

type guardedResult struct {
	response *ServiceResponse
	at       time.Time
}

func newDeliveryGuard() *deliveryGuard {
	return &deliveryGuard{results: make(map[string]guardedResult)}
}

// seen возвращает сохранённый ответ, если команда с этим идентификатором уже
// выполнялась. Пустой command_id не отслеживаем: считать все такие команды одной
// было бы хуже, чем выполнить их дважды.
func (g *deliveryGuard) seen(commandID string) (*ServiceResponse, bool) {
	if commandID == "" {
		return nil, false
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	result, ok := g.results[commandID]
	if !ok {
		return nil, false
	}
	if time.Since(result.at) > resultTTL {
		delete(g.results, commandID)
		return nil, false
	}
	return result.response, true
}

// remember сохраняет результат и попутно выметает просроченные записи, чтобы карта
// не росла бесконечно на долгоживущем сервисе.
func (g *deliveryGuard) remember(commandID string, response *ServiceResponse) {
	if commandID == "" || response == nil {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now()
	for id, result := range g.results {
		if now.Sub(result.at) > resultTTL {
			delete(g.results, id)
		}
	}
	g.results[commandID] = guardedResult{response: response, at: now}
}

// commandExpired сообщает, что движок уже перестал ждать эту команду.
//
// Движок проставляет ExpiresAt = CreatedAt + таймаут и по истечении идёт дальше,
// вплоть до компенсации. Выполнять такую команду — значит создать объект, про
// который движок уже решил, что его нет.
func commandExpired(cmd *WorkflowCommand) bool {
	return cmd != nil && !cmd.ExpiresAt.IsZero() && time.Now().After(cmd.ExpiresAt)
}
