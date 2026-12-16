package provider

import (
	"context"
	"errors"
	"io"
	"sync"
)

// MockResponse is one scripted provider response.
type MockResponse struct {
	Events []Event
	// Err, when set, is returned by Next after all Events are consumed.
	Err error
	// ErrAt is the number of Events to emit before Next returns Err. Zero
	// means the error is returned before the first event.
	ErrAt int
	// Gate, when non-nil, blocks Next before emitting Events[GateAt] (or EOF
	// when GateAt == len(Events)) until Gate is closed or ctx is done. It lets
	// tests pause a stream mid-flight.
	Gate   chan struct{}
	GateAt int
}

// Mock is a deterministic in-memory Provider for tests. Each Stream call
// consumes the next scripted response and records the request.
type Mock struct {
	mu        sync.Mutex
	requests  []Request
	responses []MockResponse
}

// NewMock returns a mock provider that plays responses in order. A request
// beyond the scripted responses fails with an error.
func NewMock(responses ...MockResponse) *Mock {
	return &Mock{responses: append([]MockResponse(nil), responses...)}
}

// Stream records req and returns the next scripted stream.
func (m *Mock) Stream(ctx context.Context, req Request) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, req)
	if len(m.responses) == 0 {
		return nil, errors.New("mock provider: no scripted response left")
	}
	resp := m.responses[0]
	m.responses = m.responses[1:]
	return &mockStream{resp: resp}, nil
}

// Requests returns a copy of all requests received so far.
func (m *Mock) Requests() []Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Request, len(m.requests))
	copy(out, m.requests)
	return out
}

type mockStream struct {
	resp   MockResponse
	index  int
	closed bool
}

func (s *mockStream) Next(ctx context.Context) (Event, error) {
	if s.closed {
		return Event{}, ErrStreamClosed
	}
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if s.resp.Gate != nil && s.index == s.resp.GateAt {
		select {
		case <-s.resp.Gate:
		case <-ctx.Done():
			return Event{}, ctx.Err()
		}
	}
	if s.resp.Err != nil && s.index >= s.resp.ErrAt {
		return Event{}, s.resp.Err
	}
	if s.index >= len(s.resp.Events) {
		return Event{}, io.EOF
	}
	ev := s.resp.Events[s.index]
	s.index++
	return ev, nil
}

func (s *mockStream) Close() error {
	s.closed = true
	return nil
}
