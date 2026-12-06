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

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/config"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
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

	publisher, err := rabbitmq.NewPublisher(settings.RabbitMQURL)
	if err != nil {
		return err
	}
	defer func() {
		if err := publisher.Close(); err != nil {
			log.Printf("close API RabbitMQ publisher")
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/health/live", liveHandler)
	mux.HandleFunc("/health/ready", readyHandler(publisher))
	mux.HandleFunc("/dev/events", devEventsHandler(publisher))

	address := net.JoinHostPort("127.0.0.1", settings.APIPort)
	server := &http.Server{
		Addr:              address,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		err := server.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
			return
		}
		serverErrors <- nil
	}()
	log.Printf("API listening on %s", address)

	shutdownContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case err := <-serverErrors:
		return err
	case <-shutdownContext.Done():
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			return fmt.Errorf("shut down API: %w", err)
		}
		return nil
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

func readyHandler(publisher interface{ Ready() bool }) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		if !publisher.Ready() {
			http.Error(w, "message broker unavailable", http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte("ready\n")); err != nil {
			log.Printf("write readiness response: %v", err)
		}
	}
}
