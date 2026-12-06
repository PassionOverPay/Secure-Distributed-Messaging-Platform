package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
)

type fakeEventPublisher struct {
	event rabbitmq.Event
	err   error
	calls int
}

func (p *fakeEventPublisher) Publish(_ context.Context, event rabbitmq.Event) error {
	p.event = event
	p.calls++
	return p.err
}

func TestDevEventsHandlerPublishesValidEvent(t *testing.T) {
	publisher := &fakeEventPublisher{}
	request := httptest.NewRequest(http.MethodPost, "/dev/events", strings.NewReader(`{"id":"evt-1","message":"hello"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	devEventsHandler(publisher).ServeHTTP(response, request)

	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusAccepted)
	}
	if publisher.calls != 1 || publisher.event.ID != "evt-1" || publisher.event.Message != "hello" {
		t.Fatalf("unexpected publish call: %+v", publisher)
	}
}

func TestDevEventsHandlerRejectsInvalidEvents(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        string
		wantStatus  int
	}{
		{name: "missing content type", body: `{"id":"evt-1","message":"hello"}`, wantStatus: http.StatusUnsupportedMediaType},
		{name: "invalid json", contentType: "application/json", body: `{`, wantStatus: http.StatusBadRequest},
		{name: "empty id", contentType: "application/json", body: `{"id":" ","message":"hello"}`, wantStatus: http.StatusBadRequest},
		{name: "extra json value", contentType: "application/json", body: `{"id":"evt-1","message":"hello"} {}`, wantStatus: http.StatusBadRequest},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			publisher := &fakeEventPublisher{}
			request := httptest.NewRequest(http.MethodPost, "/dev/events", strings.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			response := httptest.NewRecorder()

			devEventsHandler(publisher).ServeHTTP(response, request)

			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.wantStatus)
			}
			if publisher.calls != 0 {
				t.Fatalf("publisher called %d times for invalid input", publisher.calls)
			}
		})
	}
}

func TestDevEventsHandlerReportsBrokerFailure(t *testing.T) {
	publisher := &fakeEventPublisher{err: errors.New("broker unavailable")}
	request := httptest.NewRequest(http.MethodPost, "/dev/events", strings.NewReader(`{"id":"evt-1","message":"hello"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	devEventsHandler(publisher).ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
}
