package analyze

import "bytes"

// StringMode controls how the analyzer, reshaper and fixture sampler read
// backslashes. A region alone lacks the banner needed to infer its mode.
type StringMode uint8

const (
	UnknownStrings StringMode = iota
	StandardStrings
	MySQLStrings
	StringProbeBytes = 256
)

func DetectStringMode(header []byte) StringMode {
	p := bytes.TrimSpace(bytes.TrimPrefix(header[:min(len(header), StringProbeBytes)], []byte("\xef\xbb\xbf")))
	p = bytes.ToLower(p)
	for _, prefix := range []string{"pragma foreign_keys", "-- postgresql database dump", "--\n-- postgresql database dump", "--\r\n-- postgresql database dump"} {
		if bytes.HasPrefix(p, []byte(prefix)) {
			return StandardStrings
		}
	}
	if rest, ok := bytes.CutPrefix(p, []byte("/*m!999999\\- enable the sandbox mode */")); ok {
		p = bytes.TrimSpace(rest)
	}
	for _, banner := range []string{"-- mysql dump ", "-- mariadb dump "} {
		if rest, ok := bytes.CutPrefix(p, []byte(banner)); ok && len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
			return MySQLStrings
		}
	}
	return UnknownStrings
}

// A headerless apostrophe inside a word (O\'Reilly) cannot end a value
// there. At a possible closing delimiter the two interpretations diverge.
func WordContinuation(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// SQLModeGuard detects a change to MySQL string syntax even across reads
// or inside a versioned SET directive. Ignore ordinary stored text.
type SQLModeGuard struct {
	key, value int
	assigned   bool
}

func (g *SQLModeGuard) InAssignment() bool { return g.key == len("sql_mode") }

func (g *SQLModeGuard) Step(c byte, live bool) bool {
	const key, mode = "sql_mode", "no_backslash_escapes"
	if live && c == ';' {
		*g = SQLModeGuard{}
		return false
	}
	c = asciiLower(c)
	if !g.InAssignment() {
		if live && c == key[g.key] {
			g.key++
		} else {
			g.key = 0
			if live && c == 's' {
				g.key = 1
			}
		}
		return false
	}
	if !g.assigned {
		g.assigned = live && c == '='
		return false
	}
	if c == mode[g.value] {
		g.value++
	} else {
		g.value = 0
		if c == 'n' {
			g.value = 1
		}
	}
	if g.value == len(mode) {
		g.value = 0
		return true
	}
	return false
}
