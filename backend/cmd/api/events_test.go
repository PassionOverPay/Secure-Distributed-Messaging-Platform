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

type fakeReadinessPublisher bool

func (p fakeReadinessPublisher) Ready() bool {
	return bool(p)
}

type fakeDatabasePinger struct {
	err   error
	calls int
}

func (p *fakeDatabasePinger) Ping(context.Context) error {
	p.calls++
	return p.err
}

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

func TestReadyHandlerChecksPostgreSQLRedisAndRabbitMQ(t *testing.T) {
	database := &fakeDatabasePinger{}
	redis := &fakeDatabasePinger{}
	request := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	response := httptest.NewRecorder()

	readyHandler(fakeReadinessPublisher(true), database, redis).ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if database.calls != 1 {
		t.Fatalf("PostgreSQL ping calls = %d, want 1", database.calls)
	}
	if redis.calls != 1 {
		t.Fatalf("Redis ping calls = %d, want 1", redis.calls)
	}
}

func TestReadyHandlerDoesNotExposePostgreSQLError(t *testing.T) {
	database := &fakeDatabasePinger{err: errors.New("connection failed: postgres://user:secret@db.example")}
	redis := &fakeDatabasePinger{}
	request := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	response := httptest.NewRecorder()

	readyHandler(fakeReadinessPublisher(true), database, redis).ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(response.Body.String(), "secret") {
		t.Fatal("health response exposed database credentials")
	}
}

func TestReadyHandlerRequiresRedis(t *testing.T) {
	database := &fakeDatabasePinger{}
	redis := &fakeDatabasePinger{err: errors.New("redis credentials")}
	request := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	response := httptest.NewRecorder()

	readyHandler(fakeReadinessPublisher(true), database, redis).ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(response.Body.String(), "credentials") {
		t.Fatal("health response exposed Redis error details")
	}
}
