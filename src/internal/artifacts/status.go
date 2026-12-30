package artifacts

import (
	"errors"
	"os"
	"strings"
	"time"

	"novera/internal/paths"
)

var (
	ErrStatusScanBusy   = errors.New("artifact status scan is already in progress")
	ErrStatusScanBudget = errors.New("artifact status scan exceeded its safety budget; freshness is unknown")
)

const (
	maxStatusProbes   = 2048
	maxStatusScanTime = 500 * time.Millisecond
)

// Each read owns the decoded registry. Release the mutation lock before
// inspecting content files, which can be on slow or disconnected volumes.
func (s *Service) loadForStatus() ([]Artifact, *artifactStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := &artifactStatus{
		ws: s.ws, root: s.ws.Root(), files: make(map[string]fileStatus),
		deadline: time.Now().Add(maxStatusScanTime), probesRemaining: maxStatusProbes,
	}
	list, err := s.load()
	if err == nil && status.changed() {
		err = ErrRegistryConcurrentChange
	}
	return list, status, err
}

type artifactStatus struct {
	ws              Workspace
	root            string
	files           map[string]fileStatus
	deadline        time.Time
	probesRemaining int
}

type fileStatus struct {
	modified int64
	exists   bool
}

func (s *artifactStatus) changed() bool { return s.ws.Root() != s.root }

func (s *artifactStatus) lookup(path string) (fileStatus, error) {
	if time.Now().After(s.deadline) {
		return fileStatus{}, ErrStatusScanBudget
	}
	if cached, ok := s.files[path]; ok {
		return cached, nil
	}
	if s.probesRemaining <= 0 {
		return fileStatus{}, ErrStatusScanBudget
	}
	if err := validateArtifactPath(path); err != nil {
		return fileStatus{}, err
	}
	s.probesRemaining--
	var result fileStatus
	if abs, err := paths.Resolve(s.root, path); err == nil {
		if info, err := os.Stat(abs); err == nil {
			result = fileStatus{modified: info.ModTime().UnixMilli(), exists: true}
		}
	}
	s.files[path] = result
	if time.Now().After(s.deadline) {
		return fileStatus{}, ErrStatusScanBudget
	}
	return result, nil
}

func (s *artifactStatus) inspect(a *Artifact) error {
	if s.changed() {
		return ErrRegistryConcurrentChange
	}
	output, err := s.lookup(a.Path)
	if err != nil {
		return err
	}
	a.Stale, a.Missing = false, !output.exists
	if output.exists {
		for _, source := range a.Sources {
			if s.changed() {
				return ErrRegistryConcurrentChange
			}
			input, err := s.lookup(strings.TrimSpace(source))
			if err != nil {
				return err
			}
			if input.exists && input.modified > output.modified {
				a.Stale = true
				break
			}
		}
	}
	if s.changed() {
		return ErrRegistryConcurrentChange
	}
	return nil
}
