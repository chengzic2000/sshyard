package settings

import (
	"errors"
	"strconv"
)

// The anti-idle interval, in seconds (Settings.AntiIdleSeconds).
const (
	AntiIdleMin     = 30
	AntiIdleMax     = 3600
	AntiIdleDefault = 180
)

// IdleSendMax is the most bytes the anti-idle input may hold.
const IdleSendMax = 32

// Anti-idle inputs offered by name, written as ParseIdleSend reads them.
const (
	IdleSendEnter      = ""
	IdleSendSpaceEnter = ` \r`
	IdleSendNUL        = `\0`
)

// ErrIdleSend reports anti-idle input that ParseIdleSend does not take.
var ErrIdleSend = errors.New("settings: anti-idle input must be 1–32 bytes, escapes \\r \\n \\t \\e \\0 \\xHH \\\\")

// IdleSecondsOK reports an anti-idle interval in range.
func IdleSecondsOK(n int) bool { return n >= AntiIdleMin && n <= AntiIdleMax }

// ParseIdleSend is the bytes the anti-idle input s stands for: its text
// with \r, \n, \t, \e (Esc), \0 (NUL), \xHH and \\ for a backslash;
// "" is an Enter. It is 1 to IdleSendMax bytes; anything else, or an
// unknown escape, is ErrIdleSend.
func ParseIdleSend(s string) ([]byte, error) {
	if s == "" {
		return []byte{'\r'}, nil
	}
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			b = append(b, c)
			continue
		}
		if i++; i == len(s) {
			return nil, ErrIdleSend
		}
		switch s[i] {
		case 'r':
			b = append(b, '\r')
		case 'n':
			b = append(b, '\n')
		case 't':
			b = append(b, '\t')
		case 'e':
			b = append(b, 0x1b)
		case '0':
			b = append(b, 0)
		case '\\':
			b = append(b, '\\')
		case 'x':
			if i+3 > len(s) {
				return nil, ErrIdleSend
			}
			n, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				return nil, ErrIdleSend
			}
			b = append(b, byte(n))
			i += 2
		default:
			return nil, ErrIdleSend
		}
	}
	if len(b) == 0 || len(b) > IdleSendMax {
		return nil, ErrIdleSend
	}
	return b, nil
}
