package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/config"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/postgres"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
	redisstore "github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/redis"
)

type redisReader interface {
	Get(context.Context, string) (string, error)
}

func main() {
	if err := run(); err != nil {
		log.Printf("worker stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	settings, err := config.Load()
	if err != nil {
		return err
	}

	redisClient, err := redisstore.New(settings.RedisURL)
	if err != nil {
		return err
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Printf("close Redis connection")
		}
	}()

	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 5*time.Second)
	err = redisClient.Ping(startupCtx)
	cancelStartup()
	if err != nil {
		return err
	}

	databasePool, err := postgres.NewPool(context.Background(), settings.DatabaseURL)
	if err != nil {
		return err
	}
	defer databasePool.Close()
	startupCtx, cancelStartup = context.WithTimeout(context.Background(), 5*time.Second)
	err = databasePool.Ping(startupCtx)
	cancelStartup()
	if err != nil {
		return fmt.Errorf("PostgreSQL startup ping failed: %w", err)
	}

	publisher, err := rabbitmq.NewPublisher(settings.RabbitMQURL)
	if err != nil {
		return err
	}
	defer func() {
		if err := publisher.Close(); err != nil {
			log.Printf("close worker RabbitMQ publisher")
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("worker consuming RabbitMQ queue %q", rabbitmq.QueueName)
	return runWorkerLoops(ctx, func(ctx context.Context) error {
		return rabbitmq.Consume(ctx, settings.RabbitMQURL, func(ctx context.Context, body []byte) error {
			return processEvent(ctx, body, settings.RedisCheckKey, redisClient)
		})
	}, func(ctx context.Context) error {
		return runOutboxPublisher(ctx, postgres.NewOutboxRepository(databasePool), publisher, outboxSettings{
			pollInterval:   settings.OutboxPollInterval,
			batchSize:      settings.OutboxBatchSize,
			leaseDuration:  settings.OutboxLeaseDuration,
			retryBaseDelay: settings.OutboxRetryBaseDelay,
			retryMaxDelay:  settings.OutboxRetryMaxDelay,
		})
	})
}

func runWorkerLoops(ctx context.Context, loops ...func(context.Context) error) error {
	workerContext, cancel := context.WithCancel(ctx)
	defer cancel()
	errorsChannel := make(chan error, len(loops))
	var wait sync.WaitGroup
	for _, loop := range loops {
		wait.Add(1)
		go func(run func(context.Context) error) {
			defer wait.Done()
			errorsChannel <- run(workerContext)
		}(loop)
	}

	select {
	case <-ctx.Done():
		cancel()
		wait.Wait()
		return nil
	case err := <-errorsChannel:
		cancel()
		wait.Wait()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		return errors.New("worker loop stopped unexpectedly")
	}
}

func processEvent(ctx context.Context, body []byte, redisKey string, store redisReader) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var event rabbitmq.Event
	if err := decoder.Decode(&event); err != nil {
		return rabbitmq.ErrInvalidEvent
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return rabbitmq.ErrInvalidEvent
	}
	if strings.TrimSpace(event.ID) == "" || len(event.ID) > 100 ||
		strings.TrimSpace(event.Message) == "" || len(event.Message) > 1000 {
		return rabbitmq.ErrInvalidEvent
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	value, err := store.Get(ctx, redisKey)
	if errors.Is(err, redisstore.ErrKeyNotFound) {
		log.Printf("received event id=%q message=%q redis_key=%q redis_result=<missing>", event.ID, event.Message, redisKey)
		return nil
	}
	if err != nil {
		return err
	}

	log.Printf("received event id=%q message=%q redis_key=%q redis_result=%q", event.ID, event.Message, redisKey, value)
	return nil
}
