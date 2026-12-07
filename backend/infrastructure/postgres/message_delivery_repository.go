package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrMessageEventInProgress = errors.New("message event is already being processed")
	ErrMessageEventLeaseLost  = errors.New("message event processing lease lost")
	ErrMessageEventConflict   = errors.New("message event ID was reused with different data")
	ErrMessageEventNotFound   = errors.New("message event references a missing message")
	ErrMessageEventMismatch   = errors.New("message event does not match persisted message data")
)

type MessageCreatedEvent struct {
	OutboxEventID      string
	AggregateID        string
	MessageID          string
	ConversationID     string
	SequenceNumber     int64
	RecipientDeviceIDs []string
	Payload            []byte
}

type DeliveryMessage struct {
	ID                string
	ConversationID    string
	ClientMessageID   string
	SequenceNumber    int64
	SenderUserID      string
	SenderDeviceID    string
	MessageType       string
	Ciphertext        []byte
	SenderKeyID       *string
	GroupEpoch        *int64
	RecipientDeviceID *string
	ProtocolVersion   int32
	CreatedAt         time.Time
}

type MessageDeliveryTarget struct {
	UserID       string
	DeviceID     string
	AttemptCount int
	Delivered    bool
	Eligible     bool
}

type MessageDeliveryClaim struct {
	LeaseToken       string
	AlreadyProcessed bool
	Message          DeliveryMessage
	Targets          []MessageDeliveryTarget
}

type MessageDeliveryRepository struct {
	pool *pgxpool.Pool
}

func NewMessageDeliveryRepository(pool *pgxpool.Pool) *MessageDeliveryRepository {
	return &MessageDeliveryRepository{pool: pool}
}

func (r *MessageDeliveryRepository) ClaimMessageCreated(
	ctx context.Context,
	event MessageCreatedEvent,
	leaseDuration time.Duration,
) (MessageDeliveryClaim, error) {
	if leaseDuration.Microseconds() < 1 || event.SequenceNumber < 1 ||
		len(event.RecipientDeviceIDs) == 0 ||
		!json.Valid(event.Payload) {
		return MessageDeliveryClaim{}, errors.New("invalid message event claim")
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return MessageDeliveryClaim{}, fmt.Errorf("begin message event claim: %w", err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	if _, err := tx.Exec(ctx, `
		INSERT INTO message_event_inbox (outbox_event_id, event_type, aggregate_id, payload)
		VALUES ($1, 'message.created', $2, $3::jsonb)
		ON CONFLICT (outbox_event_id) DO NOTHING
	`, event.OutboxEventID, event.AggregateID, event.Payload); err != nil {
		return MessageDeliveryClaim{}, fmt.Errorf("record message event in inbox: %w", err)
	}

	var eventMatches, processed, leaseActive bool
	err = tx.QueryRow(ctx, `
		SELECT event_type = 'message.created'
		       AND aggregate_id = $2
		       AND payload = $3::jsonb,
		       processed_at IS NOT NULL,
		       COALESCE(processing_until > NOW(), false)
		FROM message_event_inbox
		WHERE outbox_event_id = $1
		FOR UPDATE
	`, event.OutboxEventID, event.AggregateID, event.Payload).Scan(
		&eventMatches, &processed, &leaseActive,
	)
	if err != nil {
		return MessageDeliveryClaim{}, fmt.Errorf("read message event inbox: %w", err)
	}
	if !eventMatches {
		return MessageDeliveryClaim{}, ErrMessageEventConflict
	}
	if processed {
		if err := tx.Commit(ctx); err != nil {
			return MessageDeliveryClaim{}, fmt.Errorf("commit duplicate message event: %w", err)
		}
		return MessageDeliveryClaim{AlreadyProcessed: true}, nil
	}
	if leaseActive {
		return MessageDeliveryClaim{}, ErrMessageEventInProgress
	}

	var leaseToken string
	err = tx.QueryRow(ctx, `
		UPDATE message_event_inbox
		SET processing_token = gen_random_uuid(),
		    processing_until = NOW() + ($2::double precision * INTERVAL '1 microsecond')
		WHERE outbox_event_id = $1
		RETURNING processing_token::text
	`, event.OutboxEventID, leaseDuration.Microseconds()).Scan(&leaseToken)
	if err != nil {
		return MessageDeliveryClaim{}, fmt.Errorf("lease message event: %w", err)
	}

	message, err := loadDeliveryMessage(ctx, tx, event.MessageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessageDeliveryClaim{}, ErrMessageEventNotFound
	}
	if err != nil {
		return MessageDeliveryClaim{}, fmt.Errorf("load persisted message: %w", err)
	}
	if message.ConversationID != event.ConversationID ||
		message.SequenceNumber != event.SequenceNumber ||
		event.AggregateID != event.MessageID {
		return MessageDeliveryClaim{}, ErrMessageEventMismatch
	}

	targets, err := loadMessageDeliveryTargets(ctx, tx, event.MessageID)
	if err != nil {
		return MessageDeliveryClaim{}, fmt.Errorf("load message delivery targets: %w", err)
	}
	persistedDeviceIDs := make([]string, len(targets))
	for i := range targets {
		persistedDeviceIDs[i] = targets[i].DeviceID
	}
	eventDeviceIDs := append([]string(nil), event.RecipientDeviceIDs...)
	sort.Strings(eventDeviceIDs)
	if !reflect.DeepEqual(persistedDeviceIDs, eventDeviceIDs) {
		return MessageDeliveryClaim{}, ErrMessageEventMismatch
	}

	if err := tx.Commit(ctx); err != nil {
		return MessageDeliveryClaim{}, fmt.Errorf("commit message event claim: %w", err)
	}
	return MessageDeliveryClaim{
		LeaseToken: leaseToken,
		Message:    message,
		Targets:    targets,
	}, nil
}

func loadDeliveryMessage(ctx context.Context, tx pgx.Tx, messageID string) (DeliveryMessage, error) {
	var message DeliveryMessage
	var senderKeyID, recipientDeviceID pgtype.Text
	var groupEpoch pgtype.Int8
	err := tx.QueryRow(ctx, `
		SELECT id::text, conversation_id::text, client_message_id::text,
		       sequence_number, sender_user_id::text, sender_device_id::text,
		       message_type, ciphertext, sender_key_id::text, group_epoch,
		       recipient_device_id::text, protocol_version, created_at
		FROM messages
		WHERE id = $1
		FOR SHARE
	`, messageID).Scan(
		&message.ID, &message.ConversationID, &message.ClientMessageID,
		&message.SequenceNumber, &message.SenderUserID, &message.SenderDeviceID,
		&message.MessageType, &message.Ciphertext, &senderKeyID, &groupEpoch,
		&recipientDeviceID, &message.ProtocolVersion, &message.CreatedAt,
	)
	if err != nil {
		return DeliveryMessage{}, err
	}
	if senderKeyID.Valid {
		message.SenderKeyID = &senderKeyID.String
	}
	if groupEpoch.Valid {
		message.GroupEpoch = &groupEpoch.Int64
	}
	if recipientDeviceID.Valid {
		message.RecipientDeviceID = &recipientDeviceID.String
	}
	return message, nil
}

func loadMessageDeliveryTargets(
	ctx context.Context,
	tx pgx.Tx,
	messageID string,
) ([]MessageDeliveryTarget, error) {
	rows, err := tx.Query(ctx, `
		SELECT d.user_id::text, delivery.device_id::text,
		       delivery.attempt_count, delivery.delivered_at IS NOT NULL,
		       d.revoked_at IS NULL AND u.disabled_at IS NULL
		FROM message_deliveries AS delivery
		JOIN devices AS d ON d.id = delivery.device_id
		JOIN users AS u ON u.id = d.user_id
		WHERE delivery.message_id = $1
		ORDER BY delivery.device_id
		FOR SHARE OF delivery, d, u
	`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var targets []MessageDeliveryTarget
	for rows.Next() {
		var target MessageDeliveryTarget
		if err := rows.Scan(
			&target.UserID, &target.DeviceID, &target.AttemptCount, &target.Delivered,
			&target.Eligible,
		); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return targets, nil
}

func (r *MessageDeliveryRepository) RecordQueueAcceptance(
	ctx context.Context,
	eventID, leaseToken, messageID, deviceID string,
) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin queue acceptance update: %w", err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	var active bool
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(
			processing_token = $2
			AND processed_at IS NULL
			AND processing_until > NOW(),
			false
		)
		FROM message_event_inbox
		WHERE outbox_event_id = $1
		FOR UPDATE
	`, eventID, leaseToken).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMessageEventLeaseLost
	}
	if err != nil {
		return fmt.Errorf("verify message event lease: %w", err)
	}
	if !active {
		return ErrMessageEventLeaseLost
	}

	result, err := tx.Exec(ctx, `
		UPDATE message_deliveries
		SET attempt_count = attempt_count + 1,
		    last_attempt_at = NOW()
		WHERE message_id = $1 AND device_id = $2 AND delivered_at IS NULL
	`, messageID, deviceID)
	if err != nil {
		return fmt.Errorf("record WebSocket queue acceptance: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrMessageEventMismatch
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit WebSocket queue acceptance: %w", err)
	}
	return nil
}

func (r *MessageDeliveryRepository) CompleteMessageCreated(
	ctx context.Context,
	eventID, leaseToken string,
) error {
	result, err := r.pool.Exec(ctx, `
		UPDATE message_event_inbox
		SET processed_at = NOW(),
		    processing_token = NULL,
		    processing_until = NULL
		WHERE outbox_event_id = $1
		  AND processing_token = $2
		  AND processed_at IS NULL
		  AND processing_until > NOW()
	`, eventID, leaseToken)
	if err != nil {
		return fmt.Errorf("complete message event: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrMessageEventLeaseLost
	}
	return nil
}

func (r *MessageDeliveryRepository) ReleaseMessageCreated(
	ctx context.Context,
	eventID, leaseToken string,
) error {
	result, err := r.pool.Exec(ctx, `
		UPDATE message_event_inbox
		SET processing_token = NULL,
		    processing_until = NULL
		WHERE outbox_event_id = $1
		  AND processing_token = $2
		  AND processed_at IS NULL
	`, eventID, leaseToken)
	if err != nil {
		return fmt.Errorf("release message event lease: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrMessageEventLeaseLost
	}
	return nil
}
