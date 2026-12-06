package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func newWebSocketTicketFixture(t *testing.T) (*Service, *fakeSessionRepository, *miniredis.Miniredis, Principal) {
	t.Helper()
	service, _, redisServer := newServiceFixture(t, &mockEmailSender{}, newFakeUserRepository())
	repository := newFakeSessionRepository()
	service.sessions = repository
	session, err := repository.CreateSession(context.Background(), CreateSessionParams{
		UserID:           "user-1",
		DeviceID:         "device-1",
		AccessTokenHash:  make([]byte, 32),
		RefreshTokenHash: make([]byte, 32),
		AccessExpiresAt:  time.Now().Add(time.Minute),
		RefreshExpiresAt: time.Now().Add(time.Hour),
		ExpiresAt:        time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, repository, redisServer, Principal{
		UserID:    session.UserID,
		DeviceID:  session.DeviceID,
		SessionID: session.ID,
	}
}

func TestWebSocketTicketIsHashedBoundToPrincipalAndExpires(t *testing.T) {
	service, _, redisServer, principal := newWebSocketTicketFixture(t)
	ticket, expiresAt, err := service.IssueWebSocketTicket(context.Background(), principal)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil || len(raw) != 32 {
		t.Fatal("ticket does not contain 256 bits of randomness")
	}
	if remaining := time.Until(expiresAt); remaining <= 0 || remaining > webSocketTicketValidity {
		t.Fatalf("ticket expiry delta %v is outside its 30-second lifetime", remaining)
	}

	stored, found, err := service.store.GetValue(context.Background(), webSocketTicketKey(ticket))
	if err != nil || !found {
		t.Fatalf("stored ticket payload: found=%t err=%v", found, err)
	}
	if strings.Contains(stored, ticket) {
		t.Fatal("Redis ticket payload contains the raw ticket")
	}
	var identity webSocketTicketIdentity
	if err := json.Unmarshal([]byte(stored), &identity); err != nil ||
		identity.UserID != principal.UserID || identity.DeviceID != principal.DeviceID ||
		identity.SessionID != principal.SessionID {
		t.Fatalf("stored identity = %+v, err=%v", identity, err)
	}
	hash := sha256.Sum256([]byte(ticket))
	if strings.Contains(webSocketTicketKey(ticket), ticket) || len(hash) != sha256.Size {
		t.Fatal("Redis ticket key is not derived from the ticket hash")
	}

	redisServer.FastForward(webSocketTicketValidity)
	if _, err := service.ConsumeWebSocketTicket(context.Background(), ticket); !errors.Is(err, ErrInvalidWebSocketTicket) {
		t.Fatalf("expired ticket error = %v, want invalid ticket", err)
	}
}

func TestWebSocketTicketCanBeConsumedOnlyOnceConcurrently(t *testing.T) {
	service, _, _, principal := newWebSocketTicketFixture(t)
	ticket, _, err := service.IssueWebSocketTicket(context.Background(), principal)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 32
	var successes atomic.Int32
	var wait sync.WaitGroup
	errorsFound := make(chan error, workers)
	for range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			got, err := service.ConsumeWebSocketTicket(context.Background(), ticket)
			if err == nil {
				if got != principal {
					errorsFound <- errors.New("ticket resolved to a different principal")
					return
				}
				successes.Add(1)
				return
			}
			if !errors.Is(err, ErrInvalidWebSocketTicket) {
				errorsFound <- err
			}
		}()
	}
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Fatal(err)
	}
	if got := successes.Load(); got != 1 {
		t.Fatalf("successful ticket consumptions = %d, want 1", got)
	}
}

func TestWebSocketTicketRejectsMissingInvalidAndRevokedSession(t *testing.T) {
	service, _, _, principal := newWebSocketTicketFixture(t)
	for _, invalid := range []string{"", "not-a-ticket", base64.RawURLEncoding.EncodeToString(make([]byte, 31))} {
		if _, err := service.ConsumeWebSocketTicket(context.Background(), invalid); !errors.Is(err, ErrInvalidWebSocketTicket) {
			t.Errorf("ConsumeWebSocketTicket(%q) error = %v, want invalid ticket", invalid, err)
		}
	}
	ticket, _, err := service.IssueWebSocketTicket(context.Background(), principal)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Logout(context.Background(), principal); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConsumeWebSocketTicket(context.Background(), ticket); !errors.Is(err, ErrInvalidWebSocketTicket) {
		t.Fatalf("revoked session ticket error = %v, want invalid ticket", err)
	}

}

func TestWebSocketTicketReportsSessionRepositoryFailure(t *testing.T) {
	service, repository, _, principal := newWebSocketTicketFixture(t)
	ticket, _, err := service.IssueWebSocketTicket(context.Background(), principal)
	if err != nil {
		t.Fatal(err)
	}
	repository.setSessionActiveError(errors.New("database unavailable"))
	if _, err := service.ConsumeWebSocketTicket(context.Background(), ticket); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("session repository error = %v, want unavailable", err)
	}
}

func TestWebSocketTicketReportsRedisFailure(t *testing.T) {
	service, _, _, principal := newWebSocketTicketFixture(t)
	ticket, _, err := service.IssueWebSocketTicket(context.Background(), principal)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.store.(interface{ Close() error }).Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConsumeWebSocketTicket(context.Background(), ticket); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Redis failure error = %v, want unavailable", err)
	}
}

func TestCreateWebSocketTicketRequiresAuthentication(t *testing.T) {
	service, _, _, _ := newWebSocketTicketFixture(t)
	mux := http.NewServeMux()
	NewHTTPHandler(service).RegisterRoutes(mux)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/auth/ws-ticket", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated ticket status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestCreateWebSocketTicketReturnsTicketWithoutCache(t *testing.T) {
	service, _, _, _ := newWebSocketTicketFixture(t)
	pair := createTestSession(t, service, "user-1", "device-1")
	mux := http.NewServeMux()
	NewHTTPHandler(service).RegisterRoutes(mux)
	request := httptest.NewRequest(http.MethodPost, "/auth/ws-ticket", nil)
	request.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	response := httptest.NewRecorder()

	mux.ServeHTTP(response, request)

	if response.Code != http.StatusCreated || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("ticket response status/cache = %d/%q", response.Code, response.Header().Get("Cache-Control"))
	}
	var result webSocketTicketResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Ticket == "" ||
		time.Until(result.ExpiresAt) <= 0 || time.Until(result.ExpiresAt) > webSocketTicketValidity {
		t.Fatalf("ticket response = %+v, err=%v", result, err)
	}
}
