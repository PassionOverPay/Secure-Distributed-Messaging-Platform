package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/devices"
)

const (
	accessTokenValidity  = 15 * time.Minute
	refreshTokenValidity = 30 * 24 * time.Hour
	sessionMaxValidity   = 30 * 24 * time.Hour
)

var (
	ErrInvalidAccessToken  = errors.New("invalid or expired access token")
	ErrInvalidRefreshToken = errors.New("invalid or expired refresh token")
	ErrRefreshTokenReuse   = errors.New("refresh token reuse detected")
)

type Principal struct {
	UserID    string
	DeviceID  string
	SessionID string
}

type Session struct {
	ID               string
	UserID           string
	DeviceID         string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
	ExpiresAt        time.Time
}

type TokenPair struct {
	SessionID        string
	AccessToken      string
	RefreshToken     string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
	ExpiresAt        time.Time
}

type CreateSessionParams struct {
	UserID           string
	DeviceID         string
	AccessTokenHash  []byte
	RefreshTokenHash []byte
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
	ExpiresAt        time.Time
}

type RotateRefreshTokenParams struct {
	RefreshTokenHash []byte
	AccessTokenHash  []byte
	NewRefreshHash   []byte
	Now              time.Time
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
}

type SessionRepository interface {
	CreateSession(context.Context, CreateSessionParams) (Session, error)
	AuthenticateAccessToken(context.Context, []byte, time.Time) (Principal, bool, error)
	IsSessionActive(context.Context, Principal, time.Time) (bool, error)
	RotateRefreshToken(context.Context, RotateRefreshTokenParams) (Session, error)
	RevokeSession(context.Context, string, string, time.Time) error
	RevokeAllSessions(context.Context, string, time.Time) error
}

func (s *Service) CreateSession(ctx context.Context, userID, deviceID string) (TokenPair, error) {
	if s.sessions == nil {
		return TokenPair{}, ErrUnavailable
	}
	accessToken, err := generateOpaqueToken()
	if err != nil {
		return TokenPair{}, ErrUnavailable
	}
	refreshToken, err := generateOpaqueToken()
	if err != nil {
		return TokenPair{}, ErrUnavailable
	}

	now := time.Now().UTC()
	session, err := s.sessions.CreateSession(ctx, CreateSessionParams{
		UserID:           userID,
		DeviceID:         deviceID,
		AccessTokenHash:  hashOpaqueToken(accessToken),
		RefreshTokenHash: hashOpaqueToken(refreshToken),
		AccessExpiresAt:  now.Add(accessTokenValidity),
		RefreshExpiresAt: now.Add(refreshTokenValidity),
		ExpiresAt:        now.Add(sessionMaxValidity),
	})
	if err != nil {
		log.Printf("authentication session persistence failed: %v", err)
		return TokenPair{}, ErrUnavailable
	}
	return TokenPair{
		SessionID:        session.ID,
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		AccessExpiresAt:  session.AccessExpiresAt,
		RefreshExpiresAt: session.RefreshExpiresAt,
		ExpiresAt:        session.ExpiresAt,
	}, nil
}

func (s *Service) EnrollDeviceAndCreateSession(
	ctx context.Context,
	enrollmentToken string,
	registration devices.Registration,
) (devices.Device, TokenPair, error) {
	if s.sessions == nil {
		return devices.Device{}, TokenPair{}, ErrUnavailable
	}
	device, err := s.EnrollDevice(ctx, enrollmentToken, registration)
	if err != nil {
		return devices.Device{}, TokenPair{}, err
	}
	tokens, err := s.CreateSession(ctx, device.UserID, device.ID)
	if err != nil {
		return devices.Device{}, TokenPair{}, err
	}
	return device, tokens, nil
}

func (s *Service) AuthenticateAccessToken(ctx context.Context, token string) (Principal, error) {
	if s.sessions == nil {
		return Principal{}, ErrUnavailable
	}
	hash, valid := parseOpaqueTokenHash(token)
	if !valid {
		return Principal{}, ErrInvalidAccessToken
	}
	principal, found, err := s.sessions.AuthenticateAccessToken(ctx, hash, time.Now().UTC())
	if err != nil {
		return Principal{}, ErrUnavailable
	}
	if !found {
		return Principal{}, ErrInvalidAccessToken
	}
	return principal, nil
}

func (s *Service) RefreshSession(ctx context.Context, refreshToken string) (TokenPair, error) {
	if s.sessions == nil {
		return TokenPair{}, ErrUnavailable
	}
	refreshHash, valid := parseOpaqueTokenHash(refreshToken)
	if !valid {
		return TokenPair{}, ErrInvalidRefreshToken
	}
	accessToken, err := generateOpaqueToken()
	if err != nil {
		return TokenPair{}, ErrUnavailable
	}
	newRefreshToken, err := generateOpaqueToken()
	if err != nil {
		return TokenPair{}, ErrUnavailable
	}

	now := time.Now().UTC()
	session, err := s.sessions.RotateRefreshToken(ctx, RotateRefreshTokenParams{
		RefreshTokenHash: refreshHash,
		AccessTokenHash:  hashOpaqueToken(accessToken),
		NewRefreshHash:   hashOpaqueToken(newRefreshToken),
		Now:              now,
		AccessExpiresAt:  now.Add(accessTokenValidity),
		RefreshExpiresAt: now.Add(refreshTokenValidity),
	})
	if errors.Is(err, ErrRefreshTokenReuse) {
		return TokenPair{}, ErrRefreshTokenReuse
	}
	if errors.Is(err, ErrInvalidRefreshToken) {
		return TokenPair{}, ErrInvalidRefreshToken
	}
	if err != nil {
		return TokenPair{}, ErrUnavailable
	}
	return TokenPair{
		SessionID:        session.ID,
		AccessToken:      accessToken,
		RefreshToken:     newRefreshToken,
		AccessExpiresAt:  session.AccessExpiresAt,
		RefreshExpiresAt: session.RefreshExpiresAt,
		ExpiresAt:        session.ExpiresAt,
	}, nil
}

func (s *Service) Logout(ctx context.Context, principal Principal) error {
	if s.sessions == nil {
		return ErrUnavailable
	}
	if err := s.sessions.RevokeSession(ctx, principal.UserID, principal.SessionID, time.Now().UTC()); err != nil {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) LogoutAll(ctx context.Context, userID string) error {
	if s.sessions == nil {
		return ErrUnavailable
	}
	if err := s.sessions.RevokeAllSessions(ctx, userID, time.Now().UTC()); err != nil {
		return ErrUnavailable
	}
	return nil
}

func hashOpaqueToken(token string) []byte {
	hash := sha256.Sum256([]byte(token))
	return hash[:]
}

func parseOpaqueTokenHash(token string) ([]byte, bool) {
	raw, err := decodeOpaqueToken(token)
	if err != nil {
		return nil, false
	}
	hash := sha256.Sum256([]byte(token))
	return hash[:], len(raw) == 32
}
