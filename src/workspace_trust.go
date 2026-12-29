package main

import (
	"sync"

	"novera/internal/workspace"
)

type trustResult struct {
	RequestID string `json:"requestId"`
	Root      string `json:"root"`
	Trusted   bool   `json:"trusted"`
}

// A native prompt belongs to a single opening of the displayed folder.
// The timer and either button may race, but only one can settle a review.
type workspaceTrustReview struct {
	mu      sync.Mutex
	pending *trustResult
}

func (r *workspaceTrustReview) begin(ws *workspace.Service, request trustResult, reply func(trustResult)) func(bool) {
	root, generation := workspace.ApprovalWorkspaceIdentity(ws)
	r.mu.Lock()
	if root != request.Root || r.pending != nil {
		r.mu.Unlock()
		reply(request)
		return nil
	}
	r.pending = &request
	r.mu.Unlock()

	return func(allow bool) {
		r.mu.Lock()
		if r.pending != &request {
			r.mu.Unlock()
			return
		}
		r.pending = nil
		r.mu.Unlock()
		request.Trusted = allow && workspace.TrustWorkspace(ws, root, generation) == nil
		reply(request)
	}
}

func parseTrustRequest(data any) (trustResult, bool) {
	if wrapped, ok := data.([]any); ok && len(wrapped) == 1 {
		data = wrapped[0]
	}
	record, ok := data.(map[string]any)
	if !ok || len(record) != 2 {
		return trustResult{}, false
	}
	root, _ := record["root"].(string)
	id, _ := record["requestId"].(string)
	if root == "" || id == "" || len(id) > 80 {
		return trustResult{}, false
	}
	return trustResult{Root: root, RequestID: id}, true
}
