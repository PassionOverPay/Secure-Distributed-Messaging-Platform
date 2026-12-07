package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

type fakeAcknowledger struct {
	ackCount    int
	nackCount   int
	nackRequeue bool
	ackErr      error
	nackErr     error
	deliveryTag uint64
}

func (a *fakeAcknowledger) Ack(tag uint64, _ bool) error {
	a.ackCount++
	a.deliveryTag = tag
	return a.ackErr
}

func (a *fakeAcknowledger) Nack(tag uint64, _ bool, requeue bool) error {
	a.nackCount++
	a.deliveryTag = tag
	a.nackRequeue = requeue
	return a.nackErr
}

func (*fakeAcknowledger) Reject(uint64, bool) error {
	return nil
}

func TestDecodeOutboxEnvelopeValidatesShape(t *testing.T) {
	body := []byte(`{"outbox_event_id":"event-1","event_type":"message.created","aggregate_id":"message-1","payload":{"message_id":"message-1"}}`)
	envelope, err := DecodeOutboxEnvelope(body)
	if err != nil {
		t.Fatal(err)
	}
	if envelope.EventType != "message.created" || envelope.AggregateID != "message-1" {
		t.Fatalf("decoded envelope = %+v", envelope)
	}

	for _, malformed := range [][]byte{
		[]byte(`{"outbox_event_id":"","event_type":"message.created","aggregate_id":"message-1","payload":{}}`),
		[]byte(`{"outbox_event_id":"event-1","event_type":"message.created","aggregate_id":"message-1","payload":[]}`),
		[]byte(`{"outbox_event_id":"event-1","event_type":"message.created","aggregate_id":"message-1","payload":{},"unknown":true}`),
		[]byte(`{"outbox_event_id":"event-1","event_type":"message.created","aggregate_id":"message-1","payload":{}} {}`),
	} {
		if _, err := DecodeOutboxEnvelope(malformed); !errors.Is(err, ErrInvalidOutboxEnvelope) {
			t.Errorf("DecodeOutboxEnvelope(%s) error = %v, want invalid envelope", malformed, err)
		}
	}
}

func TestOutboxConsumerAcksOnlySuccessfulProcessing(t *testing.T) {
	tests := []struct {
		name        string
		body        []byte
		handlerErr  error
		wantErr     error
		wantAck     int
		wantNack    int
		wantRequeue bool
		wantHandler bool
	}{
		{
			name:        "valid message",
			body:        validOutboxEnvelopeBody(),
			wantAck:     1,
			wantHandler: true,
		},
		{
			name:     "malformed envelope",
			body:     []byte(`{"event_type":`),
			wantErr:  ErrInvalidOutboxEnvelope,
			wantNack: 1,
		},
		{
			name:        "unsupported event",
			body:        []byte(`{"outbox_event_id":"event-1","event_type":"message.deleted","aggregate_id":"message-1","payload":{}}`),
			handlerErr:  ErrUnsupportedOutboxEvent,
			wantErr:     ErrUnsupportedOutboxEvent,
			wantNack:    1,
			wantHandler: true,
		},
		{
			name:        "processing failure",
			body:        validOutboxEnvelopeBody(),
			handlerErr:  errors.New("database transaction failed"),
			wantErr:     errors.New("database transaction failed"),
			wantNack:    1,
			wantRequeue: true,
			wantHandler: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			acknowledger := &fakeAcknowledger{}
			delivery := amqp.Delivery{
				Acknowledger: acknowledger,
				DeliveryTag:  17,
				Body:         test.body,
			}
			handlerCalled := false
			err := processOutboxBody(context.Background(), delivery.Body, func(context.Context, OutboxEnvelope) error {
				handlerCalled = true
				return test.handlerErr
			})
			if test.wantErr == nil {
				if err != nil {
					t.Fatalf("processOutboxBody() error = %v", err)
				}
			} else if err == nil ||
				(!errors.Is(err, test.wantErr) && err.Error() != test.wantErr.Error()) {
				t.Fatalf("processOutboxBody() error = %v, want %v", err, test.wantErr)
			}
			if settleErr := settleOutboxDelivery(delivery, err); settleErr != nil {
				t.Fatal("settle delivery:", settleErr)
			}
			if handlerCalled != test.wantHandler || acknowledger.ackCount != test.wantAck ||
				acknowledger.nackCount != test.wantNack ||
				acknowledger.nackRequeue != test.wantRequeue ||
				acknowledger.deliveryTag != 17 {
				t.Fatalf("handler=%t ack=%d nack=%d requeue=%t tag=%d",
					handlerCalled, acknowledger.ackCount, acknowledger.nackCount,
					acknowledger.nackRequeue, acknowledger.deliveryTag)
			}
		})
	}
}

func TestOutboxConsumerStopsOnGracefulCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ConsumeOutboxEvents(ctx, "", func(context.Context, OutboxEnvelope) error {
		t.Fatal("handler called after cancellation")
		return nil
	}); err != nil {
		t.Fatalf("ConsumeOutboxEvents() error = %v, want nil", err)
	}
}

func TestOutboxConsumerDialStopsDuringGracefulCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal("listen for AMQP handshake test:", err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		accepted <- conn
		buffer := make([]byte, 1)
		_, _ = conn.Read(buffer)
		_ = conn.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	dialResult := make(chan error, 1)
	go func() {
		connection, err := dialOutboxConnection(ctx, "amqp://guest:guest@"+listener.Addr().String()+"/")
		if connection != nil {
			_ = connection.Close()
		}
		dialResult <- err
	}()
	select {
	case conn := <-accepted:
		defer conn.Close()
	case <-time.After(time.Second):
		cancel()
		t.Fatal("AMQP client did not connect to handshake test listener")
	}
	cancel()
	select {
	case err := <-dialResult:
		if err == nil {
			t.Fatal("dial unexpectedly succeeded without an AMQP handshake")
		}
	case <-time.After(time.Second):
		t.Fatal("AMQP dial did not stop after context cancellation")
	}
}

func TestOutboxConsumerRabbitMQIntegration(t *testing.T) {
	connectionURL := os.Getenv("TEST_RABBITMQ_URL")
	if connectionURL == "" {
		t.Skip("set TEST_RABBITMQ_URL to run RabbitMQ outbox consumer integration tests")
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

	eventID := fmt.Sprintf("consumer-test-%d", time.Now().UnixNano())
	received := make(chan OutboxEnvelope, 1)
	var attemptsMu sync.Mutex
	attempts := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	consumerDone := make(chan error, 1)
	go func() {
		consumerDone <- ConsumeOutboxEvents(ctx, connectionURL, func(
			_ context.Context,
			envelope OutboxEnvelope,
		) error {
			if envelope.OutboxEventID == eventID {
				attemptsMu.Lock()
				attempts++
				attempt := attempts
				attemptsMu.Unlock()
				if attempt == 1 {
					return errors.New("injected transient processing failure")
				}
				received <- envelope
			}
			return nil
		})
	}()

	if err := publisher.PublishOutbox(context.Background(), OutboxEnvelope{
		OutboxEventID: eventID,
		EventType:     "message.created",
		AggregateID:   "consumer-test-message",
		Payload:       []byte(`{"message_id":"consumer-test-message"}`),
	}); err != nil {
		t.Fatal("publish test event to RabbitMQ outbox:", err)
	}
	select {
	case envelope := <-received:
		if envelope.OutboxEventID != eventID {
			t.Fatalf("received event ID = %q, want %q", envelope.OutboxEventID, eventID)
		}
		attemptsMu.Lock()
		attemptCount := attempts
		attemptsMu.Unlock()
		if attemptCount < 2 {
			t.Fatalf("processing attempts = %d, want redelivery after NACK", attemptCount)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("outbox consumer did not receive the RabbitMQ event")
	}

	cancel()
	select {
	case err := <-consumerDone:
		if err != nil {
			t.Fatalf("outbox consumer shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("outbox consumer did not stop after cancellation")
	}
}

func validOutboxEnvelopeBody() []byte {
	return []byte(`{"outbox_event_id":"event-1","event_type":"message.created","aggregate_id":"message-1","payload":{"message_id":"message-1"}}`)
}
