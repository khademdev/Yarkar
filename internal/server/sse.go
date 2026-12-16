package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/khademdev/yarkar/internal/session"
)

// sseEnvelope is the SSE data payload shape from docs/protocol.md section 4.4.
type sseEnvelope struct {
	V    int             `json:"v"`
	Seq  int64           `json:"seq"`
	TS   string          `json:"ts"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// persistEvent appends an event to the session store without broadcasting it.
func (s *Server) persistEvent(sessionID, eventType string, data any) (session.Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return session.Event{}, fmt.Errorf("encode event data: %w", err)
	}
	return s.store.AppendEvent(sessionID, eventType, raw)
}

// appendEvent persists an event and then broadcasts it to live subscribers.
// The returned event carries its assigned seq and ts.
func (s *Server) appendEvent(sessionID, eventType string, data any) (session.Event, error) {
	ev, err := s.persistEvent(sessionID, eventType, data)
	if err != nil {
		return session.Event{}, err
	}
	s.hub.publish(sessionID, ev)
	return ev, nil
}

// handleEvents implements GET /v1/sessions/{session_id}/events: replay events
// with seq > after, then continue live unless live=0.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := s.store.Get(id); err != nil {
		writeStoreError(w, err)
		return
	}

	query := r.URL.Query()
	after := int64(0)
	if query.Has("after") {
		v, err := strconv.ParseInt(query.Get("after"), 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "after must be a non-negative integer")
			return
		}
		after = v
	}
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "Last-Event-ID must be a non-negative integer")
			return
		}
		after = v
	}
	live := true
	if query.Has("live") {
		switch query.Get("live") {
		case "0":
			live = false
		case "1":
			live = true
		default:
			writeError(w, http.StatusBadRequest, "bad_request", "live must be 0 or 1")
			return
		}
	}

	// Subscribe before reading the persisted events so nothing appended during
	// the snapshot can be missed. Duplicates are skipped by seq below.
	sub := s.hub.subscribe(id)
	defer s.hub.unsubscribe(id, sub)

	events, err := s.store.Events(id, after)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	rc := http.NewResponseController(w)
	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if err := s.writeSSEFrame(w, rc, "retry: 2000\n\n"); err != nil {
		return
	}
	last := after
	for _, ev := range events {
		if ev.Seq <= last {
			continue
		}
		if err := s.writeSSEEvent(w, rc, ev); err != nil {
			return
		}
		last = ev.Seq
	}
	if !live {
		return
	}

	timer := time.NewTimer(s.heartbeat)
	defer timer.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.ctx.Done():
			return
		case ev, ok := <-sub.ch:
			if !ok {
				return
			}
			if ev.Seq <= last {
				continue
			}
			if err := s.writeSSEEvent(w, rc, ev); err != nil {
				return
			}
			last = ev.Seq
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(s.heartbeat)
		case <-timer.C:
			if err := s.writeSSEFrame(w, rc, ": ping\n\n"); err != nil {
				return
			}
			timer.Reset(s.heartbeat)
		}
	}
}

func formatSSEEvent(ev session.Event) (string, error) {
	data, err := json.Marshal(sseEnvelope{
		V:    1,
		Seq:  ev.Seq,
		TS:   ev.TS.UTC().Format(time.RFC3339Nano),
		Type: ev.Type,
		Data: ev.Data,
	})
	if err != nil {
		return "", fmt.Errorf("encode SSE envelope: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, data)
	return b.String(), nil
}

func (s *Server) writeSSEEvent(w http.ResponseWriter, rc *http.ResponseController, ev session.Event) error {
	frame, err := formatSSEEvent(ev)
	if err != nil {
		return err
	}
	return s.writeSSEFrame(w, rc, frame)
}

func (s *Server) writeSSEFrame(w http.ResponseWriter, rc *http.ResponseController, frame string) error {
	if err := rc.SetWriteDeadline(time.Now().Add(s.sendTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if _, err := io.WriteString(w, frame); err != nil {
		return err
	}
	return rc.Flush()
}
