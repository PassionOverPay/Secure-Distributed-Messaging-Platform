package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/messaging"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMessageDeliveryRepositoryPostgresIntegration(t *testing.T) {
	pool := newMessagingIntegrationPool(t)
	repository := NewMessageDeliveryRepository(pool)

	t.Run("valid event and duplicate", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		event, message := persistMessageCreatedEvent(t, pool, fixture)
		claim, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute)
		if err != nil {
			t.Fatal("claim valid message event:", err)
		}
		if claim.AlreadyProcessed || claim.Message.ID != message.ID ||
			string(claim.Message.Ciphertext) != "opaque-encrypted-payload" ||
			len(claim.Targets) != 1 || claim.Targets[0].DeviceID != fixture.bobDeviceID ||
			claim.Targets[0].UserID != fixture.bobID {
			t.Fatalf("message delivery claim = %+v", claim)
		}
		if err := repository.RecordQueueAcceptance(
			context.Background(), event.OutboxEventID, claim.LeaseToken, message.ID, fixture.bobDeviceID,
		); err != nil {
			t.Fatal("record accepted queue delivery:", err)
		}
		if err := repository.RecordQueueAcceptance(
			context.Background(), event.OutboxEventID, claim.LeaseToken, message.ID, fixture.bobDeviceID,
		); err != nil {
			t.Fatal("record retried queue delivery:", err)
		}
		if err := repository.CompleteMessageCreated(
			context.Background(), event.OutboxEventID, claim.LeaseToken,
		); err != nil {
			t.Fatal("complete message event:", err)
		}
		duplicate, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute)
		if err != nil || !duplicate.AlreadyProcessed {
			t.Fatalf("duplicate claim = %+v, %v; want already processed", duplicate, err)
		}
		var attemptCount int
		var deliveredAt *time.Time
		if err := pool.QueryRow(context.Background(), `
			SELECT attempt_count, delivered_at
			FROM message_deliveries
			WHERE message_id = $1 AND device_id = $2
		`, message.ID, fixture.bobDeviceID).Scan(&attemptCount, &deliveredAt); err != nil {
			t.Fatal("read delivery status:", err)
		}
		if attemptCount != 2 || deliveredAt != nil {
			t.Fatalf("delivery attempt/status = %d/%v, want 2/pending", attemptCount, deliveredAt)
		}
	})

	t.Run("missing message rolls back inbox insert", func(t *testing.T) {
		event := testPostgresMessageEvent(t, pool)
		_, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute)
		if !errors.Is(err, ErrMessageEventNotFound) {
			t.Fatalf("claim error = %v, want ErrMessageEventNotFound", err)
		}
		assertInboxRows(t, pool, event.OutboxEventID, 0)
	})

	t.Run("revoked recipient is ineligible for delivery", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		event, _ := persistMessageCreatedEvent(t, pool, fixture)
		if _, err := pool.Exec(context.Background(), `
			UPDATE devices SET revoked_at = NOW() WHERE id = $1
		`, fixture.bobDeviceID); err != nil {
			t.Fatal("revoke recipient device:", err)
		}

		claim, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute)
		if err != nil {
			t.Fatal("claim event for revoked recipient:", err)
		}
		if len(claim.Targets) != 1 || claim.Targets[0].DeviceID != fixture.bobDeviceID ||
			claim.Targets[0].Eligible {
			t.Fatalf("revoked recipient claim targets = %+v, want retained but ineligible", claim.Targets)
		}
	})

	t.Run("expired lease cannot complete inbox event", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		event, _ := persistMessageCreatedEvent(t, pool, fixture)
		claim, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute)
		if err != nil {
			t.Fatal("claim message event:", err)
		}
		if _, err := pool.Exec(context.Background(), `
			UPDATE message_event_inbox
			SET processing_until = NOW() - INTERVAL '1 second'
			WHERE outbox_event_id = $1
		`, event.OutboxEventID); err != nil {
			t.Fatal("expire inbox lease:", err)
		}

		if err := repository.CompleteMessageCreated(
			context.Background(), event.OutboxEventID, claim.LeaseToken,
		); !errors.Is(err, ErrMessageEventLeaseLost) {
			t.Fatalf("complete expired event error = %v, want lease lost", err)
		}
		var processedAt *time.Time
		var deliveredAt *time.Time
		if err := pool.QueryRow(context.Background(), `
			SELECT inbox.processed_at, delivery.delivered_at
			FROM message_event_inbox AS inbox
			JOIN message_deliveries AS delivery ON delivery.message_id = inbox.aggregate_id
			WHERE inbox.outbox_event_id = $1 AND delivery.device_id = $2
		`, event.OutboxEventID, fixture.bobDeviceID).Scan(&processedAt, &deliveredAt); err != nil {
			t.Fatal("read expired inbox and delivery state:", err)
		}
		if processedAt != nil || deliveredAt != nil {
			t.Fatalf("expired completion changed event/delivery state: processed=%v delivered=%v",
				processedAt, deliveredAt)
		}
	})

	t.Run("conversation sequence and recipient mismatches", func(t *testing.T) {
		tests := []struct {
			name   string
			change func(*MessageCreatedEvent, string)
		}{
			{
				name: "conversation ID",
				change: func(event *MessageCreatedEvent, otherID string) {
					event.ConversationID = otherID
				},
			},
			{
				name: "sequence number",
				change: func(event *MessageCreatedEvent, _ string) {
					event.SequenceNumber++
				},
			},
			{
				name: "recipient devices",
				change: func(event *MessageCreatedEvent, otherID string) {
					event.RecipientDeviceIDs = []string{otherID}
				},
			},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				fixture := createDirectMessageFixture(t, pool)
				event, _ := persistMessageCreatedEvent(t, pool, fixture)
				otherID := newTestUUID(t, pool)
				test.change(&event, otherID)
				event.Payload = encodeDeliveryEventPayload(t, event)

				_, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute)
				if !errors.Is(err, ErrMessageEventMismatch) {
					t.Fatalf("claim error = %v, want ErrMessageEventMismatch", err)
				}
				assertInboxRows(t, pool, event.OutboxEventID, 0)
			})
		}
	})

	t.Run("concurrent duplicate claims serialize", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		event, _ := persistMessageCreatedEvent(t, pool, fixture)
		start := make(chan struct{})
		type result struct {
			claim MessageDeliveryClaim
			err   error
		}
		results := make(chan result, 2)
		var wait sync.WaitGroup
		for i := 0; i < 2; i++ {
			wait.Add(1)
			go func() {
				defer wait.Done()
				<-start
				claim, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute)
				results <- result{claim: claim, err: err}
			}()
		}
		close(start)
		wait.Wait()
		close(results)

		successes, inProgress := 0, 0
		for result := range results {
			switch {
			case result.err == nil && !result.claim.AlreadyProcessed:
				successes++
			case errors.Is(result.err, ErrMessageEventInProgress):
				inProgress++
			default:
				t.Fatalf("concurrent claim = %+v, %v", result.claim, result.err)
			}
		}
		if successes != 1 || inProgress != 1 {
			t.Fatalf("successful/in-progress claims = %d/%d, want 1/1", successes, inProgress)
		}
	})

	t.Run("inbox transaction failure rolls back", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		event, _ := persistMessageCreatedEvent(t, pool, fixture)
		_, err := pool.Exec(context.Background(), `
			CREATE FUNCTION fail_test_message_inbox_insert() RETURNS trigger
			LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'injected inbox failure';
			END;
			$$;
			CREATE TRIGGER fail_test_message_inbox_insert
			BEFORE INSERT ON message_event_inbox
			FOR EACH ROW EXECUTE FUNCTION fail_test_message_inbox_insert();
		`)
		if err != nil {
			t.Fatal("install inbox failure trigger:", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_test_message_inbox_insert ON message_event_inbox`)
			_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS fail_test_message_inbox_insert()`)
		})

		if _, err := repository.ClaimMessageCreated(context.Background(), event, time.Minute); err == nil {
			t.Fatal("claim succeeded despite injected PostgreSQL transaction failure")
		}
		assertInboxRows(t, pool, event.OutboxEventID, 0)
	})
}

func persistMessageCreatedEvent(
	t *testing.T,
	pool *pgxpool.Pool,
	fixture messageTestFixture,
) (MessageCreatedEvent, messaging.Message) {
	t.Helper()
	submission := newDirectSubmission(t, pool, fixture)
	message, created, err := messaging.NewSubmissionService(NewMessageRepository(pool)).SubmitMessage(
		context.Background(),
		messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID},
		submission,
	)
	if err != nil || !created {
		t.Fatalf("persist message for delivery: message=%+v created=%t err=%v", message, created, err)
	}
	event := testPostgresMessageEvent(t, pool)
	event.AggregateID = message.ID
	event.MessageID = message.ID
	event.ConversationID = message.ConversationID
	event.SequenceNumber = message.SequenceNumber
	event.RecipientDeviceIDs = submission.RecipientDeviceIDs
	event.Payload = encodeDeliveryEventPayload(t, event)
	if err := pool.QueryRow(context.Background(), `
		SELECT id::text FROM outbox_events WHERE aggregate_id = $1
	`, message.ID).Scan(&event.OutboxEventID); err != nil {
		t.Fatal("read persisted outbox event ID:", err)
	}
	return event, message
}

func testPostgresMessageEvent(t *testing.T, pool *pgxpool.Pool) MessageCreatedEvent {
	t.Helper()
	messageID := newTestUUID(t, pool)
	conversationID := newTestUUID(t, pool)
	event := MessageCreatedEvent{
		OutboxEventID:      newTestUUID(t, pool),
		AggregateID:        messageID,
		MessageID:          messageID,
		ConversationID:     conversationID,
		SequenceNumber:     1,
		RecipientDeviceIDs: []string{newTestUUID(t, pool)},
	}
	event.Payload = encodeDeliveryEventPayload(t, event)
	return event
}

func encodeDeliveryEventPayload(t *testing.T, event MessageCreatedEvent) []byte {
	t.Helper()
	payload, err := json.Marshal(struct {
		MessageID        string   `json:"message_id"`
		ConversationID   string   `json:"conversation_id"`
		SequenceNumber   int64    `json:"sequence_number"`
		RecipientDevices []string `json:"recipient_device_ids"`
	}{
		MessageID:        event.MessageID,
		ConversationID:   event.ConversationID,
		SequenceNumber:   event.SequenceNumber,
		RecipientDevices: event.RecipientDeviceIDs,
	})
	if err != nil {
		t.Fatal("encode message event test payload:", err)
	}
	return payload
}

func assertInboxRows(t *testing.T, pool *pgxpool.Pool, eventID string, expected int) {
	t.Helper()
	var count int
	if err := pool.QueryRow(context.Background(), `
		SELECT count(*) FROM message_event_inbox WHERE outbox_event_id = $1
	`, eventID).Scan(&count); err != nil {
		t.Fatal("count message event inbox rows:", err)
	}
	if count != expected {
		t.Fatalf("message event inbox rows = %d, want %d", count, expected)
	}
}
