package redis

import (
	"context"
	"errors"

	"github.com/redis/go-redis/v9"
)

var ErrKeyNotFound = errors.New("Redis key not found")

type Client struct {
	client *redis.Client
}

func New(connectionURL string) (*Client, error) {
	options, err := redis.ParseURL(connectionURL)
	if err != nil {
		return nil, errors.New("parse REDIS_URL")
	}
	return &Client{client: redis.NewClient(options)}, nil
}

func (c *Client) Ping(ctx context.Context) error {
	if err := c.client.Ping(ctx).Err(); err != nil {
		return errors.New("connect to Redis")
	}
	return nil
}

func (c *Client) Get(ctx context.Context, key string) (string, error) {
	value, err := c.client.Get(ctx, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", ErrKeyNotFound
		}
		return "", errors.New("read Redis key")
	}
	return value, nil
}

func (c *Client) Close() error {
	if err := c.client.Close(); err != nil {
		return errors.New("close Redis connection")
	}
	return nil
}
