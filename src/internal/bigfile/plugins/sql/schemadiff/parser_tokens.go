package schemadiff

import (
	"strconv"
	"strings"
)

func wordSet(words string) map[string]bool {
	set := make(map[string]bool)
	for word := range strings.FieldsSeq(words) {
		set[word] = true
	}
	return set
}

func canonicalTokens(tokens []sqlToken, foldAllWords bool) string {
	var out strings.Builder
	for _, token := range tokens {
		marker := byte('p')
		value := token.raw
		switch token.kind {
		case tokenWord:
			lower := strings.ToLower(token.raw)
			if foldAllWords || semanticKeywords[lower] {
				marker = 'k'
				value = lower
			} else {
				marker = 'i'
				value = identifierTokenKey(token)
			}
		case tokenQuotedIdentifier:
			marker = 'i'
			value = identifierTokenKey(token)
		case tokenString:
			marker = 's'
		case tokenNumber:
			marker = 'n'
		case tokenSymbol:
			marker = 'p'
		}
		out.WriteByte(marker)
		out.WriteString(strconv.Itoa(len(value)))
		out.WriteByte(':')
		out.WriteString(value)
		out.WriteByte(';')
	}
	return out.String()
}

func renderTokens(tokens []sqlToken) string {
	var out strings.Builder
	for i, token := range tokens {
		if i > 0 && tokenNeedsSpace(tokens[i-1], token) {
			out.WriteByte(' ')
		}
		out.WriteString(token.raw)
	}
	return out.String()
}

func tokenNeedsSpace(previous, current sqlToken) bool {
	if current.raw == ")" || current.raw == "," || current.raw == ";" || current.raw == "." {
		return false
	}
	if previous.raw == "(" || previous.raw == "." {
		return false
	}
	if previous.raw == "," {
		return false
	}
	if current.raw == "(" {
		return false
	}
	return true
}

func definitionSpan(tokens []sqlToken) int {
	if len(tokens) == 0 {
		return 0
	}
	return tokens[len(tokens)-1].end - tokens[0].start
}

func isIdentifierToken(token sqlToken) bool {
	return token.kind == tokenWord || token.kind == tokenQuotedIdentifier
}

func identifierValue(token sqlToken) string {
	if token.kind == tokenQuotedIdentifier {
		return token.value
	}
	return token.raw
}

func identifierTokenKey(token sqlToken) string {
	if token.kind != tokenQuotedIdentifier {
		return "bare:" + token.raw
	}
	value := token.value
	if isPortableLowerBareIdentifier(value) && !semanticKeywords[value] {
		return "bare:" + value
	}
	quote := "?"
	if token.raw != "" {
		quote = token.raw[:1]
	}
	return "quoted:" + quote + ":" + value
}

func isPortableLowerBareIdentifier(value string) bool {
	if value == "" || strings.ToLower(value) != value || !isWordStart(value[0]) || value[0] >= 0x80 {
		return false
	}
	for i := 1; i < len(value); i++ {
		if !isWordContinue(value[i]) || value[i] >= 0x80 {
			return false
		}
	}
	return true
}

func tokenIsKeywordAt(tokens []sqlToken, pos int, keyword string) bool {
	return pos >= 0 && pos < len(tokens) && tokens[pos].kind == tokenWord && strings.EqualFold(tokens[pos].raw, keyword)
}

var semanticKeywords = func() map[string]bool {
	result := wordSet(`
		array as asc auto_increment autoincrement bigint binary bit blob bool boolean by
		cascade case cast char character check collate column comment compression conflict
		constraint create current_date current_time current_timestamp date datetime decimal
		default deferrable delete desc distinct double else end enum exists false first float
		foreign generated identity if in initially int integer interval key last localtime
		localtimestamp long match mediumint national no not null numeric on primary real
		references restrict set smallint spatial stored table text then time timestamp tinyint
		true unique unsigned update using uuid values varchar varying virtual when with without
		zerofill zone precision always rowid engine charset fulltext index temporary temp
		unlogged replace or partition inherits strict tablespace
	`)
	for word := range knownTypeWords {
		result[word] = true
	}
	for word := range typeContinuationWords {
		result[word] = true
	}
	for word := range columnClauseWords {
		result[word] = true
	}
	for word := range tableElementKeywords {
		result[word] = true
	}
	for _, spec := range tableOptionSpecs {
		for _, word := range spec.words {
			result[word] = true
		}
	}
	return result
}()
