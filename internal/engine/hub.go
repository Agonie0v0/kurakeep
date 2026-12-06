package engine

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

const (
	defaultSubscriberBuffer = 64
	defaultPingInterval     = 20 * time.Second
)

// Event represents a single Server-Sent Event pushed to connected web clients.
type Event struct {
	Type string
	Data []byte
}

// Hub manages SSE client subscriptions and non-blocking event broadcasts.
type Hub struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
}

// NewHub constructs an empty SSE broadcast hub.
func NewHub() *Hub {
	return &Hub{
		subs: make(map[chan Event]struct{}),
	}
}

// Subscribe registers a new SSE listener and returns an event channel plus an idempotent cleanup func.
func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, defaultSubscriberBuffer)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if _, ok := h.subs[ch]; ok {
				delete(h.subs, ch)
				close(ch)
			}
			h.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// SubscriberCount returns the number of currently connected SSE subscribers.
func (h *Hub) SubscriberCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

// Publish marshals payload to JSON and broadcasts it to all subscribers without blocking.
func (h *Hub) Publish(eventType string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.PublishRaw(eventType, data)
}

// PublishRaw broadcasts a pre-encoded JSON event payload to all subscribers without blocking.
func (h *Hub) PublishRaw(eventType string, data []byte) {
	if h == nil {
		return
	}
	ev := Event{
		Type: eventType,
		Data: data,
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
			// Drop event for slow clients so the engine never stalls.
		}
	}
}

// PublishStatus broadcasts a SystemStatus snapshot as a "status" SSE event.
func (h *Hub) PublishStatus(status SystemStatus) {
	h.Publish("status", status)
}

// PublishLog broadcasts a log entry as a "log" SSE event.
func (h *Hub) PublishLog(entry db.LogEntry) {
	h.Publish("log", entry)
}

// PublishPing broadcasts a periodic heartbeat "ping" SSE event.
func (h *Hub) PublishPing() {
	h.Publish("ping", map[string]int64{"ts": time.Now().Unix()})
}

// RunHeartbeat periodically broadcasts "ping" events until ctx is cancelled.
func (h *Hub) RunHeartbeat(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = defaultPingInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if h.SubscriberCount() > 0 {
				h.PublishPing()
			}
		}
	}
}
