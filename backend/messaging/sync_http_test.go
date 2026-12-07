package messaging

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
)

func TestAuthenticatedMessageSyncRoutesUsePrincipal(t *testing.T) {
	repository := &recordingSyncRepository{
		page: SyncPage{
			Messages:   []SyncMessage{{ID: syncTestMessageID, SequenceNumber: 8}},
			NextCursor: 8,
		},
		acknowledgement: AcknowledgementResult{
			AcknowledgedCount:      1,
			AcknowledgedMessageIDs: []string{syncTestMessageID},
		},
	}
	mux, token := newAuthenticatedSyncMux(t, repository)

	request := httptest.NewRequest(
		http.MethodGet,
		"/conversations/"+syncTestConversationID+"/messages/sync?after_seq=7&limit=1",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("sync status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var page SyncPage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal("decode sync response:", err)
	}
	if len(page.Messages) != 1 || page.Messages[0].ID != syncTestMessageID ||
		page.NextCursor != 8 || repository.userID != syncTestUserID ||
		repository.deviceID != syncTestDeviceID ||
		repository.conversationID != syncTestConversationID ||
		repository.afterSequence != 7 || repository.limit != 1 {
		t.Fatalf("sync response/repository args = %+v / %+v", page, repository)
	}

	request = httptest.NewRequest(
		http.MethodPost,
		"/conversations/"+syncTestConversationID+"/messages/ack",
		bytes.NewBufferString(`{"message_ids":["`+syncTestMessageID+`"]}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK || repository.acknowledgeCalls != 1 ||
		repository.deviceID != syncTestDeviceID {
		t.Fatalf("ack status/calls/device = %d/%d/%s",
			response.Code, repository.acknowledgeCalls, repository.deviceID)
	}
}

func TestMessageSyncHTTPRejectsInvalidQueryAndUnauthenticatedRequests(t *testing.T) {
	repository := &recordingSyncRepository{}
	mux, token := newAuthenticatedSyncMux(t, repository)
	for _, target := range []struct {
		name       string
		query      string
		authorized bool
	}{
		{name: "negative cursor", query: "?after_seq=-1", authorized: true},
		{name: "oversized page", query: "?limit=101", authorized: true},
		{name: "duplicate cursor", query: "?after_seq=0&after_seq=1", authorized: true},
		{name: "missing auth", query: "", authorized: false},
	} {
		t.Run(target.name, func(t *testing.T) {
			request := httptest.NewRequest(
				http.MethodGet,
				"/conversations/"+syncTestConversationID+"/messages/sync"+target.query,
				nil,
			)
			if target.authorized {
				request.Header.Set("Authorization", "Bearer "+token)
			}
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			expectedStatus := http.StatusBadRequest
			if !target.authorized {
				expectedStatus = http.StatusUnauthorized
			}
			if response.Code != expectedStatus {
				t.Fatalf("status = %d, want %d", response.Code, expectedStatus)
			}
		})
	}
	if repository.syncCalls != 0 {
		t.Fatalf("repository sync calls = %d, want 0", repository.syncCalls)
	}
}

func newAuthenticatedSyncMux(t *testing.T, repository SyncRepository) (*http.ServeMux, string) {
	t.Helper()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))
	tokenHash := sha256.Sum256([]byte(token))
	sessions := &messageHandlerSessionRepository{
		tokenHash: tokenHash[:],
		principal: auth.Principal{
			UserID:    syncTestUserID,
			DeviceID:  syncTestDeviceID,
			SessionID: "sync-test-session",
		},
	}
	authService, err := auth.NewServiceWithRepositories(
		bytes.Repeat([]byte{4}, 32),
		messageHandlerChallengeStore{},
		messageHandlerUserRepository{},
		messageHandlerEmailSender{},
		messageHandlerDeviceRepository{},
		sessions,
	)
	if err != nil {
		t.Fatal("create sync test authentication service:", err)
	}
	mux := http.NewServeMux()
	NewSyncHTTPHandler(NewSyncService(repository)).RegisterRoutes(mux, authService.AuthenticationMiddleware)
	return mux, token
}
