package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
)

const maxSubmissionBodyBytes = 2 << 20

type messageSubmitter interface {
	SubmitMessage(context.Context, Sender, Submission) (Message, bool, error)
}

type HTTPHandler struct {
	service messageSubmitter
}

func NewHTTPHandler(service messageSubmitter) *HTTPHandler {
	return &HTTPHandler{service: service}
}

func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSubmissionBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var submission Submission
	if err := decoder.Decode(&submission); err != nil {
		http.Error(w, "invalid message JSON", http.StatusBadRequest)
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		http.Error(w, "request must contain one JSON object", http.StatusBadRequest)
		return
	}
	submission.ConversationID = r.PathValue("conversation_id")

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	message, created, err := h.service.SubmitMessage(ctx, Sender{
		UserID:   principal.UserID,
		DeviceID: principal.DeviceID,
	}, submission)
	if err != nil {
		writeSubmissionError(w, err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(message); err != nil {
		http.Error(w, "could not write message response", http.StatusInternalServerError)
	}
}

func writeSubmissionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidSubmission):
		http.Error(w, "invalid message submission", http.StatusBadRequest)
	case errors.Is(err, ErrConversationNotFound):
		http.Error(w, "conversation not found", http.StatusNotFound)
	case errors.Is(err, ErrForbidden):
		http.Error(w, "message submission forbidden", http.StatusForbidden)
	case errors.Is(err, ErrInvalidRecipient):
		http.Error(w, "invalid recipient device", http.StatusUnprocessableEntity)
	case errors.Is(err, ErrInvalidConversation):
		http.Error(w, "conversation is invalid", http.StatusUnprocessableEntity)
	case errors.Is(err, ErrIdempotencyConflict):
		http.Error(w, "client message ID already used", http.StatusConflict)
	case errors.Is(err, ErrConflict):
		http.Error(w, "message conflicts with existing data", http.StatusConflict)
	default:
		http.Error(w, "message service temporarily unavailable", http.StatusServiceUnavailable)
	}
}
