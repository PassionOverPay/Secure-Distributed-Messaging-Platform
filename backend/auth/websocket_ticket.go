package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const webSocketTicketValidity = 30 * time.Second

var ErrInvalidWebSocketTicket = errors.New("invalid or expired WebSocket ticket")

type webSocketTicketIdentity struct {
	UserID    string `json:"user_id"`
	DeviceID  string `json:"device_id"`
	SessionID string `json:"session_id"`
}

func (s *Service) IssueWebSocketTicket(ctx context.Context, principal Principal) (string, time.Time, error) {
	if s.sessions == nil || principal.UserID == "" || principal.DeviceID == "" || principal.SessionID == "" {
		return "", time.Time{}, ErrUnavailable
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, ErrUnavailable
	}
	ticket := base64.RawURLEncoding.EncodeToString(raw)
	record, err := json.Marshal(webSocketTicketIdentity{
		UserID:    principal.UserID,
		DeviceID:  principal.DeviceID,
		SessionID: principal.SessionID,
	})
	if err != nil {
		return "", time.Time{}, ErrUnavailable
	}
	if err := s.store.SetWithTTL(ctx, webSocketTicketKey(ticket), string(record), webSocketTicketValidity); err != nil {
		return "", time.Time{}, ErrUnavailable
	}
	return ticket, time.Now().UTC().Add(webSocketTicketValidity), nil
}

func (s *Service) ConsumeWebSocketTicket(ctx context.Context, ticket string) (Principal, error) {
	if s.sessions == nil {
		return Principal{}, ErrUnavailable
	}
	raw, err := decodeOpaqueToken(ticket)
	if err != nil || len(raw) != 32 || base64.RawURLEncoding.EncodeToString(raw) != ticket {
		return Principal{}, ErrInvalidWebSocketTicket
	}
	record, found, err := s.store.TakeValue(ctx, webSocketTicketKey(ticket))
	if err != nil {
		return Principal{}, ErrUnavailable
	}
	if !found {
		return Principal{}, ErrInvalidWebSocketTicket
	}

	var identity webSocketTicketIdentity
	decoder := json.NewDecoder(bytes.NewBufferString(record))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&identity); err != nil ||
		identity.UserID == "" || identity.DeviceID == "" || identity.SessionID == "" {
		return Principal{}, ErrInvalidWebSocketTicket
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Principal{}, ErrInvalidWebSocketTicket
	}
	principal := Principal{
		UserID:    identity.UserID,
		DeviceID:  identity.DeviceID,
		SessionID: identity.SessionID,
	}
	active, err := s.sessions.IsSessionActive(ctx, principal, time.Now().UTC())
	if err != nil {
		return Principal{}, ErrUnavailable
	}
	if !active {
		return Principal{}, ErrInvalidWebSocketTicket
	}
	return principal, nil
}

func webSocketTicketKey(ticket string) string {
	hash := sha256.Sum256([]byte(ticket))
	return "auth:ws-ticket:" + hex.EncodeToString(hash[:])
}
