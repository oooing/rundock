package publisher

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// For adjacent edits Git may group distinct changes into the same hunk.
// Match a stable list of declarations, or independently added names. Never
// append a deleted declaration, rename a binding or choose a competing value.
func mergeDeclarations(kind *regexp.Regexp, b conflictText, body string) string {
	seen := map[string]bool{}
	if b.base == "" {
		if b.local == "" || b.remote == "" || !strings.HasSuffix(b.local, "\n") {
			return ""
		}
		for _, line := range strings.Split(strings.TrimSuffix(b.local+b.remote, "\n"), "\n") {
			m := kind.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil || seen[m[1]] || strings.Count(body, m[0]) != 1 {
				return ""
			}
			seen[m[1]] = true
		}
		return b.local + b.remote
	}
	base := strings.SplitAfter(b.base, "\n")
	local, remote := strings.SplitAfter(b.local, "\n"), strings.SplitAfter(b.remote, "\n")
	if len(base) != len(local) || len(base) != len(remote) {
		return ""
	}
	var merged strings.Builder
	for i, line := range base {
		if line == "" && local[i] == "" && remote[i] == "" {
			continue
		}
		m := kind.FindStringSubmatch(strings.TrimSpace(line))
		next, ok := independentValue(line, local[i], remote[i])
		if !ok || m == nil || seen[m[1]] {
			return ""
		}
		n := kind.FindStringSubmatch(strings.TrimSpace(next))
		if n == nil || m[1] != n[1] {
			return ""
		}
		// Preserve indentation, type, scope and the declaration keyword.
		before, _, _ := strings.Cut(line, " = ")
		after, _, _ := strings.Cut(next, " = ")
		if before != after {
			return ""
		}
		seen[m[1]] = true
		merged.WriteString(next)
	}
	return merged.String()
}

func independentValue(base, local, remote string) (string, bool) {
	switch {
	case local == remote || remote == base:
		return local, true
	case local == base:
		return remote, true
	default:
		return "", false
	}
}

// Only flat literals with the same keys, spelling, and order on both sides.
// No computed keys, getter calls, nested expressions, comments or spreads.
var (
	objectLine  = regexp.MustCompile(`^([ \t]*(?:(?:export )?const [a-zA-Z_]\w* = |return )\{)([^{}\r\n]+)(\};?\n?)$`)
	objectField = regexp.MustCompile(`^([ \t]*([a-zA-Z_]\w*)[ \t]*:[ \t]*)(true|false|null|-?[0-9]+|'[\w ./-]*'|"[\w ./-]*")([ \t]*)$`)
)

func mergeLiteralObject(b conflictText) string {
	base := objectLine.FindStringSubmatch(b.base)
	local := objectLine.FindStringSubmatch(b.local)
	remote := objectLine.FindStringSubmatch(b.remote)
	if base == nil || local == nil || remote == nil || base[1] != local[1] || base[1] != remote[1] ||
		base[3] != local[3] || base[3] != remote[3] {
		return ""
	}
	fields := strings.Split(base[2], ",")
	left, right := strings.Split(local[2], ","), strings.Split(remote[2], ",")
	if len(fields) != len(left) || len(fields) != len(right) {
		return ""
	}
	seen := map[string]bool{}
	for i, field := range fields {
		m := objectField.FindStringSubmatch(field)
		value, ok := independentValue(field, left[i], right[i])
		result := objectField.FindStringSubmatch(value)
		if !ok || m == nil || result == nil || m[1] != result[1] || m[4] != result[4] || seen[m[2]] || m[2] == "__proto__" {
			return ""
		}
		seen[m[2]] = true
		fields[i] = value
	}
	return base[1] + strings.Join(fields, ",") + base[3]
}

// Use the model only to select among lossless edits. Neither generated source
// nor a whole-side fallback can enter the candidate. In particular a coincident
// replacement (e.g. two different timeout values) has no valid proposal.
func proposeCombinedEdits(rel string, b conflictText) mergeChoice {
	switch path.Ext(rel) {
	case ".js", ".mjs", ".ts", ".tsx", ".jsx", ".go", ".py", ".vue":
	default:
		return mergeChoice{}
	}
	if b.base == "" || len(b.base)+len(b.local)+len(b.remote) > 1800 {
		return mergeChoice{}
	}
	for _, s := range []string{b.base, b.local, b.remote} {
		if strings.TrimSpace(s) == "" || strings.ContainsAny(s, "\x00\r") || strings.Contains(s, "<|") ||
			strings.Contains(s, "//") || strings.Contains(s, "/*") || strings.Contains(s, "*/") ||
			strings.Contains(s, "<!--") || strings.HasPrefix(strings.TrimSpace(s), "#") {
			return mergeChoice{}
		}
	}
	c := mergeChoice{Base: b.base, Local: b.local, Remote: b.remote}
	left, firstOK := singleInsertion(b.base, b.local)
	right, secondOK := singleInsertion(b.base, b.remote)
	if !firstOK || !secondOK || left.text == right.text || strings.Contains(left.text, right.text) || strings.Contains(right.text, left.text) {
		return mergeChoice{}
	}
	if left.at > right.at {
		left, right = right, left
	}
	if left.at == right.at {
		// Repeated literal equality tests on one variable have no side effects.
		// Do not reorder arbitrary statements, guards or calls.
		a, d := alternativeLiteral.FindStringSubmatch(left.text), alternativeLiteral.FindStringSubmatch(right.text)
		if a == nil || d == nil || a[1] != d[1] || a[2] != d[2] || a[3] == d[3] ||
			!strings.HasPrefix(b.base[left.at:], ")") ||
			!literalCondition.MatchString(b.base[:left.at]) {
			return mergeChoice{}
		}
		prefix := b.base[:left.at]
		baseline := literalCondition.FindStringSubmatch(prefix)
		if baseline[1] != a[1] || baseline[2] != a[2] || baseline[3] == a[3] || baseline[3] == d[3] {
			return mergeChoice{}
		}
		c.First = prefix + left.text + right.text + b.base[left.at:]
		c.Second = prefix + right.text + left.text + b.base[left.at:]
		return c
	}
	// A chain may gain a transform before and after the same expression.
	// Require full calls at token boundaries, never edits inside a literal.
	if !transformCall.MatchString(left.text) || !transformCall.MatchString(right.text) ||
		!callBoundary(b.base, left.at) || !callBoundary(b.base, right.at) ||
		!plainChain.MatchString(b.base[left.at:right.at]) {
		return mergeChoice{}
	}
	c.First = b.base[:left.at] + left.text + b.base[left.at:right.at] + right.text + b.base[right.at:]
	return c
}

type insertion struct {
	at   int
	text string
}

func singleInsertion(base, changed string) (insertion, bool) {
	n := len(changed) - len(base)
	if n <= 0 || n > 256 {
		return insertion{}, false
	}
	at := 0
	for at < len(base) && base[at] == changed[at] {
		at++
	}
	if base[at:] != changed[at+n:] {
		return insertion{}, false
	}
	// A shared dot or common call prefix belongs to the original expression.
	for at > 0 && changed[at-1] == changed[at+n-1] && !strings.HasPrefix(changed[at:], ".") && !strings.HasPrefix(changed[at:], " || ") {
		at--
	}
	added := changed[at : at+n]
	return insertion{at: at, text: added}, utf8.ValidString(added) && strings.TrimSpace(added) != "" && !strings.Contains(added, "\n")
}

const quotedLiteral = `(?:'([\w./:-]+)')`

var (
	literalCondition   = regexp.MustCompile(`^\s*if\s*\(([A-Za-z_]\w*) (===|==) ` + quotedLiteral + `$`)
	alternativeLiteral = regexp.MustCompile(`^ \|\| ([A-Za-z_]\w*) (===|==) ` + quotedLiteral + `$`)
	transformCall      = regexp.MustCompile(`^\.(?:(?:trim|toLowerCase|toUpperCase|strip|lower|upper)\(\)|normalize\('NF(?:C|D|KC|KD)'\)|replace\('[\w. /#-]{1,24}', ?'[\w. /#-]{0,24}'\))$`)
	plainChain         = regexp.MustCompile(`^(?:\.[A-Za-z_]\w*\(\))+$`)
)

func callBoundary(base string, at int) bool {
	if at == 0 || base[at-1] != ')' || strings.ContainsAny(base[:at], "`\n") {
		return false
	}
	prefix := base[:at]
	return strings.Count(prefix, "'")%2 == 0 && strings.Count(prefix, `"`)%2 == 0 &&
		(at == len(base) || strings.ContainsRune(".;\n,)", rune(base[at])))
}
