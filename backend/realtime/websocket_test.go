package realtime

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/devices"
	redisstore "github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/redis"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/users"
	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"
)

const testOrigin = "https://app.example.test"

type fakeTicketConsumer struct {
	mu         sync.Mutex
	principals map[string]auth.Principal
	err        error
	calls      int
}

func (c *fakeTicketConsumer) ConsumeWebSocketTicket(_ context.Context, ticket string) (auth.Principal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return auth.Principal{}, c.err
	}
	principal, ok := c.principals[ticket]
	if !ok {
		return auth.Principal{}, auth.ErrInvalidWebSocketTicket
	}
	return principal, nil
}

func newWebSocketFixture(
	t *testing.T,
	config ManagerConfig,
	tickets *fakeTicketConsumer,
) (*Manager, *httptest.Server) {
	t.Helper()
	manager, err := NewManager(config)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewWebSocketHandler(tickets, manager, []string{testOrigin})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Shutdown(ctx); err != nil {
			t.Errorf("manager shutdown: %v", err)
		}
		server.Close()
	})
	return manager, server
}

func dialWebSocket(server *httptest.Server, ticket, origin string) (*websocket.Conn, *http.Response, error) {
	target := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	if ticket != "" {
		target += "?ticket=" + url.QueryEscape(ticket)
	}
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	return (&websocket.Dialer{HandshakeTimeout: time.Second}).Dial(target, header)
}

func waitForCount(t *testing.T, manager *Manager, userID, deviceID string, count int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if manager.ConnectionCount(userID, deviceID) == count {
			return
		}
		time.Sleep(time.Millisecond * 5)
	}
	t.Fatalf("connection count = %d, want %d", manager.ConnectionCount(userID, deviceID), count)
}

func TestWebSocketRejectsMissingInvalidTicketsAndOrigins(t *testing.T) {
	consumer := &fakeTicketConsumer{
		principals: map[string]auth.Principal{
			"valid": {UserID: "user-1", DeviceID: "device-1", SessionID: "session-1"},
		},
	}
	_, server := newWebSocketFixture(t, ManagerConfig{}, consumer)

	tests := []struct {
		name       string
		ticket     string
		origin     string
		wantStatus int
	}{
		{name: "missing ticket", origin: testOrigin, wantStatus: http.StatusUnauthorized},
		{name: "invalid ticket", ticket: "wrong", origin: testOrigin, wantStatus: http.StatusUnauthorized},
		{name: "rejected origin", ticket: "valid", origin: "https://evil.example", wantStatus: http.StatusForbidden},
		{name: "missing origin", ticket: "valid", wantStatus: http.StatusForbidden},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conn, response, err := dialWebSocket(server, test.ticket, test.origin)
			if err == nil {
				_ = conn.Close()
				t.Fatal("websocket handshake succeeded unexpectedly")
			}
			if response == nil || response.StatusCode != test.wantStatus {
				t.Fatalf("response = %v, want status %d", response, test.wantStatus)
			}
			if conn != nil {
				_ = conn.Close()
			}
		})
	}
	consumer.mu.Lock()
	defer consumer.mu.Unlock()
	if consumer.calls != 1 {
		t.Fatalf("ticket consumer calls = %d, want only the invalid ticket attempt", consumer.calls)
	}
}

func TestWebSocketReportsAuthenticationInfrastructureFailure(t *testing.T) {
	consumer := &fakeTicketConsumer{err: auth.ErrUnavailable}
	_, server := newWebSocketFixture(t, ManagerConfig{}, consumer)
	conn, response, err := dialWebSocket(server, "ticket", testOrigin)
	if err == nil {
		_ = conn.Close()
		t.Fatal("websocket handshake succeeded while auth storage was unavailable")
	}
	if response == nil || response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("response = %v, want service unavailable", response)
	}
}

func TestAuthenticatedTicketEndpointCompletesWebSocketHandshake(t *testing.T) {
	redisServer, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(redisServer.Close)
	store, err := redisstore.New("redis://" + redisServer.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	sessions := &integrationSessionRepository{}
	service, err := auth.NewServiceWithRepositories(
		[]byte("0123456789abcdef0123456789abcdef"),
		store,
		integrationUserRepository{},
		integrationEmailSender{},
		integrationDeviceRepository{},
		sessions,
	)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := service.CreateSession(context.Background(), "user-1", "device-1")
	if err != nil {
		t.Fatal(err)
	}

	manager, err := NewManager(ManagerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewWebSocketHandler(service, manager, []string{testOrigin})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	auth.NewHTTPHandler(service).RegisterRoutes(mux)
	mux.Handle("/ws", handler)
	server := httptest.NewServer(mux)
	defer server.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Shutdown(ctx); err != nil {
			t.Errorf("manager shutdown: %v", err)
		}
	}()

	request := httptest.NewRequest(http.MethodPost, "/auth/ws-ticket", nil)
	request.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("ticket endpoint status = %d, want %d: %s", response.Code, http.StatusCreated, response.Body)
	}
	var ticketResponse struct {
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &ticketResponse); err != nil || ticketResponse.Ticket == "" {
		t.Fatalf("ticket response = %q, err=%v", response.Body, err)
	}

	client, handshake, err := dialWebSocket(server, ticketResponse.Ticket, testOrigin)
	if err != nil {
		t.Fatalf("authenticated handshake failed: response=%v err=%v", handshake, err)
	}
	defer client.Close()
	waitForCount(t, manager, "user-1", "device-1", 1)
}

func TestWebSocketTracksConnectionsAndBroadcastsToUser(t *testing.T) {
	consumer := &fakeTicketConsumer{
		principals: map[string]auth.Principal{
			"device-one": {UserID: "user-1", DeviceID: "device-1", SessionID: "session-1"},
			"device-two": {UserID: "user-1", DeviceID: "device-2", SessionID: "session-2"},
		},
	}
	manager, server := newWebSocketFixture(t, ManagerConfig{}, consumer)
	var clients []*websocket.Conn
	for _, ticket := range []string{"device-one", "device-one", "device-two"} {
		client, response, err := dialWebSocket(server, ticket, testOrigin)
		if err != nil {
			t.Fatalf("dial WebSocket: response=%v err=%v", response, err)
		}
		clients = append(clients, client)
	}
	defer func() {
		for _, client := range clients {
			_ = client.Close()
		}
	}()
	waitForCount(t, manager, "user-1", "", 3)
	waitForCount(t, manager, "user-1", "device-1", 2)
	waitForCount(t, manager, "user-1", "device-2", 1)

	if ids := manager.ConnectionIDs("user-1", "device-1"); len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("device connection IDs = %v, want two unique IDs", ids)
	}
	event := Envelope{Type: "server.ready"}
	if err := manager.SendToUser("user-1", event); err != nil {
		t.Fatalf("SendToUser() error = %v", err)
	}
	for i, client := range clients {
		if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		messageType, data, err := client.ReadMessage()
		if err != nil || messageType != websocket.TextMessage ||
			!strings.Contains(string(data), `"type":"server.ready"`) {
			t.Fatalf("client %d event = %q, type=%d, err=%v", i, data, messageType, err)
		}
	}
}

func TestSendToDeviceQueuesOnOnlyOneOfMultipleConnections(t *testing.T) {
	consumer := &fakeTicketConsumer{
		principals: map[string]auth.Principal{
			"device": {UserID: "user-1", DeviceID: "device-1", SessionID: "session-1"},
		},
	}
	manager, server := newWebSocketFixture(t, ManagerConfig{}, consumer)
	clients := make([]*websocket.Conn, 0, 2)
	for i := 0; i < 2; i++ {
		client, response, err := dialWebSocket(server, "device", testOrigin)
		if err != nil {
			t.Fatalf("dial WebSocket: response=%v err=%v", response, err)
		}
		clients = append(clients, client)
		defer client.Close()
	}
	waitForCount(t, manager, "user-1", "device-1", 2)

	if err := manager.SendToDevice("user-1", "device-1", Envelope{Type: "message.created"}); err != nil {
		t.Fatalf("SendToDevice() error = %v", err)
	}
	results := make(chan error, len(clients))
	for _, client := range clients {
		if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		go func(client *websocket.Conn) {
			_, _, err := client.ReadMessage()
			results <- err
		}(client)
	}
	accepted := 0
	for range clients {
		if err := <-results; err == nil {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("connections receiving message = %d, want exactly one", accepted)
	}
}

func TestWebSocketConnectionCleanupAndSessionDisconnect(t *testing.T) {
	consumer := &fakeTicketConsumer{
		principals: map[string]auth.Principal{
			"ticket": {UserID: "user-1", DeviceID: "device-1", SessionID: "session-1"},
		},
	}
	manager, server := newWebSocketFixture(t, ManagerConfig{}, consumer)
	client, response, err := dialWebSocket(server, "ticket", testOrigin)
	if err != nil {
		t.Fatalf("dial WebSocket: response=%v err=%v", response, err)
	}
	waitForCount(t, manager, "user-1", "", 1)
	manager.DisconnectSession("session-1")
	waitForCount(t, manager, "user-1", "", 0)
	_ = client.Close()

	client, response, err = dialWebSocket(server, "ticket", testOrigin)
	if err != nil {
		t.Fatalf("second dial: response=%v err=%v", response, err)
	}
	waitForCount(t, manager, "user-1", "", 1)
	_ = client.Close()
	waitForCount(t, manager, "user-1", "", 0)
}

func TestWebSocketPingPongAndGracefulShutdown(t *testing.T) {
	config := ManagerConfig{
		PingInterval: 15 * time.Millisecond,
		PongWait:     150 * time.Millisecond,
		WriteWait:    100 * time.Millisecond,
	}
	consumer := &fakeTicketConsumer{
		principals: map[string]auth.Principal{
			"ticket": {UserID: "user-1", DeviceID: "device-1", SessionID: "session-1"},
		},
	}
	manager, server := newWebSocketFixture(t, config, consumer)
	client, response, err := dialWebSocket(server, "ticket", testOrigin)
	if err != nil {
		t.Fatalf("dial WebSocket: response=%v err=%v", response, err)
	}
	defer client.Close()
	waitForCount(t, manager, "user-1", "", 1)

	pingReceived := make(chan struct{}, 1)
	client.SetPingHandler(func(data string) error {
		select {
		case pingReceived <- struct{}{}:
		default:
		}
		return client.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(time.Second))
	})
	readDone := make(chan error, 1)
	go func() {
		_, _, err := client.ReadMessage()
		readDone <- err
	}()
	select {
	case <-pingReceived:
	case <-time.After(time.Second):
		t.Fatal("server heartbeat ping was not received")
	}
	time.Sleep(100 * time.Millisecond)
	if manager.ConnectionCount("user-1", "") != 1 {
		t.Fatal("connection closed despite the client's pong response")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.Shutdown(ctx); err != nil {
		t.Fatalf("graceful shutdown: %v", err)
	}
	select {
	case err := <-readDone:
		var closeError *websocket.CloseError
		if !errors.As(err, &closeError) || closeError.Code != websocket.CloseGoingAway {
			t.Fatalf("client read error = %v, want graceful going-away close", err)
		}
	case <-time.After(time.Second):
		t.Fatal("client was not closed during manager shutdown")
	}
	waitForCount(t, manager, "user-1", "", 0)
}

func TestConnectionManagerReportsConfigurationAndEventErrors(t *testing.T) {
	if _, err := NewManager(ManagerConfig{OutboundBuffer: -1}); err == nil {
		t.Fatal("NewManager() accepted an invalid outbound buffer")
	}
	manager, err := NewManager(ManagerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SendToUser("missing", Envelope{Type: "test"}); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("SendToUser() error = %v, want no active connection", err)
	}
	if err := manager.SendToUser("missing", Envelope{}); !errors.Is(err, ErrInvalidServerEvent) {
		t.Fatalf("SendToUser() error = %v, want invalid event", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSlowConsumerIsRemovedWithoutBlocking(t *testing.T) {
	manager, err := NewManager(ManagerConfig{OutboundBuffer: 1})
	if err != nil {
		t.Fatal(err)
	}
	serverSocket, clientSocket := newSocketPair(t)
	defer clientSocket.Close()
	conn := &connection{
		manager:   manager,
		userID:    "user-1",
		deviceID:  "device-1",
		sessionID: "session-1",
		id:        "connection-1",
		socket:    serverSocket,
		outbound:  make(chan []byte, 1),
		done:      make(chan struct{}),
	}
	manager.mu.Lock()
	manager.byUser[conn.userID] = map[string]map[string]*connection{
		conn.deviceID: {conn.id: conn},
	}
	manager.mu.Unlock()

	if err := manager.enqueue(conn, []byte("queued")); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := manager.enqueue(conn, []byte("overflow")); !errors.Is(err, ErrSlowConsumer) {
		t.Fatalf("overflow enqueue error = %v, want slow consumer", err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("slow consumer handling blocked the sender")
	}
	if manager.ConnectionCount("user-1", "") != 0 {
		t.Fatal("slow consumer remains registered")
	}
}

func TestWebSocketRejectsClientDataAndOversizedMessages(t *testing.T) {
	config := ManagerConfig{MaxMessageSize: 32}
	consumer := &fakeTicketConsumer{
		principals: map[string]auth.Principal{
			"ticket": {UserID: "user-1", DeviceID: "device-1", SessionID: "session-1"},
		},
	}
	manager, server := newWebSocketFixture(t, config, consumer)
	client, response, err := dialWebSocket(server, "ticket", testOrigin)
	if err != nil {
		t.Fatalf("dial WebSocket: response=%v err=%v", response, err)
	}
	waitForCount(t, manager, "user-1", "", 1)
	if err := client.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("x", 64))); err != nil {
		t.Fatal(err)
	}
	waitForCount(t, manager, "user-1", "", 0)
}

func newSocketPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	serverSockets := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverSockets <- socket
		_, _, _ = socket.ReadMessage()
	}))
	t.Cleanup(server.Close)
	client, response, err := (&websocket.Dialer{}).Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("create test WebSocket pair: response=%v err=%v", response, err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return <-serverSockets, client
}

type integrationUserRepository struct{}

func (integrationUserRepository) FindOrCreateByEmail(context.Context, string) (users.User, error) {
	return users.User{ID: "user-1", Email: "test@example.test"}, nil
}

type integrationEmailSender struct{}

func (integrationEmailSender) SendOTP(context.Context, string, string) error {
	return nil
}

type integrationDeviceRepository struct{}

func (integrationDeviceRepository) Register(context.Context, string, devices.Registration) (devices.Device, error) {
	return devices.Device{}, errors.New("not used")
}

type integrationSessionRepository struct {
	mu      sync.Mutex
	session auth.Session
	hash    []byte
	revoked bool
}

func (r *integrationSessionRepository) CreateSession(
	_ context.Context,
	params auth.CreateSessionParams,
) (auth.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.session = auth.Session{
		ID:               "session-1",
		UserID:           params.UserID,
		DeviceID:         params.DeviceID,
		AccessExpiresAt:  params.AccessExpiresAt,
		RefreshExpiresAt: params.RefreshExpiresAt,
		ExpiresAt:        params.ExpiresAt,
	}
	r.hash = append([]byte(nil), params.AccessTokenHash...)
	return r.session, nil
}

func (r *integrationSessionRepository) AuthenticateAccessToken(
	_ context.Context,
	hash []byte,
	now time.Time,
) (auth.Principal, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revoked || len(hash) != len(r.hash) || subtle.ConstantTimeCompare(hash, r.hash) != 1 ||
		!r.session.AccessExpiresAt.After(now) || !r.session.ExpiresAt.After(now) {
		return auth.Principal{}, false, nil
	}
	return auth.Principal{UserID: r.session.UserID, DeviceID: r.session.DeviceID, SessionID: r.session.ID}, true, nil
}

func (r *integrationSessionRepository) IsSessionActive(
	_ context.Context,
	principal auth.Principal,
	now time.Time,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.revoked && principal.UserID == r.session.UserID &&
		principal.DeviceID == r.session.DeviceID && principal.SessionID == r.session.ID &&
		r.session.ExpiresAt.After(now), nil
}

func (r *integrationSessionRepository) RotateRefreshToken(
	context.Context,
	auth.RotateRefreshTokenParams,
) (auth.Session, error) {
	return auth.Session{}, auth.ErrInvalidRefreshToken
}

func (r *integrationSessionRepository) RevokeSession(
	_ context.Context,
	userID, sessionID string,
	_ time.Time,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if userID == r.session.UserID && sessionID == r.session.ID {
		r.revoked = true
	}
	return nil
}

func (r *integrationSessionRepository) RevokeAllSessions(
	_ context.Context,
	userID string,
	_ time.Time,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if userID == r.session.UserID {
		r.revoked = true
	}
	return nil
}
