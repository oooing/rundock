package publisher

import (
	"github.com/launcher-sidecar/internal/store"
	"path/filepath"
	"testing"
)

func TestRestartReservationExcludesCommands(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st)
	repo := t.TempDir()
	if !s.reserve(repo) {
		t.Fatal("reserve")
	}
	if _, err = s.BeginRestart(); err == nil {
		t.Fatal("restart allowed during build/check/release")
	}
	s.release(repo)
	resume, err := s.BeginRestart()
	if err != nil {
		t.Fatal(err)
	}
	if s.reserve(repo) || !s.repositoryBusy(repo) {
		t.Fatal("command raced restart")
	}
	if _, err = s.BeginRestart(); err == nil {
		t.Fatal("parallel restart allowed")
	}
	resume()
	if !s.reserve(repo) {
		t.Fatal("restart did not release reservation")
	}
	s.release(repo)
}

func TestManagedRestartsHoldThePublisherUntilTheLastOneFinishes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st)
	first, err := s.BeginProjectRestart()
	if err != nil {
		t.Fatal(err)
	}
	last, err := s.BeginProjectRestart()
	if err != nil {
		t.Fatal(err)
	}
	first()
	repo := t.TempDir()
	if s.reserve(repo) {
		t.Fatal("release started while second project still restarting")
	}
	if _, err := s.BeginRestart(); err == nil {
		t.Fatal("desktop restart raced project restart")
	}
	last()
	if !s.reserve(repo) {
		t.Fatal("publisher remained locked")
	}
	defer s.release(repo)
	if _, err := s.BeginProjectRestart(); err == nil {
		t.Fatal("restart interrupted a release")
	}
}
