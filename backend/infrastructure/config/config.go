package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	APIPort                 string
	RabbitMQURL             string
	RedisURL                string
	RedisCheckKey           string
	DatabaseURL             string
	OTPHMACSecret           []byte
	WebSocketAllowedOrigins []string
}

func Load() (Config, error) {
	if err := loadLocalEnvironment(); err != nil {
		return Config{}, err
	}

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}

	var otpHMACSecret []byte
	encodedOTPSecret := os.Getenv("OTP_HMAC_SECRET")
	if encodedOTPSecret != "" {
		decodedSecret, err := base64.StdEncoding.DecodeString(encodedOTPSecret)
		if err != nil || len(decodedSecret) < 32 {
			return Config{}, errors.New("OTP_HMAC_SECRET must be base64-encoded and contain at least 32 bytes")
		}
		otpHMACSecret = decodedSecret
	}

	rabbitMQURL := os.Getenv("RABBITMQ_URL")
	if rabbitMQURL == "" {
		user := os.Getenv("RABBITMQ_USER")
		password := os.Getenv("RABBITMQ_PASSWORD")
		if user == "" || password == "" {
			return Config{}, errors.New("set RABBITMQ_URL or both RABBITMQ_USER and RABBITMQ_PASSWORD")
		}
		rabbitMQURL = (&url.URL{
			Scheme: "amqp",
			User:   url.UserPassword(user, password),
			Host:   "localhost:5672",
			Path:   "/",
		}).String()
	}

	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		password := os.Getenv("REDIS_PASSWORD")
		if password == "" {
			return Config{}, errors.New("set REDIS_URL or REDIS_PASSWORD")
		}
		redisURL = (&url.URL{
			Scheme: "redis",
			User:   url.UserPassword("", password),
			Host:   "localhost:6379",
			Path:   "/0",
		}).String()
	}

	apiPort := os.Getenv("API_PORT")
	if apiPort == "" {
		apiPort = "8080"
	}

	checkKey := os.Getenv("REDIS_CHECK_KEY")
	if checkKey == "" {
		checkKey = "prototype:redis-check"
	}

	allowedOrigins, err := parseWebSocketOrigins(os.Getenv("WS_ALLOWED_ORIGINS"))
	if err != nil {
		return Config{}, err
	}

	return Config{
		APIPort:                 apiPort,
		RabbitMQURL:             rabbitMQURL,
		RedisURL:                redisURL,
		RedisCheckKey:           checkKey,
		DatabaseURL:             databaseURL,
		OTPHMACSecret:           otpHMACSecret,
		WebSocketAllowedOrigins: allowedOrigins,
	}, nil
}

func parseWebSocketOrigins(value string) ([]string, error) {
	var origins []string
	for _, entry := range strings.Split(value, ",") {
		origin := strings.TrimSpace(entry)
		if origin == "" {
			continue
		}
		parsed, err := url.Parse(origin)
		if strings.Contains(origin, "*") || err != nil || parsed.Host == "" ||
			(parsed.Scheme != "http" && parsed.Scheme != "https") ||
			parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" ||
			parsed.Fragment != "" || origin != parsed.Scheme+"://"+parsed.Host {
			return nil, errors.New("WS_ALLOWED_ORIGINS must contain explicit HTTP or HTTPS origins without paths or wildcards")
		}
		origins = append(origins, origin)
	}
	if len(origins) == 0 {
		return nil, errors.New("WS_ALLOWED_ORIGINS must contain at least one explicit origin")
	}
	return origins, nil
}

func loadLocalEnvironment() error {
	paths := []string{
		".env.local",
		filepath.Join("..", ".env.local"),
	}
	for _, path := range paths {
		_, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect environment file: %w", err)
		}
		if err := godotenv.Load(path); err != nil {
			return errors.New("load local environment file")
		}
		return nil
	}
	return nil
}
