package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type SessionRepository struct {
	pool *pgxpool.Pool
}

func NewSessionRepository(pool *pgxpool.Pool) *SessionRepository {
	return &SessionRepository{pool: pool}
}

func (r *SessionRepository) CreateSession(
	ctx context.Context,
	params auth.CreateSessionParams,
) (auth.Session, error) {
	if len(params.AccessTokenHash) != 32 || len(params.RefreshTokenHash) != 32 {
		return auth.Session{}, errors.New("create session")
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return auth.Session{}, sessionPersistenceError("begin transaction", err)
	}
	defer rollbackTransaction(ctx, tx)

	var activeUserID, activeDeviceID string
	err = tx.QueryRow(ctx, `
		SELECT id::text
		FROM users
		WHERE id = $1 AND disabled_at IS NULL
		FOR UPDATE
	`, params.UserID).Scan(&activeUserID)
	if err != nil {
		return auth.Session{}, sessionPersistenceError("lock active user", err)
	}
	err = tx.QueryRow(ctx, `
		SELECT id::text
		FROM devices
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL
		FOR UPDATE
	`, params.DeviceID, activeUserID).Scan(&activeDeviceID)
	if err != nil {
		return auth.Session{}, sessionPersistenceError("lock active device", err)
	}

	var session auth.Session
	err = tx.QueryRow(ctx, `
		INSERT INTO sessions (
			id, user_id, device_id, access_token_hash, access_expires_at, expires_at
		)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5)
		RETURNING id::text, user_id::text, device_id::text, access_expires_at, expires_at
	`, params.UserID, params.DeviceID, params.AccessTokenHash, params.AccessExpiresAt, params.ExpiresAt).Scan(
		&session.ID,
		&session.UserID,
		&session.DeviceID,
		&session.AccessExpiresAt,
		&session.ExpiresAt,
	)
	if err != nil {
		return auth.Session{}, sessionPersistenceError("insert session", err)
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO session_refresh_tokens (id, session_id, family_id, token_hash, expires_at)
		VALUES (
			gen_random_uuid(), $1, gen_random_uuid(), $2,
			LEAST($3::timestamptz, $4::timestamptz)
		)
		RETURNING expires_at
	`, session.ID, params.RefreshTokenHash, params.RefreshExpiresAt, session.ExpiresAt).Scan(&session.RefreshExpiresAt)
	if err != nil {
		return auth.Session{}, sessionPersistenceError("insert refresh token", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return auth.Session{}, sessionPersistenceError("commit transaction", err)
	}
	return session, nil
}

func sessionPersistenceError(operation string, err error) error {
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		return fmt.Errorf("create session: %s failed (SQLSTATE %s)", operation, postgresError.Code)
	}
	return fmt.Errorf("create session: %s failed", operation)
}

func (r *SessionRepository) AuthenticateAccessToken(
	ctx context.Context,
	tokenHash []byte,
	now time.Time,
) (auth.Principal, bool, error) {
	if len(tokenHash) != 32 {
		return auth.Principal{}, false, nil
	}
	var principal auth.Principal
	err := r.pool.QueryRow(ctx, `
		SELECT s.id::text, s.user_id::text, s.device_id::text
		FROM sessions s
		JOIN devices d ON d.id = s.device_id AND d.user_id = s.user_id
		JOIN users u ON u.id = s.user_id
		WHERE s.access_token_hash = $1
		  AND s.revoked_at IS NULL
		  AND s.access_expires_at > $2
		  AND s.expires_at > $2
		  AND d.revoked_at IS NULL
		  AND u.disabled_at IS NULL
	`, tokenHash, now).Scan(&principal.SessionID, &principal.UserID, &principal.DeviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Principal{}, false, nil
	}
	if err != nil {
		return auth.Principal{}, false, errors.New("authenticate access token")
	}
	return principal, true, nil
}

func (r *SessionRepository) IsSessionActive(
	ctx context.Context,
	principal auth.Principal,
	now time.Time,
) (bool, error) {
	var active bool
	err := r.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM sessions s
			JOIN devices d ON d.id = s.device_id AND d.user_id = s.user_id
			JOIN users u ON u.id = s.user_id
			WHERE s.id = $1 AND s.user_id = $2 AND s.device_id = $3
			  AND s.revoked_at IS NULL AND s.expires_at > $4
			  AND d.revoked_at IS NULL AND u.disabled_at IS NULL
		)
	`, principal.SessionID, principal.UserID, principal.DeviceID, now).Scan(&active)
	if err != nil {
		return false, errors.New("check active session")
	}
	return active, nil
}

func (r *SessionRepository) RotateRefreshToken(
	ctx context.Context,
	params auth.RotateRefreshTokenParams,
) (auth.Session, error) {
	if len(params.RefreshTokenHash) != 32 ||
		len(params.AccessTokenHash) != 32 ||
		len(params.NewRefreshHash) != 32 {
		return auth.Session{}, auth.ErrInvalidRefreshToken
	}

	var sessionID string
	err := r.pool.QueryRow(ctx, `
		SELECT session_id::text
		FROM session_refresh_tokens
		WHERE token_hash = $1
	`, params.RefreshTokenHash).Scan(&sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Session{}, auth.ErrInvalidRefreshToken
	}
	if err != nil {
		return auth.Session{}, errors.New("rotate refresh token")
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return auth.Session{}, errors.New("rotate refresh token")
	}
	defer rollbackTransaction(ctx, tx)

	var session auth.Session
	var sessionRevokedAt pgtype.Timestamptz
	var deviceActive bool
	err = tx.QueryRow(ctx, `
		SELECT s.id::text, s.user_id::text, s.device_id::text,
		       s.access_expires_at, s.expires_at, s.revoked_at,
		       EXISTS (
		           SELECT 1
		           FROM devices d
		           JOIN users u ON u.id = d.user_id
		           WHERE d.id = s.device_id AND d.user_id = s.user_id
		             AND d.revoked_at IS NULL AND u.disabled_at IS NULL
		       )
		FROM sessions s
		WHERE s.id = $1
		FOR UPDATE
	`, sessionID).Scan(
		&session.ID,
		&session.UserID,
		&session.DeviceID,
		&session.AccessExpiresAt,
		&session.ExpiresAt,
		&sessionRevokedAt,
		&deviceActive,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Session{}, auth.ErrInvalidRefreshToken
	}
	if err != nil {
		return auth.Session{}, errors.New("rotate refresh token")
	}

	var refreshID, familyID string
	var refreshExpiresAt time.Time
	var consumedAt, refreshRevokedAt pgtype.Timestamptz
	err = tx.QueryRow(ctx, `
		SELECT id::text, family_id::text, expires_at, consumed_at, revoked_at
		FROM session_refresh_tokens
		WHERE token_hash = $1 AND session_id = $2
		FOR UPDATE
	`, params.RefreshTokenHash, session.ID).Scan(
		&refreshID,
		&familyID,
		&refreshExpiresAt,
		&consumedAt,
		&refreshRevokedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Session{}, auth.ErrInvalidRefreshToken
	}
	if err != nil {
		return auth.Session{}, errors.New("rotate refresh token")
	}

	if consumedAt.Valid {
		if err := revokeSessionAndRefreshTokens(ctx, tx, session.ID, params.Now); err != nil {
			return auth.Session{}, errors.New("revoke session after refresh token reuse")
		}
		if err := tx.Commit(ctx); err != nil {
			return auth.Session{}, errors.New("revoke session after refresh token reuse")
		}
		return auth.Session{}, auth.ErrRefreshTokenReuse
	}
	if refreshRevokedAt.Valid || !refreshExpiresAt.After(params.Now) ||
		sessionRevokedAt.Valid || !session.ExpiresAt.After(params.Now) || !deviceActive {
		return auth.Session{}, auth.ErrInvalidRefreshToken
	}

	command, err := tx.Exec(ctx, `
		UPDATE session_refresh_tokens
		SET consumed_at = $2
		WHERE id = $1 AND consumed_at IS NULL AND revoked_at IS NULL
	`, refreshID, params.Now)
	if err != nil || command.RowsAffected() != 1 {
		return auth.Session{}, errors.New("rotate refresh token")
	}

	var newRefreshID string
	err = tx.QueryRow(ctx, `
		INSERT INTO session_refresh_tokens (id, session_id, family_id, token_hash, expires_at)
		VALUES (
			gen_random_uuid(), $1, $2, $3,
			LEAST($4::timestamptz, $5::timestamptz)
		)
		RETURNING id::text, expires_at
	`, session.ID, familyID, params.NewRefreshHash, params.RefreshExpiresAt, session.ExpiresAt).Scan(
		&newRefreshID,
		&session.RefreshExpiresAt,
	)
	if err != nil {
		return auth.Session{}, errors.New("rotate refresh token")
	}

	command, err = tx.Exec(ctx, `
		UPDATE session_refresh_tokens
		SET replaced_by_token_id = $2
		WHERE id = $1
	`, refreshID, newRefreshID)
	if err != nil || command.RowsAffected() != 1 {
		return auth.Session{}, errors.New("rotate refresh token")
	}

	err = tx.QueryRow(ctx, `
		UPDATE sessions
		SET access_token_hash = $2,
		    access_expires_at = LEAST($3, expires_at),
		    last_used_at = $4
		WHERE id = $1 AND revoked_at IS NULL
		RETURNING access_expires_at
	`, session.ID, params.AccessTokenHash, params.AccessExpiresAt, params.Now).Scan(&session.AccessExpiresAt)
	if err != nil {
		return auth.Session{}, errors.New("rotate refresh token")
	}
	if err := tx.Commit(ctx); err != nil {
		return auth.Session{}, errors.New("rotate refresh token")
	}
	return session, nil
}

func (r *SessionRepository) RevokeSession(
	ctx context.Context,
	userID, sessionID string,
	now time.Time,
) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return errors.New("revoke session")
	}
	defer rollbackTransaction(ctx, tx)

	var lockedSessionID string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM sessions
		WHERE id = $1 AND user_id = $2
		FOR UPDATE
	`, sessionID, userID).Scan(&lockedSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return errors.New("revoke session")
	}
	if _, err := tx.Exec(ctx, `
		UPDATE sessions SET revoked_at = COALESCE(revoked_at, $2)
		WHERE id = $1 AND user_id = $3
	`, sessionID, now, userID); err != nil {
		return errors.New("revoke session")
	}
	if _, err := tx.Exec(ctx, `
		UPDATE session_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2)
		WHERE session_id = $1
	`, sessionID, now); err != nil {
		return errors.New("revoke session")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New("revoke session")
	}
	return nil
}

func (r *SessionRepository) RevokeAllSessions(ctx context.Context, userID string, now time.Time) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return errors.New("revoke all sessions")
	}
	defer rollbackTransaction(ctx, tx)

	if _, err := tx.Exec(ctx, `
		UPDATE sessions SET revoked_at = COALESCE(revoked_at, $2)
		WHERE user_id = $1
	`, userID, now); err != nil {
		return errors.New("revoke all sessions")
	}
	if _, err := tx.Exec(ctx, `
		UPDATE session_refresh_tokens
		SET revoked_at = COALESCE(revoked_at, $2)
		WHERE session_id IN (SELECT id FROM sessions WHERE user_id = $1)
	`, userID, now); err != nil {
		return errors.New("revoke all sessions")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New("revoke all sessions")
	}
	return nil
}

func revokeSessionAndRefreshTokens(ctx context.Context, tx pgx.Tx, sessionID string, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		UPDATE sessions SET revoked_at = COALESCE(revoked_at, $2)
		WHERE id = $1
	`, sessionID, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE session_refresh_tokens
		SET revoked_at = COALESCE(revoked_at, $2)
		WHERE session_id = $1
	`, sessionID, now); err != nil {
		return err
	}
	return nil
}

func rollbackTransaction(ctx context.Context, tx pgx.Tx) {
	rollbackContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = tx.Rollback(rollbackContext)
}
