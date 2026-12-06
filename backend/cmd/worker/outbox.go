package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/postgres"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
)

type outboxStore interface {
	ClaimPending(context.Context, int, time.Duration) ([]postgres.OutboxEvent, error)
	RenewLease(context.Context, postgres.OutboxEvent, time.Duration) (postgres.OutboxEvent, error)
	MarkPublished(context.Context, postgres.OutboxEvent) error
	Reschedule(context.Context, postgres.OutboxEvent, time.Duration) error
}

type outboxPublisher interface {
	PublishOutbox(context.Context, rabbitmq.OutboxEnvelope) error
}

type outboxSettings struct {
	pollInterval   time.Duration
	batchSize      int
	leaseDuration  time.Duration
	retryBaseDelay time.Duration
	retryMaxDelay  time.Duration
}

func runOutboxPublisher(
	ctx context.Context,
	store outboxStore,
	publisher outboxPublisher,
	settings outboxSettings,
) error {
	if settings.pollInterval <= 0 || settings.batchSize < 1 ||
		settings.leaseDuration <= 0 || settings.retryBaseDelay <= 0 ||
		settings.retryMaxDelay < settings.retryBaseDelay {
		return errors.New("invalid outbox worker settings")
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		events, err := store.ClaimPending(ctx, settings.batchSize, settings.leaseDuration)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Printf("outbox publishing failed error_category=claim")
			if !waitOutboxPoll(ctx, settings.pollInterval) {
				return nil
			}
			continue
		}

		for _, event := range events {
			if ctx.Err() != nil {
				return nil
			}
			leasedEvent, err := store.RenewLease(ctx, event, settings.leaseDuration)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				log.Printf("outbox event lease renewal failed event_id=%s error_category=lease", event.ID)
				continue
			}
			event = leasedEvent
			envelope := rabbitmq.OutboxEnvelope{
				OutboxEventID: event.ID,
				EventType:     event.EventType,
				AggregateID:   event.AggregateID,
				Payload:       event.Payload,
			}
			publishTimeout := settings.leaseDuration / 2
			if publishTimeout <= 0 {
				publishTimeout = time.Microsecond
			}
			publishContext, cancelPublish := context.WithTimeout(ctx, publishTimeout)
			publishErr := publisher.PublishOutbox(publishContext, envelope)
			cancelPublish()
			if publishErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				log.Printf("outbox event publication failed event_id=%s error_category=publish", event.ID)
				delay := outboxRetryDelay(settings.retryBaseDelay, settings.retryMaxDelay, event.AttemptCount)
				if err := store.Reschedule(ctx, event, delay); err != nil {
					if ctx.Err() != nil {
						return nil
					}
					log.Printf("outbox event retry scheduling failed event_id=%s error_category=reschedule", event.ID)
				}
				continue
			}
			if err := store.MarkPublished(ctx, event); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				log.Printf("confirmed outbox event could not be marked published event_id=%s error_category=mark_published", event.ID)
			}
		}

		if len(events) < settings.batchSize && !waitOutboxPoll(ctx, settings.pollInterval) {
			return nil
		}
	}
}

func outboxRetryDelay(baseDelay, maxDelay time.Duration, attemptCount int) time.Duration {
	delay := baseDelay
	for attempt := 1; attempt < attemptCount && delay < maxDelay; attempt++ {
		if delay > maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}

func waitOutboxPoll(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
