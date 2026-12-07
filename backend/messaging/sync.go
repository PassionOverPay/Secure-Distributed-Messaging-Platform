package messaging

import (
	"context"
	"errors"
	"strings"
	"time"
)

const (
	DefaultSyncPageSize         = 100
	MaxSyncPageSize             = 100
	MaxAcknowledgementBatchSize = 100
)

var (
	ErrInvalidSyncRequest     = errors.New("invalid message sync request")
	ErrInvalidAcknowledgement = errors.New("invalid message acknowledgement")
	ErrDeliveryNotFound       = errors.New("message delivery not found for device")
)

type SyncMessage struct {
	ID              string    `json:"id"`
	ConversationID  string    `json:"conversation_id"`
	SequenceNumber  int64     `json:"sequence_number"`
	SenderUserID    string    `json:"sender_user_id"`
	SenderDeviceID  string    `json:"sender_device_id"`
	Ciphertext      []byte    `json:"ciphertext"`
	MessageType     string    `json:"message_type"`
	ProtocolVersion int32     `json:"protocol_version"`
	GroupEpoch      *int64    `json:"group_epoch,omitempty"`
	SenderKeyID     *string   `json:"sender_key_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type SyncPage struct {
	Messages   []SyncMessage `json:"messages"`
	NextCursor int64         `json:"next_cursor"`
	HasMore    bool          `json:"has_more"`
}

type AcknowledgementRequest struct {
	MessageIDs []string `json:"message_ids"`
}

type AcknowledgementResult struct {
	AcknowledgedCount      int      `json:"acknowledged_count"`
	AcknowledgedMessageIDs []string `json:"acknowledged_message_ids"`
}

type SyncRepository interface {
	SyncMessages(
		context.Context,
		string,
		string,
		string,
		int64,
		int,
	) (SyncPage, error)
	AcknowledgeMessages(context.Context, string, string, string, []string) (AcknowledgementResult, error)
}

type SyncService struct {
	repository SyncRepository
}

func NewSyncService(repository SyncRepository) *SyncService {
	return &SyncService{repository: repository}
}

func (s *SyncService) Sync(
	ctx context.Context,
	sender Sender,
	conversationID string,
	afterSequence int64,
	limit int,
) (SyncPage, error) {
	if s == nil || s.repository == nil {
		return SyncPage{}, ErrUnavailable
	}
	if !validUUID(sender.UserID) || !validUUID(sender.DeviceID) ||
		!validUUID(conversationID) || afterSequence < 0 ||
		limit < 1 || limit > MaxSyncPageSize {
		return SyncPage{}, ErrInvalidSyncRequest
	}
	return s.repository.SyncMessages(
		ctx,
		strings.ToLower(sender.UserID),
		strings.ToLower(sender.DeviceID),
		strings.ToLower(conversationID),
		afterSequence,
		limit,
	)
}

func (s *SyncService) Acknowledge(
	ctx context.Context,
	sender Sender,
	conversationID string,
	messageIDs []string,
) (AcknowledgementResult, error) {
	if s == nil || s.repository == nil {
		return AcknowledgementResult{}, ErrUnavailable
	}
	if !validUUID(sender.UserID) || !validUUID(sender.DeviceID) ||
		!validUUID(conversationID) || len(messageIDs) == 0 ||
		len(messageIDs) > MaxAcknowledgementBatchSize {
		return AcknowledgementResult{}, ErrInvalidAcknowledgement
	}

	normalizedIDs := make([]string, len(messageIDs))
	seen := make(map[string]struct{}, len(messageIDs))
	for index, messageID := range messageIDs {
		if !validUUID(messageID) {
			return AcknowledgementResult{}, ErrInvalidAcknowledgement
		}
		messageID = strings.ToLower(messageID)
		if _, exists := seen[messageID]; exists {
			return AcknowledgementResult{}, ErrInvalidAcknowledgement
		}
		seen[messageID] = struct{}{}
		normalizedIDs[index] = messageID
	}

	return s.repository.AcknowledgeMessages(
		ctx,
		strings.ToLower(sender.UserID),
		strings.ToLower(sender.DeviceID),
		strings.ToLower(conversationID),
		normalizedIDs,
	)
}
