package postgres

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/devices"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type DeviceRepository struct {
	pool *pgxpool.Pool
}

func NewDeviceRepository(pool *pgxpool.Pool) *DeviceRepository {
	return &DeviceRepository{pool: pool}
}

func (r *DeviceRepository) Register(
	ctx context.Context,
	userID string,
	registration devices.Registration,
) (devices.Device, error) {
	registration, err := devices.NormalizeRegistration(registration)
	if err != nil {
		return devices.Device{}, devices.ErrInvalidRegistration
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return devices.Device{}, errors.New("register device")
	}
	defer func() {
		rollbackContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackContext)
	}()

	var lockedUserID string
	err = tx.QueryRow(ctx, `
		SELECT id::text
		FROM users
		WHERE id = $1 AND disabled_at IS NULL
		FOR UPDATE
	`, userID).Scan(&lockedUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return devices.Device{}, devices.ErrUserUnavailable
	}
	if err != nil {
		return devices.Device{}, errors.New("register device")
	}

	existing, err := scanDevice(tx.QueryRow(ctx, `
		SELECT id::text, user_id::text, device_name, identity_key_public,
		       encryption_key_public, registration_id
		FROM devices
		WHERE user_id = $1 AND registration_id = $2 AND revoked_at IS NULL
		FOR UPDATE
	`, lockedUserID, registration.RegistrationID))
	if err == nil {
		if existing.Name != registration.Name ||
			!bytes.Equal(existing.IdentityKeyPublic, registration.IdentityKeyPublic) {
			return devices.Device{}, devices.ErrRegistrationConflict
		}
		if len(existing.EncryptionKeyPublic) == 0 {
			if _, err := tx.Exec(ctx, `
				UPDATE devices
				SET encryption_key_public = $2
				WHERE id = $1 AND encryption_key_public IS NULL
			`, existing.ID, registration.EncryptionKeyPublic); err != nil {
				return devices.Device{}, errors.New("register device")
			}
			existing.EncryptionKeyPublic = append([]byte(nil), registration.EncryptionKeyPublic...)
		} else if !bytes.Equal(existing.EncryptionKeyPublic, registration.EncryptionKeyPublic) {
			return devices.Device{}, devices.ErrRegistrationConflict
		}
		if err := tx.Commit(ctx); err != nil {
			return devices.Device{}, errors.New("register device")
		}
		return existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return devices.Device{}, errors.New("register device")
	}

	device, err := scanDevice(tx.QueryRow(ctx, `
		INSERT INTO devices (
			id, user_id, device_name, identity_key_public, encryption_key_public, registration_id
		)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5)
		RETURNING id::text, user_id::text, device_name, identity_key_public,
		          encryption_key_public, registration_id
	`, lockedUserID, registration.Name, registration.IdentityKeyPublic,
		registration.EncryptionKeyPublic, registration.RegistrationID))
	if err != nil {
		return devices.Device{}, errors.New("register device")
	}
	if err := tx.Commit(ctx); err != nil {
		return devices.Device{}, errors.New("register device")
	}
	return device, nil
}

func scanDevice(row pgx.Row) (devices.Device, error) {
	var device devices.Device
	if err := row.Scan(
		&device.ID,
		&device.UserID,
		&device.Name,
		&device.IdentityKeyPublic,
		&device.EncryptionKeyPublic,
		&device.RegistrationID,
	); err != nil {
		return devices.Device{}, err
	}
	return device, nil
}
