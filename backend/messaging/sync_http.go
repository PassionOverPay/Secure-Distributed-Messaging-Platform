package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
)

const maxAcknowledgementBodyBytes = 16 << 10

type SyncHTTPHandler struct {
	service *SyncService
}

func NewSyncHTTPHandler(service *SyncService) *SyncHTTPHandler {
	return &SyncHTTPHandler{service: service}
}

func (h *SyncHTTPHandler) RegisterRoutes(
	mux *http.ServeMux,
	authenticate func(http.Handler) http.Handler,
) {
	mux.Handle(
		"GET /conversations/{conversation_id}/messages/sync",
		authenticate(http.HandlerFunc(h.sync)),
	)
	mux.Handle(
		"POST /conversations/{conversation_id}/messages/ack",
		authenticate(http.HandlerFunc(h.acknowledge)),
	)
}

func (h *SyncHTTPHandler) sync(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	afterSequence, limit, err := parseSyncQuery(r.URL.Query())
	if err != nil {
		writeSyncError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	page, err := h.service.Sync(
		ctx,
		Sender{UserID: principal.UserID, DeviceID: principal.DeviceID},
		r.PathValue("conversation_id"),
		afterSequence,
		limit,
	)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeSyncJSON(w, http.StatusOK, page)
}

func (h *SyncHTTPHandler) acknowledge(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	var request AcknowledgementRequest
	if !decodeAcknowledgementRequest(w, r, &request) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	result, err := h.service.Acknowledge(
		ctx,
		Sender{UserID: principal.UserID, DeviceID: principal.DeviceID},
		r.PathValue("conversation_id"),
		request.MessageIDs,
	)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeSyncJSON(w, http.StatusOK, result)
}

func parseSyncQuery(query url.Values) (int64, int, error) {
	afterSequence := int64(0)
	if values, exists := query["after_seq"]; exists {
		if len(values) != 1 || values[0] == "" {
			return 0, 0, ErrInvalidSyncRequest
		}
		parsed, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || parsed < 0 {
			return 0, 0, ErrInvalidSyncRequest
		}
		afterSequence = parsed
	}

	limit := DefaultSyncPageSize
	if values, exists := query["limit"]; exists {
		if len(values) != 1 || values[0] == "" {
			return 0, 0, ErrInvalidSyncRequest
		}
		parsed, err := strconv.Atoi(values[0])
		if err != nil || parsed < 1 || parsed > MaxSyncPageSize {
			return 0, 0, ErrInvalidSyncRequest
		}
		limit = parsed
	}
	return afterSequence, limit, nil
}

func decodeAcknowledgementRequest(
	w http.ResponseWriter,
	r *http.Request,
	request *AcknowledgementRequest,
) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAcknowledgementBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil {
		writeAcknowledgementDecodeError(w, err)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeAcknowledgementDecodeError(w, err)
		return false
	}
	return true
}

func writeAcknowledgementDecodeError(w http.ResponseWriter, err error) {
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "invalid acknowledgement JSON", http.StatusBadRequest)
}

func writeSyncError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidSyncRequest):
		http.Error(w, "invalid message sync request", http.StatusBadRequest)
	case errors.Is(err, ErrInvalidAcknowledgement):
		http.Error(w, "invalid message acknowledgement", http.StatusBadRequest)
	case errors.Is(err, ErrConversationNotFound):
		http.Error(w, "conversation not found", http.StatusNotFound)
	case errors.Is(err, ErrDeliveryNotFound):
		http.Error(w, "message delivery not found for this device", http.StatusNotFound)
	case errors.Is(err, ErrForbidden):
		http.Error(w, "conversation or device access forbidden", http.StatusForbidden)
	default:
		http.Error(w, "message synchronization temporarily unavailable", http.StatusServiceUnavailable)
	}
}

func writeSyncJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write message synchronization response: %v", err)
	}
}
