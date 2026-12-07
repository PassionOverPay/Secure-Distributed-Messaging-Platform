package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	APIPort                 string
	RabbitMQURL             string
	RedisURL                string
	RedisCheckKey           string
	DatabaseURL             string
	OTPHMACSecret           []byte
	APIAllowedOrigins       []string
	WebSocketAllowedOrigins []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
	OutboxLeaseDuration     time.Duration
	OutboxRetryBaseDelay    time.Duration
	OutboxRetryMaxDelay     time.Duration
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
	apiAllowedOrigins, err := parseAPIOrigins(os.Getenv("API_ALLOWED_ORIGINS"))
	if err != nil {
		return Config{}, err
	}

	outboxPollInterval, err := durationSetting("OUTBOX_POLL_INTERVAL", time.Second)
	if err != nil {
		return Config{}, err
	}
	outboxBatchSize, err := integerSetting("OUTBOX_BATCH_SIZE", 50)
	if err != nil {
		return Config{}, err
	}
	outboxLeaseDuration, err := durationSetting("OUTBOX_LEASE_DURATION", 30*time.Second)
	if err != nil {
		return Config{}, err
	}
	outboxRetryBaseDelay, err := durationSetting("OUTBOX_RETRY_BASE_DELAY", time.Second)
	if err != nil {
		return Config{}, err
	}
	outboxRetryMaxDelay, err := durationSetting("OUTBOX_RETRY_MAX_DELAY", 5*time.Minute)
	if err != nil {
		return Config{}, err
	}
	if outboxBatchSize < 1 || outboxPollInterval < time.Microsecond ||
		outboxLeaseDuration < time.Microsecond || outboxRetryBaseDelay < time.Microsecond ||
		outboxRetryMaxDelay < outboxRetryBaseDelay {
		return Config{}, errors.New("outbox settings must be positive and retry max must be at least the retry base")
	}

	return Config{
		APIPort:                 apiPort,
		RabbitMQURL:             rabbitMQURL,
		RedisURL:                redisURL,
		RedisCheckKey:           checkKey,
		DatabaseURL:             databaseURL,
		OTPHMACSecret:           otpHMACSecret,
		APIAllowedOrigins:       apiAllowedOrigins,
		WebSocketAllowedOrigins: allowedOrigins,
		OutboxPollInterval:      outboxPollInterval,
		OutboxBatchSize:         outboxBatchSize,
		OutboxLeaseDuration:     outboxLeaseDuration,
		OutboxRetryBaseDelay:    outboxRetryBaseDelay,
		OutboxRetryMaxDelay:     outboxRetryMaxDelay,
	}, nil
}

func durationSetting(name string, defaultValue time.Duration) (time.Duration, error) {
	value := os.Getenv(name)
	if value == "" {
		return defaultValue, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid duration", name)
	}
	return duration, nil
}

func integerSetting(name string, defaultValue int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return defaultValue, nil
	}
	integer, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid integer", name)
	}
	return integer, nil
}

func parseWebSocketOrigins(value string) ([]string, error) {
	return parseExplicitOrigins(value, "WS_ALLOWED_ORIGINS")
}

func parseAPIOrigins(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		value = "http://127.0.0.1:5173,http://localhost:5173"
	}
	return parseExplicitOrigins(value, "API_ALLOWED_ORIGINS")
}

func parseExplicitOrigins(value, settingName string) ([]string, error) {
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
			return nil, fmt.Errorf("%s must contain explicit HTTP or HTTPS origins without paths or wildcards", settingName)
		}
		origins = append(origins, origin)
	}
	if len(origins) == 0 {
		return nil, fmt.Errorf("%s must contain at least one explicit origin", settingName)
	}
	return origins, nil
}

func loadLocalEnvironment() error {
	paths := []string{
		".env.local",
		filepath.Join("..", ".env.local"),
		".env",
		filepath.Join("..", ".env"),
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
	}
	return nil
}
