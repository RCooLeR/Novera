package terminal

import (
	"context"
	"encoding/base64"
	"errors"
)

// Read waits for a bounded output batch or an exit. The renderer asks for
// the next batch only after xterm consumes this one. No output is queued in
// Wails events, and a slow renderer applies backpressure all the way to the PTY.
func (s *Service) Read(ctx context.Context, id string) (Output, error) {
	s.mu.Lock()
	sess := s.sessions[id]
	if sess == nil && s.retired != nil && s.retired.id == id {
		sess = s.retired
	}
	s.mu.Unlock()
	if sess == nil {
		return Output{Exited: true, Code: -1}, nil
	}
	if !sess.reader.TryLock() {
		return Output{}, errors.New("terminal output read already in progress")
	}
	defer sess.reader.Unlock()

	var first []byte
	select {
	case <-ctx.Done():
		return Output{}, ctx.Err()
	case first = <-sess.output:
	case <-sess.done:
		// Once done closes, no new output can arrive. Prefer final buffered
		// bytes to the exit marker when both are ready.
		select {
		case first = <-sess.output:
		default:
			return sess.exit, nil
		}
	}
	batch := first
	for len(batch) <= terminalReadBytes-terminalOutputChunk {
		select {
		case next := <-sess.output:
			batch = append(batch, next...)
		default:
			return Output{Data: base64.StdEncoding.EncodeToString(batch)}, nil
		}
	}
	return Output{Data: base64.StdEncoding.EncodeToString(batch)}, nil
}
