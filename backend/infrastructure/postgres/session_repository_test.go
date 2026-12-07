package postgres

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSessionPersistenceErrorReportsSQLStateWithoutDatabaseDetails(t *testing.T) {
	err := sessionPersistenceError("insert session", &pgconn.PgError{
		Code:    "42P01",
		Message: "sensitive database detail",
	})
	if got, want := err.Error(), "create session: insert session failed (SQLSTATE 42P01)"; got != want {
		t.Fatalf("session persistence error = %q, want %q", got, want)
	}
}

func TestSessionPersistenceErrorOmitsUnexpectedErrorDetails(t *testing.T) {
	err := sessionPersistenceError("insert session", errors.New("sensitive database detail"))
	if got, want := err.Error(), "create session: insert session failed"; got != want {
		t.Fatalf("session persistence error = %q, want %q", got, want)
	}
}
