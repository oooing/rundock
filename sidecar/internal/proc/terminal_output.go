package proc

import (
	"strings"
	"unicode/utf8"
)

// Split one terminal read at a time. A CR redraws a progress line, unless
// followed by LF (possibly in the next read). Don't rescan partial lines.
const maxLineBytes = 64 * 1024

type lineBuffer struct {
	buf     []byte
	cr      bool
	batch   []string
	onLines func([]string)
}

func newLineBuffer(onLine func(string)) *lineBuffer {
	if onLine == nil {
		return nil
	}
	return &lineBuffer{onLines: func(lines []string) {
		for _, line := range lines {
			onLine(line)
		}
	}}
}

func (lb *lineBuffer) feed(b []byte) {
	for _, c := range b {
		switch c {
		case '\r':
			lb.cr = true
		case '\n':
			lb.emit()
			lb.cr = false
		default:
			if lb.cr {
				lb.buf = lb.buf[:0]
				lb.cr = false
			}
			// Keep a UTF-8 sequence together when splitting oversized lines.
			if len(lb.buf) >= maxLineBytes && (utf8.RuneStart(c) || len(lb.buf) >= maxLineBytes+utf8.UTFMax) {
				lb.emit()
			}
			lb.buf = append(lb.buf, c)
		}
	}
	lb.flush()
}

func (lb *lineBuffer) finish() {
	lb.emit()
	lb.flush()
}

func (lb *lineBuffer) emit() {
	line := stripANSI(string(lb.buf))
	lb.buf = lb.buf[:0]
	if line != "" {
		lb.batch = append(lb.batch, line)
		if len(lb.batch) >= 128 {
			lb.flush()
		}
	}
}

func (lb *lineBuffer) flush() {
	if len(lb.batch) != 0 {
		lb.onLines(lb.batch)
		clear(lb.batch)
		lb.batch = lb.batch[:0]
	}
}

// stripANSI converts terminal output to plain log text. Cursor movement is a
// text boundary, not just decoration: removing it must not glue a URL to the
// right-aligned clock. SGR color changes, however, must not split a URL.
func stripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	out := make([]byte, 0, len(s))
	separator := func() {
		if len(out) > 0 {
			last := out[len(out)-1]
			if last != ' ' && last != '\t' && last != '\r' && last != '\n' {
				out = append(out, ' ')
			}
		}
	}
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			out = append(out, s[i])
			i++
			continue
		}
		i++
		if i == len(s) {
			break
		}
		switch s[i] {
		case '[': // CSI: final byte is in 0x40..0x7e, not only letters.
			i++
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
			if i < len(s) {
				switch s[i] {
				case 'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'f', 'd', '`':
					separator()
				}
				i++
			}
		case ']', 'P', '^', '_': // OSC/title or terminal control strings.
			i++
			for i < len(s) {
				if s[i] == 0x07 {
					i++
					break
				}
				if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		default: // Other ESC sequences, with optional intermediate bytes.
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
				i++
			}
			if i < len(s) {
				i++
			}
		}
	}
	return string(out)
}
