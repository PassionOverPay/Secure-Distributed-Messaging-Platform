package postgres

import (
	"context"
	"strings"
	"testing"
)

func TestNewPoolDoesNotExposeConnectionURLOnParseError(t *testing.T) {
	_, err := NewPool(context.Background(), "postgres://dbuser:secret@localhost:not-a-port/testdb")
	if err == nil {
		t.Fatal("NewPool() error = nil, want parse error")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatal("NewPool() error exposed database credentials")
	}
}
