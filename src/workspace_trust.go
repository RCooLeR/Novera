package main

import (
	"path/filepath"
	"strconv"
	"sync"

	"novera/internal/workspace"
)

type trustResult struct {
	RequestID string `json:"requestId"`
	Root      string `json:"root"`
	Trusted   bool   `json:"trusted"`
}

// A native prompt belongs to a single opening of the displayed folder.
// Only one native button callback can settle the review.
type workspaceTrustReview struct {
	mu      sync.Mutex
	pending *trustResult
}

// Keep controls and direction overrides visible. For unusually long paths,
// mark the omission outside the quotes and keep the entire folder name.
func trustPathLabel(path string) string {
	const maxRunes = 320
	runes := []rune(path)
	if len(runes) <= maxRunes {
		return strconv.QuoteToGraphic(path)
	}
	tail := max(120, len([]rune(filepath.Base(path))))
	if len(runes) <= 120+tail {
		return strconv.QuoteToGraphic(path)
	}
	return strconv.QuoteToGraphic(string(runes[:120])) + " … " + strconv.QuoteToGraphic(string(runes[len(runes)-tail:]))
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
