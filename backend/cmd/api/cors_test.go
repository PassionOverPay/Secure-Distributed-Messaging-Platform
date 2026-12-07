package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCORSMiddlewareAllowsConfiguredOriginWithoutCredentials(t *testing.T) {
	handler := corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}), []string{"http://127.0.0.1:5173"})
	request := httptest.NewRequest(http.MethodOptions, "/auth/otp/request", nil)
	request.Header.Set("Origin", "http://127.0.0.1:5173")
	request.Header.Set("Access-Control-Request-Method", http.MethodPost)
	request.Header.Set("Access-Control-Request-Headers", "content-type")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent ||
		response.Header().Get("Access-Control-Allow-Origin") != "http://127.0.0.1:5173" ||
		response.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("unexpected preflight response: status=%d headers=%v", response.Code, response.Header())
	}
}

func TestCORSMiddlewareRejectsUnconfiguredOrigin(t *testing.T) {
	handler := corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("disallowed origin reached the API handler")
	}), []string{"http://127.0.0.1:5173"})
	request := httptest.NewRequest(http.MethodPost, "/auth/otp/request", nil)
	request.Header.Set("Origin", "https://untrusted.example")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusForbidden || response.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected disallowed-origin response: status=%d headers=%v", response.Code, response.Header())
	}
}
