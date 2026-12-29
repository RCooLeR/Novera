package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestTaskSelectionIsolatesHistoryAndUndo(t *testing.T) {
	s := &Service{session: []wireMsg{{Role: "user", Content: "first"}}, rollback: &rollbackJournal{}}
	if err := s.SelectTask("", "b"); err != nil {
		t.Fatal(err)
	}
	if len(s.session) != 0 || s.rollback.taskID != "b" {
		t.Fatal("restored another task")
	}
	if _, err := s.StartTask("", "stale"); !errors.Is(err, errTaskChanged) {
		t.Fatalf("stale request: %v", err)
	}
	if err := s.SelectTask("", "other"); !errors.Is(err, errTaskChanged) {
		t.Fatalf("stale switch: %v", err)
	}
	s.session = []wireMsg{{Role: "user", Content: "second"}}
	s.runs = map[string]*runLease{"live": {}}
	if err := s.SelectTask("b", ""); err == nil {
		t.Fatal("switched during a run")
	}
	s.runs = nil
	if err := s.SelectTask("b", ""); err != nil {
		t.Fatal(err)
	}
	if s.session[0].Content != "first" || s.rollback.taskID != "" {
		t.Fatal("wrong restored session")
	}
	token, err := s.BeginWorkspaceTransition()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SelectTask("", "b"); err == nil {
		t.Fatal("switched during a transition")
	}
	s.AbortWorkspaceTransition(token)
	if err := s.SelectTask("", "b"); err != nil || s.session[0].Content != "second" {
		t.Fatal("lost archived task after abort")
	}
	token, err = s.BeginWorkspaceTransition()
	if err != nil {
		t.Fatal(err)
	}
	s.EndWorkspaceTransition(token)
	if len(s.pausedTasks) != 0 || len(s.session) != 0 || s.taskID != "" || s.rollback.taskID != "" {
		t.Fatal("old tasks survived a folder change")
	}
}

func TestTaskCountIsBounded(t *testing.T) {
	s := &Service{}
	for index := 1; index <= maxSessionTasks; index++ {
		s.session = []wireMsg{{Role: "user", Content: "keep"}}
		err := s.SelectTask(s.taskID, strings.Repeat("x", index))
		if (err != nil) != (index == maxSessionTasks) {
			t.Fatalf("task %d: %v", index, err)
		}
	}
	if err := s.SelectTask(s.taskID, ""); err != nil {
		t.Fatal(err)
	}
}

func TestProviderMessagesKeepTaskAfterBothHistoryCuts(t *testing.T) {
	messages := []wireMsg{{Role: "system", Content: "rules"}, {Role: "user", Content: "goal"}}
	for i := 0; i < maxConversationMessages+5; i++ {
		messages = appendRunMessages(messages, wireMsg{Role: "assistant", Content: "step"})
		if i != 12 && i != maxConversationMessages+4 {
			continue
		}
		out := providerMessages(messages, 8, "goal")
		if len(out) > maxConversationMessages || out[0].Content != "rules" || out[2].Content != "goal" || out[len(out)-1].Content != "step" {
			t.Fatalf("lost task at step %d: %+v", i, out)
		}
	}
}

func TestToolRepliesKeepEmptyAndSkippedResults(t *testing.T) {
	replies := skippedToolReplies([]wireToolCall{{ID: "second"}, {ID: "third"}})
	if len(replies) != 2 || replies[0].Role != "tool" || replies[1].ToolCallID != "third" || replies[0].Content == "" {
		t.Fatalf("skipped: %+v", replies)
	}
	raw, err := json.Marshal(wireMsg{Role: "tool", ToolCallID: "empty"})
	if err != nil || !strings.Contains(string(raw), `"content":""`) {
		t.Fatalf("empty reply: %s %v", raw, err)
	}
	if shouldFinishAfterToolTurnContent("Starting", []wireToolCall{{Function: wireFunc{Name: "update_plan"}}}, nil) {
		t.Fatal("empty plan ended the task")
	}
}
