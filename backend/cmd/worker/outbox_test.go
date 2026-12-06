package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/postgres"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
)

type fakeOutboxStore struct {
	events      []postgres.OutboxEvent
	renewErr    error
	markErr     error
	retryErr    error
	marked      chan postgres.OutboxEvent
	rescheduled chan time.Duration
	claimCount  int
}

func (s *fakeOutboxStore) ClaimPending(
	ctx context.Context,
	_ int,
	_ time.Duration,
) ([]postgres.OutboxEvent, error) {
	if s.claimCount == 0 {
		s.claimCount++
		return s.events, nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *fakeOutboxStore) RenewLease(
	_ context.Context,
	event postgres.OutboxEvent,
	leaseDuration time.Duration,
) (postgres.OutboxEvent, error) {
	if s.renewErr != nil {
		return postgres.OutboxEvent{}, s.renewErr
	}
	event.LeaseExpiresAt = time.Now().Add(leaseDuration)
	return event, nil
}

func (s *fakeOutboxStore) MarkPublished(_ context.Context, event postgres.OutboxEvent) error {
	if s.marked != nil {
		s.marked <- event
	}
	return s.markErr
}

func (s *fakeOutboxStore) Reschedule(
	_ context.Context,
	_ postgres.OutboxEvent,
	delay time.Duration,
) error {
	if s.rescheduled != nil {
		s.rescheduled <- delay
	}
	return s.retryErr
}

type fakeOutboxPublisher struct {
	publish func(context.Context, rabbitmq.OutboxEnvelope) error
}

func (p fakeOutboxPublisher) PublishOutbox(
	ctx context.Context,
	event rabbitmq.OutboxEnvelope,
) error {
	return p.publish(ctx, event)
}

func TestOutboxRetryDelayUsesExponentialBackoffAndMaximum(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 0, want: time.Second},
		{attempt: 1, want: time.Second},
		{attempt: 2, want: 2 * time.Second},
		{attempt: 3, want: 4 * time.Second},
		{attempt: 4, want: 5 * time.Second},
		{attempt: 100, want: 5 * time.Second},
	}
	for _, test := range tests {
		if got := outboxRetryDelay(time.Second, 5*time.Second, test.attempt); got != test.want {
			t.Errorf("outboxRetryDelay(..., %d) = %s, want %s", test.attempt, got, test.want)
		}
	}
}

func TestOutboxPublisherMarksOnlyAfterSuccessfulPublish(t *testing.T) {
	store := &fakeOutboxStore{
		events: []postgres.OutboxEvent{testOutboxEvent()},
		marked: make(chan postgres.OutboxEvent, 1),
	}
	published := false
	publisher := fakeOutboxPublisher{publish: func(_ context.Context, event rabbitmq.OutboxEnvelope) error {
		published = true
		if event.OutboxEventID != "event-1" || event.EventType != "message.created" ||
			event.AggregateID != "aggregate-1" || string(event.Payload) != `{"message_id":"message-1"}` {
			t.Fatalf("published envelope = %+v", event)
		}
		return nil
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runOutboxPublisher(ctx, store, publisher, testOutboxSettings())
	}()
	marked := <-store.marked
	if !published || marked.ID != "event-1" {
		t.Fatal("event was marked before publication completed")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runOutboxPublisher() error = %v", err)
	}
}

func TestOutboxPublisherSchedulesFailedPublishWithBackoff(t *testing.T) {
	store := &fakeOutboxStore{
		events:      []postgres.OutboxEvent{testOutboxEvent()},
		rescheduled: make(chan time.Duration, 1),
	}
	publisher := fakeOutboxPublisher{publish: func(context.Context, rabbitmq.OutboxEnvelope) error {
		return errors.New("broker unavailable")
	}}
	settings := testOutboxSettings()
	settings.batchSize = 1
	settings.retryBaseDelay = time.Second
	settings.retryMaxDelay = 10 * time.Second
	event := testOutboxEvent()
	event.AttemptCount = 3
	store.events = []postgres.OutboxEvent{event}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runOutboxPublisher(ctx, store, publisher, settings)
	}()
	if delay := <-store.rescheduled; delay != 4*time.Second {
		t.Fatalf("retry delay = %s, want 4s", delay)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runOutboxPublisher() error = %v", err)
	}
	if store.marked != nil && len(store.marked) != 0 {
		t.Fatal("failed publication was marked as published")
	}
}

func TestOutboxPublisherLeavesConfirmedEventForLeaseRecoveryWhenMarkFails(t *testing.T) {
	store := &fakeOutboxStore{
		events:  []postgres.OutboxEvent{testOutboxEvent()},
		markErr: errors.New("database unavailable"),
		marked:  make(chan postgres.OutboxEvent, 1),
	}
	publisher := fakeOutboxPublisher{publish: func(context.Context, rabbitmq.OutboxEnvelope) error {
		return nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runOutboxPublisher(ctx, store, publisher, testOutboxSettings())
	}()
	<-store.marked
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runOutboxPublisher() error = %v", err)
	}
	if store.rescheduled != nil && len(store.rescheduled) != 0 {
		t.Fatal("confirmed publication was rescheduled after mark failure")
	}
}

func TestOutboxPublisherStopsOnGracefulShutdown(t *testing.T) {
	store := &fakeOutboxStore{events: []postgres.OutboxEvent{testOutboxEvent()}}
	publishStarted := make(chan struct{})
	publisher := fakeOutboxPublisher{publish: func(ctx context.Context, _ rabbitmq.OutboxEnvelope) error {
		close(publishStarted)
		<-ctx.Done()
		return ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runOutboxPublisher(ctx, store, publisher, testOutboxSettings())
	}()
	<-publishStarted
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runOutboxPublisher() error = %v", err)
	}
	if store.marked != nil && len(store.marked) != 0 {
		t.Fatal("event was marked while publication was canceled")
	}
}

func TestRunWorkerLoopsWaitsForGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- runWorkerLoops(ctx, func(ctx context.Context) error {
			<-ctx.Done()
			stopped <- struct{}{}
			return nil
		})
	}()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runWorkerLoops() error = %v", err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("worker loop was not joined during shutdown")
	}
}

func testOutboxEvent() postgres.OutboxEvent {
	return postgres.OutboxEvent{
		ID:             "event-1",
		EventType:      "message.created",
		AggregateID:    "aggregate-1",
		Payload:        []byte(`{"message_id":"message-1"}`),
		LeaseExpiresAt: time.Now().Add(time.Minute),
		AttemptCount:   1,
	}
}

func testOutboxSettings() outboxSettings {
	return outboxSettings{
		pollInterval:   time.Millisecond,
		batchSize:      2,
		leaseDuration:  time.Minute,
		retryBaseDelay: time.Second,
		retryMaxDelay:  time.Minute,
	}
}
