package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestAwaitConfirmationRejectsNegativeConfirmation(t *testing.T) {
	publisher := confirmationTestPublisher()
	publisher.confirms <- amqp.Confirmation{DeliveryTag: 1, Ack: false}

	err := publisher.awaitConfirmationLocked(context.Background(), 1, "", false)
	if !errors.Is(err, ErrPublishNacked) {
		t.Fatalf("awaitConfirmationLocked() error = %v, want ErrPublishNacked", err)
	}
}

func TestAwaitConfirmationRejectsReturnedMessage(t *testing.T) {
	publisher := confirmationTestPublisher()
	publisher.returns <- amqp.Return{MessageId: "event-1"}
	publisher.confirms <- amqp.Confirmation{DeliveryTag: 1, Ack: true}

	err := publisher.awaitConfirmationLocked(context.Background(), 1, "event-1", true)
	if !errors.Is(err, ErrPublishUnroutable) {
		t.Fatalf("awaitConfirmationLocked() error = %v, want ErrPublishUnroutable", err)
	}
}

func TestAwaitConfirmationConsumesReturnBeforeNextPublication(t *testing.T) {
	publisher := confirmationTestPublisher()
	firstResult := make(chan error, 1)
	go func() {
		firstResult <- publisher.awaitConfirmationLocked(context.Background(), 1, "event-1", true)
	}()
	publisher.returns <- amqp.Return{MessageId: "event-1"}
	select {
	case err := <-firstResult:
		t.Fatalf("first awaitConfirmationLocked() returned before confirmation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	publisher.confirms <- amqp.Confirmation{DeliveryTag: 1, Ack: true}
	var err error
	select {
	case err = <-firstResult:
	case <-time.After(time.Second):
		t.Fatal("first awaitConfirmationLocked() did not finish after confirmation")
	}
	if !errors.Is(err, ErrPublishUnroutable) {
		t.Fatalf("first awaitConfirmationLocked() error = %v, want ErrPublishUnroutable", err)
	}

	publisher.confirms <- amqp.Confirmation{DeliveryTag: 2, Ack: true}
	err = publisher.awaitConfirmationLocked(context.Background(), 2, "event-2", true)
	if err != nil {
		t.Fatalf("second awaitConfirmationLocked() error = %v, want nil", err)
	}
}

func TestAwaitConfirmationReturnsNackAfterReturnedMessage(t *testing.T) {
	publisher := confirmationTestPublisher()
	publisher.returns <- amqp.Return{MessageId: "event-1"}
	publisher.confirms <- amqp.Confirmation{DeliveryTag: 1, Ack: false}

	err := publisher.awaitConfirmationLocked(context.Background(), 1, "event-1", true)
	if !errors.Is(err, ErrPublishNacked) {
		t.Fatalf("awaitConfirmationLocked() error = %v, want ErrPublishNacked", err)
	}
}

func TestAwaitConfirmationWaitsForDelayedConfirmation(t *testing.T) {
	publisher := confirmationTestPublisher()
	result := make(chan error, 1)
	go func() {
		result <- publisher.awaitConfirmationLocked(context.Background(), 1, "event-1", true)
	}()

	publisher.returns <- amqp.Return{MessageId: "event-1"}
	select {
	case err := <-result:
		t.Fatalf("awaitConfirmationLocked() returned before confirmation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	publisher.confirms <- amqp.Confirmation{DeliveryTag: 1, Ack: true}
	select {
	case err := <-result:
		if !errors.Is(err, ErrPublishUnroutable) {
			t.Fatalf("awaitConfirmationLocked() error = %v, want ErrPublishUnroutable", err)
		}
	case <-time.After(time.Second):
		t.Fatal("awaitConfirmationLocked() did not finish after confirmation")
	}
}

func TestAwaitConfirmationRejectsUnexpectedDeliveryTag(t *testing.T) {
	publisher := confirmationTestPublisher()
	publisher.confirms <- amqp.Confirmation{DeliveryTag: 2, Ack: true}

	err := publisher.awaitConfirmationLocked(context.Background(), 1, "", false)
	if !errors.Is(err, ErrPublisherConfirmationMismatch) {
		t.Fatalf("awaitConfirmationLocked() error = %v, want confirmation mismatch", err)
	}
}

func TestAwaitConfirmationHandlesChannelAndConnectionClosure(t *testing.T) {
	tests := []struct {
		name string
		err  error
		send func(*Publisher)
	}{
		{
			name: "channel",
			err:  ErrPublisherChannelClosed,
			send: func(publisher *Publisher) { close(publisher.channelClosed) },
		},
		{
			name: "connection",
			err:  ErrPublisherConnectionClosed,
			send: func(publisher *Publisher) { close(publisher.connClosed) },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			publisher := confirmationTestPublisher()
			test.send(publisher)
			err := publisher.awaitConfirmationLocked(context.Background(), 1, "", false)
			if !errors.Is(err, test.err) {
				t.Fatalf("awaitConfirmationLocked() error = %v, want %v", err, test.err)
			}
		})
	}
}

func TestAwaitConfirmationHandlesContextCancellation(t *testing.T) {
	publisher := confirmationTestPublisher()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- publisher.awaitConfirmationLocked(ctx, 1, "event-1", true)
	}()
	cancel()

	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("awaitConfirmationLocked() error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("awaitConfirmationLocked() did not finish after context cancellation")
	}
}

func TestPublisherRabbitMQIntegration(t *testing.T) {
	connectionURL := os.Getenv("TEST_RABBITMQ_URL")
	if connectionURL == "" {
		t.Skip("set TEST_RABBITMQ_URL to run RabbitMQ publisher integration tests")
	}

	publisher, err := NewPublisher(connectionURL)
	if err != nil {
		t.Fatal("connect to RabbitMQ test broker:", err)
	}
	defer func() {
		if err := publisher.Close(); err != nil {
			t.Errorf("close RabbitMQ test publisher: %v", err)
		}
	}()

	if err := publisher.PublishOutbox(context.Background(), testOutboxEnvelope("message.created")); err != nil {
		t.Fatalf("publish with broker confirmation: %v", err)
	}

	if err := testPublisherNack(publisher); err != nil {
		t.Fatal("exercise broker negative publisher confirmation:", err)
	}
	if err := testPublisherUnroutable(publisher); err != nil {
		t.Fatal("exercise mandatory unroutable publication:", err)
	}

	publisher.mu.Lock()
	err = publisher.channel.Close()
	publisher.mu.Unlock()
	if err != nil {
		t.Fatal("close publisher channel for recovery test:", err)
	}
	if err := publisher.PublishOutbox(context.Background(), testOutboxEnvelope("message.created")); err != nil {
		t.Fatalf("publish after channel failure: %v", err)
	}

	publisher.mu.Lock()
	err = publisher.connection.Close()
	publisher.mu.Unlock()
	if err != nil {
		t.Fatal("close publisher connection for recovery test:", err)
	}
	if err := publisher.PublishOutbox(context.Background(), testOutboxEnvelope("message.created")); err != nil {
		t.Fatalf("publish after connection failure: %v", err)
	}
}

func testPublisherNack(publisher *Publisher) error {
	routingKey := fmt.Sprintf("outbox.test.nack.%d", time.Now().UnixNano())
	queueName := routingKey

	publisher.mu.Lock()
	defer publisher.mu.Unlock()
	if err := publisher.channel.QueueUnbind(OutboxQueueName, "#", OutboxExchangeName, nil); err != nil {
		return fmt.Errorf("unbind wildcard queue: %w", err)
	}
	defer func() {
		_, _ = publisher.channel.QueueDelete(queueName, false, false, false)
		_ = publisher.channel.QueueBind(OutboxQueueName, "#", OutboxExchangeName, false, nil)
	}()

	queue, err := publisher.channel.QueueDeclare(queueName, true, false, false, false, amqp.Table{
		"x-max-length": int32(1),
		"x-overflow":   "reject-publish",
	})
	if err != nil {
		return fmt.Errorf("declare reject-publish test queue: %w", err)
	}
	if err := publisher.channel.QueueBind(queue.Name, routingKey, OutboxExchangeName, false, nil); err != nil {
		return fmt.Errorf("bind reject-publish test queue: %w", err)
	}
	publisher.mu.Unlock()
	firstErr := publisher.PublishOutbox(context.Background(), testOutboxEnvelope(routingKey))
	publisher.mu.Lock()
	if firstErr != nil {
		return fmt.Errorf("publish to reject-publish test queue: %w", firstErr)
	}

	publisher.mu.Unlock()
	err = publisher.PublishOutbox(context.Background(), testOutboxEnvelope(routingKey))
	publisher.mu.Lock()
	if !errors.Is(err, ErrPublishNacked) {
		return fmt.Errorf("second publish error = %v, want ErrPublishNacked", err)
	}
	return nil
}

func testPublisherUnroutable(publisher *Publisher) error {
	publisher.mu.Lock()
	if err := publisher.channel.QueueUnbind(OutboxQueueName, "#", OutboxExchangeName, nil); err != nil {
		publisher.mu.Unlock()
		return fmt.Errorf("unbind wildcard queue: %w", err)
	}
	publisher.mu.Unlock()
	err := publisher.PublishOutbox(context.Background(), testOutboxEnvelope("message.created"))
	publisher.mu.Lock()
	bindErr := publisher.channel.QueueBind(OutboxQueueName, "#", OutboxExchangeName, false, nil)
	publisher.mu.Unlock()
	if bindErr != nil {
		return fmt.Errorf("restore outbox queue binding: %w", bindErr)
	}
	if !errors.Is(err, ErrPublishUnroutable) {
		return fmt.Errorf("unroutable publish error = %v, want ErrPublishUnroutable", err)
	}
	if err := publisher.PublishOutbox(context.Background(), testOutboxEnvelope("message.created")); err != nil {
		return fmt.Errorf("publish routable message after return: %w", err)
	}
	return nil
}

func confirmationTestPublisher() *Publisher {
	return &Publisher{
		confirms:      make(chan amqp.Confirmation, 1),
		returns:       make(chan amqp.Return, 1),
		channelClosed: make(chan *amqp.Error, 1),
		connClosed:    make(chan *amqp.Error, 1),
	}
}

func testOutboxEnvelope(eventType string) OutboxEnvelope {
	return OutboxEnvelope{
		OutboxEventID: fmt.Sprintf("outbox-test-%d", time.Now().UnixNano()),
		EventType:     eventType,
		AggregateID:   "aggregate-test",
		Payload:       []byte(`{"message_id":"message-test"}`),
	}
}
