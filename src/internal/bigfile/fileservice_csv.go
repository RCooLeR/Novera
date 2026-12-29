package bigfile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"

	"novera/internal/bigfile/document"
	"novera/internal/bigfile/encodingx"
	"novera/internal/bigfile/fileio"
	"novera/internal/bigfile/plugins/csv"
	"novera/internal/bigfile/session"
	"novera/internal/nativedialog"
)

const (
	csvSampleBytes        int64 = 2 << 20 // raw source bytes for inspect/schema/preview
	csvSampleDecodedBytes int64 = 3 * csvSampleBytes

	csvGridDefaultRawBytes = 128 * 1024
	csvGridMaxRawBytes     = maxCSVGridBytes
	csvGridMaxRows         = 500
	csvGridMaxColumns      = 256
	csvGridMaxCells        = 10_000
)

var (
	ErrCSVTransformEncodingUnsupported = errors.New("CSV transform source encoding is unsupported")
	ErrCSVSourceGenerationRequired     = errors.New("CSV source generation is required")
)

// delimiterRune parses a delimiter string ("," ";" "|" or a tab) to a rune.
func delimiterRune(s string) rune {
	switch s {
	case "", "comma":
		return ','
	case "\t", "\\t", "tab":
		return '\t'
	case "semicolon":
		return ';'
	case "pipe":
		return '|'
	case "space":
		return ' '
	}
	r, size := utf8.DecodeRuneInString(s)
	if (r == utf8.RuneError && size == 1) || size != len(s) {
		// Zero means "use comma" in the CSV engines. Return an explicitly
		// invalid nonzero rune so malformed/multi-rune requests fail closed.
		return utf8.RuneError
	}
	if size == 0 {
		return ','
	}
	return r
}

func delimiterString(r rune) string {
	if r == 0 {
		return ","
	}
	return string(r)
}

func parseCSVDelimiter(value string) (rune, error) {
	delimiter := delimiterRune(value)
	if err := csv.ValidateDelimiter(delimiter); err != nil {
		return 0, err
	}
	return delimiter, nil
}

type leasedSampleReader struct {
	io.Reader
	release func()
}

func (r *leasedSampleReader) Close() error {
	if r != nil && r.release != nil {
		r.release()
		r.release = nil
	}
	return nil
}

func (s *FileService) csvSampleReader(fileID string) (io.ReadCloser, string, error) {
	f, ok := s.reg.Get(fileID)
	if !ok {
		return nil, "", fmt.Errorf("unknown file id %q", fileID)
	}
	n := f.Doc.Size()
	// CSV samplers need one byte beyond their advertised payload budget to
	// distinguish an exact-size source from truncation and avoid accepting a
	// record cut at the sample boundary.
	if n > csvSampleBytes+1 {
		n = csvSampleBytes + 1
	}
	return &leasedSampleReader{Reader: io.NewSectionReader(f.Doc, 0, n), release: f.Release}, f.Path, nil
}

type csvDecodedSample struct {
	data       []byte
	encoding   string
	truncated  bool
	generation uint64
}

func (s *FileService) csvSample(fileID string) (csvDecodedSample, error) {
	f, ok := s.reg.Get(fileID)
	if !ok {
		return csvDecodedSample{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if f.HasStagedEdits() {
		return csvDecodedSample{}, errStagedDataSource
	}
	meta := f.Doc.Metadata()
	if meta.EncodingRequiresConfirmation {
		return csvDecodedSample{}, fmt.Errorf("%w: %s", encodingx.ErrEncodingConfirmationRequired, meta.Encoding)
	}
	if err := f.Doc.ValidateUnchanged(); err != nil {
		return csvDecodedSample{}, err
	}
	decoded, err := csv.DecodeSourceWindow(context.Background(), io.NewSectionReader(f.Doc, 0, f.Doc.Size()), csv.DecodeWindowOptions{
		Encoding:        meta.Encoding,
		AtBOF:           true,
		MaxRawBytes:     csvSampleBytes,
		MaxDecodedBytes: csvSampleDecodedBytes,
	})
	if err != nil {
		return csvDecodedSample{}, err
	}
	if err := f.Doc.ValidateUnchanged(); err != nil {
		return csvDecodedSample{}, err
	}
	return csvDecodedSample{
		data: decoded.Data, encoding: meta.Encoding, truncated: decoded.Truncated, generation: f.Generation,
	}, nil
}

func prepareCSVSample(ctx context.Context, sample csvDecodedSample, delimiter rune) ([]byte, []string, error) {
	data, omitted, err := csv.CompleteRecordPrefix(ctx, sample.data, delimiter, csvSampleDecodedBytes, sample.truncated)
	if err != nil {
		return nil, nil, err
	}
	warnings := csvSampleWarnings(sample)
	if omitted {
		if len(data) == 0 && len(sample.data) > 0 {
			return nil, nil, fmt.Errorf("the first CSV logical record exceeds the %d-byte raw preview budget", csvSampleBytes)
		}
		warnings = append(warnings, "trailing partial logical record omitted from the bounded sample")
	}
	return data, warnings, nil
}

func csvSampleWarnings(sample csvDecodedSample) []string {
	if !sample.truncated {
		return nil
	}
	return []string{fmt.Sprintf("source sample limited to %d raw bytes and decoded as %s", csvSampleBytes, sample.encoding)}
}

func decodedSampleLimit(data []byte) int64 {
	if len(data) == 0 {
		return 1
	}
	return int64(len(data))
}

// ---- transforms (stream to a chosen output file) ------------------------

type TransformResult struct {
	OutputPath     string `json:"outputPath"`
	RecordsRead    int64  `json:"recordsRead"`
	RecordsWritten int64  `json:"recordsWritten"`
	Note           string `json:"note"`
}

func saveDialog(message, defaultName string) (string, error) {
	d := application.Get().Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Title: message + " (new file only)", Message: message, Filename: defaultName, CanCreateDirectories: true,
	})
	if ext := filepath.Ext(defaultName); ext != "" {
		d.AddFilter(strings.ToUpper(ext[1:])+" files", "*"+ext)
	}
	path, err := nativedialog.Selection(d.PromptForSingleSelection())
	if err != nil || path == "" {
		return path, err
	}
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%w: choose a new output name", fileio.ErrExists)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return path, nil
}

// csvTransformSaveDialog is a test seam for non-SQL CSV transforms. Keeping it
// separate from SQL dialog seams prevents unrelated service tests from racing.
var csvTransformSaveDialog = saveDialog

// runCSVTransformVerified binds a streamed transform to the exact retained
// document generation. Each source block is authenticated before its bytes are
// released, the complete source is revalidated before publication, and the
// final path appears only through no-clobber atomic publication.
func runCSVTransformVerified[T any](
	ctx context.Context,
	doc *document.FileDocument,
	sourcePath string,
	destination string,
	progress func(int64, string),
	transform func(context.Context, io.Reader, io.Writer) (T, error),
) (_ T, retErr error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	if transform == nil {
		return zero, errors.New("CSV transform is required")
	}
	if err := checkDataTarget(ctx, sourcePath, destination); err != nil {
		return zero, err
	}
	expected, err := captureDocumentSourceExpectation(ctx, doc, sourcePath, func(completed, _ int64) {
		if progress != nil {
			progress(completed, "verifying source")
		}
	})
	if err != nil {
		return zero, err
	}
	verified, err := newVerifiedDocumentReader(ctx, expected, doc)
	if err != nil {
		return zero, err
	}
	output, err := fileio.OpenAtomicOutput(destination, []string{sourcePath}, 0o600)
	if err != nil {
		return zero, err
	}
	defer func() { retErr = errors.Join(retErr, output.Cleanup()) }()

	reader := io.NewSectionReader(verified, 0, verified.Size())
	result, err := transform(ctx, reader, output)
	if err != nil {
		return result, err
	}
	if err := expected.validateContext(ctx, doc, func(completed, _ int64) {
		if progress != nil {
			progress(completed, "revalidating source")
		}
	}); err != nil {
		return result, err
	}
	if err := output.CommitContext(ctx); err != nil {
		return result, err
	}
	return result, nil
}

func validateCSVSourceGeneration(file *session.File, expectedGeneration uint64) error {
	if expectedGeneration == 0 {
		return ErrCSVSourceGenerationRequired
	}
	if file == nil || file.Generation != expectedGeneration {
		current := uint64(0)
		if file != nil {
			current = file.Generation
		}
		return fmt.Errorf(
			"%w: CSV preview generation %d is no longer current (current generation %d)",
			ErrOutputSourceChanged,
			expectedGeneration,
			current,
		)
	}
	return nil
}

func requireCSVTransformEncoding(file *session.File) error {
	if file == nil || file.Doc == nil {
		return errors.New("CSV source document is required")
	}
	if file.HasStagedEdits() {
		return errStagedDataSource
	}
	meta := file.Doc.Metadata()
	if meta.EncodingOverride != "" {
		return errViewerEncodingOverride
	}
	if meta.EncodingRequiresConfirmation {
		return fmt.Errorf("%w: choose the source encoding explicitly before transforming", encodingx.ErrEncodingConfirmationRequired)
	}
	if meta.Encoding != "" &&
		!strings.EqualFold(meta.Encoding, "UTF-8") &&
		!strings.EqualFold(meta.Encoding, "ASCII") &&
		!strings.EqualFold(meta.Encoding, "US-ASCII") {
		return fmt.Errorf(
			"%w: %s input must be converted to UTF-8 before CSV transforms so output semantics are explicit",
			ErrCSVTransformEncodingUnsupported,
			meta.Encoding,
		)
	}
	if err := file.Doc.ValidateUnchanged(); err != nil {
		return fmt.Errorf("%w: CSV source generation changed: %v", ErrOutputSourceChanged, err)
	}
	return nil
}

// csvTransformPreflight validates the caller's analysis token and source
// encoding before a native save dialog can appear. The lease is intentionally
// released before the dialog; the transform job reacquires and revalidates the
// exact generation afterward.
func (s *FileService) csvTransformPreflight(fileID string, expectedGeneration uint64) error {
	file, ok := s.reg.Get(fileID)
	if !ok {
		return fmt.Errorf("unknown file id %q", fileID)
	}
	defer file.Release()
	if err := validateCSVSourceGeneration(file, expectedGeneration); err != nil {
		return err
	}
	return requireCSVTransformEncoding(file)
}

func (s *FileService) withCSVTransformJob(
	fileID string,
	expectedGeneration uint64,
	title string,
	fn func(context.Context, *session.File, func(int64, string)) (TransformResult, error),
) (TransformResult, error) {
	return s.withFileJob(fileID, title, func(ctx context.Context, progress func(int64, string)) (TransformResult, error) {
		file, ok := s.reg.Get(fileID)
		if !ok {
			return TransformResult{}, fmt.Errorf("unknown file id %q", fileID)
		}
		defer file.Release()
		if err := validateCSVSourceGeneration(file, expectedGeneration); err != nil {
			return TransformResult{}, err
		}
		if err := requireCSVTransformEncoding(file); err != nil {
			return TransformResult{}, err
		}
		return fn(ctx, file, csvJobProgress(progress))
	})
}

// Check the dialog destination before hashing a large source. OpenAtomicOutput
// still performs the authoritative checks again at creation and publication.
func checkDataTarget(ctx context.Context, sourcePath, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fileio.ValidateExactOutputPath(destination); err != nil {
		return err
	}
	if _, err := os.Lstat(destination); err == nil {
		same, err := fileio.SamePath(sourcePath, destination)
		if err != nil {
			return err
		}
		if same {
			return fileio.ErrSourceAlias
		}
		return fmt.Errorf("%w: choose a new output name", fileio.ErrExists)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// The job counter is monotonic. Use it for rows only, keeping byte counts in
// the note so a hash pass cannot be mistaken for a much larger row count.
func csvJobProgress(report func(int64, string)) func(int64, string) {
	var rows int64
	return func(n int64, phase string) {
		if phase == "rows read" {
			rows = n
			report(rows, phase)
			return
		}
		if rows > 0 {
			phase = "rows read · " + phase
		}
		report(rows, phase+" · "+fmtByteCount(n))
	}
}

// dirDialog prompts for an existing/new folder and returns its path ("" if cancelled).
func dirDialog(message string) (string, error) {
	d := application.Get().Dialog.OpenFile().
		SetTitle(message).
		SetMessage(message).
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true)
	return nativedialog.Selection(d.PromptForSingleSelection())
}
