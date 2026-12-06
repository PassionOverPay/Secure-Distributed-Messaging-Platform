package main

import "testing"

func TestRunRequiresExplicitOperation(t *testing.T) {
	err := run(nil, "")
	if err == nil || err.Error() != "usage: go run ./cmd/migrate <up|down>" {
		t.Fatalf("run() error = %v, want explicit-operation usage error", err)
	}
}

func TestRunRequiresUnpooledDatabaseURL(t *testing.T) {
	err := run([]string{"up"}, "")
	if err == nil || err.Error() != "DATABASE_URL_UNPOOLED is required" {
		t.Fatalf("run() error = %v, want DATABASE_URL_UNPOOLED error", err)
	}
}
