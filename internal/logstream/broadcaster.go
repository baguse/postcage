package logstream

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Message   string    `json:"message"`
	Details   string    `json:"details,omitempty"`
	UserID    string    `json:"-"`
}

type clientRegistration struct {
	conn   *websocket.Conn
	userID string
}

type Broadcaster struct {
	clients    map[*websocket.Conn]string
	broadcast  chan LogEntry
	register   chan clientRegistration
	unregister chan *websocket.Conn
	mu         sync.RWMutex
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		return u.Host == r.Host
	},
}

func NewBroadcaster() *Broadcaster {
	b := &Broadcaster{
		clients:    make(map[*websocket.Conn]string),
		broadcast:  make(chan LogEntry, 100),
		register:   make(chan clientRegistration),
		unregister: make(chan *websocket.Conn),
	}
	go b.run()
	return b
}

func (b *Broadcaster) run() {
	for {
		select {
		case reg := <-b.register:
			b.mu.Lock()
			b.clients[reg.conn] = reg.userID
			b.mu.Unlock()

		case client := <-b.unregister:
			b.mu.Lock()
			if _, ok := b.clients[client]; ok {
				delete(b.clients, client)
				client.Close()
			}
			b.mu.Unlock()

		case entry := <-b.broadcast:
			data, _ := json.Marshal(entry)
			var failed []*websocket.Conn

			b.mu.RLock()
			for client, clientUserID := range b.clients {
				if entry.UserID != "" && clientUserID != entry.UserID {
					continue
				}
				if err := client.WriteMessage(websocket.TextMessage, data); err != nil {
					failed = append(failed, client)
				}
			}
			b.mu.RUnlock()

			if len(failed) > 0 {
				b.mu.Lock()
				for _, client := range failed {
					client.Close()
					delete(b.clients, client)
				}
				b.mu.Unlock()
			}
		}
	}
}

func (b *Broadcaster) Log(msgType, message, details string) {
	b.LogForUser("", msgType, message, details)
}

func (b *Broadcaster) LogForUser(userID, msgType, message, details string) {
	entry := LogEntry{
		Timestamp: time.Now(),
		Type:      msgType,
		Message:   message,
		Details:   details,
		UserID:    userID,
	}
	select {
	case b.broadcast <- entry:
	default:
		log.Println("Log buffer full, dropping entry")
	}
}

func (b *Broadcaster) HandleWebSocket(w http.ResponseWriter, r *http.Request, userID string) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade error: %v", err)
		return
	}

	b.register <- clientRegistration{conn: conn, userID: userID}

	// Keep connection alive and handle disconnects
	go func() {
		defer func() {
			b.unregister <- conn
		}()
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				break
			}
		}
	}()
}
