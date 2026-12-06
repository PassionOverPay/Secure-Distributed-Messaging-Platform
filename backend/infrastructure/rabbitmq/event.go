package rabbitmq

import "errors"

var ErrInvalidEvent = errors.New("invalid event")

type Event struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}
