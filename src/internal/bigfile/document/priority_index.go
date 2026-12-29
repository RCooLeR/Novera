package document

import (
	"novera/internal/bigfile/lineindex"
	"novera/internal/bigfile/newlines"
)

const priorityIndexWindowSize = 4 * 1024 * 1024

// RequestPriorityIndex seeds approximate sparse anchors near the active viewport.
func (d *FileDocument) RequestPriorityIndex(offset int64) {
	if d == nil || d.isClosed() || d.idx.Done() || d.size == 0 {
		return
	}
	offset = d.ClampOffset(offset)
	d.priorityMu.Lock()
	if offset >= d.priorityWindowLo && offset < d.priorityWindowHi {
		d.priorityMu.Unlock()
		return
	}
	d.priorityMu.Unlock()
	d.startPriorityIndexWorker()
	coalescePriorityIndexRequest(d.priorityRequests, d.priorityDone, offset)
}

func (d *FileDocument) seedPriorityIndex(offset int64) {
	d.priorityMu.Lock()
	if d.idx.Done() {
		d.priorityMu.Unlock()
		return
	}

	start := offset - priorityIndexWindowSize/2
	if start < 0 {
		start = 0
	}
	end := start + priorityIndexWindowSize
	if end > d.size {
		end = d.size
	}
	if start >= end {
		d.priorityMu.Unlock()
		return
	}
	if offset >= d.priorityWindowLo && offset < d.priorityWindowHi {
		d.priorityMu.Unlock()
		return
	}
	d.priorityMu.Unlock()

	data, err := d.ReadRange(start, end)
	if err != nil || len(data) == 0 {
		return
	}

	lineNumber, ok := d.prioritySeedLine(start)
	if !ok {
		return
	}

	lineOffset := start
	if start > 0 {
		br, found := newlines.First(d.meta.Encoding, data, start, end >= d.size)
		if !found {
			return
		}
		consumed := br.End - start
		lineOffset = br.End
		data = data[consumed:]
		lineNumber++
	}

	if len(data) == 0 {
		return
	}
	if (lineNumber-1)%d.idx.EveryLines == 0 {
		d.idx.AddPriorityEntry(lineindex.Entry{Line: lineNumber, Offset: lineOffset})
	}

	currentLine := lineNumber
	scanner := newlines.New(d.meta.Encoding)
	scanner.Scan(data, lineOffset, func(br newlines.Break) bool {
		currentLine++
		if (currentLine-1)%d.idx.EveryLines == 0 {
			d.idx.AddPriorityEntry(lineindex.Entry{Line: currentLine, Offset: br.End})
		}
		return true
	})
	if end >= d.size {
		scanner.Finish(func(br newlines.Break) bool {
			currentLine++
			if (currentLine-1)%d.idx.EveryLines == 0 {
				d.idx.AddPriorityEntry(lineindex.Entry{Line: currentLine, Offset: br.End})
			}
			return true
		})
	}

	d.priorityMu.Lock()
	d.priorityWindowLo = start
	d.priorityWindowHi = end
	d.priorityMu.Unlock()
}

func (d *FileDocument) startPriorityIndexWorker() {
	d.priorityOnce.Do(func() {
		d.priorityWG.Go(func() {
			d.runPriorityIndexWorker()
		})
	})
}

func (d *FileDocument) runPriorityIndexWorker() {
	for {
		select {
		case <-d.priorityDone:
			return
		case offset := <-d.priorityRequests:
			var ok bool
			if offset, ok = latestPriorityIndexRequest(d.priorityRequests, d.priorityDone, offset); !ok {
				return
			}
			d.seedPriorityIndex(offset)
		}
	}
}

func coalescePriorityIndexRequest(requests chan int64, done <-chan struct{}, offset int64) {
	select {
	case <-done:
		return
	default:
	}

	select {
	case requests <- offset:
		return
	default:
	}

	select {
	case <-requests:
	default:
	}

	select {
	case requests <- offset:
	case <-done:
	default:
	}
}

func drainPriorityIndexRequests(requests chan int64) {
	for {
		select {
		case <-requests:
		default:
			return
		}
	}
}

func latestPriorityIndexRequest(requests <-chan int64, done <-chan struct{}, offset int64) (int64, bool) {
	for {
		select {
		case <-done:
			return offset, false
		case newer := <-requests:
			offset = newer
		default:
			return offset, true
		}
	}
}

func (d *FileDocument) prioritySeedLine(offset int64) (int64, bool) {
	if offset == 0 {
		return 1, true
	}
	entry, ok := d.idx.FloorOffsetEntry(offset)
	if !ok || abs64(offset-entry.Offset) > priorityIndexWindowSize {
		return 0, false
	}
	if entry.Offset == offset {
		return entry.Line, true
	}
	data, err := d.ReadRange(entry.Offset, offset)
	if err != nil {
		return 0, false
	}
	line := entry.Line
	scanner := newlines.New(d.meta.Encoding)
	scanner.Scan(data, entry.Offset, func(newlines.Break) bool {
		line++
		return true
	})
	return line, true
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
