package rabbitmq

import (
	"context"
	"errors"
	"log"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

func Consume(ctx context.Context, connectionURL string, handler func(context.Context, []byte) error) error {
	retryDelay := time.Second
	for ctx.Err() == nil {
		err := consumeSession(ctx, connectionURL, handler)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			log.Printf("RabbitMQ consumer unavailable; reconnecting")
		}

		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		if retryDelay < 30*time.Second {
			retryDelay *= 2
			if retryDelay > 30*time.Second {
				retryDelay = 30 * time.Second
			}
		}
	}
	return nil
}

func consumeSession(ctx context.Context, connectionURL string, handler func(context.Context, []byte) error) error {
	connection, err := amqp.Dial(connectionURL)
	if err != nil {
		return errors.New("connect to RabbitMQ")
	}
	defer func() {
		if err := connection.Close(); err != nil {
			log.Printf("close RabbitMQ connection")
		}
	}()

	channel, err := connection.Channel()
	if err != nil {
		return errors.New("open RabbitMQ channel")
	}
	defer func() {
		if err := channel.Close(); err != nil {
			log.Printf("close RabbitMQ channel")
		}
	}()

	if _, err := channel.QueueDeclare(QueueName, true, false, false, false, nil); err != nil {
		return errors.New("declare RabbitMQ queue")
	}
	if err := channel.Qos(1, 0, false); err != nil {
		return errors.New("configure RabbitMQ consumer")
	}
	deliveries, err := channel.Consume(QueueName, "", false, false, false, false, nil)
	if err != nil {
		return errors.New("start RabbitMQ consumer")
	}

	closed := connection.NotifyClose(make(chan *amqp.Error, 1))
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-closed:
			if !ok {
				return errors.New("RabbitMQ connection closed")
			}
			return errors.New("RabbitMQ connection closed")
		case delivery, ok := <-deliveries:
			if !ok {
				return errors.New("RabbitMQ delivery channel closed")
			}
			if err := handler(ctx, delivery.Body); err != nil {
				requeue := !errors.Is(err, ErrInvalidEvent)
				if nackErr := delivery.Nack(false, requeue); nackErr != nil {
					return errors.New("reject RabbitMQ delivery")
				}
				if requeue {
					log.Printf("event processing failed; delivery will be retried")
				} else {
					log.Printf("invalid event rejected without requeue")
				}
				if !requeue {
					continue
				}
				if !waitForRetry(ctx) {
					return nil
				}
				continue
			}
			if err := delivery.Ack(false); err != nil {
				return errors.New("acknowledge RabbitMQ delivery")
			}
		}
	}
}

func waitForRetry(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
