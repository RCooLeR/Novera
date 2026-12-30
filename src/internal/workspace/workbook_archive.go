package workspace

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/xuri/excelize/v2"
)

// Serialize Excelize's eager object materialization, not file acquisition or
// validation. Iterators remain independent so a retained browse cursor cannot
// block TableInfo or another query.
var workbookParseMu sync.Mutex

func openWorkbookWithLimits(abs string, compressedLimit, uncompressedLimit, xmlMemoryLimit int64) (*excelize.File, error) {
	if compressedLimit < 0 || uncompressedLimit <= 0 || xmlMemoryLimit <= 0 || xmlMemoryLimit > uncompressedLimit {
		return nil, errors.New("invalid workbook acquisition limits")
	}
	data, _, err := readRegularFileBounded(abs, compressedLimit)
	if err != nil {
		return nil, err
	}
	if err := validateWorkbookArchive(data, uncompressedLimit, maxXlsxArchiveEntries); err != nil {
		return nil, err
	}
	workbookParseMu.Lock()
	defer workbookParseMu.Unlock()
	return excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit:    uncompressedLimit,
		UnzipXMLSizeLimit: xmlMemoryLimit,
	})
}

// validateWorkbookArchive measures actual decompressed bytes from the immutable
// snapshot rather than trusting ZIP header sizes. This both enforces the
// aggregate ceiling against forged size metadata and makes Excelize's later
// header-based limit a defense-in-depth check.
func validateWorkbookArchive(data []byte, uncompressedLimit int64, entryLimit int) error {
	return validateWorkbookArchiveWithLimits(data, workbookArchiveLimits{
		bytes: uncompressedLimit, entries: entryLimit,
		metadataBytes: 8 << 20, sharedStringBytes: 32 << 20, worksheetBytes: 64 << 20,
		metadataComplexity: 100_000, worksheetComplexity: 2_000_000,
		totalComplexity: 4_000_000, depth: 64,
	})
}

// XML byte limits alone allow millions of tiny elements to become much larger
// Go structs (especially styles). Count elements and attributes before Excelize
// can materialize them, including shared-string runs and unused archive parts.
type workbookArchiveLimits struct {
	bytes, metadataBytes, sharedStringBytes, worksheetBytes                  int64
	entries, metadataComplexity, worksheetComplexity, totalComplexity, depth int
}

func validateWorkbookArchiveWithLimits(data []byte, limits workbookArchiveLimits) error {
	if min(limits.bytes, limits.metadataBytes, limits.sharedStringBytes, limits.worksheetBytes) <= 0 ||
		min(limits.entries, limits.metadataComplexity, limits.worksheetComplexity, limits.totalComplexity, limits.depth) <= 0 {
		return errors.New("invalid workbook archive limits")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("invalid workbook archive: %w", err)
	}
	if len(zr.File) > limits.entries {
		return fmt.Errorf("workbook archive has %d entries; limit is %d", len(zr.File), limits.entries)
	}
	remaining := limits.bytes
	complexityRemaining := limits.totalComplexity
	for _, entry := range zr.File {
		partLimit, complexityLimit := limits.metadataBytes, limits.metadataComplexity
		name := strings.ToLower(strings.ReplaceAll(entry.Name, "\\", "/"))
		if strings.HasPrefix(name, "xl/worksheets/") && strings.HasSuffix(name, ".xml") {
			partLimit, complexityLimit = limits.worksheetBytes, limits.worksheetComplexity
		} else if name == "xl/sharedstrings.xml" {
			partLimit = limits.sharedStringBytes
		}
		if entry.UncompressedSize64 > uint64(remaining) {
			return fmt.Errorf("workbook expands beyond the %d-byte limit", limits.bytes)
		}
		if entry.UncompressedSize64 > uint64(partLimit) {
			return fmt.Errorf("workbook archive entry %q exceeds its %d-byte part limit", entry.Name, partLimit)
		}
		r, err := entry.Open()
		if err != nil {
			return fmt.Errorf("open workbook archive entry %q: %w", entry.Name, err)
		}
		bounded := &io.LimitedReader{R: r, N: min(remaining, partLimit) + 1}
		initial := bounded.N
		var copyErr error
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			copyErr = validateWorkbookXML(bounded, complexityLimit, limits.depth, &complexityRemaining)
		} else {
			_, copyErr = io.Copy(io.Discard, bounded)
		}
		written := initial - bounded.N
		closeErr := r.Close()
		if written > remaining {
			return fmt.Errorf("workbook expands beyond the %d-byte limit", limits.bytes)
		}
		if written > partLimit {
			return fmt.Errorf("workbook archive entry %q exceeds its %d-byte part limit", entry.Name, partLimit)
		}
		if copyErr != nil {
			return fmt.Errorf("validate workbook archive entry %q: %w", entry.Name, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close workbook archive entry %q: %w", entry.Name, closeErr)
		}
		remaining -= written
	}
	return nil
}

func validateWorkbookXML(r io.Reader, complexityLimit, depthLimit int, totalRemaining *int) error {
	decoder := xml.NewDecoder(r)
	complexity, depth := 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			depth++
			cost := 1 + len(token.Attr)
			complexity += cost
			*totalRemaining -= cost
			if complexity > complexityLimit || *totalRemaining < 0 {
				return errors.New("workbook XML exceeds the element/attribute complexity limit")
			}
			if depth > depthLimit {
				return errors.New("workbook XML exceeds the nesting depth limit")
			}
		case xml.EndElement:
			depth--
		}
	}
}
