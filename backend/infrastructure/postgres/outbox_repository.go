package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrOutboxLeaseLost = errors.New("outbox event lease lost")

type OutboxEvent struct {
	ID             string
	EventType      string
	AggregateID    string
	Payload        []byte
	CreatedAt      time.Time
	LeaseExpiresAt time.Time
	AttemptCount   int
}

type OutboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) *OutboxRepository {
	return &OutboxRepository{pool: pool}
}

func (r *OutboxRepository) ClaimPending(
	ctx context.Context,
	batchSize int,
	leaseDuration time.Duration,
) ([]OutboxEvent, error) {
	if batchSize < 1 || leaseDuration.Microseconds() < 1 {
		return nil, errors.New("outbox batch size and lease duration must be positive")
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin outbox claim: %w", err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	rows, err := tx.Query(ctx, `
		WITH pending AS (
			SELECT id
			FROM outbox_events
			WHERE published_at IS NULL AND available_at <= NOW()
			ORDER BY available_at, created_at, id
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE outbox_events AS event
		SET available_at = NOW() + ($2::double precision * INTERVAL '1 microsecond'),
		    attempt_count = event.attempt_count + 1
		FROM pending
		WHERE event.id = pending.id
		RETURNING event.id::text, event.event_type, event.aggregate_id::text,
		          event.payload, event.created_at, event.available_at, event.attempt_count
	`, batchSize, leaseDuration.Microseconds())
	if err != nil {
		return nil, fmt.Errorf("claim pending outbox events: %w", err)
	}

	events := make([]OutboxEvent, 0, batchSize)
	for rows.Next() {
		var event OutboxEvent
		if err := rows.Scan(
			&event.ID,
			&event.EventType,
			&event.AggregateID,
			&event.Payload,
			&event.CreatedAt,
			&event.LeaseExpiresAt,
			&event.AttemptCount,
		); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read claimed outbox event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("read claimed outbox events: %w", err)
	}
	rows.Close()

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit outbox claim: %w", err)
	}
	return events, nil
}

func (r *OutboxRepository) MarkPublished(ctx context.Context, event OutboxEvent) error {
	result, err := r.pool.Exec(ctx, `
		UPDATE outbox_events
		SET published_at = NOW()
		WHERE id = $1 AND published_at IS NULL AND available_at = $2
	`, event.ID, event.LeaseExpiresAt)
	if err != nil {
		return fmt.Errorf("mark outbox event published: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrOutboxLeaseLost
	}
	return nil
}

func (r *OutboxRepository) RenewLease(
	ctx context.Context,
	event OutboxEvent,
	leaseDuration time.Duration,
) (OutboxEvent, error) {
	if leaseDuration.Microseconds() < 1 {
		return OutboxEvent{}, errors.New("outbox lease duration must be positive")
	}
	err := r.pool.QueryRow(ctx, `
		UPDATE outbox_events
		SET available_at = NOW() + ($3::double precision * INTERVAL '1 microsecond')
		WHERE id = $1 AND published_at IS NULL AND available_at = $2
		RETURNING available_at
	`, event.ID, event.LeaseExpiresAt, leaseDuration.Microseconds()).Scan(&event.LeaseExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboxEvent{}, ErrOutboxLeaseLost
	}
	if err != nil {
		return OutboxEvent{}, fmt.Errorf("renew outbox event lease: %w", err)
	}
	return event, nil
}

func (r *OutboxRepository) Reschedule(
	ctx context.Context,
	event OutboxEvent,
	delay time.Duration,
) error {
	if delay.Microseconds() < 1 {
		return errors.New("outbox retry delay must be positive")
	}
	result, err := r.pool.Exec(ctx, `
		UPDATE outbox_events
		SET available_at = NOW() + ($3::double precision * INTERVAL '1 microsecond')
		WHERE id = $1 AND published_at IS NULL AND available_at = $2
	`, event.ID, event.LeaseExpiresAt, delay.Microseconds())
	if err != nil {
		return fmt.Errorf("reschedule outbox event: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrOutboxLeaseLost
	}
	return nil
}
