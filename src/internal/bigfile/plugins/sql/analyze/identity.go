package analyze

import (
	"context"
	"fmt"
	"strings"

	"golang.org/x/text/cases"
)

// DataChanges records standalone statements omitted by region exports.
// An UPDATE clause inside an INSERT belongs to that INSERT instead.
type DataChanges uint8

const (
	updateRows DataChanges = 1 << iota
	deleteRows
	truncateTable
)

func (changes DataChanges) String() string {
	var names []string
	if changes&updateRows != 0 {
		names = append(names, "UPDATE")
	}
	if changes&deleteRows != 0 {
		names = append(names, "DELETE")
	}
	if changes&truncateTable != 0 {
		names = append(names, "TRUNCATE")
	}
	return strings.Join(names, ", ")
}

// Keep exact identities. The server's case and default-schema rules cannot
// safely be guessed. Retain at most one example per warning in source order.
func (summary *Summary) checkIdentities(ctx context.Context) error {
	if len(summary.Tables) < 2 {
		return nil
	}
	fold := cases.Fold()
	displays := make(map[string]bool, len(summary.Tables))
	byName := make(map[string]int, len(summary.Tables))
	byIdentity := make(map[tableIdentity]int, len(summary.Tables))
	for i, t := range summary.Tables {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if displays[t.Name] {
			return fmt.Errorf("%w: different tables share the selection name %q", ErrAmbiguousStatement, t.Name)
		}
		displays[t.Name] = true
		key := tableIdentity{database: fold.String(t.Database), table: fold.String(t.TableName)}
		if prior, ok := byIdentity[key]; !ok {
			byIdentity[key] = i
		} else if summary.CaseVariants[0] == "" {
			summary.CaseVariants = [2]string{summary.Tables[prior].Name, t.Name}
		}
		if prior, ok := byName[key.table]; !ok {
			byName[key.table] = i
		} else if summary.QualifierVariants[0] == "" && (summary.Tables[prior].Database == "") != (t.Database == "") {
			summary.QualifierVariants = [2]string{summary.Tables[prior].Name, t.Name}
		}
	}
	return nil
}
