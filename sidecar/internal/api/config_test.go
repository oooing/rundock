package api

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/launcher-sidecar/internal/store"
)

func TestConfigMergePreservesHistoryAndRollsBackAsOneUnit(t *testing.T) {
	s := restartTestServer(t)
	h := s.Router()
	const path = "/api/import-config"
	post := func(body string, ok bool) {
		t.Helper()
		res := requestAPI(t, h, "POST", path, []byte(body))
		if (res.Code == 200) != ok {
			t.Fatalf("import status %d: %s", res.Code, res.Body.String())
		}
	}
	read := func() store.ConfigSnapshot {
		t.Helper()
		res := requestAPI(t, h, "GET", "/api/export", nil)
		var got store.ConfigSnapshot
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || res.Code != 200 {
			t.Fatal(err, res.Code, res.Body.String())
		}
		got.ExportedAt = ""
		return got
	}
	post(`{"apps":[{"id":"one","name":"项目","groupId":"test","lastStatus":"running","accessLinks":[{"name":"首页","url":"http://localhost:5555/"}]}],"groups":[{"id":"test","name":"旧分组"}],"settings":{"rundock.ui.quickLinks.test":"[]"},"releaseProfiles":[{"appId":"one","buildMode":"local"}]}`, true)
	if err := s.Store.CreateReleaseRun(&store.ReleaseRun{ID: "sealed", AppID: "one", Status: "succeeded", TagName: "v2.1.9"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.CreateRun(&store.AppRun{AppID: "one", ID: "active", Status: "running", StartedAt: "2026-02-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	post(`{"apps":[{"id":"one","name":"别名","groupId":"test"},{"id":"two","lastStatus":"running"}],"groups":[{"id":"test","name":"新分组","order":["two","one"]}]}`, true)
	original := read()
	first, err := s.Store.GetApp("one")
	if err != nil || first.LastStatus != "running" || first.Name != "别名" || len(first.AccessLinks) != 1 || *first.GroupID != "test" {
		t.Fatal(first, err)
	}
	second, err := s.Store.GetApp("two")
	if err != nil || second.LastStatus != "stopped" {
		t.Fatal(second, err)
	}
	if len(original.Groups) != 1 || original.Groups[0].Name != "新分组" || len(original.Groups[0].Order) != 2 ||
		len(original.ReleaseProfiles) != 1 || original.ReleaseProfiles[0].BuildMode != "local" || original.Settings["rundock.ui.quickLinks.test"] != "[]" {
		t.Fatal(original)
	}
	for _, body := range []string{`null`, `{}{}`, `{"apps":[null]}`, `{"groups":[null]}`,
		`{"settings":{"grace_period_seconds":"-1"}}`, `{"releaseProfiles":[{"appId":"one","versionMode":"never"}]}`,
		`{"apps":[{"id":"one","name":"不可保存"}],"groups":[{"id":"test","name":"错误分组"}],"settings":{"rundock.ui.quickLinks.test":"lost"},"releaseProfiles":[{"appId":"missing"}]}`} {
		post(body, false)
		if got := read(); !reflect.DeepEqual(got, original) {
			t.Fatal("partial write", got)
		}
	}
	if _, err = s.Store.DB().Exec(`CREATE TRIGGER fail_profile BEFORE INSERT ON release_profiles BEGIN SELECT RAISE(ABORT,'write failure');END`); err != nil {
		t.Fatal(err)
	}
	post(`{"apps":[{"id":"one","name":"坏写入"}],"settings":{"other":"bad"},"releaseProfiles":[{"appId":"one"}]}`, false)
	if got := read(); !reflect.DeepEqual(got, original) {
		t.Fatal("failed write was partially imported", got)
	}
	post(`{"apps":[{"id":"one","accessLinks":[]}]}`, true)
	cleared, _ := s.Store.GetApp("one")
	if len(cleared.AccessLinks) != 0 {
		t.Fatal("explicit removal ignored")
	}
	history, err := s.Store.GetReleaseRun("sealed")
	if err != nil || history == nil || history.TagName != "v2.1.9" {
		t.Fatal(history, err)
	}
}

func TestExportDoesNotSilentlyReturnAnIncompleteSnapshot(t *testing.T) {
	s := restartTestServer(t)
	if _, err := s.Store.DB().Exec("DROP TABLE groups"); err != nil {
		t.Fatal(err)
	}
	res := requestAPI(t, s.Router(), "GET", "/api/export", nil)
	if res.Code != 500 {
		t.Fatal(res.Code, res.Body.String())
	}
}
