package messaging

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/devices"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/users"
)

type recordingMessageSubmitter struct {
	calls      int
	sender     Sender
	submission Submission
}

func TestHTTPHandlerRequiresAuthenticatedPrincipal(t *testing.T) {
	handler := NewHTTPHandler(&recordingMessageSubmitter{})
	request := httptest.NewRequest(
		http.MethodPost,
		"/conversations/00000000-0000-0000-0000-000000000001/messages",
		strings.NewReader(`{"client_message_id":"00000000-0000-0000-0000-000000000002"}`),
	)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestAuthenticatedHTTPSubmissionUsesMiddlewarePrincipal(t *testing.T) {
	const (
		userID         = "00000000-0000-0000-0000-000000000001"
		deviceID       = "00000000-0000-0000-0000-000000000002"
		conversationID = "00000000-0000-0000-0000-000000000003"
		recipientID    = "00000000-0000-0000-0000-000000000004"
	)
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	tokenHash := sha256.Sum256([]byte(token))
	sessions := &messageHandlerSessionRepository{
		tokenHash: tokenHash[:],
		principal: auth.Principal{UserID: userID, DeviceID: deviceID, SessionID: "session"},
	}
	authService, err := auth.NewServiceWithRepositories(
		make([]byte, 32),
		messageHandlerChallengeStore{},
		messageHandlerUserRepository{},
		messageHandlerEmailSender{},
		messageHandlerDeviceRepository{},
		sessions,
	)
	if err != nil {
		t.Fatal("create test authentication service:", err)
	}
	submitter := &recordingMessageSubmitter{}
	mux := http.NewServeMux()
	mux.Handle(
		"/conversations/{conversation_id}/messages",
		authService.AuthenticationMiddleware(NewHTTPHandler(submitter)),
	)

	submission := Submission{
		ClientMessageID:    "00000000-0000-0000-0000-000000000005",
		MessageType:        MessageTypeContent,
		Ciphertext:         []byte("opaque-ciphertext"),
		RecipientDeviceIDs: []string{recipientID},
		ProtocolVersion:    1,
	}
	body, err := json.Marshal(submission)
	if err != nil {
		t.Fatal("encode message submission:", err)
	}
	request := httptest.NewRequest(
		http.MethodPost,
		"/conversations/"+conversationID+"/messages",
		bytes.NewReader(body),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("authenticated submission status = %d, want %d: %s", response.Code, http.StatusCreated, response.Body.String())
	}
	if submitter.calls != 1 || submitter.sender.UserID != userID || submitter.sender.DeviceID != deviceID ||
		submitter.submission.ConversationID != conversationID {
		t.Fatalf("submitter received sender=%+v submission=%+v calls=%d",
			submitter.sender, submitter.submission, submitter.calls)
	}

	tamperedBody := strings.Replace(
		string(body),
		`"recipient_device_ids"`,
		`"sender_user_id":"00000000-0000-0000-0000-000000000099","recipient_device_ids"`,
		1,
	)
	request = httptest.NewRequest(
		http.MethodPost,
		"/conversations/"+conversationID+"/messages",
		strings.NewReader(tamperedBody),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || submitter.calls != 1 {
		t.Fatalf("sender identity substitution status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestNormalizeSubmissionRejectsInvalidRecipientsAndMessageTypes(t *testing.T) {
	submission := Submission{
		ConversationID:     "00000000-0000-0000-0000-000000000001",
		ClientMessageID:    "00000000-0000-0000-0000-000000000002",
		MessageType:        MessageTypeContent,
		Ciphertext:         []byte("opaque-ciphertext"),
		RecipientDeviceIDs: []string{"00000000-0000-0000-0000-000000000003"},
		ProtocolVersion:    1,
	}
	if _, err := normalizeSubmission(submission); err != nil {
		t.Fatalf("valid direct-message envelope rejected: %v", err)
	}

	submission.RecipientDeviceIDs = append(
		submission.RecipientDeviceIDs,
		"00000000-0000-0000-0000-000000000003",
	)
	if _, err := normalizeSubmission(submission); err != ErrInvalidSubmission {
		t.Fatalf("duplicate recipient error = %v, want %v", err, ErrInvalidSubmission)
	}

	submission.RecipientDeviceIDs = []string{"00000000-0000-0000-0000-000000000003"}
	submission.MessageType = "system"
	if _, err := normalizeSubmission(submission); err != ErrInvalidSubmission {
		t.Fatalf("unsupported message type error = %v, want %v", err, ErrInvalidSubmission)
	}
}

func (s *recordingMessageSubmitter) SubmitMessage(
	_ context.Context,
	sender Sender,
	submission Submission,
) (Message, bool, error) {
	s.calls++
	s.sender = sender
	s.submission = submission
	return Message{
		ID:              "00000000-0000-0000-0000-000000000006",
		ConversationID:  submission.ConversationID,
		ClientMessageID: submission.ClientMessageID,
		SequenceNumber:  1,
		CreatedAt:       time.Unix(1, 0).UTC(),
	}, true, nil
}

type messageHandlerChallengeStore struct{}

func (messageHandlerChallengeStore) SetWithTTL(context.Context, string, string, time.Duration) error {
	return nil
}

func (messageHandlerChallengeStore) GetValue(context.Context, string) (string, bool, error) {
	return "", false, nil
}

func (messageHandlerChallengeStore) TakeValue(context.Context, string) (string, bool, error) {
	return "", false, nil
}

func (messageHandlerChallengeStore) CompareAndDelete(context.Context, string, string) (bool, error) {
	return false, nil
}

func (messageHandlerChallengeStore) IncrementWithTTL(context.Context, string, time.Duration) (int64, error) {
	return 0, nil
}

type messageHandlerUserRepository struct{}

func (messageHandlerUserRepository) FindOrCreateByEmail(context.Context, string) (users.User, error) {
	return users.User{}, nil
}

type messageHandlerEmailSender struct{}

func (messageHandlerEmailSender) SendOTP(context.Context, string, string) error {
	return nil
}

type messageHandlerDeviceRepository struct{}

func (messageHandlerDeviceRepository) Register(
	context.Context,
	string,
	devices.Registration,
) (devices.Device, error) {
	return devices.Device{}, nil
}

type messageHandlerSessionRepository struct {
	tokenHash []byte
	principal auth.Principal
}

func (s *messageHandlerSessionRepository) CreateSession(
	context.Context,
	auth.CreateSessionParams,
) (auth.Session, error) {
	return auth.Session{}, nil
}

func (s *messageHandlerSessionRepository) AuthenticateAccessToken(
	_ context.Context,
	tokenHash []byte,
	_ time.Time,
) (auth.Principal, bool, error) {
	return s.principal, bytes.Equal(tokenHash, s.tokenHash), nil
}

func (s *messageHandlerSessionRepository) IsSessionActive(
	context.Context,
	auth.Principal,
	time.Time,
) (bool, error) {
	return true, nil
}

func (s *messageHandlerSessionRepository) RotateRefreshToken(
	context.Context,
	auth.RotateRefreshTokenParams,
) (auth.Session, error) {
	return auth.Session{}, nil
}

func (s *messageHandlerSessionRepository) RevokeSession(context.Context, string, string, time.Time) error {
	return nil
}

func (s *messageHandlerSessionRepository) RevokeAllSessions(context.Context, string, time.Time) error {
	return nil
}
