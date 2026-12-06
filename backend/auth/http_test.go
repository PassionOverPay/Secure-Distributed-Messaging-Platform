package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOTPHTTPFlowDoesNotReturnOTPOrSessionToken(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	mux := http.NewServeMux()
	NewHTTPHandler(service).RegisterRoutes(mux)

	request := httptest.NewRequest(http.MethodPost, "/auth/otp/request", strings.NewReader(`{"email":"Alice@example.com"}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "192.0.2.30:1234"
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusAccepted {
		t.Fatalf("request status = %d, want %d", response.Code, http.StatusAccepted)
	}
	code := sender.latest().code
	if strings.Contains(response.Body.String(), code) || strings.Contains(response.Body.String(), "Alice@example.com") {
		t.Fatal("OTP request response exposed the code or email")
	}

	request = httptest.NewRequest(http.MethodPost, "/auth/otp/verify", strings.NewReader(`{"email":"alice@example.com","code":"`+code+`"}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "192.0.2.30:1234"
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("verify status = %d, want %d", response.Code, http.StatusOK)
	}
	body := response.Body.String()
	if !strings.Contains(body, `"email_verified":true`) ||
		strings.Contains(body, code) ||
		strings.Contains(body, "token") {
		t.Fatal("verification response did not clearly limit itself to email identity verification")
	}
}

func TestOTPHTTPResponsesAreGenericOnInfrastructureErrors(t *testing.T) {
	sender := &mockEmailSender{err: errors.New("provider failure")}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	mux := http.NewServeMux()
	NewHTTPHandler(service).RegisterRoutes(mux)

	request := httptest.NewRequest(http.MethodPost, "/auth/otp/request", strings.NewReader(`{"email":"alice@example.com"}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "192.0.2.31:1234"
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("request status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(response.Body.String(), "provider failure") || strings.Contains(response.Body.String(), sender.latest().code) {
		t.Fatal("email delivery error response exposed sensitive details")
	}
}

func TestOTPHTTPRejectsInvalidRequestMethod(t *testing.T) {
	service, _, _ := newServiceFixture(t, &mockEmailSender{}, newFakeUserRepository())
	mux := http.NewServeMux()
	NewHTTPHandler(service).RegisterRoutes(mux)
	request := httptest.NewRequest(http.MethodGet, "/auth/otp/request", nil)
	response := httptest.NewRecorder()

	mux.ServeHTTP(response, request)

	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
}
