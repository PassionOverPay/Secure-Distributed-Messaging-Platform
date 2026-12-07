package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/conversations"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/config"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/postgres"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
	redisstore "github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/redis"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/messaging"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/realtime"
)

func main() {
	if err := run(); err != nil {
		log.Printf("API stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	settings, err := config.Load()
	if err != nil {
		return err
	}

	portNumber, err := strconv.Atoi(settings.APIPort)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return fmt.Errorf("API_PORT must be a valid TCP port, got %q", settings.APIPort)
	}
	if len(settings.OTPHMACSecret) < 32 {
		return errors.New("OTP_HMAC_SECRET must contain at least 32 bytes")
	}

	emailSender, err := auth.NewSMTPEmailSenderFromEnv()
	if err != nil {
		return err
	}

	databasePool, err := postgres.NewPool(context.Background(), settings.DatabaseURL)
	if err != nil {
		return err
	}
	defer databasePool.Close()

	startupContext, cancelStartup := context.WithTimeout(context.Background(), 5*time.Second)
	err = databasePool.Ping(startupContext)
	cancelStartup()
	if err != nil {
		return fmt.Errorf("PostgreSQL startup ping failed: %w", err)
	}

	redisClient, err := redisstore.New(settings.RedisURL)
	if err != nil {
		return err
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Printf("close API Redis client")
		}
	}()

	startupContext, cancelStartup = context.WithTimeout(context.Background(), 5*time.Second)
	err = redisClient.Ping(startupContext)
	cancelStartup()
	if err != nil {
		return errors.New("Redis startup ping failed")
	}

	authService, err := auth.NewServiceWithRepositories(
		settings.OTPHMACSecret,
		redisClient,
		postgres.NewUserRepository(databasePool),
		emailSender,
		postgres.NewDeviceRepository(databasePool),
		postgres.NewSessionRepository(databasePool),
	)
	if err != nil {
		return err
	}

	connectionManager, err := realtime.NewManager(realtime.DefaultManagerConfig())
	if err != nil {
		return err
	}
	defer func() {
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := connectionManager.Shutdown(shutdownContext); err != nil {
			log.Printf("shut down WebSocket connections: %v", err)
		}
	}()
	webSocketHandler, err := realtime.NewWebSocketHandler(
		authService,
		connectionManager,
		settings.WebSocketAllowedOrigins,
	)
	if err != nil {
		return err
	}

	publisher, err := rabbitmq.NewPublisher(settings.RabbitMQURL)
	if err != nil {
		return err
	}
	defer func() {
		if err := publisher.Close(); err != nil {
			log.Printf("close API RabbitMQ publisher")
		}
	}()

	messageDeliveryRepository := postgres.NewMessageDeliveryRepository(databasePool)
	dispatcher, err := newMessageDeliveryDispatcher(messageDeliveryRepository, connectionManager)
	if err != nil {
		return err
	}
	shutdownContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	consumerErrors := make(chan error, 1)
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		consumerErrors <- rabbitmq.ConsumeOutboxEvents(
			shutdownContext,
			settings.RabbitMQURL,
			dispatcher.Handle,
		)
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/health/live", liveHandler)
	mux.HandleFunc("/health/ready", readyHandler(publisher, databasePool, redisClient))
	mux.HandleFunc("/dev/events", devEventsHandler(publisher))
	authHandler := auth.NewHTTPHandler(authService)
	authHandler.SetSessionConnectionManager(connectionManager)
	authHandler.RegisterRoutes(mux)
	conversationService := conversations.NewService(postgres.NewConversationRepository(databasePool))
	conversations.NewHTTPHandler(conversationService).RegisterRoutes(mux, authService.AuthenticationMiddleware)
	messageService := messaging.NewSubmissionService(postgres.NewMessageRepository(databasePool))
	mux.Handle(
		"/conversations/{conversation_id}/messages",
		authService.AuthenticationMiddleware(messaging.NewHTTPHandler(messageService)),
	)
	syncService := messaging.NewSyncService(messageDeliveryRepository)
	messaging.NewSyncHTTPHandler(syncService).RegisterRoutes(mux, authService.AuthenticationMiddleware)
	mux.Handle("/ws", webSocketHandler)

	address := net.JoinHostPort("127.0.0.1", settings.APIPort)
	server := &http.Server{
		Addr:              address,
		Handler:           corsMiddleware(mux, settings.APIAllowedOrigins),
		ReadHeaderTimeout: 5 * time.Second,
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", address, err)
	}

	serverErrors := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
			return
		}
		serverErrors <- nil
	}()
	log.Printf("API listening on %s", address)

	shutdown := func() error {
		stop()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var shutdownErrors []error
		if err := connectionManager.Shutdown(ctx); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("shut down WebSocket connections: %w", err))
		}
		if err := server.Shutdown(ctx); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("shut down API: %w", err))
		}
		select {
		case <-consumerDone:
		case <-ctx.Done():
			shutdownErrors = append(shutdownErrors, fmt.Errorf("shut down RabbitMQ outbox consumer: %w", ctx.Err()))
		}
		return errors.Join(shutdownErrors...)
	}

	select {
	case err := <-serverErrors:
		return errors.Join(err, shutdown())
	case err := <-consumerErrors:
		if shutdownContext.Err() != nil {
			return shutdown()
		}
		if err != nil {
			return errors.Join(fmt.Errorf("RabbitMQ outbox consumer stopped: %w", err), shutdown())
		}
		return errors.Join(errors.New("RabbitMQ outbox consumer stopped unexpectedly"), shutdown())
	case <-shutdownContext.Done():
		return shutdown()
	}
}

func liveHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte("ok\n")); err != nil {
		log.Printf("write liveness response: %v", err)
	}
}

func readyHandler(
	publisher interface{ Ready() bool },
	database interface{ Ping(context.Context) error },
	redis interface{ Ping(context.Context) error },
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		pingContext, cancelPing := context.WithTimeout(r.Context(), 2*time.Second)
		databaseErr := database.Ping(pingContext)
		redisErr := redis.Ping(pingContext)
		cancelPing()

		if !publisher.Ready() {
			http.Error(w, "message broker unavailable", http.StatusServiceUnavailable)
			return
		}
		if databaseErr != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		if redisErr != nil {
			http.Error(w, "Redis unavailable", http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte("ready\n")); err != nil {
			log.Printf("write readiness response: %v", err)
		}
	}
}
