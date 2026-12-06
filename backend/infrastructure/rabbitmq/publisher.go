package rabbitmq

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

const QueueName = "dev.events"

type Publisher struct {
	connection *amqp.Connection
	channel    *amqp.Channel
	confirms   <-chan amqp.Confirmation
	queue      amqp.Queue
	mu         sync.Mutex
}

func NewPublisher(connectionURL string) (*Publisher, error) {
	connection, err := amqp.Dial(connectionURL)
	if err != nil {
		return nil, errors.New("connect to RabbitMQ (check RABBITMQ_URL)")
	}

	channel, err := connection.Channel()
	if err != nil {
		_ = connection.Close()
		return nil, errors.New("open RabbitMQ channel")
	}

	queue, err := channel.QueueDeclare(QueueName, true, false, false, false, nil)
	if err != nil {
		_ = channel.Close()
		_ = connection.Close()
		return nil, errors.New("declare RabbitMQ queue")
	}

	if err := channel.Confirm(false); err != nil {
		_ = channel.Close()
		_ = connection.Close()
		return nil, errors.New("enable RabbitMQ publisher confirms")
	}

	return &Publisher{
		connection: connection,
		channel:    channel,
		confirms:   channel.NotifyPublish(make(chan amqp.Confirmation, 1)),
		queue:      queue,
	}, nil
}

func (p *Publisher) Publish(ctx context.Context, event Event) error {
	body, err := json.Marshal(event)
	if err != nil {
		return errors.New("encode event")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.Ready() {
		return errors.New("RabbitMQ connection is not ready")
	}
	if err := p.channel.PublishWithContext(ctx, "", p.queue.Name, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		Body:         body,
	}); err != nil {
		return errors.New("publish event to RabbitMQ")
	}

	select {
	case confirmation, ok := <-p.confirms:
		if !ok || !confirmation.Ack {
			return errors.New("RabbitMQ did not confirm event")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Publisher) Ready() bool {
	return !p.connection.IsClosed() && !p.channel.IsClosed()
}

func (p *Publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	channelErr := p.channel.Close()
	connectionErr := p.connection.Close()
	if channelErr != nil || connectionErr != nil {
		return errors.New("close RabbitMQ publisher")
	}
	return nil
}
