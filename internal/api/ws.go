package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"kitchensync/internal/db"
)

type WSMessage struct {
	Type     string `json:"type"`
	FolderID string `json:"folder_id,omitempty"`
	Seq      int64  `json:"seq,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type wsClient struct {
	deviceID string
	conn     *websocket.Conn
	send     chan WSMessage
}

type Hub struct {
	store            *db.Store
	onPresenceChange func(deviceID string, online bool)

	mu      sync.RWMutex
	clients map[string]*wsClient
}

func NewHub(store *db.Store, onPresenceChange func(deviceID string, online bool)) *Hub {
	return &Hub{
		store:            store,
		onPresenceChange: onPresenceChange,
		clients:          make(map[string]*wsClient),
	}
}

func (h *Hub) IsOnline(deviceID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.clients[deviceID]
	return ok
}

func (h *Hub) OnlineDeviceIDs() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]string, 0, len(h.clients))
	for id := range h.clients {
		out = append(out, id)
	}
	return out
}

func (h *Hub) SendToDevice(deviceID string, msg WSMessage) {
	h.mu.RLock()
	c, ok := h.clients[deviceID]
	h.mu.RUnlock()
	if !ok {
		return
	}
	select {
	case c.send <- msg:
	default:
	}
}

func (h *Hub) NotifyFolderUpdated(ctx context.Context, folderID string, seq int64, excludeDeviceID string) {
	links, err := h.store.ListDevicesForFolder(ctx, folderID)
	if err != nil {
		return
	}
	msg := WSMessage{
		Type:     "folder_updated",
		FolderID: folderID,
		Seq:      seq,
	}
	for _, l := range links {
		if l.DeviceID == excludeDeviceID {
			continue
		}
		h.SendToDevice(l.DeviceID, msg)
	}
}

func (h *Hub) DisconnectDevice(deviceID, reason string) {
	h.mu.Lock()
	c, ok := h.clients[deviceID]
	if ok {
		delete(h.clients, deviceID)
	}
	h.mu.Unlock()
	if !ok {
		return
	}
	_ = c.conn.WriteJSON(WSMessage{Type: "revoked", Reason: reason})
	_ = c.conn.Close()
	if h.onPresenceChange != nil {
		h.onPresenceChange(deviceID, false)
	}
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request, device db.Device) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	c := &wsClient{
		deviceID: device.ID,
		conn:     conn,
		send:     make(chan WSMessage, 32),
	}

	h.mu.Lock()
	if prev, exists := h.clients[device.ID]; exists {
		_ = prev.conn.Close()
	}
	h.clients[device.ID] = c
	h.mu.Unlock()

	if h.onPresenceChange != nil {
		h.onPresenceChange(device.ID, true)
	}

	done := make(chan struct{})

	// Writer goroutine with periodic ping keepalive (friendly to Nginx proxy_read_timeout).
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case msg := <-c.send:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteJSON(msg); err != nil {
					_ = conn.Close()
					return
				}
			case <-ticker.C:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	// Reader loop to detect disconnects and handle client pings/heartbeats.
	conn.SetReadLimit(64 * 1024)
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		var incoming WSMessage
		if json.Unmarshal(data, &incoming) == nil && incoming.Type == "ping" {
			c.send <- WSMessage{Type: "pong"}
		}
	}

	close(done)
	_ = conn.Close()

	h.mu.Lock()
	if cur, ok := h.clients[device.ID]; ok && cur == c {
		delete(h.clients, device.ID)
	}
	h.mu.Unlock()

	if h.onPresenceChange != nil {
		h.onPresenceChange(device.ID, false)
	}
}
