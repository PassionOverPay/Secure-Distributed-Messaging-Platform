package config

import (
	"encoding/base64"
	"net/url"
	"testing"
	"time"
)

func TestLoadBuildsLocalURLsFromComposeCredentials(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("RABBITMQ_URL", "")
	t.Setenv("RABBITMQ_USER", "local-user")
	t.Setenv("RABBITMQ_PASSWORD", "p@ss:/word")
	t.Setenv("REDIS_URL", "")
	t.Setenv("REDIS_PASSWORD", "redis/p@ss")
	t.Setenv("API_PORT", "8181")
	t.Setenv("REDIS_CHECK_KEY", "test:check")
	t.Setenv("WS_ALLOWED_ORIGINS", "http://localhost:3000,https://app.example.test")
	t.Setenv("API_ALLOWED_ORIGINS", "")
	t.Setenv("OUTBOX_POLL_INTERVAL", "250ms")
	t.Setenv("OUTBOX_BATCH_SIZE", "12")
	t.Setenv("OUTBOX_LEASE_DURATION", "45s")
	t.Setenv("OUTBOX_RETRY_BASE_DELAY", "2s")
	t.Setenv("OUTBOX_RETRY_MAX_DELAY", "1m")

	settings, err := Load()
	if err != nil {
		t.Fatal(err)
	}

	rabbitURL, err := url.Parse(settings.RabbitMQURL)
	if err != nil {
		t.Fatal("RabbitMQ URL was not valid")
	}
	rabbitPassword, ok := rabbitURL.User.Password()
	if !ok || rabbitURL.User.Username() != "local-user" || rabbitPassword != "p@ss:/word" {
		t.Fatal("RabbitMQ credentials were not encoded correctly")
	}

	redisURL, err := url.Parse(settings.RedisURL)
	if err != nil {
		t.Fatal("Redis URL was not valid")
	}
	redisPassword, ok := redisURL.User.Password()
	if !ok || redisPassword != "redis/p@ss" {
		t.Fatal("Redis password was not encoded correctly")
	}
	if settings.APIPort != "8181" || settings.RedisCheckKey != "test:check" {
		t.Fatalf("unexpected settings: port=%q key=%q", settings.APIPort, settings.RedisCheckKey)
	}
	if settings.DatabaseURL != "postgres://test:test@localhost:5432/testdb" {
		t.Fatalf("unexpected database URL: %q", settings.DatabaseURL)
	}
	if len(settings.OTPHMACSecret) != 32 {
		t.Fatal("OTP HMAC secret was not decoded")
	}
	if len(settings.WebSocketAllowedOrigins) != 2 || settings.WebSocketAllowedOrigins[0] != "http://localhost:3000" {
		t.Fatalf("unexpected WebSocket origins: %v", settings.WebSocketAllowedOrigins)
	}
	if len(settings.APIAllowedOrigins) != 1 || settings.APIAllowedOrigins[0] != "http://127.0.0.1:5173" {
		t.Fatalf("unexpected API origins: %v", settings.APIAllowedOrigins)
	}
	if settings.OutboxPollInterval != 250*time.Millisecond || settings.OutboxBatchSize != 12 ||
		settings.OutboxLeaseDuration != 45*time.Second ||
		settings.OutboxRetryBaseDelay != 2*time.Second || settings.OutboxRetryMaxDelay != time.Minute {
		t.Fatalf("unexpected outbox settings: %+v", settings)
	}
}

func TestLoadUsesConfiguredAPIOrigins(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("RABBITMQ_URL", "amqp://user:password@localhost:5672/")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("WS_ALLOWED_ORIGINS", "http://localhost:3000")
	setDefaultOutboxEnvironment(t)
	t.Setenv("API_ALLOWED_ORIGINS", "http://127.0.0.1:5173,https://app.example.test")

	settings, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.APIAllowedOrigins) != 2 ||
		settings.APIAllowedOrigins[0] != "http://127.0.0.1:5173" ||
		settings.APIAllowedOrigins[1] != "https://app.example.test" {
		t.Fatalf("unexpected API origins: %v", settings.APIAllowedOrigins)
	}
}

func TestLoadRejectsWildcardAPIOrigin(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("RABBITMQ_URL", "amqp://user:password@localhost:5672/")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("WS_ALLOWED_ORIGINS", "http://localhost:3000")
	setDefaultOutboxEnvironment(t)
	t.Setenv("API_ALLOWED_ORIGINS", "*")

	_, err := Load()
	if err == nil || err.Error() != "API_ALLOWED_ORIGINS must contain explicit HTTP or HTTPS origins without paths or wildcards" {
		t.Fatalf("Load() error = %v, want explicit API origin validation", err)
	}
}

func TestLoadRejectsWildcardWebSocketOrigin(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("RABBITMQ_URL", "amqp://user:password@localhost:5672/")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("WS_ALLOWED_ORIGINS", "*")
	t.Setenv("API_ALLOWED_ORIGINS", "")
	setDefaultOutboxEnvironment(t)

	_, err := Load()
	if err == nil || err.Error() != "WS_ALLOWED_ORIGINS must contain explicit HTTP or HTTPS origins without paths or wildcards" {
		t.Fatalf("Load() error = %v, want wildcard origin rejection", err)
	}
}

func TestLoadRequiresPooledDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DATABASE_URL_UNPOOLED", "postgres://migration-user:migration-password@localhost:5432/testdb")
	setDefaultOutboxEnvironment(t)

	_, err := Load()
	if err == nil || err.Error() != "DATABASE_URL is required" {
		t.Fatalf("Load() error = %v, want DATABASE_URL is required", err)
	}
}

func TestLoadRejectsInvalidOTPHMACSecret(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", "not-base64")
	setDefaultOutboxEnvironment(t)

	_, err := Load()
	if err == nil || err.Error() != "OTP_HMAC_SECRET must be base64-encoded and contain at least 32 bytes" {
		t.Fatal("Load() did not reject an invalid OTP HMAC secret")
	}
}

func TestLoadRejectsShortOTPHMACSecret(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString([]byte("short")))
	setDefaultOutboxEnvironment(t)

	_, err := Load()
	if err == nil || err.Error() != "OTP_HMAC_SECRET must be base64-encoded and contain at least 32 bytes" {
		t.Fatal("Load() did not reject a short OTP HMAC secret")
	}
}

func TestLoadRejectsInvalidOutboxSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("RABBITMQ_URL", "amqp://user:password@localhost:5672/")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("WS_ALLOWED_ORIGINS", "http://localhost:3000")
	t.Setenv("OUTBOX_BATCH_SIZE", "0")

	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted a zero outbox batch size")
	}
}

func setDefaultOutboxEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("API_ALLOWED_ORIGINS", "")
	t.Setenv("OUTBOX_POLL_INTERVAL", "")
	t.Setenv("OUTBOX_BATCH_SIZE", "")
	t.Setenv("OUTBOX_LEASE_DURATION", "")
	t.Setenv("OUTBOX_RETRY_BASE_DELAY", "")
	t.Setenv("OUTBOX_RETRY_MAX_DELAY", "")
}
