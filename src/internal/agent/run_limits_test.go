package agent

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"novera/internal/settings"
)

func TestRunClampsLastBatchIncludingRetry(t *testing.T) {
	requests, checkpoints := 0, 0
	var terminal string
	s := newLifecycleService(t, agentRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		name := "list_rollbacks"
		if requests == 1 {
			name = "unknown_tool"
		}
		return agentJSONResponse(req, "{\"choices\":[{\"message\":{\"tool_calls\":[{\"id\":\"call\",\"type\":\"function\",\"function\":{\"name\":\""+name+"\",\"arguments\":\"{}\"}}]}}]}"), nil
	}))
	cfg := s.settings.Load()
	cfg.Agent = settings.Agent{StepBatch: 2, MaxTotalSteps: 3}
	s.settings = staticAgentSettings{value: cfg}
	s.eventSink = func(ev agentEvent) {
		switch ev.Type {
		case "continue_request":
			checkpoints++
			if err := s.Approve(ev.CallID, true); err != nil {
				t.Error(err)
			}
		case "error":
			terminal = ev.Text
		}
	}
	id, err := s.Start("test the step limit")
	if err != nil {
		t.Fatal(err)
	}
	waitRunLeaseReleased(t, s, id)
	if requests != 3 || checkpoints != 1 || !strings.Contains(terminal, "step ceiling (3)") {
		t.Fatalf("requests=%d checkpoints=%d terminal=%q", requests, checkpoints, terminal)
	}
}

func TestStopDuringReviewedWriteEmitsOnlyCommittedReceipt(t *testing.T) {
	for _, fail := range []bool{false, true} {
		s := newLifecycleService(t, nil)
		lease := &runLease{workspace: testAgentWorkspace(t, s.ws), taskID: "task"}
		s.runs["run"] = lease
		var events []agentEvent
		s.eventSink = func(ev agentEvent) {
			if ev.Type == "approval_request" {
				if err := s.ApproveIntent(ev.CallID, ev.IntentDigest, true); err != nil {
					t.Fatal(err)
				}
			}
			events = append(events, ev)
		}
		write := s.toolset["write_file"]
		change := write.runFile
		write.runFile = func(args map[string]any, approved approvalIntentState) (string, error) {
			// Simulate Stop winning the lifecycle lock while dispatch holds
			// the contextless tool gate.
			s.mu.Lock()
			lease.cancelRequested = true
			s.mu.Unlock()
			if fail {
				return "", errors.New("write failed")
			}
			return change(args, approved)
		}
		s.toolset["write_file"] = write
		call := wireToolCall{ID: "run-1", Function: wireFunc{Name: "write_file", Arguments: "{\"path\":\"new.txt\",\"content\":\"private\"}"}}
		result := s.dispatch(context.Background(), "run", call, map[string]bool{}, nil, settings.Agent{})
		if !result.canceled || result.output != "" {
			t.Fatalf("canceled run retained output: %+v", result)
		}
		s.emitTerminal("run", agentEvent{RunID: "run", Type: "error", Text: "Run cancelled."})
		want := 4
		if fail {
			want = 3
		}
		if len(events) != want || !events[want-1].Canceled || events[want-1].Seq != uint64(want) {
			t.Fatalf("unexpected cancellation events: %+v", events)
		}
		entries := s.rollback.list(s.ws)
		if fail {
			if len(entries) != 0 {
				t.Fatal("failed write published undo")
			}
			continue
		}
		ev := events[2]
		if ev.Type != "tool_result" || ev.Outcome != "success" || ev.Seq != 3 || ev.TaskID != "task" ||
			ev.Result == nil || len(entries) != 1 || !strings.Contains(*ev.Result, entries[0].ID) || strings.Contains(*ev.Result, "private") {
			t.Fatalf("missing or unsafe committed receipt: %+v", ev)
		}
	}
}
