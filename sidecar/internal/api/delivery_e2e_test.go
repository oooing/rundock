package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/launcher-sidecar/internal/adapter"
	"github.com/launcher-sidecar/internal/delivery"
	"github.com/launcher-sidecar/internal/publisher"
	"github.com/launcher-sidecar/internal/store"
)

// Real HTTP router, SQLite, retained artifacts and HTTPS version endpoint.
// No live GitHub service or installed RunDock instance is involved.
func TestDeliveryAPIE2E(t *testing.T) {
	if os.Getenv("RUNDOCK_DELIVERY_E2E") != "1" {
		t.Skip("opt-in acceptance")
	}
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	app := &store.App{ID: "app", Name: "acceptance", Cwd: root, EntryScript: "fixture", AdapterType: "batch", Args: []string{}, Env: map[string]string{}, Tags: []string{}, PortHints: []int{}, LastStatus: "stopped"}
	if err = st.CreateApp(app); err != nil {
		t.Fatal(err)
	}
	server := New(st, nil, adapter.NewRegistry())
	defer server.Shutdown()
	httpServer := httptest.NewServer(server.Router())
	defer httpServer.Close()
	var version atomic.Value
	version.Store("0.9.0")
	versionServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"version": version.Load().(string)}})
	}))
	defer versionServer.Close()
	previousTransport := http.DefaultTransport
	http.DefaultTransport = versionServer.Client().Transport
	defer func() { http.DefaultTransport = previousTransport }()
	run := &store.ReleaseRun{ID: "delivery-api", AppID: app.ID, RepoRoot: root, Branch: "main", RemoteName: "origin", TargetVersion: "1.0.0", TagName: "v1.0.0", Status: "succeeded", Stage: "completed", CommitSHA: strings.Repeat("a", 40)}
	if err = st.CreateReleaseRun(run); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "package.zip")
	payload := []byte("retained artifact acceptance")
	if err = os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	engine := delivery.New(st)
	batch := delivery.Batch{RunID: run.ID, AppID: app.ID, GroupID: "product", Repository: "fixture/project", Account: "fixture", Commit: run.CommitSHA, Tag: run.TagName, Version: run.TargetVersion, SyncURL: versionServer.URL, SyncPointer: "/data/version"}
	if err = engine.Seal(context.Background(), batch, []delivery.Source{{TargetID: "desktop", Path: source, SHA256: hex.EncodeToString(sum[:])}}); err != nil {
		t.Fatal(err)
	}
	if err = st.UpdateReleaseDelivery(run.ID, "product", "published", 1, "https://github.com/fixture/project/releases/tag/v1.0.0", "", ""); err != nil {
		t.Fatal(err)
	}
	checks := []string{}
	request := func(method, suffix string, status int) []byte {
		t.Helper()
		req, _ := http.NewRequest(method, httpServer.URL+"/api/releases/"+run.ID+suffix, bytes.NewReader([]byte("{}")))
		req.Header.Set("Content-Type", "application/json")
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		raw, e := io.ReadAll(res.Body)
		if e != nil {
			t.Fatal(e)
		}
		if res.StatusCode != status {
			t.Fatalf("%s %s: %d %s", method, suffix, res.StatusCode, raw)
		}
		return raw
	}
	inspect := func(want string) {
		t.Helper()
		var view publisher.RunView
		raw := request("POST", "/sync", 200)
		if e := json.Unmarshal(raw, &view); e != nil {
			t.Fatal(e)
		}
		if view.Run.Status != "succeeded" || len(view.Deliveries) != 1 || view.Deliveries[0].SyncState != want {
			t.Fatalf("sync outcome: %s", raw)
		}
		if bytes.Contains(raw, []byte("syncUrl")) || bytes.Contains(raw, []byte("manifest_json")) {
			t.Fatal("internal manifest leaked")
		}
		checks = append(checks, want)
	}
	inspect("pending")
	version.Store("1.0.0")
	inspect("verified")
	request("GET", "/sync", 405)
	request("GET", "/cancel", 405)
	request("POST", "/cancel", 200)
	checks = append(checks, "cancel completed run is idempotent; mutation methods enforced")
	if err = st.UpdateReleaseRun(run.ID, "running", "delivery_publish", run.CommitSHA, "", "", false); err != nil {
		t.Fatal(err)
	}
	// This row has no live worker in this instance. Reporting a successful
	// cancellation would mislead the user and cannot stop another instance.
	before, err := st.ReleaseLogs(run.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	rejected := request("POST", "/cancel", 409)
	var failure struct{ Code string }
	if json.Unmarshal(rejected, &failure) != nil || failure.Code != "release_in_progress" {
		t.Fatal(string(rejected))
	}
	current, err := st.GetReleaseRun(run.ID)
	if err != nil || current == nil || current.Status != "running" {
		t.Fatal(current, err)
	}
	logs, e := st.ReleaseLogs(run.ID, 0, 100)
	if e != nil || len(logs) != len(before) {
		t.Fatalf("false cancellation feedback: %v", e)
	}
	batches, e := engine.Load(run.ID)
	if e != nil || len(batches) != 1 {
		t.Fatal("cancellation lost artifacts")
	}
	if e = engine.Verify(context.Background(), batches[0]); e != nil {
		t.Fatal(e)
	}
	checks = append(checks, "foreign worker cancellation refused; verified artifact batch intact")
	// Recovery may mark an abandoned run interrupted once it owns the lock.
	if err = server.Publisher.RecoverReleases(); err != nil {
		t.Fatal(err)
	}
	if current, err = st.GetReleaseRun(run.ID); err != nil || current.Status != "failed" || current.ErrorCode != "release_interrupted" {
		t.Fatal(current, err)
	}
	if err = engine.Verify(context.Background(), batches[0]); err != nil {
		t.Fatal(err)
	}
	checks = append(checks, "interrupted run recovered without losing saved artifacts")
	raw, _ := json.MarshalIndent(map[string]any{"passed": true, "boundary": "real HTTP, HTTPS, SQLite and artifact vault; publication seeded", "checks": checks}, "", "  ")
	if dir := os.Getenv("RUNDOCK_DELIVERY_EVIDENCE"); dir != "" {
		if e = os.WriteFile(filepath.Join(dir, "delivery-api-e2e.json"), raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestCancelOwnedBuildThroughHTTP(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if err = db.CreateApp(&store.App{ID: "abort", Name: "Abort", Cwd: root, EntryScript: "fixture", LastStatus: "stopped"}); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(root, ".launcher"), 0700); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"schemaVersion":1,"versionGroups":[{"id":"web","name":"Web","currentVersion":"1.2.3","versionFiles":[]}],
 "targets":[{"id":"web","name":"Web","enabled":true,"kind":"web","workingDir":".","versionGroup":"web","runner":{"type":"local"},"steps":{"build":"node wait.cjs"},"artifacts":["out/**"]}]}`
	if err = os.WriteFile(filepath.Join(root, ".launcher", "release.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "wait.cjs"), []byte("setTimeout(()=>{},30000)"), 0600); err != nil {
		t.Fatal(err)
	}
	server := New(db, nil, adapter.NewRegistry())
	defer server.Shutdown()
	httpServer := httptest.NewServer(server.Router())
	defer httpServer.Close()
	pf, err := server.Publisher.PrepareLocalBuild(context.Background(), "abort")
	if err != nil {
		t.Fatal(err)
	}
	req := publisher.LocalBuildRequest{RequestID: "cancel-task", ConfigFingerprint: pf.ConfigFingerprint, TargetIDs: []string{"web"}}
	r, err := server.Publisher.StartLocalBuild(context.Background(), "abort", req)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Publisher.Cancel(r.ID)
	waitFor := func(done func(*store.ReleaseRun) bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			row, e := db.GetReleaseRun(r.ID)
			if e != nil || row == nil {
				t.Fatal(e)
			}
			if done(row) {
				return
			}
			if row.Status != "queued" && row.Status != "running" {
				t.Fatalf("unexpected state %s (%s) %s", row.Status, row.ErrorCode, row.ErrorMessage)
			}
		}
		t.Fatal("timed out waiting for build status")
	}
	waitFor(func(row *store.ReleaseRun) bool { return row.Stage == "local_build" && row.Status == "running" })
	// A replay must refer to exactly the same worker.
	again, err := server.Publisher.StartLocalBuild(context.Background(), "abort", req)
	if err != nil || again.ID != r.ID {
		t.Fatal(again, err)
	}
	resp, err := http.Post(httpServer.URL+"/api/local-builds/"+r.ID+"/cancel", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	waitFor(func(row *store.ReleaseRun) bool {
		return row.Status == "cancelled" && row.ErrorCode == "local_build_cancelled"
	})
	targets, err := db.ReleaseTargetRuns(r.ID)
	if err != nil || len(targets) != 1 || targets[0].Status != "cancelled" || targets[0].ErrorCode != "local_build_cancelled" {
		t.Fatalf("parent and target diverged: %v %v", targets, err)
	}
	// The final state is visible just before the worker releases its reservation.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		release, busy := server.Publisher.BeginRestart()
		if busy == nil {
			release()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker held repository after cancellation: %v", busy)
		}
	}
	logs, err := db.ReleaseLogs(r.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logs {
		if strings.Contains(l.Text, "正在取消本地构建") {
			return
		}
	}
	t.Fatal("cancellation did not record feedback")
}
