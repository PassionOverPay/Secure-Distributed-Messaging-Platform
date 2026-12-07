package conversations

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

func TestAuthenticatedCreateUsesPrincipalAndRejectsUnknownFields(t *testing.T) {
	repository := &recordingRepository{}
	mux := newAuthenticatedTestMux(t, repository)
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	body := `{"type":"direct","participant_ids":["` + testParticipantID + `"]}`

	request := httptest.NewRequest(http.MethodPost, "/conversations", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want %d: %s", response.Code, http.StatusCreated, response.Body.String())
	}
	if repository.createCalls != 1 || repository.creatorID != testCreatorID {
		t.Fatalf("repository creator/calls = %q/%d, want %q/1",
			repository.creatorID, repository.createCalls, testCreatorID)
	}

	request = httptest.NewRequest(
		http.MethodPost,
		"/conversations",
		strings.NewReader(`{"type":"direct","participant_ids":["`+testParticipantID+`"],"created_by":"attacker"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || repository.createCalls != 1 {
		t.Fatalf("unknown-field status/calls = %d/%d, want %d/1",
			response.Code, repository.createCalls, http.StatusBadRequest)
	}
}

func TestConversationRoutesRequireAuthentication(t *testing.T) {
	mux := newAuthenticatedTestMux(t, &recordingRepository{})
	for _, target := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/conversations"},
		{method: http.MethodGet, path: "/conversations"},
		{method: http.MethodGet, path: "/conversations/" + testParticipantID},
		{method: http.MethodGet, path: "/conversations/" + testParticipantID + "/keys"},
	} {
		request := httptest.NewRequest(target.method, target.path, nil)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want %d",
				target.method, target.path, response.Code, http.StatusUnauthorized)
		}
	}
}

func TestKeyDirectoryRouteUsesAuthenticatedDeviceAndDisablesCaching(t *testing.T) {
	repository := &recordingRepository{
		keyDirectory: KeyDirectory{
			ConversationID: testParticipantID,
			Recipient: KeyDirectoryDevice{
				UserID:                testParticipantID,
				DeviceID:              "00000000-0000-4000-8000-000000000004",
				IdentityKeyPublic:     "identity",
				EncryptionKeyPublic:   "encryption",
				IdentityFingerprint:   "sha256:identity",
				EncryptionFingerprint: "sha256:encryption",
			},
		},
	}
	mux := newAuthenticatedTestMux(t, repository)
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	request := httptest.NewRequest(
		http.MethodGet,
		"/conversations/"+testParticipantID+"/keys",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("key directory status/cache-control = %d/%q",
			response.Code, response.Header().Get("Cache-Control"))
	}
	var directory KeyDirectory
	if err := json.NewDecoder(response.Body).Decode(&directory); err != nil {
		t.Fatal("decode key directory response:", err)
	}
	if directory.RequesterDeviceID != "00000000-0000-4000-8000-000000000003" ||
		directory.Recipient.DeviceID != "00000000-0000-4000-8000-000000000004" {
		t.Fatalf("key directory returned unexpected devices: %+v", directory)
	}
}

func newAuthenticatedTestMux(t *testing.T, repository Repository) *http.ServeMux {
	t.Helper()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	tokenHash := sha256.Sum256([]byte(token))
	sessions := &testSessionRepository{
		tokenHash: tokenHash[:],
		principal: auth.Principal{
			UserID:    testCreatorID,
			DeviceID:  "00000000-0000-4000-8000-000000000003",
			SessionID: "test-session",
		},
	}
	service, err := auth.NewServiceWithRepositories(
		bytes.Repeat([]byte{2}, 32),
		testChallengeStore{},
		testUserRepository{},
		testEmailSender{},
		testDeviceRepository{},
		sessions,
	)
	if err != nil {
		t.Fatal("create test authentication service:", err)
	}

	mux := http.NewServeMux()
	NewHTTPHandler(NewService(repository)).RegisterRoutes(mux, service.AuthenticationMiddleware)
	return mux
}

type testChallengeStore struct{}

func (testChallengeStore) SetWithTTL(context.Context, string, string, time.Duration) error {
	return nil
}

func (testChallengeStore) GetValue(context.Context, string) (string, bool, error) {
	return "", false, nil
}

func (testChallengeStore) TakeValue(context.Context, string) (string, bool, error) {
	return "", false, nil
}

func (testChallengeStore) CompareAndDelete(context.Context, string, string) (bool, error) {
	return false, nil
}

func (testChallengeStore) IncrementWithTTL(context.Context, string, time.Duration) (int64, error) {
	return 0, nil
}

type testUserRepository struct{}

func (testUserRepository) FindOrCreateByEmail(context.Context, string) (users.User, error) {
	return users.User{}, nil
}

type testEmailSender struct{}

func (testEmailSender) SendOTP(context.Context, string, string) error {
	return nil
}

type testDeviceRepository struct{}

func (testDeviceRepository) Register(
	context.Context,
	string,
	devices.Registration,
) (devices.Device, error) {
	return devices.Device{}, nil
}

type testSessionRepository struct {
	tokenHash []byte
	principal auth.Principal
}

func (s *testSessionRepository) CreateSession(context.Context, auth.CreateSessionParams) (auth.Session, error) {
	return auth.Session{}, nil
}

func (s *testSessionRepository) AuthenticateAccessToken(
	_ context.Context,
	tokenHash []byte,
	_ time.Time,
) (auth.Principal, bool, error) {
	return s.principal, bytes.Equal(tokenHash, s.tokenHash), nil
}

func (*testSessionRepository) IsSessionActive(context.Context, auth.Principal, time.Time) (bool, error) {
	return true, nil
}

func (*testSessionRepository) RotateRefreshToken(
	context.Context,
	auth.RotateRefreshTokenParams,
) (auth.Session, error) {
	return auth.Session{}, nil
}

func (*testSessionRepository) RevokeSession(context.Context, string, string, time.Time) error {
	return nil
}

func (*testSessionRepository) RevokeAllSessions(context.Context, string, time.Time) error {
	return nil
}
