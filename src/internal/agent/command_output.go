package agent

import (
	"fmt"
	"sync"
	"unicode/utf8"
)

// boundedCommandOutput accepts all writes so os/exec can drain both pipes, but
// keeps a fixed prefix and a trailing ring buffer for final diagnostics. It is safe for concurrent stdout/stderr copies.
type boundedCommandOutput struct {
	mu      sync.Mutex
	limit   int
	bytes   []byte
	total   int64
	omitted int64
	next    int
}

func newBoundedCommandOutput(limit int) *boundedCommandOutput {
	if limit <= 0 {
		limit = 1
	}
	return &boundedCommandOutput{limit: limit, bytes: make([]byte, 0, limit)}
}

func (w *boundedCommandOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.total += int64(len(p))
	prefix := w.limit / 2
	keep := min(w.limit-len(w.bytes), len(p))
	w.bytes = append(w.bytes, p[:keep]...)
	remaining := p[keep:]
	if len(remaining) > 0 {
		tail := w.bytes[prefix:]
		if len(remaining) >= len(tail) {
			copy(tail, remaining[len(remaining)-len(tail):])
			w.next = 0
		} else {
			n := copy(tail[w.next:], remaining)
			copy(tail, remaining[n:])
			w.next = (w.next + len(remaining)) % len(tail)
		}
	}
	w.omitted = w.total - int64(len(w.bytes))
	return len(p), nil
}

func (w *boundedCommandOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.omitted == 0 {
		return decodeCommandOutput(w.bytes)
	}
	head, tail := w.bytes[:w.limit/2], w.bytes[w.limit/2:]
	suffix := append(append(make([]byte, 0, len(tail)), tail[w.next:]...), tail[:w.next]...)
	// Do not mistake a UTF-8 character split by our own byte budget for
	// evidence that the entire command used the system code page.
	start, end := 0, len(head)
	for start < len(suffix) && start < utf8.UTFMax-1 && !utf8.RuneStart(suffix[start]) {
		start++
	}
	if !utf8.Valid(head) {
		for i := len(head) - 1; i >= 0 && i >= len(head)-utf8.UTFMax; i-- {
			if utf8.RuneStart(head[i]) {
				if !utf8.FullRune(head[i:]) {
					end = i
				}
				break
			}
		}
	}
	omitted := w.omitted
	if utf8.Valid(head[:end]) && utf8.Valid(suffix[start:]) {
		omitted += int64(len(head) - end + start)
		head, suffix = head[:end], suffix[start:]
	}
	return decodeCommandOutput(head) + fmt.Sprintf("\n(output truncated; %d bytes omitted)\n", omitted) + decodeCommandOutput(suffix)
}
