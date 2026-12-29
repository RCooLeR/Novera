package artifacts

import (
	"os"
	"strings"

	"novera/internal/paths"
)

// Each read owns the decoded registry. Release the mutation lock before
// inspecting content files, which can be on slow or disconnected volumes.
func (s *Service) loadForStatus() ([]Artifact, *artifactStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := &artifactStatus{ws: s.ws, root: s.ws.Root(), files: make(map[string]fileStatus)}
	list, err := s.load()
	if err == nil && status.changed() {
		err = ErrRegistryConcurrentChange
	}
	return list, status, err
}

type artifactStatus struct {
	ws    Workspace
	root  string
	files map[string]fileStatus
}

type fileStatus struct {
	modified int64
	exists   bool
}

func (s *artifactStatus) changed() bool { return s.ws.Root() != s.root }

func (s *artifactStatus) lookup(path string) fileStatus {
	if cached, ok := s.files[path]; ok {
		return cached
	}
	var result fileStatus
	if abs, err := paths.Resolve(s.root, path); err == nil {
		if info, err := os.Stat(abs); err == nil {
			result = fileStatus{modified: info.ModTime().UnixMilli(), exists: true}
		}
	}
	s.files[path] = result
	return result
}

func (s *artifactStatus) inspect(a *Artifact) error {
	if s.changed() {
		return ErrRegistryConcurrentChange
	}
	output := s.lookup(a.Path)
	a.Stale, a.Missing = false, !output.exists
	if output.exists {
		for _, source := range a.Sources {
			if s.changed() {
				return ErrRegistryConcurrentChange
			}
			input := s.lookup(strings.TrimSpace(source))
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
