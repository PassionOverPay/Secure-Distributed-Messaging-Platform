package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeSessionRecord struct {
	session       Session
	accessHash    string
	revoked       bool
	deviceRevoked bool
}

type fakeRefreshRecord struct {
	id         string
	sessionID  string
	familyID   string
	hash       string
	expiresAt  time.Time
	consumed   bool
	revoked    bool
	replacedBy string
}

type fakeSessionRepository struct {
	mu               sync.Mutex
	sessions         map[string]*fakeSessionRecord
	accessTokens     map[string]string
	refreshTokens    map[string]*fakeRefreshRecord
	createErr        error
	authenticateErr  error
	sessionActiveErr error
	rotateErr        error
	revokeErr        error
	nextID           int
}

func newFakeSessionRepository() *fakeSessionRepository {
	return &fakeSessionRepository{
		sessions:      make(map[string]*fakeSessionRecord),
		accessTokens:  make(map[string]string),
		refreshTokens: make(map[string]*fakeRefreshRecord),
	}
}

func (r *fakeSessionRepository) CreateSession(
	_ context.Context,
	params CreateSessionParams,
) (Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return Session{}, r.createErr
	}
	r.nextID++
	id := fmt.Sprintf("session-%d", r.nextID)
	familyID := fmt.Sprintf("family-%d", r.nextID)
	session := Session{
		ID:               id,
		UserID:           params.UserID,
		DeviceID:         params.DeviceID,
		AccessExpiresAt:  params.AccessExpiresAt,
		RefreshExpiresAt: params.RefreshExpiresAt,
		ExpiresAt:        params.ExpiresAt,
	}
	if session.RefreshExpiresAt.After(session.ExpiresAt) {
		session.RefreshExpiresAt = session.ExpiresAt
	}
	accessHash := string(params.AccessTokenHash)
	r.sessions[id] = &fakeSessionRecord{session: session, accessHash: accessHash}
	r.accessTokens[accessHash] = id
	refresh := &fakeRefreshRecord{
		id:        "refresh-1",
		sessionID: id,
		familyID:  familyID,
		hash:      string(params.RefreshTokenHash),
		expiresAt: session.RefreshExpiresAt,
	}
	r.refreshTokens[refresh.hash] = refresh
	return session, nil
}

func (r *fakeSessionRepository) AuthenticateAccessToken(
	_ context.Context,
	tokenHash []byte,
	now time.Time,
) (Principal, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authenticateErr != nil {
		return Principal{}, false, r.authenticateErr
	}
	hash := string(tokenHash)
	sessionID, ok := r.accessTokens[hash]
	if !ok {
		return Principal{}, false, nil
	}
	record := r.sessions[sessionID]
	if record == nil || record.accessHash != hash || record.revoked || record.deviceRevoked ||
		!record.session.AccessExpiresAt.After(now) || !record.session.ExpiresAt.After(now) {
		return Principal{}, false, nil
	}
	return Principal{
		UserID:    record.session.UserID,
		DeviceID:  record.session.DeviceID,
		SessionID: record.session.ID,
	}, true, nil
}

func (r *fakeSessionRepository) IsSessionActive(
	_ context.Context,
	principal Principal,
	now time.Time,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessionActiveErr != nil {
		return false, r.sessionActiveErr
	}
	record := r.sessions[principal.SessionID]
	if record == nil || record.session.UserID != principal.UserID ||
		record.session.DeviceID != principal.DeviceID || record.revoked ||
		record.deviceRevoked || !record.session.ExpiresAt.After(now) {
		return false, nil
	}
	return true, nil
}

func (r *fakeSessionRepository) setSessionActiveError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessionActiveErr = err
}

func (r *fakeSessionRepository) RotateRefreshToken(
	_ context.Context,
	params RotateRefreshTokenParams,
) (Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rotateErr != nil {
		return Session{}, r.rotateErr
	}
	old := r.refreshTokens[string(params.RefreshTokenHash)]
	if old == nil {
		return Session{}, ErrInvalidRefreshToken
	}
	record := r.sessions[old.sessionID]
	if record == nil {
		return Session{}, ErrInvalidRefreshToken
	}
	if old.consumed {
		record.revoked = true
		for _, refresh := range r.refreshTokens {
			if refresh.sessionID == old.sessionID {
				refresh.revoked = true
			}
		}
		return Session{}, ErrRefreshTokenReuse
	}
	if old.revoked || !old.expiresAt.After(params.Now) || record.revoked ||
		record.deviceRevoked || !record.session.ExpiresAt.After(params.Now) {
		return Session{}, ErrInvalidRefreshToken
	}

	old.consumed = true
	record.session.AccessExpiresAt = params.AccessExpiresAt
	if record.session.AccessExpiresAt.After(record.session.ExpiresAt) {
		record.session.AccessExpiresAt = record.session.ExpiresAt
	}
	record.session.RefreshExpiresAt = params.RefreshExpiresAt
	if record.session.RefreshExpiresAt.After(record.session.ExpiresAt) {
		record.session.RefreshExpiresAt = record.session.ExpiresAt
	}
	record.accessHash = string(params.AccessTokenHash)
	r.accessTokens[record.accessHash] = record.session.ID

	r.nextID++
	replacement := &fakeRefreshRecord{
		id:        fmt.Sprintf("refresh-%d", r.nextID),
		sessionID: record.session.ID,
		familyID:  old.familyID,
		hash:      string(params.NewRefreshHash),
		expiresAt: record.session.RefreshExpiresAt,
	}
	old.replacedBy = replacement.id
	r.refreshTokens[replacement.hash] = replacement
	return record.session, nil
}

func (r *fakeSessionRepository) RevokeSession(
	_ context.Context,
	userID, sessionID string,
	_ time.Time,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revokeErr != nil {
		return r.revokeErr
	}
	record := r.sessions[sessionID]
	if record == nil || record.session.UserID != userID {
		return nil
	}
	record.revoked = true
	for _, refresh := range r.refreshTokens {
		if refresh.sessionID == sessionID {
			refresh.revoked = true
		}
	}
	return nil
}

func (r *fakeSessionRepository) RevokeAllSessions(
	_ context.Context,
	userID string,
	_ time.Time,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revokeErr != nil {
		return r.revokeErr
	}
	for sessionID, record := range r.sessions {
		if record.session.UserID != userID {
			continue
		}
		record.revoked = true
		for _, refresh := range r.refreshTokens {
			if refresh.sessionID == sessionID {
				refresh.revoked = true
			}
		}
	}
	return nil
}

func (r *fakeSessionRepository) setAccessExpiry(sessionID string, expiry time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions[sessionID].session.AccessExpiresAt = expiry
}

func (r *fakeSessionRepository) setDeviceRevoked(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions[sessionID].deviceRevoked = true
}

func (r *fakeSessionRepository) setCreateError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.createErr = err
}

func (r *fakeSessionRepository) setAuthenticateError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.authenticateErr = err
}

func (r *fakeSessionRepository) setRotateError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rotateErr = err
}

func (r *fakeSessionRepository) setRevokeError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokeErr = err
}

func (r *fakeSessionRepository) sessionRevoked(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[sessionID].revoked
}

func (r *fakeSessionRepository) refreshCount(sessionID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, refresh := range r.refreshTokens {
		if refresh.sessionID == sessionID {
			count++
		}
	}
	return count
}

func (r *fakeSessionRepository) hasTokenHashes(sessionID string, accessHash, refreshHash []byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	record := r.sessions[sessionID]
	if record == nil || record.accessHash != string(accessHash) {
		return false
	}
	refresh := r.refreshTokens[string(refreshHash)]
	return refresh != nil && refresh.sessionID == sessionID
}

func newSessionService(t *testing.T) (*Service, *fakeSessionRepository) {
	t.Helper()
	service, _, _ := newServiceFixture(t, &mockEmailSender{}, newFakeUserRepository())
	repository := newFakeSessionRepository()
	service.sessions = repository
	return service, repository
}

func createTestSession(t *testing.T, service *Service, userID, deviceID string) TokenPair {
	t.Helper()
	pair, err := service.CreateSession(context.Background(), userID, deviceID)
	if err != nil {
		t.Fatal("CreateSession() failed")
	}
	return pair
}

func TestCreateSessionStoresOnlyTokenHashesAndCapsRefreshExpiry(t *testing.T) {
	service, repository := newSessionService(t)
	pair := createTestSession(t, service, "user-1", "device-1")

	for _, token := range []string{pair.AccessToken, pair.RefreshToken} {
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(raw) != 32 {
			t.Fatal("session token did not contain 256 bits of entropy")
		}
	}
	if pair.RefreshExpiresAt.After(pair.ExpiresAt) {
		t.Fatal("refresh token outlived its session")
	}
	accessHash := sha256.Sum256([]byte(pair.AccessToken))
	refreshHash := sha256.Sum256([]byte(pair.RefreshToken))
	if !repository.hasTokenHashes(pair.SessionID, accessHash[:], refreshHash[:]) {
		t.Fatal("repository did not store the SHA-256 token hashes")
	}
	if repository.refreshCount(pair.SessionID) != 1 {
		t.Fatal("session did not create its initial refresh-token record")
	}
}

func TestAccessTokenAuthenticationAndExpiration(t *testing.T) {
	service, repository := newSessionService(t)
	pair := createTestSession(t, service, "user-1", "device-1")

	principal, err := service.AuthenticateAccessToken(context.Background(), pair.AccessToken)
	if err != nil || principal.UserID != "user-1" || principal.DeviceID != "device-1" ||
		principal.SessionID != pair.SessionID {
		t.Fatal("valid token did not resolve its authenticated principal")
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), "invalid"); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("malformed access token was not rejected")
	}
	repository.setAccessExpiry(pair.SessionID, time.Now().Add(-time.Second))
	if _, err := service.AuthenticateAccessToken(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("expired access token was not rejected")
	}
}

func TestMiddlewareAttachesPrincipalAndRejectsDatabaseErrors(t *testing.T) {
	service, repository := newSessionService(t)
	pair := createTestSession(t, service, "user-1", "device-1")
	handler := service.AuthenticationMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := PrincipalFromContext(r.Context())
		if !ok || principal.SessionID != pair.SessionID {
			t.Error("authenticated principal was not attached to request context")
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("middleware status = %d, want %d", response.Code, http.StatusNoContent)
	}

	repository.setAuthenticateError(errors.New("sensitive database detail"))
	request = httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "sensitive") {
		t.Fatal("middleware did not sanitize database failure")
	}
}

func TestRevokedSessionAndDeviceInvalidateAccess(t *testing.T) {
	t.Run("session", func(t *testing.T) {
		service, _ := newSessionService(t)
		pair := createTestSession(t, service, "user-1", "device-1")
		if err := service.Logout(context.Background(), Principal{UserID: "user-1", SessionID: pair.SessionID}); err != nil {
			t.Fatal("Logout() failed")
		}
		if _, err := service.AuthenticateAccessToken(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
			t.Fatal("revoked session access token remained valid")
		}
	})
	t.Run("device", func(t *testing.T) {
		service, repository := newSessionService(t)
		pair := createTestSession(t, service, "user-1", "device-1")
		repository.setDeviceRevoked(pair.SessionID)
		if _, err := service.AuthenticateAccessToken(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
			t.Fatal("device revocation did not invalidate access token")
		}
		if _, err := service.RefreshSession(context.Background(), pair.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
			t.Fatal("device revocation did not invalidate refresh token")
		}
	})
}

func TestRefreshRotatesTokensAndDetectsReuse(t *testing.T) {
	service, repository := newSessionService(t)
	first := createTestSession(t, service, "user-1", "device-1")

	second, err := service.RefreshSession(context.Background(), first.RefreshToken)
	if err != nil {
		t.Fatal("RefreshSession() failed")
	}
	if second.SessionID != first.SessionID || second.AccessToken == first.AccessToken ||
		second.RefreshToken == first.RefreshToken {
		t.Fatal("refresh did not issue new tokens for the existing session")
	}
	if repository.refreshCount(first.SessionID) != 2 {
		t.Fatal("refresh-token history was not retained")
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), first.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("rotated access token remained valid")
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), second.AccessToken); err != nil {
		t.Fatal("new access token was not valid")
	}
	if _, err := service.RefreshSession(context.Background(), first.RefreshToken); !errors.Is(err, ErrRefreshTokenReuse) {
		t.Fatalf("reuse error = %v, want ErrRefreshTokenReuse", err)
	}
	if !repository.sessionRevoked(first.SessionID) {
		t.Fatal("refresh-token reuse did not revoke the session")
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), second.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("refresh-token reuse did not invalidate current access token")
	}
}

func TestConcurrentRefreshHasAtMostOneSuccessfulRotation(t *testing.T) {
	service, _ := newSessionService(t)
	pair := createTestSession(t, service, "user-1", "device-1")

	var successes atomic.Int32
	var reuses atomic.Int32
	var wait sync.WaitGroup
	for range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := service.RefreshSession(context.Background(), pair.RefreshToken)
			switch {
			case err == nil:
				successes.Add(1)
			case errors.Is(err, ErrRefreshTokenReuse):
				reuses.Add(1)
			}
		}()
	}
	wait.Wait()
	if successes.Load() != 1 || reuses.Load() != 1 {
		t.Fatalf("successful rotations = %d and reuse results = %d, want 1 each", successes.Load(), reuses.Load())
	}
}

func TestRefreshRepositoryErrorDoesNotConsumeToken(t *testing.T) {
	service, repository := newSessionService(t)
	pair := createTestSession(t, service, "user-1", "device-1")
	repository.setRotateError(errors.New("sensitive database detail"))

	if _, err := service.RefreshSession(context.Background(), pair.RefreshToken); !errors.Is(err, ErrUnavailable) {
		t.Fatal("refresh repository failure was not sanitized")
	}
	if repository.refreshCount(pair.SessionID) != 1 {
		t.Fatal("failed refresh changed refresh-token history")
	}
	repository.setRotateError(nil)
	if _, err := service.RefreshSession(context.Background(), pair.RefreshToken); err != nil {
		t.Fatal("refresh token was consumed after a failed transaction")
	}
}

func TestLogoutIsScopedToAuthenticatedUserAndLogoutAllIsScoped(t *testing.T) {
	service, repository := newSessionService(t)
	aliceOne := createTestSession(t, service, "alice", "device-1")
	aliceTwo := createTestSession(t, service, "alice", "device-2")
	bob := createTestSession(t, service, "bob", "device-3")

	if err := service.Logout(context.Background(), Principal{UserID: "alice", SessionID: bob.SessionID}); err != nil {
		t.Fatal("Logout() failed")
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), bob.AccessToken); err != nil {
		t.Fatal("one user's logout revoked another user's session")
	}

	mux := http.NewServeMux()
	NewHTTPHandler(service).RegisterRoutes(mux)
	request := httptest.NewRequest(http.MethodPost, "/auth/logout-all?user_id=bob",
		strings.NewReader(`{"user_id":"bob"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+aliceOne.AccessToken)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("logout-all status = %d, want %d", response.Code, http.StatusNoContent)
	}

	for _, pair := range []TokenPair{aliceOne, aliceTwo} {
		if _, err := service.AuthenticateAccessToken(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
			t.Fatal("logout-all did not revoke all of the authenticated user's sessions")
		}
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), bob.AccessToken); err != nil {
		t.Fatal("logout-all revoked a different user's session")
	}
	if repository.sessionRevoked(bob.SessionID) {
		t.Fatal("logout-all changed another user's session state")
	}

	aliceThree := createTestSession(t, service, "alice", "device-4")
	request = httptest.NewRequest(http.MethodPost, "/auth/logout",
		strings.NewReader(`{"user_id":"bob","session_id":"`+bob.SessionID+`"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+aliceThree.AccessToken)
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want %d", response.Code, http.StatusNoContent)
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), aliceThree.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatal("logout did not revoke the authenticated session")
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), bob.AccessToken); err != nil {
		t.Fatal("logout request revoked a session named in its body")
	}
}

func TestSessionCreationAndRevocationErrorsAreSanitized(t *testing.T) {
	service, repository := newSessionService(t)
	repository.setCreateError(errors.New("sensitive database detail"))
	if _, err := service.CreateSession(context.Background(), "user-1", "device-1"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("session creation error was not sanitized")
	}
	repository.setCreateError(nil)
	pair := createTestSession(t, service, "user-1", "device-1")
	repository.setRevokeError(errors.New("sensitive database detail"))
	if err := service.Logout(context.Background(), Principal{UserID: "user-1", SessionID: pair.SessionID}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("revocation error was not sanitized")
	}
	if repository.sessionRevoked(pair.SessionID) {
		t.Fatal("failed revocation unexpectedly changed session state")
	}
	if err := service.LogoutAll(context.Background(), "user-1"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("logout-all repository failure was not sanitized")
	}
	if _, err := service.AuthenticateAccessToken(context.Background(), pair.AccessToken); err != nil {
		t.Fatal("failed logout-all changed session state")
	}
}
