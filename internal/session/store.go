// Package session stores conversations as append-only JSONL files under
// ~/.yarkar/sessions/<session-id>.jsonl. Each file starts with a
// session.created header record (seq 0) followed by protocol events with
// strictly increasing seq numbers starting at 1. Replaying the records rebuilds
// the session metadata and active run.
package session

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// SchemaVersion is the session file schema version this build reads and writes.
const SchemaVersion = 1

// HeaderType is the type of the first record in every session file.
const HeaderType = "session.created"

// DefaultTitle is used when a session is created without a title.
const DefaultTitle = "New session"

const maxTitleRunes = 200

// Event types used to derive active_run_id while replaying a session.
const (
	EventRunStarted   = "run.started"
	EventRunCompleted = "run.completed"
	EventRunFailed    = "run.failed"
	EventRunCancelled = "run.cancelled"
)

var (
	// ErrNotFound is returned for missing sessions and for invalid IDs.
	ErrNotFound = errors.New("session not found")

	base32Enc = base32.StdEncoding.WithPadding(base32.NoPadding)
)

// Session is the public session metadata (protocol Session object).
type Session struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	ProjectRoot   string    `json:"project_root"`
	SchemaVersion int       `json:"schema_version"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	ActiveRunID   *string   `json:"active_run_id"`
}

// Event is one persisted protocol event.
type Event struct {
	SchemaVersion int             `json:"schema_version"`
	Seq           int64           `json:"seq"`
	TS            time.Time       `json:"ts"`
	Type          string          `json:"type"`
	Data          json.RawMessage `json:"data"`
}

// record is the on-disk line format.
type record struct {
	SchemaVersion int             `json:"schema_version"`
	Seq           int64           `json:"seq"`
	TS            time.Time       `json:"ts"`
	Type          string          `json:"type"`
	Data          json.RawMessage `json:"data"`
}

type headerData struct {
	Title       string `json:"title"`
	ProjectRoot string `json:"project_root"`
}

// Store manages session files in one directory. It is safe for concurrent use
// within one process.
type Store struct {
	dir string
	mu  sync.RWMutex
}

// DefaultDir returns ~/.yarkar/sessions.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".yarkar", "sessions"), nil
}

// NewStore creates the store directory when needed and returns a store.
func NewStore(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("session store directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create session directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

// Dir returns the store directory.
func (s *Store) Dir() string { return s.dir }

// Create writes a new session file and returns its metadata. An empty title
// uses DefaultTitle. projectRoot is stored as an absolute path.
func (s *Store) Create(projectRoot, title string) (Session, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return Session{}, errors.New("project root is required")
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return Session{}, fmt.Errorf("resolve project root: %w", err)
	}
	title = normalizeTitle(title)

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	for attempt := 0; attempt < 5; attempt++ {
		id, err := newID("sess_")
		if err != nil {
			return Session{}, err
		}
		path := s.path(id)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return Session{}, fmt.Errorf("create session file: %w", err)
		}
		hdr := record{
			SchemaVersion: SchemaVersion,
			Seq:           0,
			TS:            now,
			Type:          HeaderType,
			Data:          mustMarshal(headerData{Title: title, ProjectRoot: absRoot}),
		}
		if err := writeRecordLine(f, hdr); err != nil {
			// Best-effort cleanup; the original error is returned.
			_ = f.Close()
			_ = os.Remove(path)
			return Session{}, fmt.Errorf("write session header: %w", err)
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return Session{}, fmt.Errorf("sync session header: %w", err)
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(path)
			return Session{}, fmt.Errorf("close session header: %w", err)
		}
		return Session{
			ID:            id,
			Title:         title,
			ProjectRoot:   absRoot,
			SchemaVersion: SchemaVersion,
			CreatedAt:     now,
			UpdatedAt:     now,
		}, nil
	}
	return Session{}, errors.New("create session: could not allocate a unique ID")
}

// Get returns one session by ID.
func (s *Store) Get(id string) (Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, err := s.load(id)
	if err != nil {
		return Session{}, err
	}
	return state.session, nil
}

// List returns all sessions, newest updated_at first.
func (s *Store) List() ([]Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("read session directory: %w", err)
	}
	out := make([]Session, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".jsonl")
		state, err := s.load(id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue // removed while listing
			}
			return nil, err
		}
		out = append(out, state.session)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// AppendEvent appends one event to a session and returns it with its assigned
// seq and timestamp. An empty data value is stored as {}.
func (s *Store) AppendEvent(id, eventType string, data json.RawMessage) (Event, error) {
	if strings.TrimSpace(eventType) == "" {
		return Event{}, errors.New("event type is required")
	}
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	if !json.Valid(data) {
		return Event{}, errors.New("event data must be valid JSON")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	state, err := s.load(id)
	if err != nil {
		return Event{}, err
	}
	ev := Event{
		SchemaVersion: SchemaVersion,
		Seq:           state.lastSeq + 1,
		TS:            time.Now().UTC(),
		Type:          eventType,
		Data:          append(json.RawMessage(nil), data...),
	}
	f, err := os.OpenFile(s.path(id), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Event{}, fmt.Errorf("open session %s for append: %w", id, err)
	}
	if err := writeRecordLine(f, record(ev)); err != nil {
		_ = f.Close()
		return Event{}, fmt.Errorf("append event to session %s: %w", id, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return Event{}, fmt.Errorf("sync session %s: %w", id, err)
	}
	if err := f.Close(); err != nil {
		return Event{}, fmt.Errorf("close session %s: %w", id, err)
	}
	return ev, nil
}

// Events returns persisted events with seq greater than after, in order.
func (s *Store) Events(id string, after int64) ([]Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	state, err := s.load(id)
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(state.events))
	for _, ev := range state.events {
		if ev.Seq > after {
			out = append(out, ev)
		}
	}
	return out, nil
}

type fileState struct {
	session Session
	events  []Event
	lastSeq int64
}

func (s *Store) path(id string) string {
	return filepath.Join(s.dir, id+".jsonl")
}

func (s *Store) load(id string) (*fileState, error) {
	if !validSessionID(id) {
		return nil, ErrNotFound
	}
	data, err := os.ReadFile(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read session %s: %w", id, err)
	}
	raw := strings.TrimSuffix(string(data), "\n")
	if raw == "" {
		return nil, fmt.Errorf("session %s: file is empty", id)
	}
	lines := strings.Split(raw, "\n")

	state := &fileState{events: make([]Event, 0, len(lines)-1)}
	var activeRun *string
	var headerTitle string
	haveFirstUserMessage := false
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			return nil, fmt.Errorf("session %s line %d: empty line", id, i+1)
		}
		var rec record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil, fmt.Errorf("session %s line %d: malformed JSON: %w", id, i+1, err)
		}
		if rec.SchemaVersion != SchemaVersion {
			return nil, fmt.Errorf("session %s: unsupported schema_version %d (supported: %d)", id, rec.SchemaVersion, SchemaVersion)
		}
		if rec.TS.IsZero() {
			return nil, fmt.Errorf("session %s line %d: missing ts", id, i+1)
		}
		ts := rec.TS.UTC()
		if i == 0 {
			if rec.Seq != 0 || rec.Type != HeaderType {
				return nil, fmt.Errorf("session %s: first record must be %s with seq 0", id, HeaderType)
			}
			var hd headerData
			if err := json.Unmarshal(rec.Data, &hd); err != nil {
				return nil, fmt.Errorf("session %s: invalid header data: %w", id, err)
			}
			if strings.TrimSpace(hd.ProjectRoot) == "" {
				return nil, fmt.Errorf("session %s: header is missing project_root", id)
			}
			headerTitle = hd.Title
			state.session = Session{
				ID:            id,
				Title:         hd.Title,
				ProjectRoot:   hd.ProjectRoot,
				SchemaVersion: SchemaVersion,
				CreatedAt:     ts,
				UpdatedAt:     ts,
			}
			continue
		}
		if rec.Seq <= state.lastSeq {
			return nil, fmt.Errorf("session %s line %d: seq %d is not greater than %d", id, i+1, rec.Seq, state.lastSeq)
		}
		if strings.TrimSpace(rec.Type) == "" {
			return nil, fmt.Errorf("session %s line %d: missing type", id, i+1)
		}
		if len(rec.Data) == 0 || !json.Valid(rec.Data) {
			return nil, fmt.Errorf("session %s line %d: invalid data", id, i+1)
		}
		state.lastSeq = rec.Seq
		state.events = append(state.events, Event{
			SchemaVersion: SchemaVersion,
			Seq:           rec.Seq,
			TS:            ts,
			Type:          rec.Type,
			Data:          rec.Data,
		})
		if ts.After(state.session.UpdatedAt) {
			state.session.UpdatedAt = ts
		}
		// A session created with the default title derives its title from the
		// first user message on replay. This keeps the append-only file
		// unchanged, gives existing sessions a stable title, and never
		// overrides a title chosen explicitly at creation time.
		if rec.Type == "user.message" && headerTitle == DefaultTitle && !haveFirstUserMessage {
			haveFirstUserMessage = true
			var payload struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(rec.Data, &payload) == nil {
				state.session.Title = DeriveTitle(payload.Text)
			}
		}
		switch rec.Type {
		case EventRunStarted, EventRunCompleted, EventRunFailed, EventRunCancelled:
			var payload struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(rec.Data, &payload); err == nil && payload.RunID != "" {
				if rec.Type == EventRunStarted {
					runID := payload.RunID
					activeRun = &runID
				} else if activeRun != nil && *activeRun == payload.RunID {
					activeRun = nil
				}
			}
		}
	}
	if state.session.ID == "" {
		return nil, fmt.Errorf("session %s: missing header record", id)
	}
	state.session.ActiveRunID = activeRun
	return state, nil
}

// validSessionID accepts only store-generated ID characters, so an ID from
// an HTTP path can never escape the store directory.
func validSessionID(id string) bool {
	if !strings.HasPrefix(id, "sess_") || len(id) <= len("sess_") || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

func newID(prefix string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate ID: %w", err)
	}
	return prefix + base32Enc.EncodeToString(buf), nil
}

// DeriveTitle builds a session title from the first user message. Runs of
// whitespace (including line breaks and tabs) collapse to single spaces, and
// the result is capped at maxTitleRunes runes. Empty input returns
// DefaultTitle.
func DeriveTitle(text string) string {
	title := strings.Join(strings.Fields(text), " ")
	if title == "" {
		return DefaultTitle
	}
	runes := []rune(title)
	if len(runes) > maxTitleRunes {
		title = strings.TrimSpace(string(runes[:maxTitleRunes]))
	}
	if title == "" {
		return DefaultTitle
	}
	return title
}

func normalizeTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return DefaultTitle
	}
	runes := []rune(title)
	if len(runes) > maxTitleRunes {
		title = string(runes[:maxTitleRunes])
	}
	return title
}

func mustMarshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		// Only plain structs of strings are passed here, so Marshal cannot fail.
		return json.RawMessage(`{}`)
	}
	return b
}

func writeRecordLine(f *os.File, rec record) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal record: %w", err)
	}
	line = append(line, '\n')
	if _, err := f.Write(line); err != nil {
		return err
	}
	return nil
}
