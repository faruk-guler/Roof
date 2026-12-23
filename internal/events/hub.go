// Package events is a minimal SSE fan-out hub: the poller and write APIs
// publish events, every connected browser receives them live.
package events

import "sync"

type Event struct {
	Type string
	Data any
}

type Hub struct {
	mu      sync.Mutex
	clients map[chan Event]struct{}
}

var Default = &Hub{clients: map[chan Event]struct{}{}}

func (h *Hub) Subscribe() chan Event {
	ch := make(chan Event, 64)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *Hub) Unsubscribe(ch chan Event) {
	h.mu.Lock()
	delete(h.clients, ch)
	h.mu.Unlock()
}

// Publish never blocks: a slow client drops events instead of stalling the API.
func (h *Hub) Publish(eventType string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients {
		select {
		case ch <- Event{Type: eventType, Data: data}:
		default:
		}
	}
}

func Publish(eventType string, data any) { Default.Publish(eventType, data) }
