package replace

// A hex blob can span many input buffers. Verify the whole token before
// counting it, without retaining the digits or counting identifier prefixes.
type sqlBinaryToken struct {
	started bool
	prefix  byte
	digits  bool
	invalid bool
}

func (t *sqlBinaryToken) step(c byte) bool {
	if !isSQLIdentifierByte(c) && c < 128 {
		return t.finish()
	}
	if !t.started {
		t.started = true
		t.invalid = c != '0'
		return false
	}
	if t.invalid {
		return false
	}
	switch t.prefix {
	case 0:
		t.prefix = c | 0x20
		t.invalid = t.prefix != 'x' && t.prefix != 'b'
	case 'x':
		t.digits = true
		t.invalid = !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F')
	case 'b':
		t.digits = true
		t.invalid = c != '0' && c != '1'
	}
	return false
}

func (t *sqlBinaryToken) finish() bool {
	valid := t.digits && !t.invalid
	*t = sqlBinaryToken{}
	return valid
}
