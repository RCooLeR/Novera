package csv

import "strings"

// CSV inequalities compare signed decimal strings exactly. A code with
// leading zeros becomes a number only when a numeric operation was chosen.
type decimal struct {
	negative          bool
	integer, fraction string
}

func parseDecimal(value string) (decimal, bool) {
	value = strings.TrimSpace(value)
	negative := strings.HasPrefix(value, "-")
	if negative || strings.HasPrefix(value, "+") {
		value = value[1:]
	}
	integer, fraction, _ := strings.Cut(value, ".")
	if integer == "" && fraction == "" {
		return decimal{}, false
	}
	for _, digits := range []string{integer, fraction} {
		for i := range len(digits) {
			if digits[i] < '0' || digits[i] > '9' {
				return decimal{}, false
			}
		}
	}
	integer = strings.TrimLeft(integer, "0")
	fraction = strings.TrimRight(fraction, "0")
	return decimal{negative: negative && (integer != "" || fraction != ""), integer: integer, fraction: fraction}, true
}

func (a decimal) compare(b decimal) int {
	if a.negative != b.negative {
		if a.negative {
			return -1
		}
		return 1
	}
	sign := 1
	if a.negative {
		sign = -1
	}
	if len(a.integer) != len(b.integer) {
		return sign * (len(a.integer) - len(b.integer))
	}
	if cmp := strings.Compare(a.integer, b.integer); cmp != 0 {
		return sign * cmp
	}
	return sign * strings.Compare(a.fraction, b.fraction)
}
