package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/messaging"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMessageSynchronizationPostgresIntegration(t *testing.T) {
	pool := newMessagingIntegrationPool(t)
	repository := NewMessageDeliveryRepository(pool)
	service := messaging.NewSyncService(repository)
	fixture := createDirectMessageFixture(t, pool)
	sender := messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID}

	offlineEvent, offlineMessage := persistMessageCreatedEvent(t, pool, fixture)
	claim, err := repository.ClaimMessageCreated(context.Background(), offlineEvent, time.Minute)
	if err != nil {
		t.Fatal("claim message event for offline recipient:", err)
	}
	if len(claim.Targets) != 1 || claim.Targets[0].DeviceID != fixture.bobDeviceID {
		t.Fatalf("offline recipient targets = %+v", claim.Targets)
	}
	if err := repository.CompleteMessageCreated(
		context.Background(), offlineEvent.OutboxEventID, claim.LeaseToken,
	); err != nil {
		t.Fatal("complete event without WebSocket queue acceptance:", err)
	}
	submitted := []messaging.Message{offlineMessage}
	for range 2 {
		submitted = append(submitted, submitOfflineTestMessage(t, pool, sender, fixture,
			[]string{fixture.bobDeviceID}))
	}

	firstPage, err := service.Sync(
		context.Background(),
		messaging.Sender{UserID: fixture.bobID, DeviceID: fixture.bobDeviceID},
		fixture.conversationID,
		0,
		2,
	)
	if err != nil {
		t.Fatal("sync first pending page:", err)
	}
	if len(firstPage.Messages) != 2 || firstPage.Messages[0].SequenceNumber != 1 ||
		firstPage.Messages[1].SequenceNumber != 2 || firstPage.NextCursor != 2 || !firstPage.HasMore {
		t.Fatalf("first sync page = %+v", firstPage)
	}
	if message := firstPage.Messages[0]; message.ID != submitted[0].ID ||
		message.ConversationID != fixture.conversationID || message.SenderUserID != fixture.aliceID ||
		message.SenderDeviceID != fixture.aliceDeviceID ||
		string(message.Ciphertext) != "opaque-encrypted-payload" ||
		message.MessageType != messaging.MessageTypeContent || message.ProtocolVersion != 1 ||
		message.GroupEpoch != nil || message.SenderKeyID != nil || message.CreatedAt.IsZero() {
		t.Fatalf("synced encrypted message = %+v", message)
	}
	assertMessageDeliveryStatus(t, pool, submitted[0].ID, fixture.bobDeviceID, nil)

	secondPage, err := service.Sync(
		context.Background(),
		messaging.Sender{UserID: fixture.bobID, DeviceID: fixture.bobDeviceID},
		fixture.conversationID,
		firstPage.NextCursor,
		2,
	)
	if err != nil || len(secondPage.Messages) != 1 ||
		secondPage.Messages[0].ID != submitted[2].ID ||
		secondPage.Messages[0].SequenceNumber != 3 ||
		secondPage.NextCursor != 3 || secondPage.HasMore {
		t.Fatalf("second sync page = %+v, %v", secondPage, err)
	}

	emptyPage, err := service.Sync(
		context.Background(),
		messaging.Sender{UserID: fixture.bobID, DeviceID: fixture.bobDeviceID},
		fixture.conversationID,
		secondPage.NextCursor,
		2,
	)
	if err != nil || len(emptyPage.Messages) != 0 ||
		emptyPage.NextCursor != secondPage.NextCursor || emptyPage.HasMore {
		t.Fatalf("empty sync page = %+v, %v", emptyPage, err)
	}
	if alicePage, err := service.Sync(
		context.Background(),
		sender,
		fixture.conversationID,
		0,
		2,
	); err != nil || len(alicePage.Messages) != 0 {
		t.Fatalf("sender device sync = %+v, %v; want empty", alicePage, err)
	}

	secondConversationID := createAdditionalDirectConversation(t, pool, fixture)
	secondConversationMessage := submitOfflineTestMessage(
		t, pool, sender, messageTestFixture{
			conversationID: secondConversationID,
			aliceID:        fixture.aliceID,
			aliceDeviceID:  fixture.aliceDeviceID,
			bobID:          fixture.bobID,
			bobDeviceID:    fixture.bobDeviceID,
		}, []string{fixture.bobDeviceID},
	)
	independentPage, err := service.Sync(
		context.Background(),
		messaging.Sender{UserID: fixture.bobID, DeviceID: fixture.bobDeviceID},
		secondConversationID,
		0,
		2,
	)
	if err != nil || len(independentPage.Messages) != 1 ||
		independentPage.Messages[0].SequenceNumber != 1 ||
		independentPage.Messages[0].ID != secondConversationMessage.ID {
		t.Fatalf("independent conversation cursor page = %+v, %v", independentPage, err)
	}

	groupFixture := createDirectMessageFixture(t, pool)
	if _, err := pool.Exec(context.Background(), `
		UPDATE conversations SET type = 'group' WHERE id = $1
	`, groupFixture.conversationID); err != nil {
		t.Fatal("convert sync fixture to a group:", err)
	}
	senderKeyID := newTestUUID(t, pool)
	groupEpoch := int64(0)
	recipientDeviceID := groupFixture.bobDeviceID
	groupSubmission := newDirectSubmission(t, pool, groupFixture)
	groupSubmission.MessageType = messaging.MessageTypeSenderKeyDistribution
	groupSubmission.SenderKeyID = &senderKeyID
	groupSubmission.GroupEpoch = &groupEpoch
	groupSubmission.RecipientDeviceID = &recipientDeviceID
	groupMessage := submitOfflineTestSubmission(
		t,
		pool,
		messaging.Sender{UserID: groupFixture.aliceID, DeviceID: groupFixture.aliceDeviceID},
		groupSubmission,
	)
	groupPage, err := service.Sync(
		context.Background(),
		messaging.Sender{UserID: groupFixture.bobID, DeviceID: groupFixture.bobDeviceID},
		groupFixture.conversationID,
		0,
		10,
	)
	if err != nil || len(groupPage.Messages) != 1 ||
		groupPage.Messages[0].ID != groupMessage.ID ||
		groupPage.Messages[0].MessageType != messaging.MessageTypeSenderKeyDistribution ||
		groupPage.Messages[0].GroupEpoch == nil || *groupPage.Messages[0].GroupEpoch != groupEpoch ||
		groupPage.Messages[0].SenderKeyID == nil || *groupPage.Messages[0].SenderKeyID != senderKeyID {
		t.Fatalf("group sync message = %+v, %v", groupPage, err)
	}
}

func TestMessageAcknowledgementPostgresIntegration(t *testing.T) {
	pool := newMessagingIntegrationPool(t)
	repository := NewMessageDeliveryRepository(pool)
	service := messaging.NewSyncService(repository)
	fixture := createDirectMessageFixture(t, pool)
	sender := messaging.Sender{UserID: fixture.aliceID, DeviceID: fixture.aliceDeviceID}
	recipient := messaging.Sender{UserID: fixture.bobID, DeviceID: fixture.bobDeviceID}

	deliveredToBob := submitOfflineTestMessage(t, pool, sender, fixture, []string{fixture.bobDeviceID})
	deliveredToAlice := submitOfflineTestMessage(t, pool, sender, fixture, []string{fixture.aliceDeviceID})

	pending, err := service.Sync(context.Background(), recipient, fixture.conversationID, 0, 10)
	if err != nil || len(pending.Messages) != 1 || pending.Messages[0].ID != deliveredToBob.ID {
		t.Fatalf("recipient pending messages = %+v, %v", pending, err)
	}
	assertMessageDeliveryStatus(t, pool, deliveredToBob.ID, fixture.bobDeviceID, nil)

	if _, err := service.Acknowledge(
		context.Background(), sender, fixture.conversationID, []string{deliveredToBob.ID},
	); !errors.Is(err, messaging.ErrDeliveryNotFound) {
		t.Fatalf("acknowledge without device delivery record error = %v, want %v",
			err, messaging.ErrDeliveryNotFound)
	}
	if _, err := service.Acknowledge(
		context.Background(), recipient, fixture.conversationID,
		[]string{deliveredToBob.ID, deliveredToAlice.ID},
	); !errors.Is(err, messaging.ErrDeliveryNotFound) {
		t.Fatalf("mixed eligible/ineligible acknowledgement error = %v, want %v",
			err, messaging.ErrDeliveryNotFound)
	}
	assertMessageDeliveryStatus(t, pool, deliveredToBob.ID, fixture.bobDeviceID, nil)

	secondBobDevice := newTestUUID(t, pool)
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO devices (id, user_id, device_name, identity_key_public, registration_id)
		VALUES ($1, $2, 'second test device', $3, 2)
	`, secondBobDevice, fixture.bobID, []byte("second-test-public-key")); err != nil {
		t.Fatal("create second recipient device:", err)
	}
	secondDevice := messaging.Sender{UserID: fixture.bobID, DeviceID: secondBobDevice}
	secondDevicePage, err := service.Sync(
		context.Background(), secondDevice, fixture.conversationID, 0, 10,
	)
	if err != nil || len(secondDevicePage.Messages) != 0 {
		t.Fatalf("other device sync = %+v, %v; want empty", secondDevicePage, err)
	}
	if _, err := service.Acknowledge(
		context.Background(), secondDevice, fixture.conversationID, []string{deliveredToBob.ID},
	); !errors.Is(err, messaging.ErrDeliveryNotFound) {
		t.Fatalf("acknowledge another device's delivery error = %v, want %v",
			err, messaging.ErrDeliveryNotFound)
	}

	acknowledgement, err := service.Acknowledge(
		context.Background(), recipient, fixture.conversationID, []string{deliveredToBob.ID},
	)
	if err != nil || acknowledgement.AcknowledgedCount != 1 ||
		len(acknowledgement.AcknowledgedMessageIDs) != 1 ||
		acknowledgement.AcknowledgedMessageIDs[0] != deliveredToBob.ID {
		t.Fatalf("acknowledgement result = %+v, %v", acknowledgement, err)
	}
	deliveredAt := assertMessageDeliveryStatus(t, pool, deliveredToBob.ID, fixture.bobDeviceID, nil)
	if deliveredAt == nil {
		t.Fatal("acknowledgement did not set delivered_at")
	}
	repeated, err := service.Acknowledge(
		context.Background(), recipient, fixture.conversationID, []string{deliveredToBob.ID},
	)
	if err != nil || repeated.AcknowledgedCount != 1 ||
		repeated.AcknowledgedMessageIDs[0] != deliveredToBob.ID {
		t.Fatalf("repeated acknowledgement = %+v, %v", repeated, err)
	}
	repeatedDeliveredAt := assertMessageDeliveryStatus(t, pool, deliveredToBob.ID, fixture.bobDeviceID, nil)
	if repeatedDeliveredAt == nil || !repeatedDeliveredAt.Equal(*deliveredAt) {
		t.Fatalf("repeated acknowledgement changed delivered_at: first=%v repeated=%v",
			deliveredAt, repeatedDeliveredAt)
	}
	if fetchedAfterAck, err := service.Sync(context.Background(), recipient, fixture.conversationID, 0, 10); err != nil || len(fetchedAfterAck.Messages) != 0 {
		t.Fatalf("sync after acknowledgement = %+v, %v; want empty", fetchedAfterAck, err)
	}
	if fetchedForAlice, err := service.Sync(context.Background(), sender, fixture.conversationID, 0, 10); err != nil || len(fetchedForAlice.Messages) != 1 ||
		fetchedForAlice.Messages[0].ID != deliveredToAlice.ID {
		t.Fatalf("sender-device pending messages = %+v, %v", fetchedForAlice, err)
	}

	outsiderID, outsiderDeviceID := createUserAndDevice(t, pool)
	if _, err := service.Sync(
		context.Background(),
		messaging.Sender{UserID: outsiderID, DeviceID: outsiderDeviceID},
		fixture.conversationID,
		0,
		10,
	); !errors.Is(err, messaging.ErrForbidden) {
		t.Fatalf("nonmember sync error = %v, want %v", err, messaging.ErrForbidden)
	}

	pendingForRevokedDevice := submitOfflineTestMessage(
		t, pool, sender, fixture, []string{fixture.bobDeviceID},
	)
	if _, err := pool.Exec(context.Background(), `
		UPDATE devices SET revoked_at = NOW() WHERE id = $1
	`, fixture.bobDeviceID); err != nil {
		t.Fatal("revoke recipient device:", err)
	}
	if _, err := service.Sync(context.Background(), recipient, fixture.conversationID, 0, 10); !errors.Is(err, messaging.ErrForbidden) {
		t.Fatalf("revoked device sync error = %v, want %v", err, messaging.ErrForbidden)
	}
	if _, err := service.Acknowledge(
		context.Background(), recipient, fixture.conversationID, []string{pendingForRevokedDevice.ID},
	); !errors.Is(err, messaging.ErrForbidden) {
		t.Fatalf("revoked device acknowledgement error = %v, want %v", err, messaging.ErrForbidden)
	}
	assertMessageDeliveryStatus(t, pool, pendingForRevokedDevice.ID, fixture.bobDeviceID, nil)
}

func submitOfflineTestMessage(
	t *testing.T,
	pool *pgxpool.Pool,
	sender messaging.Sender,
	fixture messageTestFixture,
	recipientDeviceIDs []string,
) messaging.Message {
	t.Helper()
	submission := newDirectSubmission(t, pool, fixture)
	submission.RecipientDeviceIDs = recipientDeviceIDs
	message, created, err := messaging.NewSubmissionService(NewMessageRepository(pool)).SubmitMessage(
		context.Background(), sender, submission,
	)
	if err != nil || !created {
		t.Fatalf("submit offline test message = (%+v, %t, %v)", message, created, err)
	}
	return message
}

func submitOfflineTestSubmission(
	t *testing.T,
	pool *pgxpool.Pool,
	sender messaging.Sender,
	submission messaging.Submission,
) messaging.Message {
	t.Helper()
	message, created, err := messaging.NewSubmissionService(NewMessageRepository(pool)).SubmitMessage(
		context.Background(), sender, submission,
	)
	if err != nil || !created {
		t.Fatalf("submit offline test submission = (%+v, %t, %v)", message, created, err)
	}
	return message
}

func createAdditionalDirectConversation(
	t *testing.T,
	pool *pgxpool.Pool,
	fixture messageTestFixture,
) string {
	t.Helper()
	var conversationID string
	if err := pool.QueryRow(context.Background(), `
		INSERT INTO conversations (id, type, created_by)
		VALUES (gen_random_uuid(), 'direct', $1)
		RETURNING id::text
	`, fixture.aliceID).Scan(&conversationID); err != nil {
		t.Fatal("create second direct conversation:", err)
	}
	for _, member := range []struct {
		userID string
		role   string
	}{
		{userID: fixture.aliceID, role: "owner"},
		{userID: fixture.bobID, role: "member"},
	} {
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO conversation_members (id, conversation_id, user_id, role)
			VALUES (gen_random_uuid(), $1, $2, $3)
		`, conversationID, member.userID, member.role); err != nil {
			t.Fatal("add member to second conversation:", err)
		}
	}
	return conversationID
}

func assertMessageDeliveryStatus(
	t *testing.T,
	pool *pgxpool.Pool,
	messageID, deviceID string,
	wantDeliveredAt *time.Time,
) *time.Time {
	t.Helper()
	var deliveredAt *time.Time
	if err := pool.QueryRow(context.Background(), `
		SELECT delivered_at
		FROM message_deliveries
		WHERE message_id = $1 AND device_id = $2
	`, messageID, deviceID).Scan(&deliveredAt); err != nil {
		t.Fatal("read message delivery status:", err)
	}
	if (deliveredAt == nil) != (wantDeliveredAt == nil) {
		t.Fatalf("delivered_at = %v, want %v", deliveredAt, wantDeliveredAt)
	}
	return deliveredAt
}
