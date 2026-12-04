package nats

import (
	"testing"
	"time"
)

// Повторная доставка одной команды не должна выполнять действие заново: JetStream
// доставляет at-least-once, а create_* объекты создают.
func TestDeliveryGuardRemembersResult(t *testing.T) {
	t.Parallel()

	g := newDeliveryGuard()
	stored := &ServiceResponse{CommandID: "cmd-1", Status: ResponseStatusSuccess}

	if _, ok := g.seen("cmd-1"); ok {
		t.Fatal("незнакомая команда не должна считаться выполненной")
	}

	g.remember("cmd-1", stored)

	got, ok := g.seen("cmd-1")
	if !ok || got != stored {
		t.Fatalf("ожидался сохранённый ответ, получено %v ok=%v", got, ok)
	}
}

// Пустой command_id отслеживать нельзя: иначе все такие команды сойдутся в одну
// запись, и вторая получит чужой ответ.
func TestDeliveryGuardIgnoresEmptyCommandID(t *testing.T) {
	t.Parallel()

	g := newDeliveryGuard()
	g.remember("", &ServiceResponse{Status: ResponseStatusSuccess})

	if _, ok := g.seen(""); ok {
		t.Fatal("пустой command_id не должен попадать в память результатов")
	}
}

func TestDeliveryGuardForgetsAfterTTL(t *testing.T) {
	t.Parallel()

	g := newDeliveryGuard()
	g.mu.Lock()
	g.results["old"] = guardedResult{
		response: &ServiceResponse{CommandID: "old"},
		at:       time.Now().Add(-resultTTL - time.Minute),
	}
	g.mu.Unlock()

	if _, ok := g.seen("old"); ok {
		t.Fatal("просроченная запись не должна возвращаться")
	}
}

// Движок перестаёт ждать команду по ExpiresAt и может уйти на компенсацию.
// Выполнять её после этого — значит создать объект, про который он уже решил, что его нет.
func TestCommandExpired(t *testing.T) {
	t.Parallel()

	if commandExpired(&WorkflowCommand{}) {
		t.Fatal("команда без ExpiresAt не истекает")
	}
	if commandExpired(&WorkflowCommand{ExpiresAt: time.Now().Add(time.Minute)}) {
		t.Fatal("команда со сроком в будущем не истекла")
	}
	if !commandExpired(&WorkflowCommand{ExpiresAt: time.Now().Add(-time.Second)}) {
		t.Fatal("команда с прошедшим сроком должна считаться истёкшей")
	}
}

// Подписка обязана переживать выполнение: раньше опции не передавались вовсе, и
// действовал серверный дефолт AckWait 30с при бюджете обработчика тоже в 30с.
func TestAckWaitOutlivesTheHandlerBudget(t *testing.T) {
	t.Parallel()

	if commandAckWait <= commandTimeout {
		t.Fatalf("AckWait=%v должен быть больше бюджета обработчика %v", commandAckWait, commandTimeout)
	}
	if commandMaxDeliver < 1 {
		t.Fatalf("MaxDeliver=%d обязан допускать хотя бы одну доставку", commandMaxDeliver)
	}
}
