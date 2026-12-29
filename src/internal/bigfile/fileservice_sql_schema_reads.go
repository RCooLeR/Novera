package bigfile

import (
	"context"
	"errors"
	"fmt"
	"io"

	sqlanalyze "novera/internal/bigfile/plugins/sql/analyze"
	sqlschemadiff "novera/internal/bigfile/plugins/sql/schemadiff"
)

const maxSQLSchemaStatementReadBytes = int64(sqlschemadiff.MaxStatementBytes) + 1

type sqlSchemaRead struct {
	name   string
	start  int64
	end    int64
	hasDDL bool
}

type sqlSchemaReadPlan struct {
	reads      []sqlSchemaRead
	inputBytes int64
}

type sqlSchemaDiffBudget struct {
	inputRemaining    int64
	retainedRemaining int64
	inputUsed         int64
	totalInput        int64
}

// planSQLSchemaReads computes and validates every exact CREATE-region read
// before source fingerprinting or DDL reads begin. Summaries without exact
// analyzer regions are retained as explicit unknown schemas rather than
// falling back to enclosing table/data spans.
func planSQLSchemaReads(ctx context.Context, summary sqlanalyze.Summary, sourceSize int64) (sqlSchemaReadPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return sqlSchemaReadPlan{}, err
	}
	if sourceSize < 0 {
		return sqlSchemaReadPlan{}, errors.New("SQL schema source size must be non-negative")
	}
	if len(summary.Tables) > sqlschemadiff.MaxDiffTableCount {
		return sqlSchemaReadPlan{}, fmt.Errorf(
			"%w: table count %d exceeds per-side limit %d",
			ErrSQLSchemaDiffBudget,
			len(summary.Tables),
			sqlschemadiff.MaxDiffTableCount,
		)
	}

	plan := sqlSchemaReadPlan{reads: make([]sqlSchemaRead, 0, len(summary.Tables))}
	for tableIndex, table := range summary.Tables {
		if tableIndex%64 == 0 {
			if err := ctx.Err(); err != nil {
				return sqlSchemaReadPlan{}, err
			}
		}
		read := sqlSchemaRead{name: table.Name}
		createCount := 0
		var create sqlanalyze.Region
		previousEnd := int64(-1)
		for regionIndex, region := range table.Regions {
			if regionIndex%256 == 0 {
				if err := ctx.Err(); err != nil {
					return sqlSchemaReadPlan{}, err
				}
			}
			if region.StartOffset < 0 || region.EndOffset <= region.StartOffset || region.EndOffset > sourceSize {
				return sqlSchemaReadPlan{}, fmt.Errorf(
					"table %q has invalid %s region [%d,%d)",
					table.Name,
					region.Kind,
					region.StartOffset,
					region.EndOffset,
				)
			}
			if previousEnd > region.StartOffset {
				return sqlSchemaReadPlan{}, fmt.Errorf("table %q has overlapping or unordered SQL regions", table.Name)
			}
			switch region.Kind {
			case sqlanalyze.RegionCreate:
				createCount++
				create = region
			case sqlanalyze.RegionInsert, sqlanalyze.RegionReplace:
			default:
				return sqlSchemaReadPlan{}, fmt.Errorf("table %q has unsupported SQL region kind %q", table.Name, region.Kind)
			}
			previousEnd = region.EndOffset
		}
		if createCount == 1 {
			read.start, read.end, read.hasDDL = create.StartOffset, create.EndOffset, true
			if read.end-read.start > maxSQLSchemaStatementReadBytes {
				read.end = read.start + maxSQLSchemaStatementReadBytes
			}
			readBytes := read.end - read.start
			limit := int64(sqlschemadiff.MaxDiffDefinitionBytes)
			if readBytes < 0 || plan.inputBytes > limit-readBytes {
				plan.inputBytes = limit + 1
			} else {
				plan.inputBytes += readBytes
			}
		}
		plan.reads = append(plan.reads, read)
	}
	if err := ctx.Err(); err != nil {
		return sqlSchemaReadPlan{}, err
	}
	return plan, nil
}

func newSQLSchemaDiffBudget(plans ...sqlSchemaReadPlan) (*sqlSchemaDiffBudget, error) {
	inputAdmission := int64(sqlschemadiff.MaxDiffDefinitionBytes)
	retainedAdmission := int64(sqlschemadiff.MaxDiffDefinitionBytes)
	totalInput := int64(0)
	for _, plan := range plans {
		if plan.inputBytes < 0 || plan.inputBytes > inputAdmission {
			return nil, fmt.Errorf(
				"%w: planned CREATE TABLE input exceeds %d bytes",
				ErrSQLSchemaDiffBudget,
				sqlschemadiff.MaxDiffDefinitionBytes,
			)
		}
		inputAdmission -= plan.inputBytes
		totalInput += plan.inputBytes
		for _, read := range plan.reads {
			minimum := sqlschemadiff.TableRetainedBytes(sqlschemadiff.Table{Name: read.name})
			if minimum < 0 || minimum > retainedAdmission {
				return nil, fmt.Errorf(
					"%w: minimum retained schema state exceeds %d bytes",
					ErrSQLSchemaDiffBudget,
					sqlschemadiff.MaxDiffDefinitionBytes,
				)
			}
			retainedAdmission -= minimum
		}
	}
	return &sqlSchemaDiffBudget{
		inputRemaining:    int64(sqlschemadiff.MaxDiffDefinitionBytes),
		retainedRemaining: int64(sqlschemadiff.MaxDiffDefinitionBytes),
		totalInput:        totalInput,
	}, nil
}

func (budget *sqlSchemaDiffBudget) reserveInput(byteCount int64) error {
	if budget == nil || byteCount < 0 || byteCount > budget.inputRemaining {
		return fmt.Errorf(
			"%w: aggregate CREATE TABLE input exceeds %d bytes",
			ErrSQLSchemaDiffBudget,
			sqlschemadiff.MaxDiffDefinitionBytes,
		)
	}
	budget.inputRemaining -= byteCount
	budget.inputUsed += byteCount
	return nil
}

func (budget *sqlSchemaDiffBudget) reserveRetained(byteCount int64) error {
	if budget == nil || byteCount < 0 || byteCount > budget.retainedRemaining {
		return fmt.Errorf(
			"%w: aggregate retained schema state exceeds %d bytes",
			ErrSQLSchemaDiffBudget,
			sqlschemadiff.MaxDiffDefinitionBytes,
		)
	}
	budget.retainedRemaining -= byteCount
	return nil
}

// parsedSchemaFromLease reads only preplanned exact CREATE regions through a
// source-block-verifying reader. Missing or duplicate CREATE regions remain
// zero Definitions, which the diff engine surfaces as explicit unknowns.
func (s *FileService) parsedSchemaFromLease(
	ctx context.Context,
	lease *sqlSchemaLease,
	budget *sqlSchemaDiffBudget,
	progress func(int64, string),
) ([]sqlschemadiff.Table, error) {
	if lease == nil || lease.file == nil || lease.verified == nil {
		return nil, errors.New("SQL schema parsing requires a verified analysis lease")
	}
	tables := make([]sqlschemadiff.Table, 0, len(lease.plan.reads))
	for index, read := range lease.plan.reads {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		table := sqlschemadiff.Table{Name: read.name}
		if read.hasDDL {
			readBytes := read.end - read.start
			if readBytes < 0 || readBytes > maxSQLSchemaStatementReadBytes {
				return nil, fmt.Errorf("invalid bounded schema read [%d,%d)", read.start, read.end)
			}
			if err := budget.reserveInput(readBytes); err != nil {
				return nil, err
			}
			if err := notifySQLSchemaDiffRead(ctx, lease.file.ID, read.start, read.end); err != nil {
				return nil, err
			}
			ddl, err := io.ReadAll(io.NewSectionReader(lease.verified, read.start, readBytes))
			if err != nil {
				return nil, err
			}
			if int64(len(ddl)) != readBytes {
				return nil, fmt.Errorf("schema read returned %d of %d bytes", len(ddl), readBytes)
			}
			parsed, err := sqlschemadiff.ParseTableContext(ctx, ddl)
			if err != nil {
				return nil, err
			}
			table.Definition = parsed
			if progress != nil {
				progress(budget.inputUsed, fmt.Sprintf("%d schema definitions parsed", index+1))
			}
		}
		if err := budget.reserveRetained(sqlschemadiff.TableRetainedBytes(table)); err != nil {
			return nil, err
		}
		tables = append(tables, table)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return tables, nil
}
