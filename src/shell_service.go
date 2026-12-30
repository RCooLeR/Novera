package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"novera/internal/buildinfo"
	"novera/internal/nativedialog"
)

// Shell exposes host/OS interactions that require the running application
// instance (native dialogs, opening external resources). It is intentionally
// thin — file logic lives in the workspace service.
type Shell struct {
	unsavedResources atomic.Bool
	nativeClose      nativeCloseGate
}

const (
	nativeCloseRequestTimeout       = 5 * time.Second
	nativeCloseAuthorizationTimeout = 2 * time.Second
	nativeCloseReplayPasses         = 2
)

// nativeCloseGate is the native half of the close-decision handshake. The
// renderer's asynchronously mirrored dirty bit is deliberately not consulted:
// every fresh native close is cancelled until the renderer answers a nonce
// from its current Zustand snapshot. Only a matching clean answer or explicit
// confirmation in the native recovery dialog can grant a short quit replay.
type nativeCloseGate struct {
	mu                   sync.Mutex
	now                  func() time.Time
	newNonce             func() (string, error)
	requestTimeout       time.Duration
	authorizationTimeout time.Duration
	pendingNonce         string
	pendingUntil         time.Time
	pendingTimer         *time.Timer
	recoveryNonce        string
	showRecovery         func(string)
	authorizedUntil      time.Time
	authorizedPasses     uint8
}

type nativeCloseRequest struct {
	Nonce string `json:"nonce"`
}

type nativeCloseResolution uint8

const (
	nativeCloseStale nativeCloseResolution = iota
	nativeCloseBlocked
	nativeCloseAuthorized
)

func secureNativeCloseNonce() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func (g *nativeCloseGate) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *nativeCloseGate) requestTTL() time.Duration {
	if g.requestTimeout > 0 {
		return g.requestTimeout
	}
	return nativeCloseRequestTimeout
}

func (g *nativeCloseGate) authorizationTTL() time.Duration {
	if g.authorizationTimeout > 0 {
		return g.authorizationTimeout
	}
	return nativeCloseAuthorizationTimeout
}

func (g *nativeCloseGate) makeNonce() (string, error) {
	if g.newNonce != nil {
		return g.newNonce()
	}
	return secureNativeCloseNonce()
}

// requestClose returns true only while replaying a recently authorized close.
// A nil request means nonce creation failed; callers must still cancel the
// native close, but have nothing safe to send to the renderer.
func (g *nativeCloseGate) requestClose() (bool, *nativeCloseRequest) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.clock()
	if g.authorizedPasses > 0 && now.Before(g.authorizedUntil) {
		g.authorizedPasses--
		if g.authorizedPasses == 0 {
			g.authorizedUntil = time.Time{}
		}
		return true, nil
	}
	g.authorizedUntil = time.Time{}
	g.authorizedPasses = 0

	if g.recoveryNonce != "" || (g.pendingNonce != "" && (g.pendingTimer != nil || now.Before(g.pendingUntil))) {
		// The original native close is already cancelled and its renderer
		// decision is still in flight. Do not create duplicate responders.
		return false, nil
	}
	g.clearPendingLocked()

	nonce, err := g.makeNonce()
	if err != nil || nonce == "" {
		return false, nil
	}
	g.pendingNonce = nonce
	g.pendingUntil = now.Add(g.requestTTL())
	if g.showRecovery != nil {
		g.pendingTimer = time.AfterFunc(g.requestTTL(), func() { g.offerRecovery(nonce) })
	}
	return false, &nativeCloseRequest{Nonce: nonce}
}

func (g *nativeCloseGate) clearPendingLocked() {
	if g.pendingTimer != nil {
		g.pendingTimer.Stop()
		g.pendingTimer = nil
	}
	g.pendingNonce = ""
	g.pendingUntil = time.Time{}
}

// A timeout can only open a native prompt. Retire the renderer nonce first
// so even a late clean response cannot decide for the user.
func (g *nativeCloseGate) offerRecovery(nonce string) {
	g.mu.Lock()
	if nonce == "" || nonce != g.pendingNonce || g.clock().Before(g.pendingUntil) {
		g.mu.Unlock()
		return
	}
	g.clearPendingLocked()
	g.recoveryNonce = nonce
	g.mu.Unlock()
	g.showRecovery(nonce)
}

// Stop the response timer before the native edit review takes over.
// Late renderer responses and repeated close clicks cannot decide this prompt.
func (g *nativeCloseGate) holdForEditReview(nonce string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nonce == "" || nonce != g.pendingNonce || !g.clock().Before(g.pendingUntil) {
		return false
	}
	g.clearPendingLocked()
	g.recoveryNonce = nonce
	return true
}

func (g *nativeCloseGate) finishRecovery(nonce string, quit bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nonce == "" || nonce != g.recoveryNonce {
		return false
	}
	g.recoveryNonce = ""
	if quit {
		g.authorizeLocked(g.clock())
	}
	return quit
}

func (g *nativeCloseGate) resolve(nonce string, hasUnsavedResources bool) nativeCloseResolution {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.clock()
	if g.pendingNonce == "" || nonce == "" || nonce != g.pendingNonce || !now.Before(g.pendingUntil) {
		// A stale answer must not cancel a scheduled recovery prompt or
		// disturb a newer in-flight request.
		return nativeCloseStale
	}

	g.clearPendingLocked()
	if hasUnsavedResources {
		return nativeCloseBlocked
	}
	g.authorizeLocked(now)
	return nativeCloseAuthorized
}

func (g *nativeCloseGate) authorizeLocked(now time.Time) {
	g.authorizedUntil = now.Add(g.authorizationTTL())
	// App.Quit first traverses ShouldQuit, then App.cleanup closes the main
	// window and traverses WindowClosing. Bound the permit to those two native
	// gates as well as a short deadline so it cannot become a general bypass.
	g.authorizedPasses = nativeCloseReplayPasses
}

func (s *Shell) requestNativeClose() (bool, *nativeCloseRequest) {
	if s == nil {
		return false, nil
	}
	return s.nativeClose.requestClose()
}

func (s *Shell) resolveNativeClose(nonce string, hasUnsavedResources bool) nativeCloseResolution {
	if s == nil {
		return nativeCloseStale
	}
	return s.nativeClose.resolve(nonce, hasUnsavedResources)
}

// parseNativeCloseDecision accepts only the JSON shapes produced by the Wails
// event bridge. In particular, it never coerces strings/numbers to booleans.
func parseNativeCloseDecision(data any) (nonce string, hasUnsavedResources bool, ok bool) {
	if wrapped, wrappedOK := data.([]any); wrappedOK {
		if len(wrapped) != 1 {
			return "", false, false
		}
		return parseNativeCloseDecision(wrapped[0])
	}
	record, recordOK := data.(map[string]any)
	if !recordOK {
		return "", false, false
	}
	nonce, nonceOK := record["nonce"].(string)
	hasUnsavedResources, dirtyOK := record["hasUnsavedResources"].(bool)
	if !nonceOK || nonce == "" || !dirtyOK {
		return "", false, false
	}
	return nonce, hasUnsavedResources, true
}

// SetUnsavedResources mirrors the renderer's aggregate dirty-resource state
// for Windows session-end queries. Normal close authorization never trusts this
// asynchronous mirror; it uses the nonce-based live renderer handshake above.
func (s *Shell) SetUnsavedResources(unsaved bool) {
	s.unsavedResources.Store(unsaved)
}

func (s *Shell) hasUnsavedResources() bool {
	return s != nil && s.unsavedResources.Load()
}

// BuildInfo returns the canonical, non-secret identity embedded in the running
// executable so users and support can identify the exact build in About.
func (s *Shell) BuildInfo() buildinfo.Info {
	return buildinfo.Current()
}

// SelectFolder opens a native directory picker and returns the chosen absolute
// path. An empty string means the user cancelled.
func (s *Shell) SelectFolder() (string, error) {
	return nativedialog.Selection(application.Get().Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true).
		SetTitle("Open Folder").
		PromptForSingleSelection())
}

// SaveTextFile opens a native Save dialog seeded with suggestedName and writes
// content to the chosen path. Returns the path, or "" if the user cancelled.
func (s *Shell) SaveTextFile(suggestedName, content string) (string, error) {
	return saveNewTextExport(suggestedName, []byte(content), func(name, directory, message string) (string, error) {
		dialog := application.Get().Dialog.SaveFile()
		// Windows save dialogs display Title but ignore Message.
		dialog.SetOptions(&application.SaveFileDialogOptions{
			Filename: name, Directory: directory, Title: message, Message: message, CanCreateDirectories: true,
		})
		return dialog.PromptForSingleSelection()
	})
}

var errExportDestinationExists = errors.New("export destination exists, choose a new file name")

func saveNewTextExport(suggestedName string, content []byte, choose func(string, string, string) (string, error)) (string, error) {
	name, directory := suggestedName, ""
	message := "Export a new file (existing files are not replaced)"
	for attempt := 1; ; attempt++ {
		path, err := nativedialog.Selection(choose(name, directory, message))
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(path) == "" {
			return "", nil
		}
		if err := writeTextAtomic(path, content); err != nil {
			if !errors.Is(err, errExportDestinationExists) {
				return "", err
			}
			// A new explicit dialog decision is required after each collision.
			// Keep Cancel available and never turn overwrite confirmation into a write.
			ext := filepath.Ext(path)
			name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(filepath.Base(path), ext), attempt+1, ext)
			directory = filepath.Dir(path)
			message = "File was not replaced. Choose a new export name or Cancel."
			continue
		}
		return path, nil
	}
}

// Table and database exports are snapshots. Never overwrite an existing
// file, even if another writer creates the destination while we are saving.
func writeTextAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if _, err := os.Lstat(path); err == nil {
		return errExportDestinationExists
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, ".novera-export-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
		_ = os.Remove(tmp)
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	closed = true
	if err := publishNewExport(tmp, path); err != nil {
		if os.IsExist(err) {
			return errExportDestinationExists
		}
		return err
	}
	return syncExportDirectory(dir, path)
}

// OpenExternal is Novera's link handler. Its allowlist applies to calls
// through this service. Wails also exposes its own Browser.OpenURL runtime
// primitive, so keep untrusted content out of the renderer's execution context.
func (s *Shell) OpenExternal(target string) error {
	target = strings.TrimSpace(target)
	if strings.HasPrefix(target, "\\\\") || strings.HasPrefix(target, "//") {
		return fmt.Errorf("refusing to open UNC path")
	}
	u, err := url.Parse(target)
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return application.Get().Browser.OpenURL(target)
	case "mailto":
		// Rebuild the mailto from scratch with only safe headers so params like
		// attach/attachment (which some legacy handlers honour to pre-attach a
		// local file) can't ride along.
		return application.Get().Browser.OpenURL(safeMailto(u))
	default:
		return fmt.Errorf("refusing to open scheme %q", u.Scheme)
	}
}

// safeMailto reconstructs a mailto: URL keeping only the recipient(s) and an
// allowlist of headers (subject, body, cc, bcc); every other parameter —
// notably attach/attachment — is dropped.
func safeMailto(u *url.URL) string {
	out := &url.URL{Scheme: "mailto", Opaque: u.Opaque}
	in := u.Query()
	safe := url.Values{}
	for _, k := range []string{"subject", "body", "cc", "bcc"} {
		if v := in.Get(k); v != "" {
			safe.Set(k, v)
		}
	}
	if enc := safe.Encode(); enc != "" {
		out.RawQuery = strings.ReplaceAll(enc, "+", "%20")
	}
	return out.String()
}
