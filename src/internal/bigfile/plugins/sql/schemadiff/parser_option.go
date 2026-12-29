package schemadiff

import (
	"fmt"
	"sort"
)

type optionValueMode uint8

const (
	optionOne optionValueMode = iota + 1
	optionParen
	optionUntilNext
	optionFlag
	optionRest
)

type tableOptionSpec struct {
	words    []string
	name     string
	mode     optionValueMode
	foldWord bool
}

var tableOptionSpecs = []tableOptionSpec{
	{words: []string{"default", "character", "set"}, name: "charset", mode: optionOne, foldWord: true},
	{words: []string{"default", "charset"}, name: "charset", mode: optionOne, foldWord: true},
	{words: []string{"character", "set"}, name: "charset", mode: optionOne, foldWord: true},
	{words: []string{"default", "collate"}, name: "collation", mode: optionOne, foldWord: true},
	{words: []string{"data", "directory"}, name: "data-directory", mode: optionOne},
	{words: []string{"index", "directory"}, name: "index-directory", mode: optionOne},
	{words: []string{"on", "commit"}, name: "on-commit", mode: optionUntilNext, foldWord: true},
	{words: []string{"partition", "by"}, name: "partition", mode: optionRest},
	{words: []string{"without", "rowid"}, name: "without-rowid", mode: optionFlag},
	{words: []string{"auto_increment"}, name: "auto-increment", mode: optionOne},
	{words: []string{"avg_row_length"}, name: "avg-row-length", mode: optionOne},
	{words: []string{"delay_key_write"}, name: "delay-key-write", mode: optionOne, foldWord: true},
	{words: []string{"key_block_size"}, name: "key-block-size", mode: optionOne},
	{words: []string{"stats_auto_recalc"}, name: "stats-auto-recalc", mode: optionOne, foldWord: true},
	{words: []string{"stats_persistent"}, name: "stats-persistent", mode: optionOne, foldWord: true},
	{words: []string{"stats_sample_pages"}, name: "stats-sample-pages", mode: optionOne},
	{words: []string{"engine"}, name: "engine", mode: optionOne, foldWord: true},
	{words: []string{"type"}, name: "engine", mode: optionOne, foldWord: true},
	{words: []string{"charset"}, name: "charset", mode: optionOne, foldWord: true},
	{words: []string{"collate"}, name: "collation", mode: optionOne, foldWord: true},
	{words: []string{"comment"}, name: "comment", mode: optionOne},
	{words: []string{"checksum"}, name: "checksum", mode: optionOne},
	{words: []string{"max_rows"}, name: "max-rows", mode: optionOne},
	{words: []string{"min_rows"}, name: "min-rows", mode: optionOne},
	{words: []string{"pack_keys"}, name: "pack-keys", mode: optionOne, foldWord: true},
	{words: []string{"password"}, name: "password", mode: optionOne},
	{words: []string{"row_format"}, name: "row-format", mode: optionOne, foldWord: true},
	{words: []string{"insert_method"}, name: "insert-method", mode: optionOne, foldWord: true},
	{words: []string{"compression"}, name: "compression", mode: optionOne, foldWord: true},
	{words: []string{"encryption"}, name: "encryption", mode: optionOne, foldWord: true},
	{words: []string{"tablespace"}, name: "tablespace", mode: optionUntilNext},
	{words: []string{"union"}, name: "union", mode: optionParen},
	{words: []string{"with"}, name: "with", mode: optionParen},
	{words: []string{"inherits"}, name: "inherits", mode: optionParen},
	{words: []string{"using"}, name: "using", mode: optionOne, foldWord: true},
	{words: []string{"strict"}, name: "strict", mode: optionFlag},
}

func parseTableOptions(tokens []sqlToken) ([]TableOption, error) {
	options := make([]TableOption, 0, minInt(len(tokens)/2+1, MaxTableOptionCount))
	seen := make(map[string]bool)
	for pos := 0; pos < len(tokens); {
		if tokens[pos].raw == "," {
			return nil, fmt.Errorf("empty or trailing table option")
		}
		spec, ok := matchTableOption(tokens, pos)
		if !ok {
			return nil, fmt.Errorf("unsupported or truncated table option near %q", tokens[pos].raw)
		}
		if seen[spec.name] {
			return nil, fmt.Errorf("duplicate table option %q is ambiguous", spec.name)
		}
		seen[spec.name] = true
		valueStart := pos + len(spec.words)
		if valueStart < len(tokens) && tokens[valueStart].raw == "=" {
			valueStart++
		}
		valueEnd := valueStart
		switch spec.mode {
		case optionFlag:
			valueEnd = valueStart
		case optionOne:
			if valueStart >= len(tokens) || tokens[valueStart].raw == "," || tokens[valueStart].kind == tokenSymbol {
				return nil, fmt.Errorf("table option %q has no value", spec.name)
			}
			valueEnd = valueStart + 1
		case optionParen:
			if valueStart >= len(tokens) || tokens[valueStart].raw != "(" {
				return nil, fmt.Errorf("table option %q requires a parenthesized value", spec.name)
			}
			close, err := matchingParen(tokens, valueStart)
			if err != nil {
				return nil, fmt.Errorf("table option %q: %w", spec.name, err)
			}
			valueEnd = close + 1
		case optionUntilNext:
			valueEnd = nextTableOption(tokens, valueStart)
			if valueEnd == valueStart {
				return nil, fmt.Errorf("table option %q has no value", spec.name)
			}
		case optionRest:
			valueEnd = len(tokens)
			if valueEnd == valueStart {
				return nil, fmt.Errorf("table option %q has no value", spec.name)
			}
		}

		valueTokens := tokens[valueStart:valueEnd]
		if spec.name == "comment" && (len(valueTokens) != 1 || valueTokens[0].kind != tokenString) {
			return nil, fmt.Errorf("table COMMENT option requires one quoted string")
		}
		value := "true"
		canonical := "true"
		if len(valueTokens) > 0 {
			if definitionSpan(valueTokens) > MaxDefinitionBytes {
				return nil, fmt.Errorf("table option %q exceeds %d-byte definition limit", spec.name, MaxDefinitionBytes)
			}
			value = renderTokens(valueTokens)
			canonical = canonicalTokens(valueTokens, spec.foldWord)
		}
		options = append(options, TableOption{Name: spec.name, Value: value, canonical: canonical})
		if len(options) > MaxTableOptionCount {
			return nil, fmt.Errorf("table option count exceeds limit of %d", MaxTableOptionCount)
		}
		pos = valueEnd
		if pos < len(tokens) && tokens[pos].raw == "," {
			pos++
			if pos == len(tokens) {
				return nil, fmt.Errorf("trailing comma leaves an incomplete table option")
			}
		}
	}
	sort.Slice(options, func(i, j int) bool { return options[i].Name < options[j].Name })
	return options, nil
}

func matchTableOption(tokens []sqlToken, pos int) (tableOptionSpec, bool) {
	for _, spec := range tableOptionSpecs {
		if pos+len(spec.words) > len(tokens) {
			continue
		}
		matched := true
		for i, word := range spec.words {
			if !tokenIsKeywordAt(tokens, pos+i, word) {
				matched = false
				break
			}
		}
		if matched {
			return spec, true
		}
	}
	return tableOptionSpec{}, false
}

func nextTableOption(tokens []sqlToken, start int) int {
	depth := 0
	for pos := start; pos < len(tokens); pos++ {
		if depth == 0 {
			if tokens[pos].raw == "," {
				return pos
			}
			if pos > start {
				if _, ok := matchTableOption(tokens, pos); ok {
					return pos
				}
			}
		}
		switch tokens[pos].raw {
		case "(":
			depth++
		case ")":
			depth--
		}
	}
	return len(tokens)
}
