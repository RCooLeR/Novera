package analyze

import (
	"bytes"
	"regexp"
)

var viewAlgorithmComment = regexp.MustCompile(`(?i)^CREATE\s+ALGORITHM\s*=\s*(?:UNDEFINED|MERGE|TEMPTABLE)$`)
var viewDefinerComment = regexp.MustCompile(`(?i)^` + definerClause + `\s+SQL\s+SECURITY\s+(?:DEFINER|INVOKER)$`)

// mysqldump emits a view as three adjacent executable comments. Accept only
// that complete, bounded sequence, including its final semicolon. Accepting
// the fragments independently could hide a later table-owning statement.
func safeVersionedView(input []byte, start int) (int, bool) {
	end := min(len(input), start+analyzerCarrySize)
	input = input[:end]
	pos := start
	var bodies [3][]byte
	for i := range bodies {
		for pos < len(input) && isSQLSpace(input[pos]) {
			pos++
		}
		if !bytes.HasPrefix(input[pos:], []byte("/*!")) {
			return 0, false
		}
		pos += 3
		for pos < len(input) && input[pos] >= '0' && input[pos] <= '9' {
			pos++
		}
		closing := bytes.Index(input[pos:], []byte("*/"))
		if closing < 0 {
			return 0, false
		}
		body := bytes.TrimSpace(input[pos : pos+closing])
		if bytes.Contains(body, []byte("/*")) {
			return 0, false
		}
		bodies[i] = body
		pos += closing + 2
	}
	for pos < len(input) && isSQLSpace(input[pos]) {
		pos++
	}
	if pos >= len(input) || input[pos] != ';' || !viewAlgorithmComment.Match(bodies[0]) || !viewDefinerComment.Match(bodies[1]) {
		return 0, false
	}
	// Reuse the strict executable-comment tail scanner for quote boundaries,
	// nested comment markers, semicolons and hidden data-owning keywords.
	definer := append(append([]byte("SET "), bodies[1]...), []byte("*/")...)
	view := append(append([]byte("CREATE "), bodies[2]...), []byte("*/")...)
	if !safeExecutableComment(definer, 0, false) || !safeExecutableComment(view, 0, false) {
		return 0, false
	}
	return pos + 1, true
}
