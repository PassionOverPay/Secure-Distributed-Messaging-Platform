package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/messaging"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (r *MessageDeliveryRepository) SyncMessages(
	ctx context.Context,
	userID, deviceID, conversationID string,
	afterSequence int64,
	limit int,
) (messaging.SyncPage, error) {
	if afterSequence < 0 || limit < 1 || limit > messaging.MaxSyncPageSize {
		return messaging.SyncPage{}, messaging.ErrInvalidSyncRequest
	}

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return messaging.SyncPage{}, databaseSyncError(err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	if err := requireConversation(ctx, tx, conversationID); err != nil {
		return messaging.SyncPage{}, err
	}
	if err := requireActiveMember(ctx, tx, conversationID, userID, false); err != nil {
		return messaging.SyncPage{}, err
	}
	if err := requireActiveDevice(ctx, tx, userID, deviceID, false); err != nil {
		return messaging.SyncPage{}, err
	}

	rows, err := tx.Query(ctx, `
		SELECT message.id::text, message.conversation_id::text, message.sequence_number,
		       message.sender_user_id::text, message.sender_device_id::text,
		       message.ciphertext, message.message_type, message.protocol_version,
		       message.group_epoch, message.sender_key_id::text, message.created_at
		FROM messages AS message
		JOIN message_deliveries AS delivery
		  ON delivery.message_id = message.id AND delivery.device_id = $2
		JOIN devices AS device
		  ON device.id = delivery.device_id
		JOIN users AS recipient
		  ON recipient.id = device.user_id
		JOIN conversation_members AS membership
		  ON membership.conversation_id = message.conversation_id
		 AND membership.user_id = $1 AND membership.left_at IS NULL
		WHERE message.conversation_id = $3
		  AND message.sequence_number > $4
		  AND delivery.delivered_at IS NULL
		  AND device.user_id = $1
		  AND device.revoked_at IS NULL
		  AND recipient.disabled_at IS NULL
		ORDER BY message.sequence_number
		LIMIT $5
	`, userID, deviceID, conversationID, afterSequence, limit+1)
	if err != nil {
		return messaging.SyncPage{}, databaseSyncError(err)
	}
	defer rows.Close()

	page := messaging.SyncPage{
		Messages:   make([]messaging.SyncMessage, 0, limit),
		NextCursor: afterSequence,
	}
	for rows.Next() {
		var (
			message     messaging.SyncMessage
			senderKeyID pgtype.Text
			groupEpoch  pgtype.Int8
		)
		if err := rows.Scan(
			&message.ID,
			&message.ConversationID,
			&message.SequenceNumber,
			&message.SenderUserID,
			&message.SenderDeviceID,
			&message.Ciphertext,
			&message.MessageType,
			&message.ProtocolVersion,
			&groupEpoch,
			&senderKeyID,
			&message.CreatedAt,
		); err != nil {
			return messaging.SyncPage{}, databaseSyncError(err)
		}
		if groupEpoch.Valid {
			message.GroupEpoch = &groupEpoch.Int64
		}
		if senderKeyID.Valid {
			message.SenderKeyID = &senderKeyID.String
		}
		page.Messages = append(page.Messages, message)
	}
	if err := rows.Err(); err != nil {
		return messaging.SyncPage{}, databaseSyncError(err)
	}
	if len(page.Messages) > limit {
		page.HasMore = true
		page.Messages = page.Messages[:limit]
	}
	if len(page.Messages) > 0 {
		page.NextCursor = page.Messages[len(page.Messages)-1].SequenceNumber
	}
	if err := tx.Commit(ctx); err != nil {
		return messaging.SyncPage{}, databaseSyncError(err)
	}
	return page, nil
}

func (r *MessageDeliveryRepository) AcknowledgeMessages(
	ctx context.Context,
	userID, deviceID, conversationID string,
	messageIDs []string,
) (messaging.AcknowledgementResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return messaging.AcknowledgementResult{}, databaseSyncError(err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	if err := requireConversation(ctx, tx, conversationID); err != nil {
		return messaging.AcknowledgementResult{}, err
	}
	if err := requireActiveMember(ctx, tx, conversationID, userID, true); err != nil {
		return messaging.AcknowledgementResult{}, err
	}
	if err := requireActiveDevice(ctx, tx, userID, deviceID, true); err != nil {
		return messaging.AcknowledgementResult{}, err
	}

	rows, err := tx.Query(ctx, `
		SELECT message.id::text
		FROM unnest($1::text[]) AS requested(message_id)
		JOIN messages AS message
		  ON message.id = requested.message_id::uuid
		JOIN message_deliveries AS delivery
		  ON delivery.message_id = message.id AND delivery.device_id = $2
		WHERE message.conversation_id = $3
		ORDER BY message.sequence_number
		FOR UPDATE OF delivery
	`, messageIDs, deviceID, conversationID)
	if err != nil {
		return messaging.AcknowledgementResult{}, databaseSyncError(err)
	}
	eligibleIDs := make([]string, 0, len(messageIDs))
	for rows.Next() {
		var messageID string
		if err := rows.Scan(&messageID); err != nil {
			rows.Close()
			return messaging.AcknowledgementResult{}, databaseSyncError(err)
		}
		eligibleIDs = append(eligibleIDs, messageID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return messaging.AcknowledgementResult{}, databaseSyncError(err)
	}
	rows.Close()
	if len(eligibleIDs) != len(messageIDs) {
		return messaging.AcknowledgementResult{}, messaging.ErrDeliveryNotFound
	}

	result, err := tx.Exec(ctx, `
		UPDATE message_deliveries AS delivery
		SET delivered_at = COALESCE(delivery.delivered_at, NOW())
		FROM messages AS message
		WHERE delivery.message_id = message.id
		  AND delivery.device_id = $1
		  AND message.conversation_id = $2
		  AND message.id::text = ANY($3::text[])
	`, deviceID, conversationID, messageIDs)
	if err != nil {
		return messaging.AcknowledgementResult{}, databaseSyncError(err)
	}
	if result.RowsAffected() != int64(len(messageIDs)) {
		return messaging.AcknowledgementResult{}, databaseSyncError(
			fmt.Errorf("acknowledged %d deliveries, expected %d", result.RowsAffected(), len(messageIDs)),
		)
	}
	if err := tx.Commit(ctx); err != nil {
		return messaging.AcknowledgementResult{}, databaseSyncError(err)
	}
	return messaging.AcknowledgementResult{
		AcknowledgedCount:      len(eligibleIDs),
		AcknowledgedMessageIDs: eligibleIDs,
	}, nil
}

func requireConversation(ctx context.Context, tx pgx.Tx, conversationID string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM conversations WHERE id = $1)
	`, conversationID).Scan(&exists); err != nil {
		return databaseSyncError(err)
	}
	if !exists {
		return messaging.ErrConversationNotFound
	}
	return nil
}

func requireActiveMember(
	ctx context.Context,
	tx pgx.Tx,
	conversationID, userID string,
	lock bool,
) error {
	query := `
		SELECT user_id::text
		FROM conversation_members
		WHERE conversation_id = $1 AND user_id = $2 AND left_at IS NULL
	`
	if lock {
		query += ` FOR SHARE`
	}
	var activeUserID string
	err := tx.QueryRow(ctx, query, conversationID, userID).Scan(&activeUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return messaging.ErrForbidden
	}
	if err != nil {
		return databaseSyncError(err)
	}
	return nil
}

func requireActiveDevice(
	ctx context.Context,
	tx pgx.Tx,
	userID, deviceID string,
	lock bool,
) error {
	query := `
		SELECT device.id::text
		FROM devices AS device
		JOIN users AS owner ON owner.id = device.user_id
		WHERE device.id = $1 AND device.user_id = $2
		  AND device.revoked_at IS NULL AND owner.disabled_at IS NULL
	`
	if lock {
		query += ` FOR SHARE OF device, owner`
	}
	var activeDeviceID string
	err := tx.QueryRow(ctx, query, deviceID, userID).Scan(&activeDeviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return messaging.ErrForbidden
	}
	if err != nil {
		return databaseSyncError(err)
	}
	return nil
}

func databaseSyncError(err error) error {
	return fmt.Errorf("%w: %v", messaging.ErrUnavailable, err)
}
