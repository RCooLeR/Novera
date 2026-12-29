package agent

import (
	"errors"
	"regexp"
)

// The initial task uses the empty ID. Subsequent IDs are opaque renderer
// handles. Keep one running lease and one shared byte-limited undo journal.
const maxSessionTasks = 8

var (
	validTaskID    = regexp.MustCompile("^[a-zA-Z0-9_-]{0,64}$")
	errTaskChanged = errors.New("the selected task changed")
)

// SelectTask parks the current transcript and restores only the requested
// one. This deliberately refuses switching during an approval or stream.
func (s *Service) SelectTask(current, next string) error {
	if !validTaskID.MatchString(next) {
		return errors.New("invalid task ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shuttingDown {
		return ErrAgentShuttingDown
	}
	if s.taskID != current {
		return errTaskChanged
	}
	if s.transitionToken != "" || s.startAttempts != 0 || len(s.runs) != 0 {
		return errors.New("wait for the active task or folder change to finish")
	}
	if current == next {
		return nil
	}
	if s.pausedTasks == nil {
		s.pausedTasks = make(map[string][]wireMsg)
	}
	session, exists := s.pausedTasks[next]
	if !exists && len(s.session) > 0 && len(s.pausedTasks) >= maxSessionTasks-1 {
		return errors.New("clear a task before creating another")
	}
	delete(s.pausedTasks, next)
	if len(s.session) != 0 {
		s.pausedTasks[current] = s.session
	}
	s.session = session
	s.sessionID++
	s.taskID = next
	if s.rollback != nil {
		s.rollback.selectTask(next)
	}
	return nil
}

func (j *rollbackJournal) selectTask(taskID string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.taskID = taskID
}

func (j *rollbackJournal) reset() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.taskID = ""
	j.entries = nil
}
