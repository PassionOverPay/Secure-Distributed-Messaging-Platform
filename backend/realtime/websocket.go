package realtime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
	"github.com/gorilla/websocket"
)

type TicketConsumer interface {
	ConsumeWebSocketTicket(context.Context, string) (auth.Principal, error)
}

type WebSocketHandler struct {
	tickets        TicketConsumer
	manager        *Manager
	allowedOrigins map[string]struct{}
	upgrader       websocket.Upgrader
}

func NewWebSocketHandler(tickets TicketConsumer, manager *Manager, allowedOrigins []string) (*WebSocketHandler, error) {
	if tickets == nil || manager == nil || len(allowedOrigins) == 0 {
		return nil, errors.New("WebSocket tickets, manager, and allowed origins are required")
	}
	origins := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		if !isExplicitOrigin(origin) {
			return nil, errors.New("WebSocket origins must be explicit HTTP or HTTPS origins")
		}
		origins[origin] = struct{}{}
	}
	handler := &WebSocketHandler{
		tickets:        tickets,
		manager:        manager,
		allowedOrigins: origins,
	}
	handler.upgrader = websocket.Upgrader{
		CheckOrigin: handler.originAllowed,
	}
	return handler, nil
}

func (h *WebSocketHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "WebSocket upgrade required", http.StatusBadRequest)
		return
	}
	if !h.originAllowed(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	tickets := r.URL.Query()["ticket"]
	if len(tickets) != 1 || tickets[0] == "" ||
		r.URL.Query().Has("access_token") || r.URL.Query().Has("refresh_token") {
		http.Error(w, "valid WebSocket ticket required", http.StatusUnauthorized)
		return
	}
	principal, err := h.tickets.ConsumeWebSocketTicket(r.Context(), tickets[0])
	if err != nil {
		if errors.Is(err, auth.ErrUnavailable) {
			http.Error(w, "authentication temporarily unavailable", http.StatusServiceUnavailable)
		} else {
			http.Error(w, "authentication required", http.StatusUnauthorized)
		}
		return
	}
	socket, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn, err := h.manager.add(principal, socket)
	if err != nil {
		code := websocket.ClosePolicyViolation
		if errors.Is(err, ErrManagerClosed) {
			code = websocket.CloseGoingAway
		}
		_ = socket.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(code, "connection unavailable"),
			time.Now().Add(h.manager.config.WriteWait),
		)
		_ = socket.Close()
		return
	}
	select {
	case <-conn.done:
	case <-r.Context().Done():
		h.manager.remove(conn, websocket.CloseNormalClosure, "request cancelled")
	}
}

func (h *WebSocketHandler) originAllowed(r *http.Request) bool {
	values := r.Header.Values("Origin")
	if len(values) != 1 || !isExplicitOrigin(values[0]) {
		return false
	}
	_, allowed := h.allowedOrigins[values[0]]
	return allowed
}

func isExplicitOrigin(origin string) bool {
	if origin == "" || strings.Contains(origin, "*") {
		return false
	}
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") &&
		parsed.Host != "" && parsed.User == nil && parsed.Path == "" &&
		parsed.RawQuery == "" && parsed.Fragment == "" &&
		origin == parsed.Scheme+"://"+parsed.Host
}
