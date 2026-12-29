package bigfile

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"novera/internal/bigfile/regexutil"
	"novera/internal/bigfile/search"
	"novera/internal/bigfile/session"
)

const harvestRegexMatchWindow = 1 << 20

var harvestSaveDialog = saveDialog

// HarvestMatchesViaDialog runs a regex over the whole file and writes every
// match, one per line, to a chosen file — e.g. extract every email or id.
func (s *FileService) HarvestMatchesViaDialog(fileID, pattern string, caseInsensitive bool) (TransformResult, error) {
	if err := validateServiceSearchQuery(pattern, true); err != nil {
		return TransformResult{}, err
	}
	f, ok := s.reg.Get(fileID)
	if !ok {
		return TransformResult{}, fmt.Errorf("unknown file id %q", fileID)
	}
	// A native dialog can re-enter shutdown, which waits for all leases.
	generation := f.Generation
	meta := f.Doc.Metadata()
	f.Release()
	if meta.EncodingOverride != "" {
		return TransformResult{}, errViewerEncodingOverride
	}
	enc := meta.Encoding
	if strings.TrimSpace(pattern) == "" {
		return TransformResult{}, errors.New("enter a regex pattern")
	}
	if !(enc == "" || strings.EqualFold(enc, "UTF-8")) {
		return TransformResult{}, fmt.Errorf("regex harvest needs a UTF-8 file (this file is %s)", enc)
	}
	re, _, err := regexutil.CompileBounded([]byte(pattern), caseInsensitive, harvestRegexMatchWindow)
	if err != nil {
		return TransformResult{}, err
	}
	dst, err := harvestSaveDialog("Save extracted matches as", "matches.txt")
	if err != nil || strings.TrimSpace(dst) == "" {
		return TransformResult{}, err
	}
	return s.withFileJob(fileID, "Harvest regex matches", func(ctx context.Context, progress func(int64, string)) (TransformResult, error) {
		current, ok := s.reg.Get(fileID)
		if !ok {
			return TransformResult{}, ErrOutputSourceChanged
		}
		defer current.Release()
		if current.Generation != generation {
			return TransformResult{}, ErrOutputSourceChanged
		}
		return s.harvestMatchesToPath(ctx, current, re, caseInsensitive, dst, progress)
	})
}

func (s *FileService) harvestMatchesToPath(ctx context.Context, f *session.File, re *regexp.Regexp, caseInsensitive bool, dst string, progress func(int64, string)) (TransformResult, error) {
	if f == nil || f.Doc == nil {
		return TransformResult{}, errors.New("source file is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := regexutil.ValidateCompiledBounded(re, harvestRegexMatchWindow); err != nil {
		return TransformResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return TransformResult{}, err
	}
	if err := checkDataTarget(ctx, f.Path, dst); err != nil {
		return TransformResult{}, err
	}
	report := func(done int64, note string) {
		if progress != nil {
			progress(done, note)
		}
	}
	expected, err := captureDocumentSourceExpectation(ctx, f.Doc, f.Path, func(n, _ int64) { report(n, "bytes verified") })
	if err != nil {
		return TransformResult{}, err
	}
	verified, err := newVerifiedDocumentReader(ctx, expected, f.Doc)
	if err != nil {
		return TransformResult{}, err
	}

	var count int64
	_, err = writeDataOutput(ctx, f.Doc, f.Path, dst, func(out io.Writer) error {
		bw := bufio.NewWriterSize(out, 1<<20)
		if err := search.FindRegexp(ctx, verified, re, search.RegexOptions{
			CaseInsensitive: caseInsensitive,
			MaxMatchWindow:  harvestRegexMatchWindow,
			Progress: func(p search.Progress) {
				report(expected.size+p.BytesProcessed, fmt.Sprintf("total bytes processed · %d matches written", count))
			},
		}, func(m search.Match) error {
			if m.Length < 0 || m.Length > harvestRegexMatchWindow {
				return fmt.Errorf("regex match length %d is outside 0..%d", m.Length, harvestRegexMatchWindow)
			}
			match := make([]byte, m.Length)
			if len(match) > 0 {
				n, readErr := verified.ReadAt(match, m.Offset)
				if readErr != nil && !errors.Is(readErr, io.EOF) {
					return readErr
				}
				if n != len(match) {
					return io.ErrUnexpectedEOF
				}
			}
			if _, writeErr := bw.Write(flattenHarvestMatchNewlines(match)); writeErr != nil {
				return writeErr
			}
			count++
			return bw.WriteByte('\n')
		}); err != nil {
			return err
		}
		return bw.Flush()
	}, func(validateCtx context.Context) error {
		return expected.validateContext(validateCtx, f.Doc, func(n, _ int64) { report(2*expected.size+n, "bytes processed · reverifying") })
	})
	if err != nil {
		return TransformResult{}, err
	}
	return TransformResult{OutputPath: dst, RecordsWritten: count, Note: fmt.Sprintf("%d matches", count)}, nil
}

func flattenHarvestMatchNewlines(match []byte) []byte {
	write := 0
	for read := 0; read < len(match); read++ {
		switch match[read] {
		case '\r':
			match[write] = ' '
			write++
			if read+1 < len(match) && match[read+1] == '\n' {
				read++
			}
		case '\n':
			match[write] = ' '
			write++
		default:
			match[write] = match[read]
			write++
		}
	}
	return match[:write]
}
