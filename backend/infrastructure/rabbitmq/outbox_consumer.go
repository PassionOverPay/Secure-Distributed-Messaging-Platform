package rabbitmq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	OutboxConsumerPrefetch     = 8
	OutboxConsumerConcurrency  = 4
	outboxConsumerRetryDelay   = time.Second
	outboxConsumerMaximumDelay = 30 * time.Second
)

var ErrInvalidOutboxEnvelope = errors.New("invalid outbox event envelope")
var ErrUnsupportedOutboxEvent = errors.New("unsupported outbox event type")

func DecodeOutboxEnvelope(body []byte) (OutboxEnvelope, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var envelope OutboxEnvelope
	if err := decoder.Decode(&envelope); err != nil {
		return OutboxEnvelope{}, fmt.Errorf("%w: %v", ErrInvalidOutboxEnvelope, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return OutboxEnvelope{}, ErrInvalidOutboxEnvelope
	}
	payload := bytes.TrimSpace(envelope.Payload)
	if strings.TrimSpace(envelope.OutboxEventID) == "" ||
		strings.TrimSpace(envelope.EventType) == "" ||
		strings.TrimSpace(envelope.AggregateID) == "" ||
		len(envelope.Payload) == 0 || !json.Valid(envelope.Payload) ||
		len(payload) == 0 || payload[0] != '{' {
		return OutboxEnvelope{}, ErrInvalidOutboxEnvelope
	}
	return envelope, nil
}

func ConsumeOutboxEvents(
	ctx context.Context,
	connectionURL string,
	handler func(context.Context, OutboxEnvelope) error,
) error {
	if handler == nil {
		return errors.New("outbox event handler is required")
	}

	retryDelay := outboxConsumerRetryDelay
	for ctx.Err() == nil {
		err := consumeOutboxSession(ctx, connectionURL, handler)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			log.Printf("RabbitMQ outbox consumer unavailable; reconnecting")
		}
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		if retryDelay < outboxConsumerMaximumDelay {
			retryDelay *= 2
			if retryDelay > outboxConsumerMaximumDelay {
				retryDelay = outboxConsumerMaximumDelay
			}
		}
	}
	return nil
}

func consumeOutboxSession(
	ctx context.Context,
	connectionURL string,
	handler func(context.Context, OutboxEnvelope) error,
) error {
	connection, err := dialOutboxConnection(ctx, connectionURL)
	if err != nil {
		return errors.New("connect to RabbitMQ outbox consumer")
	}
	defer func() {
		if err := connection.Close(); err != nil {
			log.Printf("close RabbitMQ outbox consumer connection")
		}
	}()

	channel, err := connection.Channel()
	if err != nil {
		return errors.New("open RabbitMQ outbox consumer channel")
	}
	defer func() {
		if err := channel.Close(); err != nil {
			log.Printf("close RabbitMQ outbox consumer channel")
		}
	}()
	if err := declareOutboxTopology(channel); err != nil {
		return err
	}
	if err := channel.Qos(OutboxConsumerPrefetch, 0, false); err != nil {
		return errors.New("configure RabbitMQ outbox consumer prefetch")
	}
	deliveries, err := channel.Consume(OutboxQueueName, "", false, false, false, false, nil)
	if err != nil {
		return errors.New("start RabbitMQ outbox consumer")
	}

	connectionClosed := connection.NotifyClose(make(chan *amqp.Error, 1))
	channelClosed := channel.NotifyClose(make(chan *amqp.Error, 1))
	sessionContext, cancelSession := context.WithCancel(ctx)
	jobs := make(chan amqp.Delivery, OutboxConsumerPrefetch)
	results := make(chan outboxDeliveryResult, OutboxConsumerPrefetch)
	var workers sync.WaitGroup
	for i := 0; i < OutboxConsumerConcurrency; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				select {
				case <-sessionContext.Done():
					return
				case delivery, ok := <-jobs:
					if !ok {
						return
					}
					err := processOutboxBody(sessionContext, delivery.Body, handler)
					if err != nil && !isPermanentOutboxError(err) &&
						!waitOutboxConsumerRetry(sessionContext) {
						return
					}
					select {
					case results <- outboxDeliveryResult{delivery: delivery, err: err}:
					case <-sessionContext.Done():
						return
					}
				}
			}
		}()
	}
	defer func() {
		cancelSession()
		close(jobs)
		workers.Wait()
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-connectionClosed:
			if !ok {
				return errors.New("RabbitMQ outbox consumer connection closed")
			}
			return errors.New("RabbitMQ outbox consumer connection closed")
		case _, ok := <-channelClosed:
			if !ok {
				return errors.New("RabbitMQ outbox consumer channel closed")
			}
			return errors.New("RabbitMQ outbox consumer channel closed")
		case delivery, ok := <-deliveries:
			if !ok {
				return errors.New("RabbitMQ outbox delivery channel closed")
			}
			select {
			case jobs <- delivery:
			case <-ctx.Done():
				return nil
			}
		case result := <-results:
			if result.err != nil {
				if isPermanentOutboxError(result.err) {
					log.Printf("RabbitMQ outbox event dead-lettered: %v", result.err)
				} else {
					log.Printf("RabbitMQ outbox event will be retried: %v", result.err)
				}
			}
			if err := settleOutboxDelivery(result.delivery, result.err); err != nil {
				return err
			}
		}
	}
}

func dialOutboxConnection(ctx context.Context, connectionURL string) (*amqp.Connection, error) {
	var stopCancellation func() bool
	connection, err := amqp.DialConfig(connectionURL, amqp.Config{
		Dial: func(network, address string) (net.Conn, error) {
			conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			stopCancellation = context.AfterFunc(ctx, func() {
				_ = conn.Close()
			})
			return conn, nil
		},
	})
	if stopCancellation != nil {
		stopCancellation()
	}
	return connection, err
}

type outboxDeliveryResult struct {
	delivery amqp.Delivery
	err      error
}

func processOutboxBody(
	ctx context.Context,
	body []byte,
	handler func(context.Context, OutboxEnvelope) error,
) error {
	envelope, err := DecodeOutboxEnvelope(body)
	if err != nil {
		return err
	}
	return handler(ctx, envelope)
}

func settleOutboxDelivery(delivery amqp.Delivery, processingErr error) error {
	if processingErr != nil {
		requeue := !isPermanentOutboxError(processingErr)
		if err := delivery.Nack(false, requeue); err != nil {
			return fmt.Errorf("negative-acknowledge RabbitMQ outbox delivery: %w", err)
		}
		return nil
	}
	if err := delivery.Ack(false); err != nil {
		return fmt.Errorf("acknowledge RabbitMQ outbox delivery: %w", err)
	}
	return nil
}

func isPermanentOutboxError(err error) bool {
	return errors.Is(err, ErrInvalidOutboxEnvelope) ||
		errors.Is(err, ErrUnsupportedOutboxEvent)
}

func waitOutboxConsumerRetry(ctx context.Context) bool {
	timer := time.NewTimer(outboxConsumerRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
