package auth

import (
	"context"
	"crypto/hmac"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/users"
)

const (
	otpValidity          = 5 * time.Minute
	requestEmailLimit    = 3
	requestIPLimit       = 10
	requestLimitWindow   = 15 * time.Minute
	verifyChallengeLimit = 5
	verifyIPLimit        = 20
	verifyIPLimitWindow  = 15 * time.Minute
)

var (
	ErrInvalidOTP      = errors.New("invalid or expired one-time code")
	ErrRateLimited     = errors.New("authentication rate limit exceeded")
	ErrUnavailable     = errors.New("authentication temporarily unavailable")
	ErrAccountDisabled = errors.New("account is unavailable")
	ErrInvalidClientIP = errors.New("invalid client IP address")
)

type ChallengeStore interface {
	SetWithTTL(context.Context, string, string, time.Duration) error
	GetValue(context.Context, string) (string, bool, error)
	CompareAndDelete(context.Context, string, string) (bool, error)
	IncrementWithTTL(context.Context, string, time.Duration) (int64, error)
}

type Service struct {
	secret []byte
	store  ChallengeStore
	users  users.Repository
	sender EmailSender
}

func NewService(secret []byte, store ChallengeStore, userRepository users.Repository, sender EmailSender) (*Service, error) {
	if len(secret) < 32 {
		return nil, errors.New("OTP_HMAC_SECRET must contain at least 32 bytes")
	}
	if store == nil || userRepository == nil || sender == nil {
		return nil, errors.New("authentication dependencies are required")
	}

	return &Service{
		secret: append([]byte(nil), secret...),
		store:  store,
		users:  userRepository,
		sender: sender,
	}, nil
}

func (s *Service) RequestOTP(ctx context.Context, rawEmail, rawClientIP string) error {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	clientIP, err := normalizeClientIP(rawClientIP)
	if err != nil {
		return err
	}

	emailRequestCount, err := s.store.IncrementWithTTL(ctx, s.rateKey("request-email", email), requestLimitWindow)
	if err != nil {
		return ErrUnavailable
	}
	ipRequestCount, err := s.store.IncrementWithTTL(ctx, s.rateKey("request-ip", clientIP), requestLimitWindow)
	if err != nil {
		return ErrUnavailable
	}
	if emailRequestCount > requestEmailLimit || ipRequestCount > requestIPLimit {
		return ErrRateLimited
	}

	code, err := generateOTP()
	if err != nil {
		return ErrUnavailable
	}
	challengeID, err := generateChallengeID()
	if err != nil {
		return ErrUnavailable
	}

	challengeKey := s.challengeKey(email)
	record := encodeChallenge(challengeID, challengeMAC(s.secret, email, challengeID, code))
	if err := s.store.SetWithTTL(ctx, challengeKey, record, otpValidity); err != nil {
		return ErrUnavailable
	}

	if err := s.sender.SendOTP(ctx, email, code); err != nil {
		cleanupContext, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancelCleanup()
		if _, cleanupErr := s.store.CompareAndDelete(cleanupContext, challengeKey, record); cleanupErr != nil {
			return ErrUnavailable
		}
		return ErrUnavailable
	}
	return nil
}

func (s *Service) VerifyOTP(ctx context.Context, rawEmail, code, rawClientIP string) (users.User, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return users.User{}, err
	}
	clientIP, err := normalizeClientIP(rawClientIP)
	if err != nil {
		return users.User{}, err
	}

	ipAttemptCount, err := s.store.IncrementWithTTL(ctx, s.rateKey("verify-ip", clientIP), verifyIPLimitWindow)
	if err != nil {
		return users.User{}, ErrUnavailable
	}
	if ipAttemptCount > verifyIPLimit {
		return users.User{}, ErrRateLimited
	}

	challengeKey := s.challengeKey(email)
	record, found, err := s.store.GetValue(ctx, challengeKey)
	if err != nil {
		return users.User{}, ErrUnavailable
	}
	if !found {
		return users.User{}, ErrInvalidOTP
	}

	challengeID, storedMAC, validRecord := decodeChallenge(record)
	if !validRecord {
		return users.User{}, ErrInvalidOTP
	}

	expectedMAC := challengeMAC(s.secret, email, challengeID, code)
	if !isOTPCode(code) || !hmac.Equal(storedMAC, expectedMAC) {
		challengeAttemptCount, err := s.store.IncrementWithTTL(
			ctx,
			s.rateKey("verify-challenge", challengeID),
			otpValidity,
		)
		if err != nil {
			return users.User{}, ErrUnavailable
		}
		if challengeAttemptCount >= verifyChallengeLimit {
			if _, err := s.store.CompareAndDelete(ctx, challengeKey, record); err != nil {
				return users.User{}, ErrUnavailable
			}
			return users.User{}, ErrRateLimited
		}
		return users.User{}, ErrInvalidOTP
	}

	consumed, err := s.store.CompareAndDelete(ctx, challengeKey, record)
	if err != nil {
		return users.User{}, ErrUnavailable
	}
	if !consumed {
		return users.User{}, ErrInvalidOTP
	}

	user, err := s.users.FindOrCreateByEmail(ctx, email)
	if err != nil {
		return users.User{}, ErrUnavailable
	}
	if user.DisabledAt != nil {
		return users.User{}, ErrAccountDisabled
	}

	return user, nil
}

func (s *Service) challengeKey(email string) string {
	return "auth:otp:challenge:" + keyedDigest(s.secret, "otp-email", email)
}

func (s *Service) rateKey(purpose, value string) string {
	return "auth:otp:limit:" + purpose + ":" + keyedDigest(s.secret, purpose, value)
}

func normalizeClientIP(value string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(value))
	if ip == nil {
		return "", ErrInvalidClientIP
	}
	return ip.String(), nil
}
