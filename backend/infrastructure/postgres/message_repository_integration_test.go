package postgres

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/messaging"
	"github.com/jackc/pgx/v5/pgxpool"
)

type messageTestFixture struct {
	conversationID string
	aliceID        string
	aliceDeviceID  string
	bobID          string
	bobDeviceID    string
}

func TestMessageSubmissionPostgresIntegration(t *testing.T) {
	pool := newMessagingIntegrationPool(t)
	service := messaging.NewSubmissionService(NewMessageRepository(pool))

	t.Run("success and outbox event", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		submission := newDirectSubmission(t, pool, fixture)

		message, created, err := service.SubmitMessage(
			context.Background(),
			messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID},
			submission,
		)
		if err != nil || !created {
			t.Fatalf("submit message = (%+v, %t, %v), want a newly created message", message, created, err)
		}
		if message.SequenceNumber != 1 || message.ConversationID != fixture.conversationID {
			t.Fatalf("message = %+v, want conversation sequence 1", message)
		}

		var messageCount, deliveryCount, outboxCount int
		err = pool.QueryRow(context.Background(), `
			SELECT
				(SELECT count(*) FROM messages WHERE id = $1),
				(SELECT count(*) FROM message_deliveries WHERE message_id = $1),
				(SELECT count(*) FROM outbox_events WHERE aggregate_id = $1)
		`, message.ID).Scan(&messageCount, &deliveryCount, &outboxCount)
		if err != nil {
			t.Fatal("query persisted message records:", err)
		}
		if messageCount != 1 || deliveryCount != 1 || outboxCount != 1 {
			t.Fatalf("persisted rows = message:%d delivery:%d outbox:%d", messageCount, deliveryCount, outboxCount)
		}
		var persistedCiphertext []byte
		if err := pool.QueryRow(context.Background(), `
			SELECT ciphertext FROM messages WHERE id = $1
		`, message.ID).Scan(&persistedCiphertext); err != nil {
			t.Fatal("read persisted ciphertext:", err)
		}
		if !bytes.Equal(persistedCiphertext, submission.Ciphertext) {
			t.Fatal("persisted ciphertext differs from the submitted opaque payload")
		}

		var eventType string
		var payload []byte
		if err := pool.QueryRow(context.Background(), `
			SELECT event_type, payload
			FROM outbox_events
			WHERE aggregate_id = $1
		`, message.ID).Scan(&eventType, &payload); err != nil {
			t.Fatal("read outbox event:", err)
		}
		var event struct {
			MessageID        string   `json:"message_id"`
			ConversationID   string   `json:"conversation_id"`
			SequenceNumber   int64    `json:"sequence_number"`
			RecipientDevices []string `json:"recipient_device_ids"`
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			t.Fatal("decode outbox payload:", err)
		}
		if eventType != "message.created" || event.MessageID != message.ID ||
			event.ConversationID != fixture.conversationID || event.SequenceNumber != 1 ||
			!reflect.DeepEqual(event.RecipientDevices, []string{fixture.bobDeviceID}) {
			t.Fatalf("outbox event = %q %+v", eventType, event)
		}
	})

	t.Run("unauthorized sender and inactive membership", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		unauthorizedID, unauthorizedDeviceID := createUserAndDevice(t, pool)
		submission := newDirectSubmission(t, pool, fixture)

		_, _, err := service.SubmitMessage(context.Background(),
			messaging.Sender{UserID: unauthorizedID, DeviceID: unauthorizedDeviceID}, submission)
		if !errors.Is(err, messaging.ErrForbidden) {
			t.Fatalf("unauthorized submission error = %v, want %v", err, messaging.ErrForbidden)
		}

		if _, err := pool.Exec(context.Background(), `
			UPDATE conversation_members
			SET left_at = NOW()
			WHERE conversation_id = $1 AND user_id = $2
		`, fixture.conversationID, fixture.aliceID); err != nil {
			t.Fatal("leave conversation:", err)
		}
		_, _, err = service.SubmitMessage(context.Background(),
			messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID}, submission)
		if !errors.Is(err, messaging.ErrForbidden) {
			t.Fatalf("inactive member error = %v, want %v", err, messaging.ErrForbidden)
		}
	})

	t.Run("invalid recipient device", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		_, unrelatedDeviceID := createUserAndDevice(t, pool)
		submission := newDirectSubmission(t, pool, fixture)
		submission.RecipientDeviceIDs = []string{unrelatedDeviceID}

		_, _, err := service.SubmitMessage(context.Background(),
			messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID}, submission)
		if !errors.Is(err, messaging.ErrInvalidRecipient) {
			t.Fatalf("invalid recipient error = %v, want %v", err, messaging.ErrInvalidRecipient)
		}
	})

	t.Run("conversation encryption metadata", func(t *testing.T) {
		directFixture := createDirectMessageFixture(t, pool)
		directSubmission := newDirectSubmission(t, pool, directFixture)
		senderKeyID := newTestUUID(t, pool)
		groupEpoch := int64(0)
		directSubmission.SenderKeyID = &senderKeyID
		directSubmission.GroupEpoch = &groupEpoch
		_, _, err := service.SubmitMessage(context.Background(),
			messaging.Sender{UserID: directFixture.aliceID, DeviceID: directFixture.aliceDeviceID},
			directSubmission)
		if !errors.Is(err, messaging.ErrInvalidSubmission) {
			t.Fatalf("direct message with group metadata error = %v, want %v", err, messaging.ErrInvalidSubmission)
		}

		groupFixture := createDirectMessageFixture(t, pool)
		if _, err := pool.Exec(context.Background(), `
			UPDATE conversations SET type = 'group' WHERE id = $1
		`, groupFixture.conversationID); err != nil {
			t.Fatal("convert fixture to group conversation:", err)
		}
		groupSubmission := newDirectSubmission(t, pool, groupFixture)
		_, _, err = service.SubmitMessage(context.Background(),
			messaging.Sender{UserID: groupFixture.aliceID, DeviceID: groupFixture.aliceDeviceID},
			groupSubmission)
		if !errors.Is(err, messaging.ErrInvalidSubmission) {
			t.Fatalf("group message without sender key metadata error = %v, want %v",
				err, messaging.ErrInvalidSubmission)
		}
		groupSubmission.SenderKeyID = &senderKeyID
		staleEpoch := int64(1)
		groupSubmission.GroupEpoch = &staleEpoch
		_, _, err = service.SubmitMessage(context.Background(),
			messaging.Sender{UserID: groupFixture.aliceID, DeviceID: groupFixture.aliceDeviceID},
			groupSubmission)
		if !errors.Is(err, messaging.ErrInvalidSubmission) {
			t.Fatalf("stale group epoch error = %v, want %v", err, messaging.ErrInvalidSubmission)
		}

		currentEpoch := int64(0)
		groupSubmission.GroupEpoch = &currentEpoch
		sender := messaging.Sender{UserID: groupFixture.aliceID, DeviceID: groupFixture.aliceDeviceID}
		message, created, err := service.SubmitMessage(context.Background(), sender, groupSubmission)
		if err != nil || !created {
			t.Fatalf("valid group content submission = (%+v, %t, %v)", message, created, err)
		}
		if _, err := pool.Exec(context.Background(), `
			UPDATE conversations SET group_epoch = 1 WHERE id = $1
		`, groupFixture.conversationID); err != nil {
			t.Fatal("advance group epoch:", err)
		}
		retry, created, err := service.SubmitMessage(context.Background(), sender, groupSubmission)
		if err != nil || created || retry.ID != message.ID {
			t.Fatalf("retry after epoch change = (%+v, %t, %v)", retry, created, err)
		}

		distribution := groupSubmission
		distribution.ClientMessageID = newTestUUID(t, pool)
		distribution.MessageType = messaging.MessageTypeSenderKeyDistribution
		distribution.GroupEpoch = &staleEpoch
		distribution.RecipientDeviceID = &groupFixture.bobDeviceID
		distributionMessage, created, err := service.SubmitMessage(context.Background(), sender, distribution)
		if err != nil || !created {
			t.Fatalf("sender-key distribution submission = (%+v, %t, %v)",
				distributionMessage, created, err)
		}
		var distributionCount int
		if err := pool.QueryRow(context.Background(), `
			SELECT count(*) FROM sender_key_distributions
			WHERE distribution_message_id = $1
		`, distributionMessage.ID).Scan(&distributionCount); err != nil {
			t.Fatal("count sender-key distribution record:", err)
		}
		if distributionCount != 1 {
			t.Fatalf("sender-key distribution records = %d, want 1", distributionCount)
		}
	})

	t.Run("duplicate client message ID", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		submission := newDirectSubmission(t, pool, fixture)
		sender := messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID}

		first, created, err := service.SubmitMessage(context.Background(), sender, submission)
		if err != nil || !created {
			t.Fatalf("first submission = (%+v, %t, %v)", first, created, err)
		}
		retry, created, err := service.SubmitMessage(context.Background(), sender, submission)
		if err != nil || created || retry.ID != first.ID || retry.SequenceNumber != first.SequenceNumber {
			t.Fatalf("retry = (%+v, %t, %v), want original message", retry, created, err)
		}
		submission.Ciphertext = []byte("different-ciphertext")
		_, _, err = service.SubmitMessage(context.Background(), sender, submission)
		if !errors.Is(err, messaging.ErrIdempotencyConflict) {
			t.Fatalf("changed duplicate error = %v, want %v", err, messaging.ErrIdempotencyConflict)
		}

		assertMessageCounts(t, pool, fixture.conversationID, 1, 1, 1)
	})

	t.Run("concurrent sequence allocation", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		const submissions = 12
		type result struct {
			message messaging.Message
			err     error
		}
		results := make(chan result, submissions)
		var wait sync.WaitGroup
		for i := 0; i < submissions; i++ {
			submission := newDirectSubmission(t, pool, fixture)
			wait.Add(1)
			go func() {
				defer wait.Done()
				message, _, err := service.SubmitMessage(context.Background(),
					messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID}, submission)
				results <- result{message: message, err: err}
			}()
		}
		wait.Wait()
		close(results)

		sequences := make([]int, 0, submissions)
		for result := range results {
			if result.err != nil {
				t.Fatalf("concurrent submission failed: %v", result.err)
			}
			sequences = append(sequences, int(result.message.SequenceNumber))
		}
		sort.Ints(sequences)
		for i, sequence := range sequences {
			if sequence != i+1 {
				t.Fatalf("allocated sequences = %v, want 1..%d", sequences, submissions)
			}
		}
		assertMessageCounts(t, pool, fixture.conversationID, submissions, submissions, submissions)
	})

	t.Run("outbox failure rolls back all persistence", func(t *testing.T) {
		fixture := createDirectMessageFixture(t, pool)
		_, err := pool.Exec(context.Background(), `
			CREATE FUNCTION fail_test_outbox_insert() RETURNS trigger
			LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'injected outbox failure';
			END;
			$$;
			CREATE TRIGGER fail_test_outbox_insert
			BEFORE INSERT ON outbox_events
			FOR EACH ROW EXECUTE FUNCTION fail_test_outbox_insert();
		`)
		if err != nil {
			t.Fatal("install outbox failure trigger:", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_test_outbox_insert ON outbox_events`)
			_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS fail_test_outbox_insert()`)
		})

		submission := newDirectSubmission(t, pool, fixture)
		_, _, err = service.SubmitMessage(context.Background(),
			messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID}, submission)
		if !errors.Is(err, messaging.ErrUnavailable) {
			t.Fatalf("forced persistence failure = %v, want %v", err, messaging.ErrUnavailable)
		}
		assertMessageCounts(t, pool, fixture.conversationID, 0, 0, 0)
		var sequence int64
		if err := pool.QueryRow(context.Background(), `
			SELECT last_message_seq FROM conversations WHERE id = $1
		`, fixture.conversationID).Scan(&sequence); err != nil {
			t.Fatal("read conversation sequence:", err)
		}
		if sequence != 0 {
			t.Fatalf("sequence after rollback = %d, want 0", sequence)
		}
	})
}

func newMessagingIntegrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL message integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminPool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal("connect to PostgreSQL test database:", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Fatal("ping PostgreSQL test database:", err)
	}

	var schemaSuffix string
	if err := adminPool.QueryRow(ctx, `SELECT replace(gen_random_uuid()::text, '-', '')`).Scan(&schemaSuffix); err != nil {
		adminPool.Close()
		t.Fatal("generate isolated test schema name:", err)
	}
	schema := "message_test_" + schemaSuffix
	if _, err := adminPool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		adminPool.Close()
		t.Fatal("create isolated test schema:", err)
	}

	var pool *pgxpool.Pool
	t.Cleanup(func() {
		if pool != nil {
			pool.Close()
		}
		cleanupContext, cancelCleanup := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelCleanup()
		if _, err := adminPool.Exec(cleanupContext, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Errorf("drop isolated test schema: %v", err)
		}
		adminPool.Close()
	})

	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal("parse PostgreSQL test database URL:", err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err = pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal("create isolated PostgreSQL test pool:", err)
	}
	var currentSchema string
	if err := pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&currentSchema); err != nil {
		t.Fatal("verify isolated PostgreSQL test schema:", err)
	}
	if currentSchema != schema {
		t.Fatalf("PostgreSQL test pool uses schema %q, want isolated schema %q", currentSchema, schema)
	}

	for _, name := range []string{
		"000001_initial_schema.up.sql",
		"000002_messaging.up.sql",
		"000003_sender_keys_outbox.up.sql",
		"000005_message_event_inbox.up.sql",
		"000006_device_encryption_keys.up.sql",
	} {
		migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal("read migration", name, ":", err)
		}
		if _, err := pool.Exec(ctx, string(migration)); err != nil {
			t.Fatal("apply migration", name, ":", err)
		}
	}
	return pool
}

func TestMessagingIntegrationPoolsUseIsolatedSchemas(t *testing.T) {
	var mu sync.Mutex
	schemas := make(map[string]bool)

	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := newMessagingIntegrationPool(t)

			var schema string
			if err := pool.QueryRow(context.Background(), `SELECT current_schema()`).Scan(&schema); err != nil {
				t.Fatal("read isolated PostgreSQL test schema:", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if schemas[schema] {
				t.Errorf("integration test pools share schema %q", schema)
			}
			schemas[schema] = true
		})
	}
}

func createDirectMessageFixture(t *testing.T, pool *pgxpool.Pool) messageTestFixture {
	t.Helper()
	aliceID, aliceDeviceID := createUserAndDevice(t, pool)
	bobID, bobDeviceID := createUserAndDevice(t, pool)
	conversationID := newTestUUID(t, pool)
	_, err := pool.Exec(context.Background(), `
		INSERT INTO conversations (id, type, created_by)
		VALUES ($1, 'direct', $2)
	`, conversationID, aliceID)
	if err != nil {
		t.Fatal("create direct conversation:", err)
	}
	for _, userID := range []string{aliceID, bobID} {
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO conversation_members (id, conversation_id, user_id)
			VALUES (gen_random_uuid(), $1, $2)
		`, conversationID, userID); err != nil {
			t.Fatal("create conversation member:", err)
		}
	}
	return messageTestFixture{
		conversationID: conversationID,
		aliceID:        aliceID,
		aliceDeviceID:  aliceDeviceID,
		bobID:          bobID,
		bobDeviceID:    bobDeviceID,
	}
}

func createUserAndDevice(t *testing.T, pool *pgxpool.Pool) (string, string) {
	t.Helper()
	userID := newTestUUID(t, pool)
	_, err := pool.Exec(context.Background(), `
		INSERT INTO users (id, email) VALUES ($1, $2)
	`, userID, userID+"@example.test")
	if err != nil {
		t.Fatal("create test user:", err)
	}
	deviceID := newTestUUID(t, pool)
	encryptionKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("generate test device encryption key:", err)
	}
	_, err = pool.Exec(context.Background(), `
		INSERT INTO devices (
			id, user_id, device_name, identity_key_public, encryption_key_public, registration_id
		)
		VALUES ($1, $2, 'test device', $3, $4, 1)
	`, deviceID, userID, make([]byte, 32), encryptionKey.PublicKey().Bytes())
	if err != nil {
		t.Fatal("create test device:", err)
	}
	return userID, deviceID
}

func newDirectSubmission(
	t *testing.T,
	pool *pgxpool.Pool,
	fixture messageTestFixture,
) messaging.Submission {
	t.Helper()
	return messaging.Submission{
		ConversationID:     fixture.conversationID,
		ClientMessageID:    newTestUUID(t, pool),
		MessageType:        messaging.MessageTypeContent,
		Ciphertext:         []byte("opaque-encrypted-payload"),
		RecipientDeviceIDs: []string{fixture.bobDeviceID},
		ProtocolVersion:    1,
	}
}

func newTestUUID(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		t.Fatal("generate test UUID:", err)
	}
	return id
}

func assertMessageCounts(
	t *testing.T,
	pool *pgxpool.Pool,
	conversationID string,
	messages, deliveries, outbox int,
) {
	t.Helper()
	var actualMessages, actualDeliveries, actualOutbox int
	err := pool.QueryRow(context.Background(), `
		SELECT
			(SELECT count(*) FROM messages WHERE conversation_id = $1),
			(SELECT count(*) FROM message_deliveries WHERE message_id IN (
				SELECT id FROM messages WHERE conversation_id = $1
			)),
			(SELECT count(*) FROM outbox_events WHERE aggregate_id IN (
				SELECT id FROM messages WHERE conversation_id = $1
			))
	`, conversationID).Scan(&actualMessages, &actualDeliveries, &actualOutbox)
	if err != nil {
		t.Fatal("count message persistence rows:", err)
	}
	if actualMessages != messages || actualDeliveries != deliveries || actualOutbox != outbox {
		t.Fatalf("persisted counts = message:%d delivery:%d outbox:%d; want %d:%d:%d",
			actualMessages, actualDeliveries, actualOutbox, messages, deliveries, outbox)
	}
}
