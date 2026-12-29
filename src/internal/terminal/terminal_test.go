package terminal

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"novera/internal/workspace"
)

func trustedTerminal(t *testing.T) *Service {
	t.Helper()
	ws := workspace.New()
	if _, err := ws.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	root, generation := workspace.ApprovalWorkspaceIdentity(ws)
	if err := workspace.TrustWorkspace(ws, root, generation); err != nil {
		t.Fatal(err)
	}
	return New(ws)
}

func TestStartRejectsMissingWorkspaceBeforeLaunchingShell(t *testing.T) {
	s := New(workspace.New())
	if id, err := s.Start(80, 24); err == nil || id != "" {
		t.Fatalf("Start without a workspace = (%q, %v), want a pre-launch error", id, err)
	}
}

func TestStartRejectsUntrustedWorkspace(t *testing.T) {
	s := trustedTerminal(t)
	if _, err := s.ws.Open(s.ws.Root()); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Start(80, 24); !errors.Is(err, workspace.ErrUntrusted) || id != "" {
		t.Fatalf("Start after reopen = (%q, %v), want untrusted error", id, err)
	}
	if len(s.sessions) != 0 || s.pendingStarts != 0 {
		t.Fatal("untrusted terminal start left a session or reservation")
	}
}

func TestShellExitReapsSessionAndAllowsRestart(t *testing.T) {
	s := trustedTerminal(t)
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	id, err := s.Start(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sess := s.get(id)
	if sess == nil {
		t.Fatal("new session is missing")
	}
	if err := s.Write(id, "exit\r"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		output, err := s.Read(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if output.Exited {
			break
		}
	}
	select {
	case <-sess.done:
	case <-time.After(10 * time.Second):
		t.Fatal("exited shell did not close its terminal session")
	}
	if s.get(id) != nil || sess.cmd.ProcessState == nil {
		t.Fatal("exited session remained active or was not reaped")
	}
	restarted, err := s.Start(80, 24)
	if err != nil || restarted == "" || restarted == id {
		t.Fatalf("restart = %q, %v", restarted, err)
	}
}

func TestReadReturnsBoundedBatchesBeforeExit(t *testing.T) {
	s := New(workspace.New())
	sess := &session{id: "retired", output: make(chan []byte, 5), done: make(chan struct{})}
	s.retired = sess
	sess.exit = Output{Exited: true, Code: 7}
	for range 5 {
		sess.output <- bytes.Repeat([]byte("x"), terminalOutputChunk)
	}
	close(sess.done)
	for _, want := range []int{terminalReadBytes, terminalOutputChunk} {
		output, err := s.Read(t.Context(), sess.id)
		if err != nil || output.Exited || len(output.Data) != base64.StdEncoding.EncodedLen(want) {
			t.Fatalf("read = %d encoded bytes, exited=%v, err=%v", len(output.Data), output.Exited, err)
		}
	}
	output, err := s.Read(t.Context(), sess.id)
	if err != nil || !output.Exited || output.Code != 7 {
		t.Fatalf("final read = %+v, %v", output, err)
	}
}

func TestRendererAttachmentOnlyRetiresEarlierSessions(t *testing.T) {
	s := New(workspace.New())
	if !s.attachRenderer(10) {
		t.Fatal("initial renderer attachment was refused")
	}
	old := &session{stop: make(chan struct{})}
	s.sessions["old"] = old
	if !s.attachRenderer(20) {
		t.Fatal("replacement renderer attachment was refused")
	}
	select {
	case <-old.stop:
	default:
		t.Fatal("attachment did not stop the earlier shell")
	}
	next := &session{stop: make(chan struct{})}
	s.sessions["next"] = next
	if s.attachRenderer(10) || !s.attachRenderer(20) {
		t.Fatal("stale or repeated attachment status was wrong")
	}
	select {
	case <-next.stop:
		t.Fatal("attachment affected the current shell")
	default:
	}
}

func TestServiceShutdownPermanentlyRejectsNewStarts(t *testing.T) {
	s := trustedTerminal(t)
	if err := s.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Start(80, 24); !errors.Is(err, errServiceStopping) || id != "" {
		t.Fatalf("Start after shutdown = (%q, %v), want permanent stopping error", id, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopping || s.pendingStarts != 0 || len(s.sessions) != 0 {
		t.Fatalf("shutdown state = stopping %v pending %d sessions %d", s.stopping, s.pendingStarts, len(s.sessions))
	}
}

func TestServiceShutdownTimesOutButLateStartStillSelfRejects(t *testing.T) {
	s := trustedTerminal(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	s.beforeRootCheck = func() {
		close(entered)
		<-release
	}
	s.startDrainTimeout = 10 * time.Millisecond

	type startResult struct {
		id  string
		err error
	}
	startDone := make(chan startResult, 1)
	go func() {
		id, err := s.Start(80, 24)
		startDone <- startResult{id: id, err: err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not reserve its pending slot before reading the root")
	}

	if err := s.ServiceShutdown(); !errors.Is(err, errStartDrainTimeout) {
		t.Fatalf("ServiceShutdown with blocked Start = %v, want bounded timeout", err)
	}
	select {
	case result := <-startDone:
		t.Fatalf("blocked Start unexpectedly finished before release: %#v", result)
	default:
	}

	close(release)
	select {
	case result := <-startDone:
		if result.id != "" || !errors.Is(result.err, errServiceStopping) {
			t.Fatalf("late Start after shutdown timeout = (%q, %v), want stopping error", result.id, result.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late Start did not self-reject after root call returned")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopping || s.pendingStarts != 0 || s.startsDrained != nil || len(s.sessions) != 0 {
		t.Fatalf(
			"post-timeout state = stopping %v pending %d drained %v sessions %d",
			s.stopping, s.pendingStarts, s.startsDrained != nil, len(s.sessions),
		)
	}
}

func TestServiceShutdownWinsConcurrentStartedProcessAndWaitsForReap(t *testing.T) {
	s := trustedTerminal(t)
	reachedCommit := make(chan *session, 1)
	releaseCommit := make(chan struct{})
	s.beforeStartCommit = func(sess *session) {
		reachedCommit <- sess
		<-releaseCommit
	}

	type startResult struct {
		id  string
		err error
	}
	startDone := make(chan startResult, 1)
	go func() {
		id, err := s.Start(80, 24)
		startDone <- startResult{id: id, err: err}
	}()

	var started *session
	select {
	case started = <-reachedCommit:
	case result := <-startDone:
		t.Fatalf("terminal failed before deterministic commit gate: id=%q err=%v", result.id, result.err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out starting terminal process")
	}

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- s.ServiceShutdown() }()
	waitForTerminalStopping(t, s)
	select {
	case err := <-shutdownDone:
		t.Fatalf("ServiceShutdown returned before pending Start cleaned up: %v", err)
	default:
	}

	close(releaseCommit)
	select {
	case result := <-startDone:
		if result.id != "" || !errors.Is(result.err, errServiceStopping) {
			t.Fatalf("Start that lost shutdown race = (%q, %v), want stopping error", result.id, result.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out killing and reaping rejected terminal process")
	}
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ServiceShutdown did not finish after pending Start cleanup")
	}

	if started.cmd == nil || started.cmd.ProcessState == nil {
		t.Fatal("shutdown-raced terminal process was killed but not reaped with Wait")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingStarts != 0 || len(s.sessions) != 0 {
		t.Fatalf("post-shutdown state = pending %d sessions %d", s.pendingStarts, len(s.sessions))
	}
}

func waitForTerminalStopping(t *testing.T, s *Service) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		stopping := s.stopping
		s.mu.Unlock()
		if stopping {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("ServiceShutdown did not enter stopping state")
		}
		time.Sleep(time.Millisecond)
	}
}
