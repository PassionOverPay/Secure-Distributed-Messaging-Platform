package main

import (
	"context"
	"errors"
	"testing"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
)

type fakeRedisReader struct {
	value string
	err   error
	key   string
}

func (r *fakeRedisReader) Get(_ context.Context, key string) (string, error) {
	r.key = key
	return r.value, r.err
}

func TestProcessEventReadsConfiguredRedisKey(t *testing.T) {
	store := &fakeRedisReader{value: "redis-ok"}
	err := processEvent(context.Background(), []byte(`{"id":"evt-1","message":"hello"}`), "prototype:check", store)
	if err != nil {
		t.Fatal(err)
	}
	if store.key != "prototype:check" {
		t.Fatalf("Redis key = %q, want prototype:check", store.key)
	}
}

func TestProcessEventRejectsMalformedEvent(t *testing.T) {
	store := &fakeRedisReader{}
	err := processEvent(context.Background(), []byte(`{"id":"","message":"hello"}`), "prototype:check", store)
	if !errors.Is(err, rabbitmq.ErrInvalidEvent) {
		t.Fatal("expected invalid event error")
	}
	if store.key != "" {
		t.Fatal("Redis was queried for an invalid event")
	}
}
