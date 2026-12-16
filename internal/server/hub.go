package server

import (
	"sync"
	"time"

	"github.com/khademdev/yarkar/internal/session"
)

// subscriberBuffer is how many live events a subscriber may lag behind before
// a publish blocks and eventually drops it.
const subscriberBuffer = 32

type subscriber struct {
	ch chan session.Event
}

// eventHub fans persisted events out to live SSE subscribers per session.
type eventHub struct {
	mu          sync.Mutex
	sessions    map[string]map[*subscriber]struct{}
	sendTimeout time.Duration
}

func newEventHub(sendTimeout time.Duration) *eventHub {
	return &eventHub{
		sessions:    make(map[string]map[*subscriber]struct{}),
		sendTimeout: sendTimeout,
	}
}

func (h *eventHub) subscribe(sessionID string) *subscriber {
	sub := &subscriber{ch: make(chan session.Event, subscriberBuffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	subs := h.sessions[sessionID]
	if subs == nil {
		subs = make(map[*subscriber]struct{})
		h.sessions[sessionID] = subs
	}
	subs[sub] = struct{}{}
	return sub
}

func (h *eventHub) unsubscribe(sessionID string, sub *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(sessionID, sub)
}

// removeLocked removes and closes sub. It must be called with h.mu held.
func (h *eventHub) removeLocked(sessionID string, sub *subscriber) {
	subs := h.sessions[sessionID]
	if subs == nil {
		return
	}
	if _, ok := subs[sub]; !ok {
		return
	}
	delete(subs, sub)
	close(sub.ch)
	if len(subs) == 0 {
		delete(h.sessions, sessionID)
	}
}

// publish sends ev to every live subscriber of the session. A subscriber that
// does not accept the event within sendTimeout is dropped and its channel is
// closed so its SSE handler exits instead of blocking the publisher.
func (h *eventHub) publish(sessionID string, ev session.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.sessions[sessionID] {
		timer := time.NewTimer(h.sendTimeout)
		select {
		case sub.ch <- ev:
			timer.Stop()
		case <-timer.C:
			h.removeLocked(sessionID, sub)
		}
	}
}

// subscriberCount reports live subscribers for one session (used in tests).
func (h *eventHub) subscriberCount(sessionID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sessions[sessionID])
}
