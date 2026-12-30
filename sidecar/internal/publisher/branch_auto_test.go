package publisher

import (
	"strings"
	"testing"
)

func TestAutomaticSyncDecisions(t *testing.T) {
	for _, tc := range []struct{ file, local, remote, expected string }{
		{"a.js", "let first = false;", "let second;", "declarations"},
		{"a.js", "let first = false;", "let first = true;", ""},
		{"a.js", "runA();", "runB();", ""},
		{"a.css", "#grid .cell { margin: 4px; }", "#list,#table{height:100px}", "styles"},
		{"a.css", "#grid .cell { color: red; }", "#grid{color:blue}", ""},
		{"a.html", "<section id=\"one\"><h2>First</h2></section>", "<section id=\"two\"><h2>Second</h2></section>", "sections"},
		{"a.html", "<section id=\"one\"><h2>First</h2></section>", "<section id=\"one\"><h2>Second</h2></section>", ""},
		{"config.json", "true", "false", ""},
	} {
		block := conflictText{local: tc.local + "\n", remote: tc.remote + "\n"}
		item := SyncBlock{Path: tc.file}
		both := block.local + block.remote
		got := combineIndependentChanges(&item, block, both, false)
		if item.Resolution != tc.expected || (tc.expected != "" && got != both) || (tc.expected == "" && got != "") {
			t.Errorf("bad decision for %s %s vs %s: %q %q", tc.file, tc.local, tc.remote, item.Resolution, got)
		}
	}
	base := "items: await Promise.all(list.map(async row => {\n"
	local := "settings: getSettings(),\n" + base
	remote := "page: await getPage(),\n" + strings.Replace(base, "list.map", "list.filter(a => !a.hidden).map", 1)
	body := "return { other: value,\n<<<<<<< local\n" + local + "||||||| base\n" + base + "=======\n" + remote + ">>>>>>> remote\nreturn row;\n})),\n};\n"
	v := &BranchSyncView{}
	got, err := resolveBlocks("list.js", body, "local", "remote", v, false)
	if err != nil || unresolved(v.Conflicts) || !strings.Contains(got, "settings: getSettings(),\n"+remote) || strings.Count(got, "items:") != 1 {
		t.Fatalf("lost fields or filter: %v %s", err, got)
	}
	if _, err = resolveBlocks("list.js", strings.Replace(body, "||||||| base\n", "", 1), "local", "remote", v, false); err == nil {
		t.Fatal("accepted malformed markers")
	}
}

func TestHTMLSyncRequiresUniqueIDsInMergedDocument(t *testing.T) {
	const local = `<section id="one"><h2>Local</h2><input id="amount"></section>`
	const remote = `<section id="two"><h2>Remote</h2><input ATTR></section>`
	body := "<main>\n<<<<<<< left\n" + local + "\n||||||| base\n=======\n" + remote + "\n>>>>>>> right\n</main>\n"
	for _, tc := range []struct {
		attr, suffix string
		ok           bool
	}{
		{"id='amount'", "", false},
		{"ID = amount", "", false},
		{"Id = 'am&#111;unt'", "", false},
		{"id='price' id='extra'", "", false},
		{"id='price'", "<div id='amount'></div>", false},
		{"id='price'", "<!-- id='amount' -->", true},
		{"id='Amount'", "", true},
	} {
		view := &BranchSyncView{}
		result, err := resolveBlocks("a.html", strings.Replace(body, "ATTR", tc.attr, 1)+tc.suffix, "left", "right", view, false)
		if err != nil || len(view.Conflicts) != 1 || unresolved(view.Conflicts) == tc.ok || (tc.ok && !strings.Contains(result, local)) {
			t.Fatalf("attr=%s suffix=%s: %v %v", tc.attr, tc.suffix, view.Conflicts, err)
		}
	}
}
