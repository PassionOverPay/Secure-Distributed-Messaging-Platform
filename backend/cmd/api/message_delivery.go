package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/postgres"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/realtime"
)

const messageEventLeaseDuration = time.Minute

type messageDeliveryStore interface {
	ClaimMessageCreated(
		context.Context,
		postgres.MessageCreatedEvent,
		time.Duration,
	) (postgres.MessageDeliveryClaim, error)
	RecordQueueAcceptance(context.Context, string, string, string, string) error
	CompleteMessageCreated(context.Context, string, string) error
	ReleaseMessageCreated(context.Context, string, string) error
}

type deviceMessageSender interface {
	SendToDevice(string, string, realtime.Envelope) error
}

type messageDeliveryDispatcher struct {
	store   messageDeliveryStore
	manager deviceMessageSender
}

type messageCreatedPayload struct {
	MessageID        string   `json:"message_id"`
	ConversationID   string   `json:"conversation_id"`
	SequenceNumber   int64    `json:"sequence_number"`
	RecipientDevices []string `json:"recipient_device_ids"`
}

type websocketMessagePayload struct {
	ID                string    `json:"id"`
	ConversationID    string    `json:"conversation_id"`
	ClientMessageID   string    `json:"client_message_id"`
	SequenceNumber    int64     `json:"sequence_number"`
	SenderUserID      string    `json:"sender_user_id"`
	SenderDeviceID    string    `json:"sender_device_id"`
	MessageType       string    `json:"message_type"`
	Ciphertext        []byte    `json:"ciphertext"`
	SenderKeyID       *string   `json:"sender_key_id,omitempty"`
	GroupEpoch        *int64    `json:"group_epoch,omitempty"`
	RecipientDeviceID *string   `json:"recipient_device_id,omitempty"`
	ProtocolVersion   int32     `json:"protocol_version"`
	CreatedAt         time.Time `json:"created_at"`
}

func newMessageDeliveryDispatcher(
	store messageDeliveryStore,
	manager deviceMessageSender,
) (*messageDeliveryDispatcher, error) {
	if store == nil || manager == nil {
		return nil, errors.New("message delivery store and WebSocket manager are required")
	}
	return &messageDeliveryDispatcher{store: store, manager: manager}, nil
}

func (d *messageDeliveryDispatcher) Handle(ctx context.Context, envelope rabbitmq.OutboxEnvelope) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if envelope.EventType != "message.created" {
		return rabbitmq.ErrUnsupportedOutboxEvent
	}
	if !validDeliveryUUID(envelope.OutboxEventID) || !validDeliveryUUID(envelope.AggregateID) {
		return rabbitmq.ErrInvalidOutboxEnvelope
	}
	envelope.OutboxEventID = strings.ToLower(envelope.OutboxEventID)
	envelope.AggregateID = strings.ToLower(envelope.AggregateID)

	payload, canonicalPayload, err := decodeMessageCreatedPayload(envelope.Payload)
	if err != nil {
		return err
	}
	if envelope.AggregateID != payload.MessageID {
		return postgres.ErrMessageEventMismatch
	}
	event := postgres.MessageCreatedEvent{
		OutboxEventID:      envelope.OutboxEventID,
		AggregateID:        envelope.AggregateID,
		MessageID:          payload.MessageID,
		ConversationID:     payload.ConversationID,
		SequenceNumber:     payload.SequenceNumber,
		RecipientDeviceIDs: payload.RecipientDevices,
		Payload:            canonicalPayload,
	}
	claim, err := d.store.ClaimMessageCreated(ctx, event, messageEventLeaseDuration)
	if err != nil {
		return err
	}
	if claim.AlreadyProcessed {
		return nil
	}

	defer func() {
		if err == nil {
			return
		}
		releaseContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if releaseErr := d.store.ReleaseMessageCreated(
			releaseContext, event.OutboxEventID, claim.LeaseToken,
		); releaseErr != nil && !errors.Is(releaseErr, postgres.ErrMessageEventLeaseLost) {
			err = errors.Join(err, fmt.Errorf("release message event lease: %w", releaseErr))
		}
	}()

	for _, target := range claim.Targets {
		if target.Delivered || !target.Eligible {
			continue
		}
		messagePayload, err := json.Marshal(websocketMessagePayload{
			ID:                claim.Message.ID,
			ConversationID:    claim.Message.ConversationID,
			ClientMessageID:   claim.Message.ClientMessageID,
			SequenceNumber:    claim.Message.SequenceNumber,
			SenderUserID:      claim.Message.SenderUserID,
			SenderDeviceID:    claim.Message.SenderDeviceID,
			MessageType:       claim.Message.MessageType,
			Ciphertext:        claim.Message.Ciphertext,
			SenderKeyID:       claim.Message.SenderKeyID,
			GroupEpoch:        claim.Message.GroupEpoch,
			RecipientDeviceID: claim.Message.RecipientDeviceID,
			ProtocolVersion:   claim.Message.ProtocolVersion,
			CreatedAt:         claim.Message.CreatedAt,
		})
		if err != nil {
			return fmt.Errorf("encode encrypted message delivery: %w", err)
		}
		websocketEvent := realtime.Envelope{
			Type:      "message.created",
			ID:        claim.Message.ID,
			Timestamp: claim.Message.CreatedAt,
			Payload:   messagePayload,
		}
		if err := d.manager.SendToDevice(target.UserID, target.DeviceID, websocketEvent); err != nil {
			if errors.Is(err, realtime.ErrConnectionNotFound) {
				continue
			}
			return fmt.Errorf("queue message for device %s: %w", target.DeviceID, err)
		}
		if err := d.store.RecordQueueAcceptance(
			ctx, event.OutboxEventID, claim.LeaseToken, claim.Message.ID, target.DeviceID,
		); err != nil {
			return fmt.Errorf("record queued message for device %s: %w", target.DeviceID, err)
		}
	}

	if err := d.store.CompleteMessageCreated(ctx, event.OutboxEventID, claim.LeaseToken); err != nil {
		return err
	}
	return nil
}

func decodeMessageCreatedPayload(raw json.RawMessage) (messageCreatedPayload, []byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var payload messageCreatedPayload
	if err := decoder.Decode(&payload); err != nil {
		return messageCreatedPayload{}, nil, rabbitmq.ErrInvalidOutboxEnvelope
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return messageCreatedPayload{}, nil, rabbitmq.ErrInvalidOutboxEnvelope
	}
	if !validDeliveryUUID(payload.MessageID) ||
		!validDeliveryUUID(payload.ConversationID) ||
		payload.SequenceNumber < 1 || len(payload.RecipientDevices) == 0 {
		return messageCreatedPayload{}, nil, rabbitmq.ErrInvalidOutboxEnvelope
	}

	payload.MessageID = strings.ToLower(payload.MessageID)
	payload.ConversationID = strings.ToLower(payload.ConversationID)
	for i := range payload.RecipientDevices {
		payload.RecipientDevices[i] = strings.ToLower(payload.RecipientDevices[i])
	}
	sort.Strings(payload.RecipientDevices)
	for i, deviceID := range payload.RecipientDevices {
		if !validDeliveryUUID(deviceID) ||
			(i > 0 && payload.RecipientDevices[i-1] == deviceID) {
			return messageCreatedPayload{}, nil, rabbitmq.ErrInvalidOutboxEnvelope
		}
	}
	canonical, err := json.Marshal(payload)
	if err != nil {
		return messageCreatedPayload{}, nil, fmt.Errorf("encode message.created payload: %w", err)
	}
	return payload, canonical, nil
}

func validDeliveryUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' ||
		value[18] != '-' || value[23] != '-' {
		return false
	}
	compact := strings.ReplaceAll(value, "-", "")
	if len(compact) != 32 {
		return false
	}
	_, err := hex.DecodeString(compact)
	return err == nil
}
