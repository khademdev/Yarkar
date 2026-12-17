package permission

import "sync"

// AllowStore holds session-scoped approval grants ("allow for this session").
// Grants live in memory for the server process lifetime and are safe for
// concurrent use. Dangerous calls are never stored.
type AllowStore struct {
	mu       sync.Mutex
	sessions map[string]map[string]struct{}
}

// NewAllowStore returns an empty store.
func NewAllowStore() *AllowStore {
	return &AllowStore{sessions: make(map[string]map[string]struct{})}
}

func grantKey(tool, target string) string {
	return tool + "\x00" + target
}

// Allow stores a session-scoped grant. Only the "write" and "execute" classes
// can be granted; any other class (in particular "dangerous") is refused and
// returns false. Empty session, tool, or target values are refused.
func (s *AllowStore) Allow(sessionID, tool, target, class string) bool {
	if sessionID == "" || tool == "" || target == "" {
		return false
	}
	if class != "write" && class != "execute" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	grants := s.sessions[sessionID]
	if grants == nil {
		grants = make(map[string]struct{})
		s.sessions[sessionID] = grants
	}
	grants[grantKey(tool, target)] = struct{}{}
	return true
}

// Allowed reports whether the session holds a grant for tool and target.
func (s *AllowStore) Allowed(sessionID, tool, target string) bool {
	if sessionID == "" || tool == "" || target == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.sessions[sessionID][grantKey(tool, target)]
	return ok
}

// Clear removes all grants for one session.
func (s *AllowStore) Clear(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sessionID)
}

// ClearAll removes all grants. The server calls it on shutdown.
func (s *AllowStore) ClearAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = make(map[string]map[string]struct{})
}
