package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProvisionerEnsureDeduplicatesConcurrentRequests(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "access-token")
	if err := os.WriteFile(tokPath, []byte("test-app-token\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var deployed atomic.Bool
	var deployCount atomic.Int32
	vosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-app-token" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1000/app/projects/status":
			if !deployed.Load() {
				json.NewEncoder(w).Encode(map[string]any{"code": 10226, "msg": "not found"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"instance": map[string]any{"app_id": appID, "state": "deployed"},
					"runtime": map[string]any{
						"aggregate_state": "running",
						"containers":      []map[string]any{{"state": "running", "health": "healthy"}},
					},
				},
			})
		case "/v1000/app/projects/deploy_async":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode deploy: %v", err)
			}
			if body["app_id"] != appID || body["project_name"] != defaultProjectTemplate {
				t.Errorf("unexpected deploy target: %+v", body)
			}
			deployCount.Add(1)
			time.Sleep(40 * time.Millisecond)
			deployed.Store(true)
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "t-1", "state": "running"}})
		case "/v1000/async-task/get":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"status": "Completed"}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer vosSrv.Close()

	p := newProvisioner(vosSrv.URL, tokPath)
	p.pollWait = 5 * time.Millisecond
	h := p.handler()

	project := "vr-0123456789abcdef01234567"
	var wg sync.WaitGroup
	var okCount atomic.Int32
	for range 4 {
		wg.Go(func() {
			req := httptest.NewRequest(http.MethodPost, "/ensure", bytes.NewBufferString(`{"project":"`+project+`","roam_host":"m112-01234567-roam.local:1180","platform_host":"192.168.1.35:1180"}`))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code == 200 {
				okCount.Add(1)
			}
		})
	}
	wg.Wait()
	if okCount.Load() != 4 {
		t.Fatalf("expected all 4 concurrent ensures to succeed, got %d", okCount.Load())
	}
	if deployCount.Load() != 1 {
		t.Fatalf("expected exactly 1 deploy call, got %d", deployCount.Load())
	}
}

func TestProvisionerStopPreservesVolumesAndRejectsBadNames(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "access-token")
	if err := os.WriteFile(tokPath, []byte("tok-1"), 0600); err != nil {
		t.Fatal(err)
	}
	var gotRemoveVolumes any
	var gotToken string
	var removed atomic.Bool
	vosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/v1000/app/projects/remove_async":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			gotRemoveVolumes = body["remove_volumes"]
			removed.Store(true)
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "t-rm"}})
		case "/v1000/app/projects/status":
			if removed.Load() {
				json.NewEncoder(w).Encode(map[string]any{"code": 10226, "msg": "not found"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"instance": map[string]any{"app_id": appID, "state": "removing"},
				"runtime":  map[string]any{"aggregate_state": "absent"},
			}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer vosSrv.Close()

	p := newProvisioner(vosSrv.URL, tokPath)
	p.pollWait = 5 * time.Millisecond
	h := p.handler()

	// Reject arbitrary project names.
	for _, bad := range []string{"vos-app-foo", "vr-short", "../etc", "other-0123456789abcdef01234567"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/stop", bytes.NewBufferString(`{"project":"`+bad+`"}`)))
		if w.Code != 400 {
			t.Fatalf("expected 400 for %q, got %d", bad, w.Code)
		}
	}

	// Rotate token on disk and confirm fresh read + remove_volumes=false.
	if err := os.WriteFile(tokPath, []byte("tok-rotated"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/stop", bytes.NewBufferString(`{"project":"vr-abcdef0123456789abcdef01"}`)))
	if w.Code != 200 {
		t.Fatalf("stop failed: %d", w.Code)
	}
	if gotRemoveVolumes != false {
		t.Fatalf("remove_volumes must be false, got %v", gotRemoveVolumes)
	}
	if gotToken != "Bearer tok-rotated" {
		t.Fatalf("token was not re-read on rotation: %q", gotToken)
	}
}

func TestProvisionerLimitsExtMountsAndExposed(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "access-token")
	if err := os.WriteFile(tokPath, []byte("tok-p015"), 0600); err != nil {
		t.Fatal(err)
	}
	var gotEnv map[string]any
	vosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1000/app/exposed_path/list":
			json.NewEncoder(w).Encode(map[string]any{"code": 10208, "msg": "not granted"})
		case "/v1000/app/projects/list":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []map[string]any{
				{"compose_project_name": "vr-0123456789abcdef01234567", "state": "deployed"},
			}})
		case "/v1000/app/projects/status":
			if gotEnv == nil {
				json.NewEncoder(w).Encode(map[string]any{"code": 10226})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"instance": map[string]any{"app_id": appID, "state": "deployed"},
				"runtime": map[string]any{
					"aggregate_state": "running",
					"containers":      []map[string]any{{"state": "running", "health": "healthy", "image": "vi-roam:0.1.0-p0.15"}},
				},
			}})
		case "/v1000/app/projects/deploy_async":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			gotEnv, _ = body["env_vars"].(map[string]any)
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"task_id": "t-1"}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer vosSrv.Close()

	p := newProvisioner(vosSrv.URL, tokPath)
	p.instancesDir = t.TempDir()
	p.pollWait = 5 * time.Millisecond
	h := p.handler()

	// 10208 returns clean empty exposed list.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/exposed", nil))
	if w.Code != 200 {
		t.Fatalf("/exposed failed: %d", w.Code)
	}

	// Reject mounting the exposed root itself or path traversal.
	for _, bad := range []string{"/share/v/apps/com.ictrek.vi-roam/exposed", "/share/v/../etc", "relative/path"} {
		if validateExtMountPath(bad) {
			t.Fatalf("unsafe mount path accepted: %q", bad)
		}
	}

	// Valid ensure passes resource limits, platform_origins & ext mounts and creates empty-ext dir.
	payload := `{"project":"vr-0123456789abcdef01234567","roam_host":"m112-01234567-roam.local:1180","platform_host":"192.168.1.35:1180","platform_origins":"https://192.168.1.35:1180,https://0f44a2.d.ictrek.com","cpus":3,"mem_limit_mb":4096,"pids_limit":512,"ext_mounts":[{"slot":"ro1","src":"/share/v/apps/com.ictrek.vi-roam/exposed/v/public/docs","name":"public-docs"}]}`
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/ensure", bytes.NewBufferString(payload)))
	if w.Code != 200 {
		t.Fatalf("ensure with limits/mounts failed: %d", w.Code)
	}
	if gotEnv["INSTANCE_CPUS"] != "3" || gotEnv["INSTANCE_MEM_LIMIT"] != "4096m" || gotEnv["INSTANCE_PIDS_LIMIT"] != "512" || gotEnv["EXT_RO_1_NAME"] != "public-docs" || gotEnv["PLATFORM_ORIGINS"] != "https://192.168.1.35:1180,https://0f44a2.d.ictrek.com" {
		t.Fatalf("unexpected deploy env: %+v", gotEnv)
	}
	// Reject invalid platform_origins.
	badPayload := `{"project":"vr-0123456789abcdef01234567","roam_host":"m112-01234567-roam.local:1180","platform_origins":"http://evil.test"}`
	wBad := httptest.NewRecorder()
	h.ServeHTTP(wBad, httptest.NewRequest(http.MethodPost, "/ensure", bytes.NewBufferString(badPayload)))
	if wBad.Code != 400 {
		t.Fatalf("expected 400 for non-https platform_origins, got %d", wBad.Code)
	}
	if _, err := os.Stat(filepath.Join(p.instancesDir, "vr-0123456789abcdef01234567", "empty-ext")); err != nil {
		t.Fatalf("empty-ext dir missing: %v", err)
	}
}

func TestProjectTemplateSelection(t *testing.T) {
	if got := resolveProjectTemplate(""); got != defaultProjectTemplate {
		t.Fatalf("empty template: got %q want %q", got, defaultProjectTemplate)
	}
	if got := resolveProjectTemplate("vi-roam-instance-amd"); got != "vi-roam-instance-amd" {
		t.Fatalf("valid amd template: got %q", got)
	}
	if got := resolveProjectTemplate("vi-roam-instance-arm"); got != "vi-roam-instance-arm" {
		t.Fatalf("valid arm template: got %q", got)
	}
	if got := resolveProjectTemplate("../evil"); got != defaultProjectTemplate {
		t.Fatalf("invalid template should fall back to default, got %q", got)
	}
}
