package terminal

import (
	"sync/atomic"
	"testing"

	pty "github.com/aymanbagabas/go-pty"
)

type closingPTY struct {
	pty.Pty
	entered chan struct{}
	finish  chan struct{}
	calls   atomic.Int32
}

func (p *closingPTY) Close() error {
	close(p.entered)
	<-p.finish
	return nil
}

func (p *closingPTY) Resize(int, int) error {
	p.calls.Add(1)
	return nil
}

func (p *closingPTY) Write(b []byte) (int, error) {
	p.calls.Add(1)
	return len(b), nil
}

func TestLateInputDuringConsoleClose(t *testing.T) {
	p := &closingPTY{entered: make(chan struct{}), finish: make(chan struct{})}
	sess := &session{id: "test", pty: p}
	s := New(nil)
	s.sessions[sess.id] = sess
	send := func() {
		t.Helper()
		if err := s.Resize(sess.id, 100, 40); err != nil {
			t.Error(err)
		}
		if err := s.Write(sess.id, "x"); err != nil {
			t.Error(err)
		}
	}
	send()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sess.closePTY()
	}()
	<-p.entered
	send()
	close(p.finish)
	<-done
	send()
	if got := p.calls.Load(); got != 2 {
		t.Fatalf("expected only the initial resize and write, got %d calls", got)
	}
}
