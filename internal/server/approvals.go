package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/khademdev/yarkar/internal/agent"
	"github.com/khademdev/yarkar/internal/tools"
)

type approvalDecision struct {
	decision string
	scope    string
	by       string
}

// pendingApproval tracks one approval request from approval.requested until it
// is resolved. Resolved entries stay in the map so later answers get
// approval_expired instead of approval_not_found.
type pendingApproval struct {
	id         string
	sessionID  string
	runID      string
	tool       string
	target     string
	permission tools.PermissionClass
	resolved   bool
	decision   string
	scope      string
	by         string
	ch         chan approvalDecision
}

// requestApproval runs inside the run goroutine when a tool needs permission.
// It emits approval.requested, blocks until an answer arrives or the run is
// cancelled, and on cancellation resolves the approval as deny by system.
func (s *Server) requestApproval(run *activeRun, ctx context.Context, req agent.ApprovalRequest) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// A session-scoped grant covers safe write/execute calls for the same
	// tool and normalized target without a new approval request.
	if (req.Permission == tools.PermWrite || req.Permission == tools.PermExecute) &&
		s.grants.Allowed(run.sessionID, req.Tool, req.Target) {
		return true, nil
	}
	approvalID := newID("apr_")
	apr := &pendingApproval{
		id:         approvalID,
		sessionID:  run.sessionID,
		runID:      run.id,
		tool:       req.Tool,
		target:     req.Target,
		permission: req.Permission,
		ch:         make(chan approvalDecision, 1),
	}
	s.approvalsMu.Lock()
	s.approvals[approvalID] = apr
	s.approvalsMu.Unlock()

	if _, err := s.appendEvent(run.sessionID, "approval.requested", map[string]any{
		"run_id":           run.id,
		"approval_id":      approvalID,
		"call_id":          req.CallID,
		"tool":             req.Tool,
		"permission_class": string(req.Permission),
		"summary":          req.Summary,
		"preview": map[string]string{
			"kind": req.PreviewKind,
			"text": req.Preview,
		},
	}); err != nil {
		return false, fmt.Errorf("store approval.requested: %w", err)
	}

	select {
	case ans := <-apr.ch:
		return ans.decision == "allow", nil
	case <-ctx.Done():
		decision, scope, by, won := s.claimApproval(approvalID, "deny", "once", "system")
		if won {
			s.emitApprovalResolved(run.sessionID, run.id, approvalID, decision, scope, by)
			return false, nil
		}
		// The user answered first; the answer is delivered right after its
		// approval.resolved event is stored.
		ans := <-apr.ch
		return ans.decision == "allow", nil
	}
}

// claimApproval marks an approval resolved if nobody has resolved it yet.
// Only the winner may emit approval.resolved.
func (s *Server) claimApproval(id, decision, scope, by string) (string, string, string, bool) {
	s.approvalsMu.Lock()
	defer s.approvalsMu.Unlock()
	apr := s.approvals[id]
	if apr == nil || apr.resolved {
		return "", "", "", false
	}
	apr.resolved = true
	apr.decision = decision
	apr.scope = scope
	apr.by = by
	return decision, scope, by, true
}

// deliverApproval delivers the claimed answer to the waiting run goroutine.
// It is called after approval.resolved is persisted so the tool result event
// can never be stored before the resolution event.
func (s *Server) deliverApproval(id string) {
	s.approvalsMu.Lock()
	apr := s.approvals[id]
	var d approvalDecision
	if apr != nil {
		d = approvalDecision{decision: apr.decision, scope: apr.scope, by: apr.by}
	}
	s.approvalsMu.Unlock()
	if apr == nil {
		return
	}
	select {
	case apr.ch <- d:
	default:
	}
}

func (s *Server) emitApprovalResolved(sessionID, runID, approvalID, decision, scope, by string) {
	s.appendEvent(sessionID, "approval.resolved", map[string]any{
		"run_id":      runID,
		"approval_id": approvalID,
		"decision":    decision,
		"scope":       scope,
		"by":          by,
	})
}

// handleApproval implements POST /v1/sessions/{session_id}/approvals/{approval_id}.
func (s *Server) handleApproval(w http.ResponseWriter, r *http.Request, sessionID, approvalID string) {
	if _, err := s.store.Get(sessionID); err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Scope    string `json:"scope"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Decision != "allow" && req.Decision != "deny" {
		writeError(w, http.StatusBadRequest, "bad_request", "decision must be allow or deny")
		return
	}
	scope := req.Scope
	if scope == "" {
		scope = "once"
	}
	if scope != "once" && scope != "session" {
		writeError(w, http.StatusBadRequest, "bad_request", "scope must be once or session")
		return
	}

	s.approvalsMu.Lock()
	apr := s.approvals[approvalID]
	if apr == nil || apr.sessionID != sessionID {
		s.approvalsMu.Unlock()
		writeError(w, http.StatusNotFound, "approval_not_found", "unknown approval id")
		return
	}
	if apr.resolved {
		s.approvalsMu.Unlock()
		writeError(w, http.StatusConflict, "approval_expired", "approval is already resolved")
		return
	}
	if scope == "session" && apr.permission == tools.PermDangerous {
		s.approvalsMu.Unlock()
		writeError(w, http.StatusBadRequest, "session_scope_forbidden", "dangerous tools cannot be allowed for the whole session")
		return
	}
	apr.resolved = true
	apr.decision = req.Decision
	apr.scope = scope
	apr.by = "user"
	runID := apr.runID
	// Remember session-scoped allows for safe classes only; the store also
	// refuses dangerous and unknown classes.
	if req.Decision == "allow" && scope == "session" {
		s.grants.Allow(sessionID, apr.tool, apr.target, string(apr.permission))
	}
	s.approvalsMu.Unlock()

	s.emitApprovalResolved(sessionID, runID, approvalID, req.Decision, scope, "user")
	s.deliverApproval(approvalID)

	writeJSON(w, http.StatusOK, struct {
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Scope      string `json:"scope"`
	}{ApprovalID: approvalID, Decision: req.Decision, Scope: scope})
}
