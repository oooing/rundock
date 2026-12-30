package store

import (
	"path/filepath"
	"testing"
)

func TestDashboardReadOnlyAndMemoryFallback(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "reads.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.dashboard == st.db {
		t.Fatal("file-backed WAL database reused the writer")
	}
	if _, err := st.dashboard.Exec("DELETE FROM apps"); err == nil {
		t.Fatal("dashboard connection accepted a write")
	}

	mem, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	if err := mem.CreateApp(&App{ID: "m", Name: "memory"}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := mem.Dashboard()
	if err != nil || len(rows) != 1 || rows[0].ID != "m" {
		t.Fatalf("in-memory dashboard lost data: %v, %v", rows, err)
	}
}
