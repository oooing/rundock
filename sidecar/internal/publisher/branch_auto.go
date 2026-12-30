package publisher

import (
	"context"
	"html"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tdewolff/parse/v2"
	htmlparse "github.com/tdewolff/parse/v2/html"
)

func unresolved(blocks []SyncBlock) bool {
	for _, block := range blocks {
		if block.Resolution == "" {
			return true
		}
	}
	return false
}

// A generated copy can follow an independent, conflict-free source only if
// both sides already agree on which file it mirrors. Never run project scripts.
func (s *Service) hasMatchingCopy(ctx context.Context, repo, path, local, tip, tree string) bool {
	files := func(rev string) map[string]string {
		out, err := s.gitRaw(ctx, repo, "ls-tree", "-rz", rev)
		if err != nil {
			return nil
		}
		result := map[string]string{}
		for _, row := range strings.Split(out, "\x00") {
			meta, name, ok := strings.Cut(row, "\t")
			if ok && strings.HasPrefix(meta, "100644 blob ") && filepath.Ext(name) == filepath.Ext(path) {
				result[name] = strings.TrimPrefix(meta, "100644 blob ")
			}
		}
		return result
	}
	left, right, clean := files(local), files(tip), files(tree)
	for name, hash := range left {
		if name != path && hash == left[path] && right[name] != "" && right[name] == right[path] && clean[name] == hash {
			return true
		}
	}
	return false
}

var (
	simpleDeclaration = regexp.MustCompile(`^let ([a-zA-Z_]\w*)(?: = (?:true|false|null|[0-9]+))?;$`)
	addedProperty     = regexp.MustCompile(`^([a-zA-Z_]\w*): (?:await )?[a-zA-Z_]\w*\(\),$`)
	mappedProperty    = regexp.MustCompile(`^([a-zA-Z_]\w*): await Promise\.all\(([a-zA-Z_]\w*)\.map\(async ([a-zA-Z_]\w*) => \{$`)
	section           = regexp.MustCompile(`(?s)^<section [^>]*\bid="[a-zA-Z][\w-]*"[^>]*>\s*<h2[^>]*>([^<>\r\n]{1,60})</h2>.*</section>$`)
	idRule            = regexp.MustCompile(`^(#[a-zA-Z][\w-]*(?:[ :]\.?[a-zA-Z-]+)?(?:,#[a-zA-Z][\w-]*)*)\s*\{[^{}]*\}`)
	listFilter        = regexp.MustCompile(`^\.filter\(([a-zA-Z_]\w*) => !([a-zA-Z_]\w*)\.[a-zA-Z_]\w*\)$`)
)

func combineIndependentChanges(item *SyncBlock, block conflictText, body string, mirror bool) string {
	if mirror {
		item.Resolution = "copy"
		return block.local
	}
	a, b := strings.TrimSpace(block.local), strings.TrimSpace(block.remote)
	if a == "" || b == "" {
		return ""
	}
	switch filepath.Ext(item.Path) {
	case ".js":
		if block.base != "" {
			return combineProperties(item, block, body)
		}
		x, y := simpleDeclaration.FindStringSubmatch(a), simpleDeclaration.FindStringSubmatch(b)
		if x == nil || y == nil || x[1] == y[1] {
			return ""
		}
		item.Resolution = "declarations"
	case ".html":
		x, y := section.FindStringSubmatch(a), section.FindStringSubmatch(b)
		if block.base != "" || x == nil || y == nil || x[1] == y[1] {
			return ""
		}
		for _, fragment := range []string{a, b} {
			lower := strings.ToLower(fragment)
			if strings.Count(lower, "<section") != 1 || strings.Count(lower, "</section>") != 1 || strings.Contains(lower, "<script") {
				return ""
			}
		}
		if !uniqueHTMLIDs(a+b, true) {
			return ""
		}
		item.Labels = []string{x[1], y[1]}
		item.Resolution = "sections"
	case ".css":
		if block.base != "" || !independentStyles(a, b) {
			return ""
		}
		item.Resolution = "styles"
	default:
		return ""
	}
	return block.local + block.remote
}

// Check the candidate fragments and the final document, never the diff markers.
// The HTML lexer treats embedded foreign markup as opaque, so decline it.
func uniqueHTMLIDs(document string, requireSectionIDs bool) bool {
	ids, ok := inspectHTMLIDs(document, requireSectionIDs)
	return ok && duplicateIDCount(ids) == 0
}

func duplicateIDCount(ids map[string]int) int {
	duplicates := 0
	for _, count := range ids {
		if count > 1 {
			duplicates++
		}
	}
	return duplicates
}

// Count distinct duplicate IDs, not occurrences. A clean Git merge can
// introduce duplicates without a single conflict marker in the document.
func inspectHTMLIDs(document string, requireSectionIDs bool) (map[string]int, bool) {
	lexer := htmlparse.NewLexer(parse.NewInputString(document))
	seen := make(map[string]int)
	var inTag, needsID, hasID bool
	for {
		kind, _ := lexer.Next()
		switch kind {
		case htmlparse.ErrorToken:
			return seen, lexer.Err() == io.EOF && !inTag
		case htmlparse.SVGToken, htmlparse.MathToken, htmlparse.XMLToken, htmlparse.TemplateToken:
			return nil, false
		case htmlparse.StartTagToken:
			inTag, hasID = true, false
			needsID = requireSectionIDs && string(lexer.Text()) == "section"
		case htmlparse.StartTagCloseToken, htmlparse.StartTagVoidToken:
			if needsID && !hasID {
				return nil, false
			}
			inTag = false
		case htmlparse.AttributeToken:
			if !strings.EqualFold(string(lexer.AttrKey()), "id") {
				continue
			}
			id := string(lexer.AttrVal())
			if len(id) >= 2 && (id[0] == '"' || id[0] == '\'') && id[0] == id[len(id)-1] {
				id = id[1 : len(id)-1]
			}
			id = html.UnescapeString(id)
			if hasID || id == "" || strings.ContainsAny(id, " \r\n\t\f") {
				return nil, false
			}
			seen[id]++
			hasID = true
		}
	}
}

// One side inserted a field above an existing list. The other inserted a
// different field and filtered the same list. Preserve the filter exactly.
func combineProperties(item *SyncBlock, block conflictText, body string) string {
	base := mappedProperty.FindStringSubmatch(strings.TrimSpace(block.base))
	if base == nil {
		return ""
	}
	left, rest, ok := strings.Cut(block.local, "\n")
	right, filtered, ok2 := strings.Cut(block.remote, "\n")
	if !ok || !ok2 || rest != block.base {
		return ""
	}
	a, b := addedProperty.FindStringSubmatch(strings.TrimSpace(left)), addedProperty.FindStringSubmatch(strings.TrimSpace(right))
	if a == nil || b == nil || a[1] == b[1] || a[1] == base[1] || b[1] == base[1] {
		return ""
	}
	// A field can also occur in other objects, e.g. the settings store.
	// Only combine fields at the start of a returned object literal.
	start := strings.Index(body, "<<<<<<< ")
	if start < 0 {
		return ""
	}
	previous := strings.TrimSuffix(body[:start], "\n")
	open := previous[strings.LastIndex(previous, "\n")+1:]
	if !strings.HasPrefix(strings.TrimSpace(open), "return {") {
		return ""
	}
	scope, _, found := strings.Cut(body[start:], "};")
	if !found {
		return ""
	}
	for _, key := range []string{a[1], b[1]} {
		if strings.Count(open+scope, key+":") != 1 {
			return ""
		}
	}
	prefix, suffix, _ := strings.Cut(block.base, base[2]+".map(")
	filter := strings.TrimSuffix(strings.TrimPrefix(filtered, prefix+base[2]), ".map("+suffix)
	m := listFilter.FindStringSubmatch(filter)
	if m == nil || m[1] != m[2] || filtered != prefix+base[2]+filter+".map("+suffix {
		return ""
	}
	item.Resolution = "properties"
	return left + "\n" + block.remote
}

func independentStyles(a, b string) bool {
	seen := map[string]bool{}
	for _, css := range []string{a, b} {
		current := map[string]bool{}
		for css != "" {
			m := idRule.FindStringSubmatch(css)
			if m == nil {
				return false
			}
			for _, selector := range strings.Split(m[1], ",") {
				id := strings.FieldsFunc(selector, func(c rune) bool { return c == ' ' || c == ':' })[0]
				if seen[id] {
					return false
				}
				current[id] = true
			}
			css = strings.TrimSpace(css[len(m[0]):])
		}
		seen = current
	}
	return true
}
