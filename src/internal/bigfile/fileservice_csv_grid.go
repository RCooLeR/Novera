package bigfile

import (
	"context"
	"errors"
	"fmt"
	"io"

	"novera/internal/bigfile/encodingx"
	"novera/internal/bigfile/plugins/csv"
)

// ---- windowed grid (spreadsheet view) -----------------------------------

type CsvGridResult struct {
	FileID       string     `json:"fileId"`
	Generation   uint64     `json:"generation"`
	Encoding     string     `json:"encoding"`
	StartByte    int64      `json:"startByte"`
	NextByte     int64      `json:"nextByte"`
	StartRow     int64      `json:"startRow"` // approximate physical line of the first record
	Rows         [][]string `json:"rows"`
	Columns      int        `json:"columns"`
	SourceBytes  int64      `json:"sourceBytes"`
	DecodedBytes int        `json:"decodedBytes"`
	AtBof        bool       `json:"atBof"`
	AtEof        bool       `json:"atEof"`
}

// GetCsvGrid parses a bounded raw-byte window into complete logical CSV
// records. startByte must be zero or a NextByte returned by an earlier call for
// the same file generation and delimiter. Physical newlines inside quoted
// fields never become cursors.
func (s *FileService) GetCsvGrid(fileID string, delimiter string, startByte int64, maxBytes int) (CsvGridResult, error) {
	parsedDelimiter, err := parseCSVDelimiter(delimiter)
	if err != nil {
		return CsvGridResult{}, err
	}
	f, ok := s.reg.Get(fileID)
	if !ok {
		return CsvGridResult{}, fmt.Errorf("unknown file id %q", fileID)
	}
	defer f.Release()
	if maxBytes < 0 {
		return CsvGridResult{}, errors.New("CSV grid raw-byte budget must not be negative")
	}
	if maxBytes == 0 {
		maxBytes = csvGridDefaultRawBytes
	}
	if maxBytes > csvGridMaxRawBytes {
		return CsvGridResult{}, fmt.Errorf("CSV grid raw-byte budget %d exceeds hard limit %d", maxBytes, csvGridMaxRawBytes)
	}
	meta := f.Doc.Metadata()
	if meta.EncodingRequiresConfirmation {
		return CsvGridResult{}, fmt.Errorf("%w: %s", encodingx.ErrEncodingConfirmationRequired, meta.Encoding)
	}
	size := f.Doc.Size()
	if startByte < 0 || startByte > size {
		return CsvGridResult{}, fmt.Errorf("CSV grid cursor %d is outside [0, %d]", startByte, size)
	}
	if err := s.csvCursors.validate(fileID, f.Generation, parsedDelimiter, startByte); err != nil {
		return CsvGridResult{}, err
	}
	aligned, err := f.Doc.AlignTextOffsetBackward(startByte)
	if err != nil {
		return CsvGridResult{}, err
	}
	if aligned != startByte {
		return CsvGridResult{}, fmt.Errorf("CSV grid cursor %d splits a %s source character", startByte, meta.Encoding)
	}
	if err := f.Doc.ValidateUnchanged(); err != nil {
		return CsvGridResult{}, err
	}
	decoded, err := csv.DecodeSourceWindow(context.Background(), io.NewSectionReader(f.Doc, startByte, size-startByte), csv.DecodeWindowOptions{
		Encoding:        meta.Encoding,
		AtBOF:           startByte == 0,
		MaxRawBytes:     int64(maxBytes),
		MaxDecodedBytes: int64(3 * maxBytes),
		TrackOffsets:    true,
	})
	if err != nil {
		return CsvGridResult{}, err
	}
	records, err := csv.ParseRecordWindow(context.Background(), decoded.Data, csv.RecordWindowOptions{
		Delimiter:       parsedDelimiter,
		SourceTruncated: decoded.Truncated,
		MaxRecordBytes:  int64(3 * maxBytes),
		MaxRows:         csvGridMaxRows,
		MaxColumns:      csvGridMaxColumns,
		MaxCells:        csvGridMaxCells,
	})
	if err != nil {
		return CsvGridResult{}, err
	}
	rawEnd, err := decoded.RawOffsetForDecodedEnd(records.DecodedEnd)
	if err != nil {
		return CsvGridResult{}, err
	}
	if records.DecodedEnd == 0 && len(decoded.Data) == 0 && !decoded.Truncated {
		rawEnd = decoded.RawBytesDecoded
	}
	nextByte := startByte + rawEnd
	if nextByte == startByte && startByte < size {
		return CsvGridResult{}, errors.New("CSV grid raw-byte budget is too small for one complete source character or logical record")
	}
	if nextByte > size {
		return CsvGridResult{}, errors.New("CSV parser continuation exceeds the opened source size")
	}
	if err := f.Doc.ValidateUnchanged(); err != nil {
		return CsvGridResult{}, err
	}
	s.csvCursors.issue(fileID, f.Generation, parsedDelimiter, nextByte)
	startRow, _ := f.Doc.ApproxOffsetToLine(startByte)
	if startRow <= 0 {
		startRow = 1
	}
	return CsvGridResult{
		FileID:       fileID,
		Generation:   f.Generation,
		Encoding:     meta.Encoding,
		StartByte:    startByte,
		NextByte:     nextByte,
		StartRow:     startRow,
		Rows:         records.Rows,
		Columns:      records.Columns,
		SourceBytes:  nextByte - startByte,
		DecodedBytes: records.DecodedEnd,
		AtBof:        startByte == 0,
		AtEof:        nextByte >= size,
	}, nil
}
