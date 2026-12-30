package lineindex

const (
	defaultEveryLines       int64 = 4096
	MaxIndexEntries               = 250_000
	maxPriorityIndexEntries       = 4096
)

// Keep some of the same fixed anchor budget for line starts spaced by
// bytes. Long records then need far less scanning between stride anchors.
func byteStrideForSize(size int64) int64 {
	const budget = MaxIndexEntries * 9 / 10
	return max(512<<10, 1+(size-1)/budget)
}

func NewForSize(size int64) *Index {
	idx := New(EveryLinesForSize(size))
	idx.byteStride = byteStrideForSize(size)
	return idx
}

// EveryLinesForSize returns a sparse-index stride sized to keep anchor counts
// predictable for huge short-line files while preserving the historical default
// for ordinary files.
func EveryLinesForSize(sizeBytes int64) int64 {
	if sizeBytes <= 0 {
		return defaultEveryLines
	}
	// A file made entirely of one-byte LF records is the actual worst case.
	// Reserve space for the mandatory first line and every byte anchor.
	anchorBudget := int64(MaxIndexEntries-1) - sizeBytes/byteStrideForSize(sizeBytes)
	minEvery := sizeBytes / anchorBudget
	if sizeBytes%anchorBudget != 0 {
		minEvery++
	}
	if minEvery <= defaultEveryLines {
		return defaultEveryLines
	}
	return nextPowerOfTwo(minEvery)
}

func nextPowerOfTwo(value int64) int64 {
	if value <= 1 {
		return 1
	}
	pow := int64(1)
	for pow < value && pow > 0 {
		pow <<= 1
	}
	if pow <= 0 {
		return value
	}
	return pow
}
