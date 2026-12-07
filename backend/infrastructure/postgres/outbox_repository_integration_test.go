package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOutboxRepositoryPostgresIntegration(t *testing.T) {
	t.Run("failed published timestamp update leaves event pending", func(t *testing.T) {
		pool := newMessagingIntegrationPool(t)
		ctx := context.Background()
		eventID := insertOutboxTestEvent(t, pool)
		repository := NewOutboxRepository(pool)
		claimed, err := repository.ClaimPending(ctx, 1, time.Minute)
		if err != nil {
			t.Fatal("claim outbox event:", err)
		}
		event := findOutboxTestEvent(t, claimed, eventID)
		_, err = pool.Exec(ctx, `
			CREATE FUNCTION fail_test_outbox_mark() RETURNS trigger
			LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'injected published timestamp update failure';
			END;
			$$;
			CREATE TRIGGER fail_test_outbox_mark
			BEFORE UPDATE OF published_at ON outbox_events
			FOR EACH ROW WHEN (NEW.published_at IS NOT NULL)
			EXECUTE FUNCTION fail_test_outbox_mark();
		`)
		if err != nil {
			t.Fatal("install published timestamp failure trigger:", err)
		}

		if err := repository.MarkPublished(ctx, event); err == nil {
			t.Fatal("MarkPublished() succeeded despite PostgreSQL trigger failure")
		}
		var publishedAt *time.Time
		if err := pool.QueryRow(ctx, `
			SELECT published_at FROM outbox_events WHERE id = $1
		`, eventID).Scan(&publishedAt); err != nil {
			t.Fatal("read published timestamp after failure:", err)
		}
		if publishedAt != nil {
			t.Fatal("event was marked published despite the failed database update")
		}
	})

	t.Run("claim and expired lease recovery", func(t *testing.T) {
		pool := newMessagingIntegrationPool(t)
		ctx := context.Background()
		eventID := insertOutboxTestEvent(t, pool)
		repository := NewOutboxRepository(pool)

		claimed, err := repository.ClaimPending(ctx, 10, time.Minute)
		if err != nil {
			t.Fatal("claim pending outbox event:", err)
		}
		event := findOutboxTestEvent(t, claimed, eventID)
		if event.AttemptCount != 1 ||
			event.EventType != "message.created" || event.AggregateID == "" ||
			string(event.Payload) != `{"message_id":"message-1"}` {
			t.Fatalf("claimed outbox event = %+v", event)
		}
		var leaseActive bool
		if err := pool.QueryRow(ctx, `
			SELECT available_at > NOW()
			FROM outbox_events
			WHERE id = $1
		`, eventID).Scan(&leaseActive); err != nil {
			t.Fatal("check claimed outbox lease:", err)
		}
		if !leaseActive {
			t.Fatalf("claimed outbox lease has expired: %s", event.LeaseExpiresAt)
		}

		var publishedAt *time.Time
		if err := pool.QueryRow(ctx, `
			SELECT published_at FROM outbox_events WHERE id = $1
		`, eventID).Scan(&publishedAt); err != nil {
			t.Fatal("read published timestamp:", err)
		}
		if publishedAt != nil {
			t.Fatal("claim marked an event as published before broker confirmation")
		}

		renewed, err := repository.RenewLease(ctx, event, time.Minute)
		if err != nil {
			t.Fatal("renew event lease before publication:", err)
		}
		if !renewed.LeaseExpiresAt.After(event.LeaseExpiresAt) {
			t.Fatalf("renewed lease expiration = %s, not later than %s",
				renewed.LeaseExpiresAt, event.LeaseExpiresAt)
		}
		if err := repository.MarkPublished(ctx, event); err != ErrOutboxLeaseLost {
			t.Fatalf("mark stale lease result = %v, want ErrOutboxLeaseLost", err)
		}

		if _, err := pool.Exec(ctx, `
			UPDATE outbox_events SET available_at = NOW() - INTERVAL '1 second' WHERE id = $1
		`, eventID); err != nil {
			t.Fatal("expire outbox event lease:", err)
		}
		recovered, err := repository.ClaimPending(ctx, 1, time.Minute)
		if err != nil {
			t.Fatal("reclaim expired outbox event:", err)
		}
		reclaimedEvent := findOutboxTestEvent(t, recovered, eventID)
		if reclaimedEvent.AttemptCount != 2 {
			t.Fatalf("attempt count after lease recovery = %d, want 2", reclaimedEvent.AttemptCount)
		}

		if err := repository.MarkPublished(ctx, reclaimedEvent); err != nil {
			t.Fatal("mark confirmed outbox event published:", err)
		}
		if err := repository.MarkPublished(ctx, renewed); err != ErrOutboxLeaseLost {
			t.Fatalf("mark expired lease result = %v, want ErrOutboxLeaseLost", err)
		}
		if err := pool.QueryRow(ctx, `
			SELECT published_at FROM outbox_events WHERE id = $1
		`, eventID).Scan(&publishedAt); err != nil {
			t.Fatal("read final published timestamp:", err)
		}
		if publishedAt == nil {
			t.Fatal("confirmed event was not marked as published")
		}
	})

	t.Run("concurrent claims skip locked rows", func(t *testing.T) {
		pool := newMessagingIntegrationPool(t)
		ctx := context.Background()
		firstID := insertOutboxTestEvent(t, pool)
		secondID := insertOutboxTestEvent(t, pool)
		if _, err := pool.Exec(ctx, `
			UPDATE outbox_events
			SET available_at = CASE id WHEN $1 THEN NOW() - INTERVAL '2 seconds'
			                           ELSE NOW() - INTERVAL '1 second' END
			WHERE id IN ($1, $2)
		`, firstID, secondID); err != nil {
			t.Fatal("order test outbox events:", err)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal("begin lock transaction:", err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		var lockedID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM outbox_events WHERE id = $1 FOR UPDATE`, firstID).Scan(&lockedID); err != nil {
			t.Fatal("lock first outbox event:", err)
		}

		repository := NewOutboxRepository(pool)
		claimContext, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		claimed, err := repository.ClaimPending(claimContext, 1, time.Minute)
		if err != nil {
			t.Fatal("claim while another transaction holds a row lock:", err)
		}
		if len(claimed) != 1 || claimed[0].ID != secondID {
			t.Fatalf("claim skipped-lock result = %+v, want only %s", claimed, secondID)
		}

		claimedAgain, err := repository.ClaimPending(ctx, 2, time.Minute)
		if err != nil {
			t.Fatal("check simultaneous ownership:", err)
		}
		if len(claimedAgain) != 0 {
			t.Fatalf("leased rows were claimed twice: %+v", claimedAgain)
		}

		if err := tx.Rollback(ctx); err != nil {
			t.Fatal("release first row lock:", err)
		}
		recovered, err := repository.ClaimPending(ctx, 1, time.Minute)
		if err != nil {
			t.Fatal("claim released row:", err)
		}
		if len(recovered) != 1 || recovered[0].ID != firstID {
			t.Fatalf("released-row claim = %+v, want %s", recovered, firstID)
		}
	})
}

func insertOutboxTestEvent(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var eventID string
	if err := pool.QueryRow(context.Background(), `
		INSERT INTO outbox_events (id, event_type, aggregate_id, payload)
		VALUES (gen_random_uuid(), 'message.created', gen_random_uuid(), '{"message_id":"message-1"}')
		RETURNING id::text
	`).Scan(&eventID); err != nil {
		t.Fatal("insert outbox test event:", err)
	}
	return eventID
}

func findOutboxTestEvent(t *testing.T, events []OutboxEvent, eventID string) OutboxEvent {
	t.Helper()
	for _, event := range events {
		if event.ID == eventID {
			return event
		}
	}
	t.Fatalf("claimed outbox events do not include %s: %+v", eventID, events)
	return OutboxEvent{}
}
