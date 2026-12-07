package conversations

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	TypeDirect = "direct"
	TypeGroup  = "group"
)

var (
	ErrInvalidRequest           = errors.New("invalid conversation request")
	ErrInvalidParticipants      = errors.New("invalid conversation participants")
	ErrNotFound                 = errors.New("conversation not found")
	ErrForbidden                = errors.New("conversation access forbidden")
	ErrUnavailable              = errors.New("conversation service unavailable")
	ErrKeyDirectoryUnavailable  = errors.New("conversation key directory unavailable")
	ErrUnsupportedKeyDirectory  = errors.New("conversation key directory unsupported")
	ErrMultipleRecipientDevices = errors.New("multiple recipient devices are not supported")
)

type Participant struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
}

type Conversation struct {
	ID             string        `json:"id"`
	Type           string        `json:"type"`
	CreatedBy      string        `json:"created_by"`
	CreatedAt      time.Time     `json:"created_at"`
	GroupEpoch     int64         `json:"group_epoch"`
	LastMessageSeq int64         `json:"last_message_seq"`
	Participants   []Participant `json:"participants"`
}

type CreateRequest struct {
	Type           string   `json:"type"`
	ParticipantIDs []string `json:"participant_ids"`
}

type KeyDirectory struct {
	ConversationID    string             `json:"conversation_id"`
	RequesterDeviceID string             `json:"requester_device_id"`
	Recipient         KeyDirectoryDevice `json:"recipient"`
}

type KeyDirectoryDevice struct {
	UserID                string `json:"user_id"`
	DeviceID              string `json:"device_id"`
	IdentityKeyPublic     string `json:"identity_key_public"`
	EncryptionKeyPublic   string `json:"encryption_key_public"`
	IdentityFingerprint   string `json:"identity_fingerprint"`
	EncryptionFingerprint string `json:"encryption_fingerprint"`
}

type Repository interface {
	Create(context.Context, string, string, []string) (Conversation, error)
	List(context.Context, string) ([]Conversation, error)
	Get(context.Context, string, string) (Conversation, error)
	GetDirectKeyDirectory(context.Context, string, string) (KeyDirectory, error)
}

type Service struct {
	repository Repository
}

func NewService(repository Repository) *Service {
	return &Service{repository: repository}
}

func (s *Service) Create(
	ctx context.Context,
	creatorID string,
	request CreateRequest,
) (Conversation, error) {
	if s == nil || s.repository == nil {
		return Conversation{}, ErrUnavailable
	}
	if !validUUID(creatorID) {
		return Conversation{}, ErrInvalidRequest
	}
	creatorID = strings.ToLower(creatorID)

	switch request.Type {
	case TypeDirect:
		if len(request.ParticipantIDs) != 1 {
			return Conversation{}, ErrInvalidRequest
		}
	case TypeGroup:
		if len(request.ParticipantIDs) < 1 {
			return Conversation{}, ErrInvalidRequest
		}
	default:
		return Conversation{}, ErrInvalidRequest
	}

	participants := make([]string, len(request.ParticipantIDs))
	seen := map[string]struct{}{creatorID: {}}
	for index, participantID := range request.ParticipantIDs {
		if !validUUID(participantID) {
			return Conversation{}, ErrInvalidRequest
		}
		participantID = strings.ToLower(participantID)
		if _, exists := seen[participantID]; exists {
			return Conversation{}, ErrInvalidRequest
		}
		seen[participantID] = struct{}{}
		participants[index] = participantID
	}

	return s.repository.Create(ctx, creatorID, request.Type, participants)
}

func (s *Service) List(ctx context.Context, userID string) ([]Conversation, error) {
	if s == nil || s.repository == nil {
		return nil, ErrUnavailable
	}
	if !validUUID(userID) {
		return nil, ErrInvalidRequest
	}
	return s.repository.List(ctx, strings.ToLower(userID))
}

func (s *Service) Get(ctx context.Context, userID, conversationID string) (Conversation, error) {
	if s == nil || s.repository == nil {
		return Conversation{}, ErrUnavailable
	}
	if !validUUID(userID) || !validUUID(conversationID) {
		return Conversation{}, ErrInvalidRequest
	}
	return s.repository.Get(ctx, strings.ToLower(userID), strings.ToLower(conversationID))
}

func (s *Service) GetDirectKeyDirectory(
	ctx context.Context,
	userID, conversationID string,
) (KeyDirectory, error) {
	if s == nil || s.repository == nil {
		return KeyDirectory{}, ErrUnavailable
	}
	if !validUUID(userID) || !validUUID(conversationID) {
		return KeyDirectory{}, ErrInvalidRequest
	}
	return s.repository.GetDirectKeyDirectory(
		ctx,
		strings.ToLower(userID),
		strings.ToLower(conversationID),
	)
}

func Fingerprint(publicKey []byte) string {
	digest := sha256.Sum256(publicKey)
	return fmt.Sprintf("sha256:%x", digest)
}

func EncodePublicKey(publicKey []byte) string {
	return base64.StdEncoding.EncodeToString(publicKey)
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
