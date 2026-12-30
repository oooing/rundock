package proc

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStripANSI(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"WXT clock", "\x1b[32m√\x1b[0m Started dev server @ http://localhost:3000\x1b[95G13:01:58", "√ Started dev server @ http://localhost:3000 13:01:58"},
		{"colors inside URL", "http://local\x1b[34mhost:3000\x1b[0m", "http://localhost:3000"},
		{"title BEL", "\x1b]0;npm\x07ready", "ready"},
		{"title ST", "\x1b]0;npm\x1b\\ready", "ready"},
		{"hyperlink", "\x1b]8;;http://localhost:3000\x1b\\http://localhost:3000\x1b]8;;\x1b\\", "http://localhost:3000"},
		{"CSI nonletter final", "\x1b[200~ready\x1b[201~", "ready"},
		{"erase and unicode", "\x1b[2K✓ 启动完成", "✓ 启动完成"},
		{"cursor row column", "ready\x1b[2;90H13:01:58", "ready 13:01:58"},
		{"incomplete control", "ready\x1b[", "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripANSI(tc.input); got != tc.want {
				t.Fatalf("stripANSI() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTerminalProgressAndExitTail(t *testing.T) {
	var lines []string
	b := newLineBuffer(func(line string) { lines = append(lines, line) })
	b.feed([]byte("正常\r"))
	b.feed([]byte("\n"))
	block := []byte(strings.Repeat("12%\r", 1024))
	for i := 0; i < 2048; i++ {
		b.feed(block)
	}
	if len(b.buf) > len(block) || len(lines) != 1 {
		t.Fatalf("progress grew to %d bytes, %d lines", len(b.buf), len(lines))
	}
	for _, c := range []byte("100%\r\n\x1b[31m错误退出\x1b[0m") {
		b.feed([]byte{c})
	}
	b.finish()
	b.finish()
	if !slices.Equal(lines, []string{"正常", "100%", "错误退出"}) {
		t.Fatalf("incomplete output %q", lines)
	}
}

func TestOversizedOutputPreservesUTF8AndOrder(t *testing.T) {
	var lines []string
	b := newLineBuffer(func(line string) {
		if !utf8.ValidString(line) || len(line) > maxLineBytes+utf8.UTFMax {
			t.Fatalf("bad chunk of %d bytes", len(line))
		}
		lines = append(lines, line)
	})
	text := strings.Repeat("章", maxLineBytes+11)
	b.feed([]byte(text))
	b.finish()
	if strings.Join(lines, "") != text {
		t.Fatal("bytes dropped or duplicated")
	}
}
