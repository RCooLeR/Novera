package gitsvc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type stagedEntry struct{ path, mode, object string }

type repositorySnapshot struct {
	branch, head, aheadBehind string
	changes                   []FileChange
	staged                    []stagedEntry
	conflicted                bool
}

func reviewToken(root gitWorkspace, branch, head string, entries []stagedEntry) string {
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00%d\x00%s\x00%s\x00", root.path, root.generation, branch, head)
	slices.SortFunc(entries, func(a, b stagedEntry) int { return strings.Compare(a.path, b.path) })
	for _, entry := range entries {
		fmt.Fprintf(hash, "%s\x00%s\x00%s\x00", entry.path, entry.mode, entry.object)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// Porcelain v2 provides the status rows and staged object IDs in one snapshot.
// Split each record only through its fixed fields so paths remain literal.
func parseStatusZ(output string) (repositorySnapshot, error) {
	var snapshot repositorySnapshot
	if strings.Count(output, "\x00") > maxStatusChanges*2+8 {
		return snapshot, errGitOutputTooLarge
	}
	badStatus := errors.New("invalid Git status record")
	records := strings.Split(output, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if rec == "" {
			continue
		}
		if strings.HasPrefix(rec, "# ") {
			key, value, _ := strings.Cut(rec[2:], " ")
			switch key {
			case "branch.head":
				snapshot.branch = value
			case "branch.oid":
				if value != "(initial)" {
					snapshot.head = value
				}
			case "branch.ab":
				ahead, behind, ok := strings.Cut(value, " ")
				if ok && (ahead != "+0" || behind != "-0") {
					snapshot.aheadBehind = fmt.Sprintf("ahead %s, behind %s", strings.TrimPrefix(ahead, "+"), strings.TrimPrefix(behind, "-"))
				}
			}
			continue
		}
		if len(snapshot.changes) >= maxStatusChanges {
			return repositorySnapshot{}, errGitOutputTooLarge
		}
		if len(rec) < 3 || rec[1] != ' ' {
			return repositorySnapshot{}, badStatus
		}
		var change FileChange
		switch rec[0] {
		case '?':
			change = FileChange{Path: rec[2:], Index: "?", Worktree: "?", Summary: "untracked"}
		case 'u':
			parts := strings.SplitN(rec, " ", 11)
			if len(parts) != 11 || len(parts[1]) != 2 {
				return repositorySnapshot{}, badStatus
			}
			change = FileChange{Path: parts[10], Index: parts[1][:1], Worktree: parts[1][1:], Summary: "conflicted"}
			snapshot.conflicted = true
		case '1', '2':
			fields := 9
			if rec[0] == '2' {
				fields = 10
			}
			parts := strings.SplitN(rec, " ", fields)
			if len(parts) != fields || len(parts[1]) != 2 {
				return repositorySnapshot{}, badStatus
			}
			change = FileChange{Path: parts[fields-1], Index: strings.Trim(parts[1][:1], "."), Worktree: strings.Trim(parts[1][1:], ".")}
			if rec[0] == '2' {
				i++
				if i >= len(records) || records[i] == "" {
					return repositorySnapshot{}, badStatus
				}
				change.OldPath = records[i]
			}
			change.Summary = changeSummary(change.Index, change.Worktree, change.OldPath)
			if change.Index != "" {
				snapshot.staged = append(snapshot.staged, stagedEntry{change.Path, parts[4], parts[7]})
				if change.Index == "R" {
					snapshot.staged = append(snapshot.staged, stagedEntry{change.OldPath, "000000", strings.Repeat("0", len(parts[7]))})
				}
			}
		default:
			return repositorySnapshot{}, badStatus
		}
		snapshot.changes = append(snapshot.changes, change)
	}
	if snapshot.branch == "" {
		return repositorySnapshot{}, badStatus
	}
	return snapshot, nil
}

func splitChanges(changes []FileChange) (staged, unstaged []FileChange) {
	staged = []FileChange{}
	unstaged = []FileChange{}
	for _, c := range changes {
		if c.Index != "" && c.Index != "?" && c.Summary != "conflicted" {
			s := c
			s.Staged = true
			staged = append(staged, s)
		}
		if c.Worktree != "" || c.Index == "?" {
			u := c
			u.Staged = false
			unstaged = append(unstaged, u)
		}
	}
	return staged, unstaged
}

func changeSummary(index, worktree, oldPath string) string {
	if oldPath != "" || index == "R" || worktree == "R" {
		return "renamed"
	}
	if index == "?" || worktree == "?" {
		return "untracked"
	}
	if index == "A" || worktree == "A" {
		return "added"
	}
	if index == "D" || worktree == "D" {
		return "deleted"
	}
	if index == "M" || worktree == "M" {
		return "modified"
	}
	return "changed"
}

func cleanRelPath(value string) (string, error) {
	value = filepath.ToSlash(value)
	if value == "" || value == "." {
		return "", errors.New("a path is required")
	}
	if !filepath.IsLocal(value) || value == ".." || strings.HasPrefix(value, "../") ||
		strings.Contains(value, "/../") || strings.HasSuffix(value, "/..") {
		return "", errors.New("path must stay inside the repository")
	}
	return value, nil
}
