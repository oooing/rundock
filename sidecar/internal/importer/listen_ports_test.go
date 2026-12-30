package importer

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestDeclaredListenPortsSeparateDependenciesFromBindings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "start.cmd")
	err := os.WriteFile(p, []byte("set PROXY=http://127.0.0.1:7890\nset DATABASE_URL=http://localhost:5432\nset PORT=3000\nnode server --port 8100\nrem rundock:ready http://localhost:9100/health\n# rundock:open http://[::1]:9200/\n"), 0600)
	if err != nil {
		t.Fatal(err)
	}
	got := DeclaredListenPorts(p)
	sort.Ints(got)
	if !reflect.DeepEqual(got, []int{3000, 8100, 9100, 9200}) {
		t.Fatal(got)
	}
	// Import candidates must not include shared proxy or database dependencies.
	hints := DeclaredListenPorts(p)
	sort.Ints(hints)
	if !reflect.DeepEqual(hints, []int{3000, 8100, 9100, 9200}) {
		t.Fatal(hints)
	}
}

func TestPortHintsAllowExplicitBindingsOnAnyPort(t *testing.T) {
	p := filepath.Join(t.TempDir(), "start.cmd")
	if err := os.WriteFile(p, []byte("set PROXY=http://127.0.0.1:7890\nnode server --port 7890\nnode server --port 7890\nnode server --port 8009\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got := DeclaredListenPorts(p)
	sort.Ints(got)
	if !reflect.DeepEqual(got, []int{7890, 8009}) {
		t.Fatal(got)
	}
}

func TestExplicitEndpointDoesNotConsumeQueryParametersOrTruncatedNumbers(t *testing.T) {
	text := "\ufeffrem rundock:open http://127.0.0.2:5123/?port=5678\nset PORT=123456\nnode app.js --port=3100\nset PROXY=http://example.com/?q=x&port=3104\nset SERVER_PORT=3101"
	got := ListenPortsIn(text)
	if !reflect.DeepEqual(got, []int{3100, 3101, 5123}) {
		t.Fatal(got)
	}
}
