package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
)

type eventPublisher interface {
	Publish(context.Context, rabbitmq.Event) error
}

func devEventsHandler(publisher eventPublisher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var event rabbitmq.Event
		if err := decoder.Decode(&event); err != nil {
			http.Error(w, "invalid event JSON", http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			http.Error(w, "request must contain one JSON object", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(event.ID) == "" || len(event.ID) > 100 ||
			strings.TrimSpace(event.Message) == "" || len(event.Message) > 1000 {
			http.Error(w, "id and message are required and must be within length limits", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := publisher.Publish(ctx, event); err != nil {
			log.Printf("publish event failed id=%q", event.ID)
			http.Error(w, "event broker unavailable", http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if _, err := w.Write([]byte("{\"status\":\"accepted\"}\n")); err != nil {
			log.Printf("write event response id=%q: %v", event.ID, err)
		}
	}
}
