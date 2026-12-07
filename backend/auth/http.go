package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/devices"
)

type HTTPHandler struct {
	service     *Service
	connections SessionConnectionManager
}

type requestOTPRequest struct {
	Email string `json:"email"`
}

type verifyOTPRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type verifyOTPResponse struct {
	EmailVerified   bool   `json:"email_verified"`
	EnrollmentToken string `json:"enrollment_token"`
	User            struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} `json:"user"`
}

type enrollDeviceRequest struct {
	EnrollmentToken     string `json:"enrollment_token"`
	DeviceName          string `json:"device_name"`
	IdentityKeyPublic   string `json:"identity_key_public"`
	EncryptionKeyPublic string `json:"encryption_key_public"`
	RegistrationID      int32  `json:"registration_id"`
}

type enrollDeviceResponse struct {
	DeviceID         string    `json:"device_id"`
	SessionID        string    `json:"session_id"`
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type tokenPairResponse struct {
	SessionID        string    `json:"session_id"`
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type webSocketTicketResponse struct {
	Ticket    string    `json:"ticket"`
	ExpiresAt time.Time `json:"expires_at"`
}

func NewHTTPHandler(service *Service) *HTTPHandler {
	return &HTTPHandler{service: service}
}

func (h *HTTPHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/auth/otp/request", h.requestOTP)
	mux.HandleFunc("/auth/otp/verify", h.verifyOTP)
	mux.HandleFunc("/auth/devices/enroll", h.enrollDevice)
	mux.HandleFunc("/auth/refresh", h.refresh)
	mux.Handle("/auth/ws-ticket", h.service.AuthenticationMiddleware(http.HandlerFunc(h.createWebSocketTicket)))
	mux.Handle("/auth/logout", h.service.AuthenticationMiddleware(http.HandlerFunc(h.logout)))
	mux.Handle("/auth/logout-all", h.service.AuthenticationMiddleware(http.HandlerFunc(h.logoutAll)))
}

type SessionConnectionManager interface {
	DisconnectSession(string)
	DisconnectUser(string)
}

func (h *HTTPHandler) SetSessionConnectionManager(manager SessionConnectionManager) {
	h.connections = manager
}

func (h *HTTPHandler) requestOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var request requestOTPRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	clientIP, ok := requestClientIP(r)
	if !ok {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}

	if err := h.service.RequestOTP(r.Context(), request.Email, clientIP); err != nil {
		writeAuthError(w, err)
		return
	}

	writeJSON(w, http.StatusAccepted, struct {
		Status string `json:"status"`
	}{Status: "accepted"})
}

func (h *HTTPHandler) verifyOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var request verifyOTPRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	clientIP, ok := requestClientIP(r)
	if !ok {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}

	user, enrollmentToken, err := h.service.VerifyOTPAndIssueEnrollmentToken(
		r.Context(),
		request.Email,
		request.Code,
		clientIP,
	)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	response := verifyOTPResponse{EmailVerified: true, EnrollmentToken: enrollmentToken}
	response.User.ID = user.ID
	response.User.Email = user.Email
	writeJSON(w, http.StatusOK, response)
}

func (h *HTTPHandler) enrollDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var request enrollDeviceRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	identityKeyPublic, err := base64.StdEncoding.Strict().DecodeString(request.IdentityKeyPublic)
	if err != nil || base64.StdEncoding.EncodeToString(identityKeyPublic) != request.IdentityKeyPublic {
		writeAuthError(w, ErrInvalidDeviceRegistration)
		return
	}
	encryptionKeyPublic, err := base64.StdEncoding.Strict().DecodeString(request.EncryptionKeyPublic)
	if err != nil || base64.StdEncoding.EncodeToString(encryptionKeyPublic) != request.EncryptionKeyPublic {
		writeAuthError(w, ErrInvalidDeviceRegistration)
		return
	}
	device, tokens, err := h.service.EnrollDeviceAndCreateSession(r.Context(), request.EnrollmentToken, devices.Registration{
		Name:                request.DeviceName,
		IdentityKeyPublic:   identityKeyPublic,
		EncryptionKeyPublic: encryptionKeyPublic,
		RegistrationID:      request.RegistrationID,
	})
	if err != nil {
		writeAuthError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, enrollDeviceResponse{
		DeviceID:         device.ID,
		SessionID:        tokens.SessionID,
		AccessToken:      tokens.AccessToken,
		RefreshToken:     tokens.RefreshToken,
		AccessExpiresAt:  tokens.AccessExpiresAt,
		RefreshExpiresAt: tokens.RefreshExpiresAt,
		ExpiresAt:        tokens.ExpiresAt,
	})
}

func (h *HTTPHandler) refresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var request refreshRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	tokens, err := h.service.RefreshSession(r.Context(), request.RefreshToken)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenPairResponse{
		SessionID:        tokens.SessionID,
		AccessToken:      tokens.AccessToken,
		RefreshToken:     tokens.RefreshToken,
		AccessExpiresAt:  tokens.AccessExpiresAt,
		RefreshExpiresAt: tokens.RefreshExpiresAt,
		ExpiresAt:        tokens.ExpiresAt,
	})
}

func (h *HTTPHandler) createWebSocketTicket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	ticket, expiresAt, err := h.service.IssueWebSocketTicket(r.Context(), principal)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusCreated, webSocketTicketResponse{Ticket: ticket, ExpiresAt: expiresAt})
}

func (h *HTTPHandler) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if err := h.service.Logout(r.Context(), principal); err != nil {
		writeAuthError(w, err)
		return
	}
	if h.connections != nil {
		h.connections.DisconnectSession(principal.SessionID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) logoutAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if err := h.service.LogoutAll(r.Context(), principal.UserID); err != nil {
		writeAuthError(w, err)
		return
	}
	if h.connections != nil {
		h.connections.DisconnectUser(principal.UserID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		http.Error(w, "invalid JSON request", http.StatusBadRequest)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		http.Error(w, "request must contain one JSON object", http.StatusBadRequest)
		return false
	}
	return true
}

func requestClientIP(r *http.Request) (string, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "", false
	}
	return ip.String(), true
}

func writeAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrUnavailable):
		http.Error(w, "authentication temporarily unavailable", http.StatusServiceUnavailable)
	case errors.Is(err, ErrInvalidEmail):
		http.Error(w, "invalid email address", http.StatusBadRequest)
	case errors.Is(err, ErrInvalidOTP):
		http.Error(w, "invalid or expired code", http.StatusUnauthorized)
	case errors.Is(err, ErrRateLimited):
		http.Error(w, "too many authentication attempts", http.StatusTooManyRequests)
	case errors.Is(err, ErrAccountDisabled):
		http.Error(w, "authentication unavailable", http.StatusForbidden)
	case errors.Is(err, ErrInvalidAccessToken),
		errors.Is(err, ErrInvalidRefreshToken),
		errors.Is(err, ErrInvalidWebSocketTicket),
		errors.Is(err, ErrRefreshTokenReuse):
		http.Error(w, "invalid or expired authentication token", http.StatusUnauthorized)
	case errors.Is(err, ErrInvalidEnrollmentToken):
		http.Error(w, "invalid or expired enrollment token", http.StatusUnauthorized)
	case errors.Is(err, ErrInvalidDeviceRegistration):
		http.Error(w, "invalid device registration", http.StatusBadRequest)
	case errors.Is(err, ErrDeviceRegistrationConflict):
		http.Error(w, "device registration conflict", http.StatusConflict)
	default:
		http.Error(w, "authentication temporarily unavailable", http.StatusServiceUnavailable)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write authentication response")
	}
}
