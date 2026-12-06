package messaging

import (
	"context"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"
)

var (
	ErrInvalidSubmission    = errors.New("invalid message submission")
	ErrConversationNotFound = errors.New("conversation not found")
	ErrInvalidConversation  = errors.New("invalid conversation")
	ErrForbidden            = errors.New("message submission forbidden")
	ErrInvalidRecipient     = errors.New("invalid recipient device")
	ErrIdempotencyConflict  = errors.New("client message ID conflict")
	ErrConflict             = errors.New("message conflicts with existing data")
	ErrUnavailable          = errors.New("message service unavailable")
)

const (
	MessageTypeContent               = "content"
	MessageTypeSenderKeyDistribution = "sender_key_distribution"
)

type Sender struct {
	UserID   string
	DeviceID string
}

type Submission struct {
	ConversationID     string   `json:"-"`
	ClientMessageID    string   `json:"client_message_id"`
	MessageType        string   `json:"message_type"`
	Ciphertext         []byte   `json:"ciphertext"`
	SenderKeyID        *string  `json:"sender_key_id"`
	GroupEpoch         *int64   `json:"group_epoch"`
	RecipientDeviceID  *string  `json:"recipient_device_id"`
	RecipientDeviceIDs []string `json:"recipient_device_ids"`
	ProtocolVersion    int32    `json:"protocol_version"`
}

type Message struct {
	ID              string    `json:"id"`
	ConversationID  string    `json:"conversation_id"`
	ClientMessageID string    `json:"client_message_id"`
	SequenceNumber  int64     `json:"sequence_number"`
	CreatedAt       time.Time `json:"created_at"`
}

type Repository interface {
	SubmitMessage(context.Context, Sender, Submission) (Message, bool, error)
}

type SubmissionService struct {
	repository Repository
}

func NewSubmissionService(repository Repository) *SubmissionService {
	return &SubmissionService{repository: repository}
}

func (s *SubmissionService) SubmitMessage(
	ctx context.Context,
	sender Sender,
	submission Submission,
) (Message, bool, error) {
	if s == nil || s.repository == nil ||
		!validUUID(sender.UserID) || !validUUID(sender.DeviceID) {
		return Message{}, false, ErrInvalidSubmission
	}

	normalized, err := normalizeSubmission(submission)
	if err != nil {
		return Message{}, false, err
	}
	return s.repository.SubmitMessage(ctx, sender, normalized)
}

func normalizeSubmission(submission Submission) (Submission, error) {
	if !validUUID(submission.ConversationID) ||
		!validUUID(submission.ClientMessageID) ||
		submission.ProtocolVersion < 1 ||
		len(submission.Ciphertext) == 0 ||
		(submission.GroupEpoch != nil && *submission.GroupEpoch < 0) {
		return Submission{}, ErrInvalidSubmission
	}

	submission.ConversationID = strings.ToLower(submission.ConversationID)
	submission.ClientMessageID = strings.ToLower(submission.ClientMessageID)
	if submission.SenderKeyID != nil {
		if !validUUID(*submission.SenderKeyID) {
			return Submission{}, ErrInvalidSubmission
		}
		normalized := strings.ToLower(*submission.SenderKeyID)
		submission.SenderKeyID = &normalized
	}
	if submission.RecipientDeviceID != nil {
		if !validUUID(*submission.RecipientDeviceID) {
			return Submission{}, ErrInvalidSubmission
		}
		normalized := strings.ToLower(*submission.RecipientDeviceID)
		submission.RecipientDeviceID = &normalized
	}

	if len(submission.RecipientDeviceIDs) == 0 {
		return Submission{}, ErrInvalidSubmission
	}
	for i := range submission.RecipientDeviceIDs {
		if !validUUID(submission.RecipientDeviceIDs[i]) {
			return Submission{}, ErrInvalidSubmission
		}
		submission.RecipientDeviceIDs[i] = strings.ToLower(submission.RecipientDeviceIDs[i])
	}
	sort.Strings(submission.RecipientDeviceIDs)
	for i := 1; i < len(submission.RecipientDeviceIDs); i++ {
		if submission.RecipientDeviceIDs[i] == submission.RecipientDeviceIDs[i-1] {
			return Submission{}, ErrInvalidSubmission
		}
	}

	switch submission.MessageType {
	case MessageTypeContent:
		if submission.RecipientDeviceID != nil {
			return Submission{}, ErrInvalidSubmission
		}
	case MessageTypeSenderKeyDistribution:
		if submission.SenderKeyID == nil || submission.GroupEpoch == nil ||
			submission.RecipientDeviceID == nil ||
			len(submission.RecipientDeviceIDs) != 1 ||
			submission.RecipientDeviceIDs[0] != *submission.RecipientDeviceID {
			return Submission{}, ErrInvalidSubmission
		}
	default:
		return Submission{}, ErrInvalidSubmission
	}
	return submission, nil
}

func validUUID(value string) bool {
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
