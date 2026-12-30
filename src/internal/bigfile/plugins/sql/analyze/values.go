package analyze

// valueRun marks a part of the masked window containing only punctuation,
// numbers, horizontal space, masked strings and line breaks followed by '('.
// Keep the original offsets. This is a lexer shortcut, not a SQL grammar.
type valueRun struct {
	start, end int
	multiline  bool
}

// maskValues starts on an opening parenthesis in normal mode. It stops in
// normal mode before any byte that needs full lexer state, including a quote
// split at the carry boundary. A newline is safe only when the next byte
// proves the new physical line cannot start with a client command.
func maskValues(raw, masked []byte, start int) valueRun {
	run := valueRun{start: start, end: start + 1}
	for run.end < len(raw) {
		i := run.end
		switch raw[i] {
		case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9', '.', ',', '(', ')', ' ', '\t', '+':
			run.end++
		case '-':
			if i+1 == len(raw) || raw[i+1] < '0' || raw[i+1] > '9' {
				return run
			}
			run.end++
		case '\r', '\n':
			j := i + 1
			if raw[i] == '\r' && j < len(raw) && raw[j] == '\n' {
				j++
			}
			if j == len(raw) || raw[j] != '(' {
				return run
			}
			run.multiline = true
			run.end = j + 1
		case '\'':
			end := maskValueString(raw, masked, i)
			if end == i {
				return run
			}
			run.end = end
		default:
			return run
		}
	}
	return run
}

// Consume the separator as well, so a closing quote cannot be the first
// half of a doubled escape. Restore an incomplete string for the full lexer.
func maskValueString(raw, masked []byte, start int) int {
	masked[start] = ' '
	i := start + 1
	for i < len(raw) {
		c := raw[i]
		if c == '\r' || c == '\n' {
			break
		}
		masked[i] = ' '
		i++
		if c == '\\' || (c == '\'' && i < len(raw) && raw[i] == '\'') {
			if c == '\\' && i < len(raw) && raw[i] == '\'' {
				break // the full lexer checks ambiguous escapes using the banner
			}
			if i == len(raw) || raw[i] == '\r' || raw[i] == '\n' {
				break
			}
			masked[i] = ' '
			i++
		} else if c == '\'' {
			if i < len(raw) && (raw[i] == ',' || raw[i] == ')') {
				return i + 1
			}
			break
		}
	}
	copy(masked[start:i], raw[start:i])
	return start
}
