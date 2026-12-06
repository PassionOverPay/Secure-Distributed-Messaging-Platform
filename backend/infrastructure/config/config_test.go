package config

import (
	"net/url"
	"testing"
)

func TestLoadBuildsLocalURLsFromComposeCredentials(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/testdb")
	t.Setenv("RABBITMQ_URL", "")
	t.Setenv("RABBITMQ_USER", "local-user")
	t.Setenv("RABBITMQ_PASSWORD", "p@ss:/word")
	t.Setenv("REDIS_URL", "")
	t.Setenv("REDIS_PASSWORD", "redis/p@ss")
	t.Setenv("API_PORT", "8181")
	t.Setenv("REDIS_CHECK_KEY", "test:check")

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
}
