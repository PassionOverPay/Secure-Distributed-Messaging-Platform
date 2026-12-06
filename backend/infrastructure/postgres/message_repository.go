package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/messaging"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type MessageRepository struct {
	pool *pgxpool.Pool
}

func NewMessageRepository(pool *pgxpool.Pool) *MessageRepository {
	return &MessageRepository{pool: pool}
}

func (r *MessageRepository) SubmitMessage(
	ctx context.Context,
	sender messaging.Sender,
	submission messaging.Submission,
) (messaging.Message, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	lockKey := sender.DeviceID + ":" + submission.ClientMessageID
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}

	var activeSenderDeviceID string
	err = tx.QueryRow(ctx, `
		SELECT d.id::text
		FROM devices d
		JOIN users u ON u.id = d.user_id
		WHERE d.id = $1 AND d.user_id = $2
		  AND d.revoked_at IS NULL AND u.disabled_at IS NULL
		FOR SHARE OF d, u
	`, sender.DeviceID, sender.UserID).Scan(&activeSenderDeviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return messaging.Message{}, false, messaging.ErrForbidden
	}
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}

	var conversationType string
	var currentGroupEpoch int64
	err = tx.QueryRow(ctx, `
		SELECT type, group_epoch
		FROM conversations
		WHERE id = $1
		FOR UPDATE
	`, submission.ConversationID).Scan(&conversationType, &currentGroupEpoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return messaging.Message{}, false, messaging.ErrConversationNotFound
	}
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}

	memberRows, err := tx.Query(ctx, `
		SELECT user_id::text
		FROM conversation_members
		WHERE conversation_id = $1 AND left_at IS NULL
		ORDER BY user_id
		FOR SHARE
	`, submission.ConversationID)
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	activeMembers := make(map[string]struct{})
	for memberRows.Next() {
		var userID string
		if err := memberRows.Scan(&userID); err != nil {
			memberRows.Close()
			return messaging.Message{}, false, databaseMessageError(err)
		}
		activeMembers[userID] = struct{}{}
	}
	if err := memberRows.Err(); err != nil {
		memberRows.Close()
		return messaging.Message{}, false, databaseMessageError(err)
	}
	memberRows.Close()
	if _, isMember := activeMembers[sender.UserID]; !isMember {
		return messaging.Message{}, false, messaging.ErrForbidden
	}

	existing, err := findMessageByClientID(ctx, tx, sender.DeviceID, submission.ClientMessageID)
	if err == nil {
		existingRecipients, err := messageRecipientDeviceIDs(ctx, tx, existing.ID)
		if err != nil {
			return messaging.Message{}, false, databaseMessageError(err)
		}
		if !sameMessageSubmission(existing, existingRecipients, submission) {
			return messaging.Message{}, false, messaging.ErrIdempotencyConflict
		}
		if err := tx.Commit(ctx); err != nil {
			return messaging.Message{}, false, databaseMessageError(err)
		}
		return existing.Message, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return messaging.Message{}, false, databaseMessageError(err)
	}

	if (conversationType == "direct" && len(activeMembers) != 2) ||
		(conversationType == "group" && len(activeMembers) < 2) {
		return messaging.Message{}, false, messaging.ErrInvalidConversation
	}

	switch conversationType {
	case "direct":
		if submission.MessageType != messaging.MessageTypeContent ||
			submission.SenderKeyID != nil || submission.GroupEpoch != nil {
			return messaging.Message{}, false, messaging.ErrInvalidSubmission
		}
	case "group":
		if submission.SenderKeyID == nil || submission.GroupEpoch == nil ||
			*submission.GroupEpoch != currentGroupEpoch {
			return messaging.Message{}, false, messaging.ErrInvalidSubmission
		}
	default:
		return messaging.Message{}, false, messaging.ErrInvalidConversation
	}
	if submission.MessageType == messaging.MessageTypeSenderKeyDistribution &&
		(submission.RecipientDeviceID == nil || *submission.RecipientDeviceID == sender.DeviceID) {
		return messaging.Message{}, false, messaging.ErrInvalidSubmission
	}

	recipientRows, err := tx.Query(ctx, `
		SELECT d.id::text
		FROM unnest($1::text[]) AS target(device_id)
		JOIN devices d ON d.id = target.device_id::uuid
		JOIN users u ON u.id = d.user_id
		JOIN conversation_members cm
		  ON cm.conversation_id = $2 AND cm.user_id = d.user_id AND cm.left_at IS NULL
		WHERE d.revoked_at IS NULL AND u.disabled_at IS NULL
		ORDER BY d.id
		FOR SHARE OF d, u, cm
	`, submission.RecipientDeviceIDs, submission.ConversationID)
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	var activeRecipients []string
	for recipientRows.Next() {
		var deviceID string
		if err := recipientRows.Scan(&deviceID); err != nil {
			recipientRows.Close()
			return messaging.Message{}, false, databaseMessageError(err)
		}
		activeRecipients = append(activeRecipients, deviceID)
	}
	if err := recipientRows.Err(); err != nil {
		recipientRows.Close()
		return messaging.Message{}, false, databaseMessageError(err)
	}
	recipientRows.Close()
	if !reflect.DeepEqual(activeRecipients, submission.RecipientDeviceIDs) {
		return messaging.Message{}, false, messaging.ErrInvalidRecipient
	}

	if submission.MessageType == messaging.MessageTypeSenderKeyDistribution {
		var distributionExists bool
		err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM sender_key_distributions
				WHERE conversation_id = $1
				  AND group_epoch = $2
				  AND sender_device_id = $3
				  AND recipient_device_id = $4
			)
		`, submission.ConversationID, *submission.GroupEpoch, sender.DeviceID, *submission.RecipientDeviceID).Scan(&distributionExists)
		if err != nil {
			return messaging.Message{}, false, databaseMessageError(err)
		}
		if distributionExists {
			return messaging.Message{}, false, messaging.ErrConflict
		}
	}

	var sequenceNumber int64
	err = tx.QueryRow(ctx, `
		UPDATE conversations
		SET last_message_seq = last_message_seq + 1
		WHERE id = $1
		RETURNING last_message_seq
	`, submission.ConversationID).Scan(&sequenceNumber)
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}

	message, err := insertMessage(ctx, tx, sender, submission, sequenceNumber)
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO message_deliveries (message_id, device_id)
		SELECT $1::uuid, target.device_id::uuid
		FROM unnest($2::text[]) AS target(device_id)
	`, message.ID, submission.RecipientDeviceIDs); err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	if submission.MessageType == messaging.MessageTypeSenderKeyDistribution {
		if _, err := tx.Exec(ctx, `
			INSERT INTO sender_key_distributions (
				id, conversation_id, group_epoch, sender_device_id,
				recipient_device_id, sender_key_id, distribution_message_id
			)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6)
		`, submission.ConversationID, *submission.GroupEpoch, sender.DeviceID,
			*submission.RecipientDeviceID, *submission.SenderKeyID, message.ID); err != nil {
			return messaging.Message{}, false, databaseMessageError(err)
		}
	}

	eventPayload, err := json.Marshal(struct {
		MessageID        string   `json:"message_id"`
		ConversationID   string   `json:"conversation_id"`
		SequenceNumber   int64    `json:"sequence_number"`
		RecipientDevices []string `json:"recipient_device_ids"`
	}{
		MessageID:        message.ID,
		ConversationID:   message.ConversationID,
		SequenceNumber:   message.SequenceNumber,
		RecipientDevices: submission.RecipientDeviceIDs,
	})
	if err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, event_type, aggregate_id, payload)
		VALUES (gen_random_uuid(), 'message.created', $1, $2::jsonb)
	`, message.ID, string(eventPayload)); err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return messaging.Message{}, false, databaseMessageError(err)
	}
	return message, true, nil
}

func insertMessage(
	ctx context.Context,
	tx pgx.Tx,
	sender messaging.Sender,
	submission messaging.Submission,
	sequenceNumber int64,
) (messaging.Message, error) {
	var message messaging.Message
	var err error
	if submission.SenderKeyID == nil {
		err = tx.QueryRow(ctx, `
			INSERT INTO messages (
				id, conversation_id, sequence_number, sender_user_id, sender_device_id,
				client_message_id, message_type, ciphertext, protocol_version
			)
			VALUES (
				gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8
			)
			RETURNING id::text, conversation_id::text, client_message_id::text,
			          sequence_number, created_at
		`, submission.ConversationID, sequenceNumber, sender.UserID, sender.DeviceID,
			submission.ClientMessageID, submission.MessageType, submission.Ciphertext,
			submission.ProtocolVersion).Scan(
			&message.ID, &message.ConversationID, &message.ClientMessageID,
			&message.SequenceNumber, &message.CreatedAt)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO messages (
				id, conversation_id, sequence_number, sender_user_id, sender_device_id,
				client_message_id, message_type, ciphertext, sender_key_id, group_epoch,
				recipient_device_id, protocol_version
			)
			VALUES (
				gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
			)
			RETURNING id::text, conversation_id::text, client_message_id::text,
			          sequence_number, created_at
		`, submission.ConversationID, sequenceNumber, sender.UserID, sender.DeviceID,
			submission.ClientMessageID, submission.MessageType, submission.Ciphertext,
			*submission.SenderKeyID, submission.GroupEpoch, submission.RecipientDeviceID,
			submission.ProtocolVersion).Scan(
			&message.ID, &message.ConversationID, &message.ClientMessageID,
			&message.SequenceNumber, &message.CreatedAt)
	}
	return message, err
}

func findMessageByClientID(
	ctx context.Context,
	tx pgx.Tx,
	senderDeviceID, clientMessageID string,
) (messageSubmissionRecord, error) {
	var record messageSubmissionRecord
	var senderKeyID, recipientDeviceID pgtype.Text
	var groupEpoch pgtype.Int8
	err := tx.QueryRow(ctx, `
		SELECT id::text, conversation_id::text, client_message_id::text,
		       sequence_number, message_type, ciphertext, sender_key_id::text,
		       group_epoch, recipient_device_id::text, protocol_version, created_at
		FROM messages
		WHERE sender_device_id = $1 AND client_message_id = $2
		FOR SHARE
	`, senderDeviceID, clientMessageID).Scan(
		&record.ID, &record.ConversationID, &record.ClientMessageID,
		&record.SequenceNumber, &record.MessageType, &record.Ciphertext,
		&senderKeyID, &groupEpoch, &recipientDeviceID,
		&record.ProtocolVersion, &record.CreatedAt)
	if err != nil {
		return messageSubmissionRecord{}, err
	}
	if senderKeyID.Valid {
		record.SenderKeyID = &senderKeyID.String
	}
	if groupEpoch.Valid {
		record.GroupEpoch = &groupEpoch.Int64
	}
	if recipientDeviceID.Valid {
		record.RecipientDeviceID = &recipientDeviceID.String
	}
	return record, nil
}

type messageSubmissionRecord struct {
	messaging.Message
	MessageType       string
	Ciphertext        []byte
	SenderKeyID       *string
	GroupEpoch        *int64
	RecipientDeviceID *string
	ProtocolVersion   int32
}

func messageRecipientDeviceIDs(ctx context.Context, tx pgx.Tx, messageID string) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT device_id::text
		FROM message_deliveries
		WHERE message_id = $1
		ORDER BY device_id
	`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var recipients []string
	for rows.Next() {
		var recipient string
		if err := rows.Scan(&recipient); err != nil {
			return nil, err
		}
		recipients = append(recipients, recipient)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return recipients, nil
}

func sameMessageSubmission(
	existing messageSubmissionRecord,
	existingRecipients []string,
	submission messaging.Submission,
) bool {
	return existing.ConversationID == submission.ConversationID &&
		existing.ClientMessageID == submission.ClientMessageID &&
		existing.MessageType == submission.MessageType &&
		bytes.Equal(existing.Ciphertext, submission.Ciphertext) &&
		equalOptionalString(existing.SenderKeyID, submission.SenderKeyID) &&
		equalOptionalInt64(existing.GroupEpoch, submission.GroupEpoch) &&
		equalOptionalString(existing.RecipientDeviceID, submission.RecipientDeviceID) &&
		existing.ProtocolVersion == submission.ProtocolVersion &&
		reflect.DeepEqual(existingRecipients, submission.RecipientDeviceIDs)
}

func equalOptionalString(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func equalOptionalInt64(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func databaseMessageError(err error) error {
	return fmt.Errorf("%w: %v", messaging.ErrUnavailable, err)
}

func rollbackMessageTransaction(ctx context.Context, tx pgx.Tx) {
	rollbackContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = tx.Rollback(rollbackContext)
}
