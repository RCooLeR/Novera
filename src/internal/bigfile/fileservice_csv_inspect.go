package bigfile

import (
	"bytes"
	"context"

	"novera/internal/bigfile/plugins/csv"
)

// ---- inspect (delimiter detection) -------------------------------------

type CsvDelimiterOption struct {
	Delimiter string  `json:"delimiter"`
	Name      string  `json:"name"`
	Columns   int     `json:"columns"`
	Score     float64 `json:"score"`
}

type CsvInspectResult struct {
	Generation    uint64               `json:"generation"`
	Delimiter     string               `json:"delimiter"`
	DelimiterName string               `json:"delimiterName"`
	Confidence    string               `json:"confidence"`
	Columns       int                  `json:"columns"`
	HasHeader     bool                 `json:"hasHeader"`
	Candidates    []CsvDelimiterOption `json:"candidates"`
	Warnings      []string             `json:"warnings"`
}

// CsvInspect detects the most likely delimiter (and ranked alternatives) from a
// bounded sample, so the UI can preselect it and offer overrides.
func (s *FileService) CsvInspect(fileID string) (CsvInspectResult, error) {
	sample, err := s.csvSample(fileID)
	if err != nil {
		return CsvInspectResult{}, err
	}
	rep, err := csv.InspectReaderContext(context.Background(), bytes.NewReader(sample.data), csv.InspectOptions{
		MaxBytes: decodedSampleLimit(sample.data), MaxRows: 1000, SourceTruncated: sample.truncated,
	})
	if err != nil {
		return CsvInspectResult{}, err
	}
	cands := make([]CsvDelimiterOption, 0, len(rep.Candidates))
	for _, c := range rep.Candidates {
		cands = append(cands, CsvDelimiterOption{
			Delimiter: delimiterString(c.Delimiter),
			Name:      c.Name,
			Columns:   c.Columns,
			Score:     c.Score,
		})
	}
	return CsvInspectResult{
		Generation:    sample.generation,
		Delimiter:     delimiterString(rep.Delimiter),
		DelimiterName: rep.DelimiterName,
		Confidence:    rep.Confidence,
		Columns:       rep.Columns,
		HasHeader:     rep.HasHeader,
		Candidates:    cands,
		Warnings:      append(rep.Warnings, csvSampleWarnings(sample)...),
	}, nil
}

// ---- schema / preview ---------------------------------------------------

type CsvColumn struct {
	Name    string   `json:"name"`
	SQLType string   `json:"sqlType"`
	NonNull int      `json:"nonNull"`
	Null    int      `json:"null"`
	Samples []string `json:"samples"`
}

type CsvSchemaResult struct {
	Generation uint64      `json:"generation"`
	Columns    []CsvColumn `json:"columns"`
	HasHeader  bool        `json:"hasHeader"`
	Warnings   []string    `json:"warnings"`
}

func (s *FileService) CsvSchema(fileID string, delimiter string, hasHeader bool) (CsvSchemaResult, error) {
	parsedDelimiter, err := parseCSVDelimiter(delimiter)
	if err != nil {
		return CsvSchemaResult{}, err
	}
	sample, err := s.csvSample(fileID)
	if err != nil {
		return CsvSchemaResult{}, err
	}
	data, warnings, err := prepareCSVSample(context.Background(), sample, parsedDelimiter)
	if err != nil {
		return CsvSchemaResult{}, err
	}
	rep, err := csv.InferSchemaContext(context.Background(), bytes.NewReader(data), csv.SchemaOptions{
		Delimiter:  parsedDelimiter,
		HasHeader:  hasHeader,
		MaxBytes:   decodedSampleLimit(data),
		MaxRows:    2000,
		NullValues: []string{"", "NULL", "null", "\\N"},
	})
	if err != nil {
		return CsvSchemaResult{}, err
	}
	cols := make([]CsvColumn, 0, len(rep.Columns))
	for _, c := range rep.Columns {
		cols = append(cols, CsvColumn{Name: c.Name, SQLType: c.SQLType, NonNull: c.NonNullCount, Null: c.NullCount, Samples: c.SampleValues})
	}
	return CsvSchemaResult{
		Generation: sample.generation,
		Columns:    cols,
		HasHeader:  rep.HasHeader,
		Warnings:   append(rep.Warnings, warnings...),
	}, nil
}

type CsvPreviewResult struct {
	Generation uint64     `json:"generation"`
	Header     []string   `json:"header"`
	Rows       [][]string `json:"rows"`
	Warnings   []string   `json:"warnings"`
}

func (s *FileService) CsvPreview(fileID string, delimiter string, hasHeader bool, maxRows int) (CsvPreviewResult, error) {
	parsedDelimiter, err := parseCSVDelimiter(delimiter)
	if err != nil {
		return CsvPreviewResult{}, err
	}
	maxRows = clampRequestInt(maxRows, defaultCSVPreviewRows, maxCSVPreviewRows)
	sample, err := s.csvSample(fileID)
	if err != nil {
		return CsvPreviewResult{}, err
	}
	data, warnings, err := prepareCSVSample(context.Background(), sample, parsedDelimiter)
	if err != nil {
		return CsvPreviewResult{}, err
	}
	rep, err := csv.PreviewRowsContext(context.Background(), bytes.NewReader(data), csv.PreviewOptions{
		Delimiter: parsedDelimiter,
		HasHeader: hasHeader,
		MaxBytes:  decodedSampleLimit(data),
		MaxRows:   maxRows,
	})
	if err != nil {
		return CsvPreviewResult{}, err
	}
	return CsvPreviewResult{
		Generation: sample.generation,
		Header:     rep.Header,
		Rows:       rep.Rows,
		Warnings:   append(rep.Warnings, warnings...),
	}, nil
}

// CsvProfileResult is a per-column data profile over a bounded sample.
type CsvProfileResult struct {
	Generation     uint64              `json:"generation"`
	Columns        []csv.ColumnProfile `json:"columns"`
	RecordsScanned int                 `json:"recordsScanned"`
	RaggedRows     int                 `json:"raggedRows"`
	Truncated      bool                `json:"truncated"`
}

// CsvProfile profiles each column (null %, distinct, min/max, top values) and
// counts ragged rows over a bounded sample.
func (s *FileService) CsvProfile(fileID, delimiter string, hasHeader bool) (CsvProfileResult, error) {
	parsedDelimiter, err := parseCSVDelimiter(delimiter)
	if err != nil {
		return CsvProfileResult{}, err
	}
	sample, err := s.csvSample(fileID)
	if err != nil {
		return CsvProfileResult{}, err
	}
	data, _, err := prepareCSVSample(context.Background(), sample, parsedDelimiter)
	if err != nil {
		return CsvProfileResult{}, err
	}
	rep, err := csv.ProfileColumns(context.Background(), bytes.NewReader(data), csv.SchemaOptions{
		Delimiter:  parsedDelimiter,
		HasHeader:  hasHeader,
		MaxBytes:   decodedSampleLimit(data),
		MaxRows:    csv.MaxSampleRows,
		NullValues: []string{"", "NULL", "null", "\\N"},
	})
	if err != nil {
		return CsvProfileResult{}, err
	}
	if sample.truncated {
		for i := range rep.Columns {
			rep.Columns[i].DistinctCapped = true
		}
	}
	rowsScanned := rep.RecordsScanned
	if hasHeader && rowsScanned > 0 {
		rowsScanned--
	}
	return CsvProfileResult{
		Generation:     sample.generation,
		Columns:        rep.Columns,
		RecordsScanned: rowsScanned,
		RaggedRows:     rep.RaggedRows,
		Truncated:      rep.TruncatedSample || sample.truncated,
	}, nil
}
