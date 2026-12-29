package workspace

import (
	"errors"
	"os"

	"novera/internal/paths"
)

// ErrUntrusted means that the current open folder has no session consent.
var ErrUntrusted = errors.New("trust this folder to enable process execution")

// TrustWorkspace grants consent only to the folder and generation shown by
// the native dialog. Package functions keep this capability off the bridge.
func TrustWorkspace(s *Service, root string, generation uint64) error {
	if s == nil || root == "" {
		return paths.ErrNoWorkspace
	}
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return err
	}
	// Stat the handle so Windows records the directory's file ID now, not
	// lazily by name after the directory may have been replaced.
	dir, err := os.Open(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrWorkspaceChanged
	}
	s.mu.Lock()
	s.trusted = info
	s.mu.Unlock()
	return nil
}

// TrustedRoot returns the active folder only while trusted in this session.
func TrustedRoot(s *Service) (string, error) {
	root, _, err := TrustedWorkspaceIdentity(s)
	return root, err
}

// TrustedWorkspaceIdentity pins a multi-command operation to one opening of
// the folder. Reopening even the same folder invalidates a pending launch.
func TrustedWorkspaceIdentity(s *Service) (string, uint64, error) {
	if s == nil {
		return "", 0, paths.ErrNoWorkspace
	}
	s.mu.RLock()
	root, generation, trusted := s.root, s.rootGeneration, s.trusted
	s.mu.RUnlock()
	if root == "" {
		return "", 0, paths.ErrNoWorkspace
	}
	if trusted == nil {
		return "", 0, ErrUntrusted
	}
	current, err := os.Lstat(root)
	if err != nil || !current.IsDir() || !os.SameFile(trusted, current) {
		return "", 0, ErrWorkspaceChanged
	}
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return "", 0, err
	}
	return root, generation, nil
}

// StartTrustedProcess excludes workspace transitions during the final check
// and process start. Callers wait for process completion outside this lock.
func StartTrustedProcess(s *Service, root string, generation uint64, start func() error) error {
	if s == nil {
		return paths.ErrNoWorkspace
	}
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	if err := s.validateWorkspaceSnapshot(root, generation); err != nil {
		return err
	}
	if _, err := TrustedRoot(s); err != nil {
		return err
	}
	return start()
}
