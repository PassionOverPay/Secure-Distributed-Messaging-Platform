package config

import (
	"encoding/base64"
	"net/url"
	"testing"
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
}

func TestLoadRejectsWildcardWebSocketOrigin(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("RABBITMQ_URL", "amqp://user:password@localhost:5672/")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("WS_ALLOWED_ORIGINS", "*")

	_, err := Load()
	if err == nil || err.Error() != "WS_ALLOWED_ORIGINS must contain explicit HTTP or HTTPS origins without paths or wildcards" {
		t.Fatalf("Load() error = %v, want wildcard origin rejection", err)
	}
}

func TestLoadRequiresPooledDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DATABASE_URL_UNPOOLED", "postgres://migration-user:migration-password@localhost:5432/testdb")

	_, err := Load()
	if err == nil || err.Error() != "DATABASE_URL is required" {
		t.Fatalf("Load() error = %v, want DATABASE_URL is required", err)
	}
}

func TestLoadRejectsInvalidOTPHMACSecret(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", "not-base64")

	_, err := Load()
	if err == nil || err.Error() != "OTP_HMAC_SECRET must be base64-encoded and contain at least 32 bytes" {
		t.Fatal("Load() did not reject an invalid OTP HMAC secret")
	}
}

func TestLoadRejectsShortOTPHMACSecret(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("OTP_HMAC_SECRET", base64.StdEncoding.EncodeToString([]byte("short")))

	_, err := Load()
	if err == nil || err.Error() != "OTP_HMAC_SECRET must be base64-encoded and contain at least 32 bytes" {
		t.Fatal("Load() did not reject a short OTP HMAC secret")
	}
}
