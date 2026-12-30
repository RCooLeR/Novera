// Package terminal is the Wails service backing the integrated terminal. It
// runs a real interactive shell on a pseudo-terminal (ConPTY on Windows, a
// unix PTY elsewhere) and streams output to the frontend on demand.
// Output is base64-encoded so a chunk boundary that splits a multi-byte rune
// can never corrupt the stream.
package terminal

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/wailsapp/wails/v3/pkg/application"
	"novera/internal/workspace"
)

var (
	errServiceStopping   = errors.New("terminal service is shutting down")
	errStartDrainTimeout = errors.New("terminal shutdown timed out waiting for pending starts")
	errTerminalWait      = errors.New("terminal shell did not exit after closing the console")
	errTerminalDrain     = errors.New("terminal console did not finish closing")
)

const (
	terminalStartDrainTimeout = 5 * time.Second
	terminalCloseGrace        = 1500 * time.Millisecond
	terminalOutputDrain       = 2 * time.Second
	terminalOutputChunk       = 16 * 1024
	terminalOutputQueue       = 16
	terminalReadBytes         = 64 * 1024
	maxTerminalDimension      = 4096
	maxTerminalInput          = 1024 * 1024
)

// Output is either one bounded batch of base64-encoded PTY bytes or the
// final exit after all retained bytes have been read.
type Output struct {
	Data      string `json:"data"`
	Exited    bool   `json:"exited"`
	Code      int    `json:"code"`
	Signaled  bool   `json:"signaled"`
	Truncated bool   `json:"truncated"`
}

type session struct {
	id       string
	pty      pty.Pty
	ptyMu    sync.Mutex // serializes Resize with the start of native handle shutdown
	closing  bool
	cmd      *pty.Cmd
	tree     *terminalProcessTree
	stopOnce sync.Once
	stop     chan struct{}
	done     chan struct{}
	closeErr error // written by runSession before closing done

	output      chan []byte
	abortOutput chan struct{}
	reader      sync.Mutex
	exit        Output // published by closing done
}

// Service is the bound Wails terminal service.
type Service struct {
	mu            sync.Mutex
	ws            *workspace.Service
	sessions      map[string]*session
	retired       *session
	rendererEpoch float64
	seq           int
	stopping      bool
	pendingStarts int
	startsDrained chan struct{}

	// startDrainTimeout is a test seam; zero uses the production deadline.
	startDrainTimeout time.Duration
	beforeRootCheck   func()

	// beforeStartCommit is a deterministic test seam reached only after a
	// process has started and its process tree is owned, but before it can be
	// published in sessions. Production leaves it nil.
	beforeStartCommit func(*session)
}

// New constructs the terminal service.
func New(ws *workspace.Service) *Service {
	return &Service{ws: ws, sessions: map[string]*session{}}
}

// RegisterRendererAttachment retires a terminal from the old renderer even
// when the new renderer never opens its terminal panel.
func RegisterRendererAttachment(app *application.App, service *Service) {
	app.Event.On("term:renderer-ready", func(event *application.CustomEvent) {
		if event == nil || event.Sender != "main" {
			return
		}
		data := event.Data
		if wrapped, ok := data.([]any); ok && len(wrapped) == 1 {
			data = wrapped[0]
		}
		token, ok := data.(string)
		if !ok || len(token) > 32 {
			return
		}
		epoch, err := strconv.ParseFloat(token, 64)
		if err != nil || math.IsNaN(epoch) || math.IsInf(epoch, 0) || epoch <= 0 || !service.attachRenderer(epoch) {
			return
		}
		app.Event.Emit("term:renderer-attached", token)
	})
}

func (s *Service) attachRenderer(epoch float64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || epoch < s.rendererEpoch {
		return false
	}
	if epoch > s.rendererEpoch {
		s.rendererEpoch = epoch
		s.retired = nil
		for _, sess := range s.sessions {
			sess.requestStop()
		}
	}
	return true
}

// Start launches a shell on a new pseudo-terminal sized to cols×rows and returns
// the session id. Read returns output for that session.
func (s *Service) Start(cols, rows int) (string, error) {
	epoch, err := s.reserveStart()
	if err != nil {
		return "", err
	}
	// Keep the reservation until every failure path has closed the PTY and, if
	// a process was created, killed and reaped it. ServiceShutdown waits on this
	// count before returning.
	defer s.finishStart()

	if s.beforeRootCheck != nil {
		s.beforeRootCheck()
	}
	root, generation, err := workspace.TrustedWorkspaceIdentity(s.ws)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", fmt.Errorf("terminal workspace root: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("terminal workspace root is not a directory")
	}
	if s.isStopping() {
		return "", errServiceStopping
	}
	if err := s.closePrevious(); err != nil {
		return "", err
	}
	p, err := pty.New()
	if err != nil {
		return "", err
	}
	if cols > 0 && rows > 0 {
		_ = p.Resize(min(cols, maxTerminalDimension), min(rows, maxTerminalDimension))
	}
	name, args := defaultShell()
	cmd := p.Command(name, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	prepareTerminalCommand(cmd)
	if s.isStopping() {
		_ = p.Close()
		return "", errServiceStopping
	}
	if err := workspace.StartTrustedProcess(s.ws, root, generation, cmd.Start); err != nil {
		_ = p.Close()
		return "", err
	}
	tree, err := ownTerminalProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = p.Close()
		_ = cmd.Wait()
		return "", fmt.Errorf("terminal process-tree ownership: %w", err)
	}

	sess := &session{
		pty: p, cmd: cmd, tree: tree,
		stop: make(chan struct{}), done: make(chan struct{}),
		output: make(chan []byte, terminalOutputQueue), abortOutput: make(chan struct{}),
	}
	if s.beforeStartCommit != nil {
		s.beforeStartCommit(sess)
	}

	s.mu.Lock()
	if s.stopping || s.rendererEpoch != epoch {
		err := errors.New("terminal renderer changed during start")
		if s.stopping {
			err = errServiceStopping
		}
		s.mu.Unlock()
		// This process was never visible. Close it before releasing Start's reservation.
		sess.requestStop()
		s.runSession(sess)
		return "", errors.Join(err, sess.closeErr)
	}
	s.seq++
	id := fmt.Sprintf("term-%d", s.seq)
	sess.id = id
	s.sessions[id] = sess
	s.retired = nil
	s.mu.Unlock()

	go s.runSession(sess)

	return id, nil
}

// ServiceShutdown permanently closes the start gate and tears down every live
// session. It waits a bounded interval for already-reserved starts to finish
// their own cleanup so an OS-level root/PTY/process call cannot hang application
// shutdown indefinitely.
func (s *Service) ServiceShutdown() error {
	s.mu.Lock()
	s.stopping = true
	s.retired = nil
	live := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		live = append(live, sess)
	}
	drained := s.startsDrained
	drainTimeout := s.startDrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = terminalStartDrainTimeout
	}
	s.mu.Unlock()
	for _, sess := range live {
		sess.requestStop()
	}
	var closeErr error
	for _, sess := range live {
		<-sess.done
		closeErr = errors.Join(closeErr, sess.closeErr)
	}
	if drained == nil {
		return closeErr
	}
	timer := time.NewTimer(drainTimeout)
	defer timer.Stop()
	select {
	case <-drained:
		return closeErr
	case <-timer.C:
		// Avoid reporting a timeout if the final cleanup raced the timer.
		s.mu.Lock()
		pending := s.pendingStarts
		s.mu.Unlock()
		if pending == 0 {
			return closeErr
		}
		return errors.Join(closeErr, fmt.Errorf("%w: %d start(s) still cleaning up", errStartDrainTimeout, pending))
	}
}

// reserveStart establishes a shutdown-visible reservation before Start reads
// the workspace root or allocates OS resources. Once stopping is set it is
// permanent: a late renderer call can never reopen the service lifecycle.
func (s *Service) reserveStart() (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return 0, errServiceStopping
	}
	if s.pendingStarts != 0 {
		return 0, errors.New("terminal start is already in progress")
	}
	s.startsDrained = make(chan struct{})
	s.pendingStarts++
	return s.rendererEpoch, nil
}

func (s *Service) closePrevious() error {
	s.mu.Lock()
	var previous *session
	for _, sess := range s.sessions {
		previous = sess
		break
	}
	s.mu.Unlock()
	if previous == nil {
		return nil
	}
	return s.Close(previous.id)
}

func (s *Service) finishStart() {
	s.mu.Lock()
	s.pendingStarts--
	if s.pendingStarts < 0 {
		// This is an internal invariant, not renderer input. Keep a broken
		// lifecycle from letting shutdown proceed under a false count.
		s.mu.Unlock()
		panic("terminal: negative pending start count")
	}
	if s.pendingStarts == 0 && s.startsDrained != nil {
		close(s.startsDrained)
		s.startsDrained = nil
	}
	s.mu.Unlock()
}

func (s *Service) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

// Write sends user input (keystrokes) to the session's shell. An unknown id is
// treated as an already-closed session (no-op, nil error) — the same contract as
// Resize and Close — so a late keystroke racing a restart isn't a hard error.
func (s *Service) Write(id, data string) error {
	sess := s.get(id)
	if sess == nil {
		return nil
	}
	if len(data) > maxTerminalInput {
		return errors.New("terminal input exceeds 1 MiB")
	}
	sess.ptyMu.Lock()
	closing := sess.closing
	sess.ptyMu.Unlock()
	if closing {
		return nil
	}
	// Write uses the input pipe. Close must be able to interrupt a blocked
	// write, so never hold the console handle lock across pipe I/O.
	_, err := sess.pty.Write([]byte(data))
	return err
}

// Resize updates the pseudo-terminal dimensions.
func (s *Service) Resize(id string, cols, rows int) error {
	sess := s.get(id)
	if sess == nil {
		return nil
	}
	if cols <= 0 || rows <= 0 {
		return nil
	}
	sess.ptyMu.Lock()
	defer sess.ptyMu.Unlock()
	if sess.closing {
		return nil
	}
	return sess.pty.Resize(min(cols, maxTerminalDimension), min(rows, maxTerminalDimension))
}

func (sess *session) closePTY() {
	sess.ptyMu.Lock()
	sess.closing = true
	sess.ptyMu.Unlock()
	_ = sess.pty.Close()
}

// Close terminates a session (UI-initiated). The UI already knows it closed
// the panel and can cancel its outstanding Read.
func (s *Service) Close(id string) error {
	sess := s.get(id)
	if sess == nil {
		return nil
	}
	sess.requestStop()
	<-sess.done
	return sess.closeErr
}

func (sess *session) requestStop() {
	sess.stopOnce.Do(func() { close(sess.stop) })
}

// A process exit is independent of PTY EOF. In particular ConPTY can keep its
// output pipe open after the shell exits, so wait and drain concurrently.
func (s *Service) runSession(sess *session) {
	defer close(sess.done)
	defer sess.tree.close()
	readerDone := make(chan struct{})
	go func(done chan<- struct{}) {
		s.readLoop(sess)
		close(done)
	}(readerDone)
	processDone := make(chan error, 1)
	go func() { processDone <- sess.cmd.Wait() }()

	var waitErr error
	waited := false
	select {
	case waitErr = <-processDone:
		waited = true
	case <-sess.stop:
	case <-readerDone:
	}
	// Keep the reader active while closing ConPTY. Older Windows versions
	// can block ClosePseudoConsole until the final output has been consumed.
	ptyClosed := make(chan struct{})
	go func(done chan<- struct{}) {
		defer close(done)
		sess.closePTY()
	}(ptyClosed)
	if !waited {
		select {
		case waitErr = <-processDone:
		case <-time.After(terminalCloseGrace):
			// Use the OS process handle for the shell only. An independent GUI
			// program launched from this shell should still be able to save work.
			_ = sess.cmd.Process.Kill()
			select {
			case waitErr = <-processDone:
			case <-time.After(terminalCloseGrace):
				waitErr = errTerminalWait
				sess.closeErr = waitErr
			}
		}
	}
	drain := time.NewTimer(terminalOutputDrain)
	defer drain.Stop()
	for readerDone != nil || ptyClosed != nil {
		select {
		case <-readerDone:
			readerDone = nil
		case <-ptyClosed:
			ptyClosed = nil
		case <-drain.C:
			sess.closeErr = errors.Join(sess.closeErr, errTerminalDrain)
			close(sess.abortOutput)
			sess.exit.Truncated = true
			readerDone, ptyClosed = nil, nil
		}
	}
	sess.exit.Exited = true
	sess.exit.Code, sess.exit.Signaled = exitInfo(waitErr)
	s.retire(sess)
}

// exitInfo derives the process exit code (and whether it was signalled) from a
// cmd.Wait() error. A nil error is a clean exit (code 0); ExitCode() returns -1
// when the process was terminated by a signal.
func exitInfo(waitErr error) (code int, signaled bool) {
	if waitErr == nil {
		return 0, false
	}
	if ee, ok := errors.AsType[*exec.ExitError](waitErr); ok && ee.ProcessState != nil {
		code = ee.ProcessState.ExitCode()
		return code, code == -1
	}
	return -1, false
}

func (s *Service) readLoop(sess *session) {
	buf := make([]byte, terminalOutputChunk)
	for {
		n, err := sess.pty.Read(buf)
		if n > 0 {
			// Stop queuing when closing. Keep reading so ConPTY can drain and
			// ClosePseudoConsole can return even without a renderer.
			select {
			case <-sess.stop:
			case <-sess.abortOutput:
			default:
				chunk := append([]byte(nil), buf[:n]...)
				select {
				case sess.output <- chunk:
				case <-sess.stop:
				case <-sess.abortOutput:
				}
			}
		}
		if err != nil {
			break
		}
	}
}

func (s *Service) get(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (s *Service) retire(sess *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sess.id)
	select {
	case <-sess.stop:
	default:
		// A natural exit may happen before the renderer asks for the final
		// bytes. Retain at most one bounded queue until the next Start.
		s.retired = sess
	}
}

// defaultShell returns an ABSOLUTE shell path. ConPTY resolves a bare name
// relative to the cwd, so we must resolve via PATH (LookPath) and fall back to
// known absolute locations — otherwise starting a session in a workspace dir
// that has no powershell.exe fails.
func defaultShell() (string, []string) {
	if runtime.GOOS == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, nil
			}
		}
		if root := os.Getenv("SystemRoot"); root != "" {
			ps := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
			if _, err := os.Stat(ps); err == nil {
				return ps, nil
			}
		}
		if comspec := os.Getenv("ComSpec"); comspec != "" {
			return comspec, nil
		}
		return `C:\Windows\System32\cmd.exe`, nil
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh, nil
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p, nil
	}
	return "/bin/sh", nil
}
