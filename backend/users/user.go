package users

import (
	"context"
	"time"
)

type User struct {
	ID         string
	Email      string
	CreatedAt  time.Time
	DisabledAt *time.Time
}

type Repository interface {
	FindOrCreateByEmail(context.Context, string) (User, error)
}
