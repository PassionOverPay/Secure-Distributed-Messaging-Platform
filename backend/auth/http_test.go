package auth

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOTPHTTPFlowReturnsEnrollmentTokenButNotOTP(t *testing.T) {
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
	var verified verifyOTPResponse
	if err := json.Unmarshal(response.Body.Bytes(), &verified); err != nil {
		t.Fatal("verification response was not valid JSON")
	}
	tokenBytes, err := base64.RawURLEncoding.DecodeString(verified.EnrollmentToken)
	if err != nil || !verified.EmailVerified || len(tokenBytes) != 32 || verified.User.Email != "alice@example.com" {
		t.Fatal("successful verification did not return a 256-bit enrollment token")
	}
	var responseFields map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &responseFields); err != nil {
		t.Fatal("verification response was not valid JSON")
	}
	if _, includesOTP := responseFields["code"]; includesOTP {
		t.Fatal("verification response included an OTP field")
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

func TestDeviceEnrollmentHTTPRejectsUserIDSubstitution(t *testing.T) {
	service, sender, repository, _ := newDeviceEnrollmentFixture(t)
	mux := http.NewServeMux()
	NewHTTPHandler(service).RegisterRoutes(mux)
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.32")
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	encryptionKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("generate enrollment test key:", err)
	}
	encryptionKeyEncoded := base64.StdEncoding.EncodeToString(encryptionKey.PublicKey().Bytes())
	body, err := json.Marshal(map[string]any{
		"enrollment_token":      token,
		"device_name":           "phone",
		"identity_key_public":   key,
		"encryption_key_public": encryptionKeyEncoded,
		"registration_id":       42,
		"user_id":               "attacker-controlled-user",
		"private_key":           key,
	})
	if err != nil {
		t.Fatal("encode enrollment request")
	}

	request := httptest.NewRequest(http.MethodPost, "/auth/devices/enroll", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("user ID substitution status = %d, want %d", response.Code, http.StatusBadRequest)
	}
	if repository.callCount() != 0 {
		t.Fatal("user ID substitution reached the device repository")
	}

	body, err = json.Marshal(map[string]any{
		"enrollment_token":    token,
		"device_name":         "phone",
		"identity_key_public": key,
		"registration_id":     42,
	})
	if err != nil {
		t.Fatal("encode enrollment missing an encryption key")
	}
	request = httptest.NewRequest(http.MethodPost, "/auth/devices/enroll", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || repository.callCount() != 0 {
		t.Fatalf("missing encryption key status/repository calls = %d/%d, want %d/0",
			response.Code, repository.callCount(), http.StatusBadRequest)
	}

	body, err = json.Marshal(map[string]any{
		"enrollment_token":      token,
		"device_name":           "phone",
		"identity_key_public":   key,
		"encryption_key_public": encryptionKeyEncoded,
		"registration_id":       42,
	})
	if err != nil {
		t.Fatal("encode valid enrollment request")
	}
	request = httptest.NewRequest(http.MethodPost, "/auth/devices/enroll", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("valid enrollment status = %d, want %d: %s", response.Code, http.StatusCreated, response.Body.String())
	}
	var enrolled enrollDeviceResponse
	if err := json.Unmarshal(response.Body.Bytes(), &enrolled); err != nil {
		t.Fatal("enrollment response was not valid JSON")
	}
	accessBytes, accessErr := base64.RawURLEncoding.DecodeString(enrolled.AccessToken)
	refreshBytes, refreshErr := base64.RawURLEncoding.DecodeString(enrolled.RefreshToken)
	if enrolled.DeviceID == "" || enrolled.SessionID == "" ||
		accessErr != nil || len(accessBytes) != 32 ||
		refreshErr != nil || len(refreshBytes) != 32 {
		t.Fatal("enrollment did not return its device and session credentials")
	}
}
