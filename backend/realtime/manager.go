package realtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/auth"
	"github.com/gorilla/websocket"
)

const (
	defaultOutboundBuffer     = 16
	defaultMaxConnectionsUser = 20
	defaultMaxConnectionsDev  = 10
	defaultPingInterval       = 25 * time.Second
	defaultPongWait           = 60 * time.Second
	defaultWriteWait          = 10 * time.Second
	closeControlWait          = time.Second
	defaultMaxMessageSize     = 16 * 1024
)

var (
	ErrManagerClosed        = errors.New("WebSocket connection manager is closed")
	ErrConnectionLimit      = errors.New("WebSocket connection limit reached")
	ErrConnectionNotFound   = errors.New("WebSocket connection not found")
	ErrSlowConsumer         = errors.New("WebSocket client exceeded its outbound buffer")
	ErrInvalidServerEvent   = errors.New("invalid WebSocket server event")
	ErrInvalidConnectionKey = errors.New("invalid WebSocket connection identity")
)

type ManagerConfig struct {
	OutboundBuffer          int
	MaxConnectionsPerUser   int
	MaxConnectionsPerDevice int
	PingInterval            time.Duration
	PongWait                time.Duration
	WriteWait               time.Duration
	MaxMessageSize          int64
}

func DefaultManagerConfig() ManagerConfig {
	return ManagerConfig{
		OutboundBuffer:          defaultOutboundBuffer,
		MaxConnectionsPerUser:   defaultMaxConnectionsUser,
		MaxConnectionsPerDevice: defaultMaxConnectionsDev,
		PingInterval:            defaultPingInterval,
		PongWait:                defaultPongWait,
		WriteWait:               defaultWriteWait,
		MaxMessageSize:          defaultMaxMessageSize,
	}
}

type Envelope struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type Manager struct {
	mu      sync.RWMutex
	byUser  map[string]map[string]map[string]*connection
	config  ManagerConfig
	ctx     context.Context
	cancel  context.CancelFunc
	closed  bool
	workers sync.WaitGroup
	closers sync.WaitGroup
}

type connection struct {
	manager   *Manager
	userID    string
	deviceID  string
	sessionID string
	id        string
	socket    *websocket.Conn
	outbound  chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func NewManager(config ManagerConfig) (*Manager, error) {
	defaults := DefaultManagerConfig()
	if config.OutboundBuffer == 0 {
		config.OutboundBuffer = defaults.OutboundBuffer
	}
	if config.MaxConnectionsPerUser == 0 {
		config.MaxConnectionsPerUser = defaults.MaxConnectionsPerUser
	}
	if config.MaxConnectionsPerDevice == 0 {
		config.MaxConnectionsPerDevice = defaults.MaxConnectionsPerDevice
	}
	if config.PingInterval == 0 {
		config.PingInterval = defaults.PingInterval
	}
	if config.PongWait == 0 {
		config.PongWait = defaults.PongWait
	}
	if config.WriteWait == 0 {
		config.WriteWait = defaults.WriteWait
	}
	if config.MaxMessageSize == 0 {
		config.MaxMessageSize = defaults.MaxMessageSize
	}
	if config.OutboundBuffer < 1 || config.MaxConnectionsPerUser < 1 ||
		config.MaxConnectionsPerDevice < 1 || config.PingInterval <= 0 ||
		config.PongWait <= config.PingInterval || config.WriteWait <= 0 ||
		config.MaxMessageSize < 1 {
		return nil, errors.New("invalid WebSocket connection manager configuration")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		byUser: make(map[string]map[string]map[string]*connection),
		config: config,
		ctx:    ctx,
		cancel: cancel,
	}, nil
}

func (m *Manager) add(principal auth.Principal, socket *websocket.Conn) (*connection, error) {
	if principal.UserID == "" || principal.DeviceID == "" || principal.SessionID == "" || socket == nil {
		return nil, ErrInvalidConnectionKey
	}
	id, err := newConnectionID()
	if err != nil {
		return nil, errors.New("generate WebSocket connection ID")
	}
	conn := &connection{
		manager:   m,
		userID:    principal.UserID,
		deviceID:  principal.DeviceID,
		sessionID: principal.SessionID,
		id:        id,
		socket:    socket,
		outbound:  make(chan []byte, m.config.OutboundBuffer),
		done:      make(chan struct{}),
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	userConnections := m.byUser[conn.userID]
	deviceConnections := userConnections[conn.deviceID]
	if countConnections(userConnections) >= m.config.MaxConnectionsPerUser ||
		len(deviceConnections) >= m.config.MaxConnectionsPerDevice {
		m.mu.Unlock()
		return nil, ErrConnectionLimit
	}
	if userConnections == nil {
		userConnections = make(map[string]map[string]*connection)
		m.byUser[conn.userID] = userConnections
	}
	if deviceConnections == nil {
		deviceConnections = make(map[string]*connection)
		userConnections[conn.deviceID] = deviceConnections
	}
	deviceConnections[conn.id] = conn
	m.workers.Add(2)
	m.mu.Unlock()

	go conn.readPump()
	go conn.writePump()
	return conn, nil
}

func (m *Manager) SendToConnection(userID, deviceID, connectionID string, event Envelope) error {
	data, err := marshalEvent(event)
	if err != nil {
		return err
	}
	m.mu.RLock()
	conn := m.byUser[userID][deviceID][connectionID]
	m.mu.RUnlock()
	if conn == nil {
		return ErrConnectionNotFound
	}
	return m.enqueue(conn, data)
}

func (m *Manager) SendToDevice(userID, deviceID string, event Envelope) error {
	data, err := marshalEvent(event)
	if err != nil {
		return err
	}

	m.mu.RLock()
	deviceConnections := m.byUser[userID][deviceID]
	connections := make([]*connection, 0, len(deviceConnections))
	for _, conn := range deviceConnections {
		connections = append(connections, conn)
	}
	m.mu.RUnlock()
	if len(connections) == 0 {
		return ErrConnectionNotFound
	}

	sort.Slice(connections, func(i, j int) bool {
		return connections[i].id < connections[j].id
	})
	var sendErr error
	for _, conn := range connections {
		if err := m.enqueue(conn, data); err == nil {
			return nil
		} else {
			sendErr = errors.Join(sendErr, err)
		}
	}
	return sendErr
}

func (m *Manager) SendToUser(userID string, event Envelope) error {
	data, err := marshalEvent(event)
	if err != nil {
		return err
	}
	m.mu.RLock()
	var connections []*connection
	for _, devices := range m.byUser[userID] {
		for _, conn := range devices {
			connections = append(connections, conn)
		}
	}
	m.mu.RUnlock()
	if len(connections) == 0 {
		return ErrConnectionNotFound
	}

	var sendErr error
	for _, conn := range connections {
		if err := m.enqueue(conn, data); err != nil {
			sendErr = errors.Join(sendErr, err)
		}
	}
	return sendErr
}

func (m *Manager) enqueue(conn *connection, data []byte) error {
	select {
	case <-conn.done:
		return ErrConnectionNotFound
	default:
	}
	select {
	case conn.outbound <- data:
		return nil
	case <-conn.done:
		return ErrConnectionNotFound
	default:
		m.remove(conn, websocket.ClosePolicyViolation, "slow consumer")
		return ErrSlowConsumer
	}
}

func (m *Manager) DisconnectSession(sessionID string) {
	m.disconnectMatching(func(conn *connection) bool { return conn.sessionID == sessionID })
}

func (m *Manager) DisconnectUser(userID string) {
	m.disconnectMatching(func(conn *connection) bool { return conn.userID == userID })
}

func (m *Manager) disconnectMatching(matches func(*connection) bool) {
	m.mu.RLock()
	var connections []*connection
	for _, devices := range m.byUser {
		for _, deviceConnections := range devices {
			for _, conn := range deviceConnections {
				if matches(conn) {
					connections = append(connections, conn)
				}
			}
		}
	}
	m.mu.RUnlock()
	for _, conn := range connections {
		m.remove(conn, websocket.CloseNormalClosure, "session closed")
	}
}

func (m *Manager) ConnectionCount(userID, deviceID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if deviceID != "" {
		return len(m.byUser[userID][deviceID])
	}
	return countConnections(m.byUser[userID])
}

func (m *Manager) ConnectionIDs(userID, deviceID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var ids []string
	for id := range m.byUser[userID][deviceID] {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m *Manager) remove(conn *connection, closeCode int, reason string) {
	m.mu.Lock()
	devices := m.byUser[conn.userID]
	deviceConnections := devices[conn.deviceID]
	if deviceConnections[conn.id] == conn {
		delete(deviceConnections, conn.id)
		if len(deviceConnections) == 0 {
			delete(devices, conn.deviceID)
		}
		if len(devices) == 0 {
			delete(m.byUser, conn.userID)
		}
	}
	m.mu.Unlock()
	conn.close(closeCode, reason)
}

func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		m.cancel()
	}
	var connections []*connection
	for _, devices := range m.byUser {
		for _, deviceConnections := range devices {
			for _, conn := range deviceConnections {
				connections = append(connections, conn)
			}
		}
	}
	m.mu.Unlock()

	for _, conn := range connections {
		m.remove(conn, websocket.CloseGoingAway, "server shutting down")
	}
	done := make(chan struct{})
	go func() {
		m.workers.Wait()
		m.closers.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *connection) readPump() {
	defer c.manager.workers.Done()
	defer c.manager.remove(c, websocket.CloseNormalClosure, "connection closed")
	c.socket.SetReadLimit(c.manager.config.MaxMessageSize)
	if err := c.socket.SetReadDeadline(time.Now().Add(c.manager.config.PongWait)); err != nil {
		return
	}
	c.socket.SetPongHandler(func(string) error {
		return c.socket.SetReadDeadline(time.Now().Add(c.manager.config.PongWait))
	})
	c.socket.SetPingHandler(func(data string) error {
		return c.socket.WriteControl(
			websocket.PongMessage,
			[]byte(data),
			time.Now().Add(c.manager.config.WriteWait),
		)
	})
	for {
		messageType, _, err := c.socket.ReadMessage()
		if err != nil {
			return
		}
		if messageType == websocket.TextMessage || messageType == websocket.BinaryMessage {
			c.manager.remove(c, websocket.CloseUnsupportedData, "client data is not supported")
			return
		}
	}
}

func (c *connection) writePump() {
	defer c.manager.workers.Done()
	ticker := time.NewTicker(c.manager.config.PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.manager.ctx.Done():
			c.manager.remove(c, websocket.CloseGoingAway, "server shutting down")
			return
		case <-c.done:
			return
		case message := <-c.outbound:
			if err := c.socket.SetWriteDeadline(time.Now().Add(c.manager.config.WriteWait)); err != nil {
				c.manager.remove(c, websocket.CloseAbnormalClosure, "write failed")
				return
			}
			if err := c.socket.WriteMessage(websocket.TextMessage, message); err != nil {
				c.manager.remove(c, websocket.CloseAbnormalClosure, "write failed")
				return
			}
		case <-ticker.C:
			if err := c.socket.WriteControl(
				websocket.PingMessage,
				nil,
				time.Now().Add(c.manager.config.WriteWait),
			); err != nil {
				c.manager.remove(c, websocket.CloseAbnormalClosure, "heartbeat failed")
				return
			}
		}
	}
}

func (c *connection) close(closeCode int, reason string) {
	c.closeOnce.Do(func() {
		close(c.done)
		c.manager.closers.Add(1)
		go func() {
			defer c.manager.closers.Done()
			_ = c.socket.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(closeCode, reason),
				time.Now().Add(closeControlWait),
			)
			_ = c.socket.Close()
		}()
	})
}

func marshalEvent(event Envelope) ([]byte, error) {
	if strings.TrimSpace(event.Type) == "" {
		return nil, ErrInvalidServerEvent
	}
	if event.ID == "" {
		id, err := newConnectionID()
		if err != nil {
			return nil, errors.New("generate WebSocket event ID")
		}
		event.ID = id
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}
	if event.Payload == nil {
		event.Payload = json.RawMessage("null")
	}
	data, err := json.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid payload", ErrInvalidServerEvent)
	}
	return data, nil
}

func newConnectionID() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return hex.EncodeToString(random), nil
}

func countConnections(devices map[string]map[string]*connection) int {
	count := 0
	for _, connections := range devices {
		count += len(connections)
	}
	return count
}
