package rabbitmq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	QueueName          = "dev.events"
	OutboxExchangeName = "messaging.events"
	OutboxQueueName    = "messaging.events"
)

var (
	ErrPublisherClosed               = errors.New("RabbitMQ publisher is closed")
	ErrPublisherChannelClosed        = errors.New("RabbitMQ publisher channel closed")
	ErrPublisherConnectionClosed     = errors.New("RabbitMQ publisher connection closed")
	ErrPublisherConfirmationMismatch = errors.New("RabbitMQ publisher confirmation sequence mismatch")
	ErrPublishNacked                 = errors.New("RabbitMQ negatively confirmed publication")
	ErrPublishUnroutable             = errors.New("RabbitMQ returned unroutable publication")
)

type OutboxEnvelope struct {
	OutboxEventID string          `json:"outbox_event_id"`
	EventType     string          `json:"event_type"`
	AggregateID   string          `json:"aggregate_id"`
	Payload       json.RawMessage `json:"payload"`
}

type Publisher struct {
	connectionURL string
	connection    *amqp.Connection
	channel       *amqp.Channel
	confirms      chan amqp.Confirmation
	returns       chan amqp.Return
	channelClosed chan *amqp.Error
	connClosed    chan *amqp.Error
	mu            sync.Mutex
	closed        bool
}

func NewPublisher(connectionURL string) (*Publisher, error) {
	publisher := &Publisher{connectionURL: connectionURL}
	publisher.mu.Lock()
	err := publisher.connectLocked()
	publisher.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return publisher, nil
}

func (p *Publisher) connectLocked() error {
	connection, err := amqp.Dial(p.connectionURL)
	if err != nil {
		return errors.New("connect to RabbitMQ (check RABBITMQ_URL)")
	}

	channel, err := connection.Channel()
	if err != nil {
		_ = connection.Close()
		return errors.New("open RabbitMQ channel")
	}
	if _, err := channel.QueueDeclare(QueueName, true, false, false, false, nil); err != nil {
		_ = channel.Close()
		_ = connection.Close()
		return errors.New("declare RabbitMQ queue")
	}
	if err := channel.ExchangeDeclare(OutboxExchangeName, "topic", true, false, false, false, nil); err != nil {
		_ = channel.Close()
		_ = connection.Close()
		return errors.New("declare outbox RabbitMQ exchange")
	}
	queue, err := channel.QueueDeclare(OutboxQueueName, true, false, false, false, nil)
	if err != nil {
		_ = channel.Close()
		_ = connection.Close()
		return errors.New("declare outbox RabbitMQ queue")
	}
	if err := channel.QueueBind(queue.Name, "#", OutboxExchangeName, false, nil); err != nil {
		_ = channel.Close()
		_ = connection.Close()
		return errors.New("bind outbox RabbitMQ queue")
	}
	if err := channel.Confirm(false); err != nil {
		_ = channel.Close()
		_ = connection.Close()
		return errors.New("enable RabbitMQ publisher confirms")
	}

	p.connection = connection
	p.channel = channel
	p.confirms = channel.NotifyPublish(make(chan amqp.Confirmation, 1))
	p.returns = channel.NotifyReturn(make(chan amqp.Return, 1))
	p.channelClosed = channel.NotifyClose(make(chan *amqp.Error, 1))
	p.connClosed = connection.NotifyClose(make(chan *amqp.Error, 1))
	return nil
}

func (p *Publisher) Publish(ctx context.Context, event Event) error {
	body, err := json.Marshal(event)
	if err != nil {
		return errors.New("encode event")
	}
	return p.publish(ctx, "", QueueName, event.ID, false, body)
}

func (p *Publisher) PublishOutbox(ctx context.Context, event OutboxEnvelope) error {
	if strings.TrimSpace(event.OutboxEventID) == "" ||
		strings.TrimSpace(event.EventType) == "" ||
		strings.TrimSpace(event.AggregateID) == "" ||
		len(event.Payload) == 0 || !json.Valid(event.Payload) {
		return errors.New("invalid outbox event envelope")
	}
	body, err := json.Marshal(event)
	if err != nil {
		return errors.New("encode outbox event")
	}
	return p.publish(ctx, OutboxExchangeName, event.EventType, event.OutboxEventID, true, body)
}

func (p *Publisher) publish(
	ctx context.Context,
	exchange, routingKey, messageID string,
	mandatory bool,
	body []byte,
) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return ErrPublisherClosed
	}
	if !p.readyLocked() {
		p.disconnectLocked()
		if err := p.connectLocked(); err != nil {
			return err
		}
	}

	deliveryTag := p.channel.GetNextPublishSeqNo()
	if err := p.channel.PublishWithContext(ctx, exchange, routingKey, mandatory, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    messageID,
		Body:         body,
	}); err != nil {
		p.disconnectLocked()
		return fmt.Errorf("publish to RabbitMQ: %w", err)
	}

	if err := p.awaitConfirmationLocked(ctx, deliveryTag, mandatory); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, ErrPublisherChannelClosed) || errors.Is(err, ErrPublisherConnectionClosed) ||
			errors.Is(err, ErrPublisherConfirmationMismatch) {
			p.disconnectLocked()
		}
		return err
	}
	return nil
}

func (p *Publisher) awaitConfirmationLocked(
	ctx context.Context,
	deliveryTag uint64,
	mandatory bool,
) error {
	returns := p.returns
	returned := false
	for {
		select {
		case confirmation, ok := <-p.confirms:
			if !ok {
				return ErrPublisherChannelClosed
			}
			if confirmation.DeliveryTag != deliveryTag {
				return fmt.Errorf("%w: got tag %d, want %d",
					ErrPublisherConfirmationMismatch, confirmation.DeliveryTag, deliveryTag)
			}
			if !confirmation.Ack {
				return ErrPublishNacked
			}
			if mandatory && !returned {
				select {
				case _, ok := <-returns:
					if ok {
						returned = true
					}
				default:
				}
			}
			if returned {
				return ErrPublishUnroutable
			}
			return nil
		case _, ok := <-returns:
			if !ok {
				returns = nil
				continue
			}
			if mandatory {
				returned = true
			}
		case <-p.channelClosed:
			return ErrPublisherChannelClosed
		case <-p.connClosed:
			return ErrPublisherConnectionClosed
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (p *Publisher) readyLocked() bool {
	return p.connection != nil && p.channel != nil &&
		!p.connection.IsClosed() && !p.channel.IsClosed()
}

func (p *Publisher) Ready() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.closed && p.readyLocked()
}

func (p *Publisher) disconnectLocked() {
	channel, connection := p.channel, p.connection
	p.channel = nil
	p.connection = nil
	p.confirms = nil
	p.returns = nil
	p.channelClosed = nil
	p.connClosed = nil
	if channel != nil {
		_ = channel.Close()
	}
	if connection != nil {
		_ = connection.Close()
	}
}

func (p *Publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	channel, connection := p.channel, p.connection
	p.channel = nil
	p.connection = nil
	if channel != nil {
		if err := channel.Close(); err != nil {
			if connection != nil {
				_ = connection.Close()
			}
			return errors.New("close RabbitMQ publisher channel")
		}
	}
	if connection != nil {
		if err := connection.Close(); err != nil {
			return errors.New("close RabbitMQ publisher connection")
		}
	}
	return nil
}
