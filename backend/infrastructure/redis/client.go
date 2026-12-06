package redis

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrKeyNotFound = errors.New("Redis key not found")

var compareAndDeleteScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
    return redis.call("DEL", KEYS[1])
end
return 0
`)

var takeValueScript = redis.NewScript(`
local value = redis.call("GET", KEYS[1])
if value then
    redis.call("DEL", KEYS[1])
    return value
end
return nil
`)

var incrementWithTTLScript = redis.NewScript(`
local count = redis.call("INCR", KEYS[1])
if count == 1 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return count
`)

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
	value, found, err := c.GetValue(ctx, key)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrKeyNotFound
	}
	return value, nil
}

func (c *Client) SetWithTTL(ctx context.Context, key, value string, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("Redis TTL must be positive")
	}
	if err := c.client.Set(ctx, key, value, ttl).Err(); err != nil {
		return errors.New("write Redis key")
	}
	return nil
}

func (c *Client) GetValue(ctx context.Context, key string) (string, bool, error) {
	value, err := c.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errors.New("read Redis key")
	}
	return value, true, nil
}

func (c *Client) TakeValue(ctx context.Context, key string) (string, bool, error) {
	value, err := takeValueScript.Run(ctx, c.client, []string{key}).Text()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errors.New("consume Redis key")
	}
	return value, true, nil
}

func (c *Client) CompareAndDelete(ctx context.Context, key, expectedValue string) (bool, error) {
	deleted, err := compareAndDeleteScript.Run(ctx, c.client, []string{key}, expectedValue).Int64()
	if err != nil {
		return false, errors.New("compare and delete Redis key")
	}
	return deleted == 1, nil
}

func (c *Client) IncrementWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	milliseconds := ttl.Milliseconds()
	if milliseconds < 1 {
		return 0, errors.New("Redis TTL must be at least one millisecond")
	}
	count, err := incrementWithTTLScript.Run(ctx, c.client, []string{key}, milliseconds).Int64()
	if err != nil {
		return 0, errors.New("increment Redis counter")
	}
	return count, nil
}

func (c *Client) Close() error {
	if err := c.client.Close(); err != nil {
		return errors.New("close Redis connection")
	}
	return nil
}
