package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
)

const maxConversationRequestBytes = 64 << 10

type HTTPHandler struct {
	service *Service
}

func NewHTTPHandler(service *Service) *HTTPHandler {
	return &HTTPHandler{service: service}
}

func (h *HTTPHandler) RegisterRoutes(
	mux *http.ServeMux,
	authenticate func(http.Handler) http.Handler,
) {
	mux.Handle("POST /conversations", authenticate(http.HandlerFunc(h.create)))
	mux.Handle("GET /conversations", authenticate(http.HandlerFunc(h.list)))
	mux.Handle("GET /conversations/{conversation_id}", authenticate(http.HandlerFunc(h.get)))
	mux.Handle("GET /conversations/{conversation_id}/keys", authenticate(http.HandlerFunc(h.keyDirectory)))
}

func (h *HTTPHandler) create(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	var request CreateRequest
	if !decodeCreateRequest(w, r, &request) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	conversation, err := h.service.Create(ctx, principal.UserID, request)
	if err != nil {
		writeConversationError(w, err)
		return
	}
	writeConversationJSON(w, http.StatusCreated, conversation)
}

func (h *HTTPHandler) list(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	conversations, err := h.service.List(ctx, principal.UserID)
	if err != nil {
		writeConversationError(w, err)
		return
	}
	writeConversationJSON(w, http.StatusOK, conversations)
}

func (h *HTTPHandler) get(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	conversation, err := h.service.Get(ctx, principal.UserID, r.PathValue("conversation_id"))
	if err != nil {
		writeConversationError(w, err)
		return
	}
	writeConversationJSON(w, http.StatusOK, conversation)
}

func (h *HTTPHandler) keyDirectory(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	directory, err := h.service.GetDirectKeyDirectory(
		ctx,
		principal.UserID,
		r.PathValue("conversation_id"),
	)
	if err != nil {
		writeConversationError(w, err)
		return
	}
	directory.RequesterDeviceID = principal.DeviceID
	w.Header().Set("Cache-Control", "no-store")
	writeConversationJSON(w, http.StatusOK, directory)
}

func decodeCreateRequest(w http.ResponseWriter, r *http.Request, request *CreateRequest) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxConversationRequestBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil {
		writeConversationDecodeError(w, err)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeConversationDecodeError(w, err)
		return false
	}
	return true
}

func writeConversationDecodeError(w http.ResponseWriter, err error) {
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "invalid conversation JSON", http.StatusBadRequest)
}

func writeConversationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidRequest):
		http.Error(w, "invalid conversation request", http.StatusBadRequest)
	case errors.Is(err, ErrInvalidParticipants):
		http.Error(w, "invalid conversation participants", http.StatusUnprocessableEntity)
	case errors.Is(err, ErrNotFound):
		http.Error(w, "conversation not found", http.StatusNotFound)
	case errors.Is(err, ErrForbidden):
		http.Error(w, "conversation access forbidden", http.StatusForbidden)
	case errors.Is(err, ErrUnsupportedKeyDirectory):
		http.Error(w, "key directory is available only for direct conversations", http.StatusUnprocessableEntity)
	case errors.Is(err, ErrMultipleRecipientDevices):
		http.Error(w, "multiple active recipient devices are not supported", http.StatusConflict)
	case errors.Is(err, ErrKeyDirectoryUnavailable):
		http.Error(w, "recipient device has no usable encryption keys", http.StatusConflict)
	default:
		http.Error(w, "conversation service temporarily unavailable", http.StatusServiceUnavailable)
	}
}

func writeConversationJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write conversation response: %v", err)
	}
}
