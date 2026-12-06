package postgres

import (
	"context"
	"errors"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/users"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type UserRepository struct {
	pool *pgxpool.Pool
}

func NewUserRepository(pool *pgxpool.Pool) *UserRepository {
	return &UserRepository{pool: pool}
}

func (r *UserRepository) FindOrCreateByEmail(ctx context.Context, email string) (users.User, error) {
	user, err := r.findByEmail(ctx, email)
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return users.User{}, errors.New("find user")
	}

	user, err = r.create(ctx, email)
	if err == nil {
		return user, nil
	}

	var postgresError *pgconn.PgError
	if !errors.As(err, &postgresError) || postgresError.Code != "23505" {
		return users.User{}, errors.New("create user")
	}

	user, err = r.findByEmail(ctx, email)
	if err != nil {
		return users.User{}, errors.New("find user after concurrent registration")
	}
	return user, nil
}

func (r *UserRepository) findByEmail(ctx context.Context, email string) (users.User, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id::text, email, created_at, disabled_at
		FROM users
		WHERE email = $1
	`, email)
	return scanUser(row)
}

func (r *UserRepository) create(ctx context.Context, email string) (users.User, error) {
	row := r.pool.QueryRow(ctx, `
		INSERT INTO users (id, email)
		VALUES (gen_random_uuid(), $1)
		RETURNING id::text, email, created_at, disabled_at
	`, email)
	return scanUser(row)
}

func scanUser(row pgx.Row) (users.User, error) {
	var user users.User
	var disabledAt pgtype.Timestamptz
	if err := row.Scan(&user.ID, &user.Email, &user.CreatedAt, &disabledAt); err != nil {
		return users.User{}, err
	}
	if disabledAt.Valid {
		user.DisabledAt = &disabledAt.Time
	}
	return user, nil
}
