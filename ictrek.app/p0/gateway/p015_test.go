package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setupP015Env(t *testing.T) (*instanceStore, *httptest.Server, func()) {
	t.Helper()
	origStore, origHost, origPlatform, origAPI := store, host, platform, api
	origInstDir, origEnsure, origEnsureOpts, origStop := instancesDir, ensureBackendFn, ensureBackendWithOptsFn, stopBackendFn
	origSessions, origPreviewSessions, origAdminSessions := sessions, previewSessions, adminSessions
	origProvStatus, origProvExposed, origMetrics, origLogs, origSyncSSH := provisionerStatusFn, provisionerExposedFn, instanceMetricsFn, instanceLogsFn, syncSSHPolicyFn

	host = "m112-roam.local:1180"
	platform = "https://192.168.1.35:1180"
	instancesDir = t.TempDir()
	sessions = newRegistry()
	previewSessions = &previewRegistry{byID: make(map[string]*previewLease), byHandle: make(map[string]*previewLease)}
	adminSessions = &adminRegistry{leases: make(map[string]*adminLease)}

	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store = s

	vosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			code := r.PostFormValue("code")
			fmt.Fprintf(w, `{"access_token":"tok-%s","refresh_token":"ref-%s","expires_in":300}`, code, code)
		case "/oauth2/userinfo":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			switch tok {
			case "tok-admin":
				fmt.Fprint(w, `{"sub":"sub-admin","preferred_username":"admin","role_code":"system_admin","enable":1}`)
			case "tok-alice":
				fmt.Fprint(w, `{"sub":"sub-alice","preferred_username":"alice","role_code":"normal_user","enable":1}`)
			case "tok-bob":
				fmt.Fprint(w, `{"sub":"sub-bob","preferred_username":"bob","role_code":"normal_user","enable":1}`)
			case "tok-charlie":
				fmt.Fprint(w, `{"sub":"sub-charlie","preferred_username":"charlie","role_code":"normal_user","enable":1}`)
			default:
				w.WriteHeader(401)
			}
		case "/me/permissions":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			switch tok {
			case "tok-admin":
				fmt.Fprint(w, `{"code":0,"data":{"is_super_admin":true,"permission_codes":["platform:app:manage"],"role_codes":["system_admin"]}}`)
			case "tok-alice", "tok-bob", "tok-charlie":
				fmt.Fprint(w, `{"code":0,"data":{"is_super_admin":false,"permission_codes":[],"role_codes":["normal_user"]}}`)
			default:
				w.WriteHeader(401)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	api = vosSrv.URL + "/oauth2"

	makeSockets := func(inst instanceRecord) {
		dir := inst.socketDir(legacyBridgeDir, instancesDir)
		_ = os.MkdirAll(dir, 0700)
		_ = os.WriteFile(filepath.Join(dir, "web"), nil, 0600)
		_ = os.WriteFile(filepath.Join(dir, "control"), nil, 0600)
	}
	ensureBackendFn = func(_ context.Context, inst instanceRecord) error {
		makeSockets(inst)
		return nil
	}
	ensureBackendWithOptsFn = func(_ context.Context, inst instanceRecord, _ bool) error {
		makeSockets(inst)
		return nil
	}
	stopBackendFn = func(_ context.Context, _ string) error { return nil }
	provisionerStatusFn = func(_ context.Context, _ string) (provisionerStatusView, error) {
		return provisionerStatusView{Found: true, State: "deployed", AggregateState: "running", Healthy: true, Image: "vi-roam:0.1.0-p0.15"}, nil
	}
	instanceMetricsFn = func(_ instanceRecord) instanceMetricsView {
		return instanceMetricsView{Reachable: true, Version: "0.1.0-p0.15", MemUsedMB: 256, MemLimitMB: 3072, PidsCurrent: 12}
	}
	instanceLogsFn = func(_ instanceRecord) []sysLogEntry {
		return []sysLogEntry{{Timestamp: time.Now().UTC().Format(time.RFC3339), Level: "info", Component: "instance", Message: "ready Bearer supersecret123"}}
	}
	syncSSHPolicyFn = func(_ instanceRecord, _ bool) error { return nil }

	cleanup := func() {
		vosSrv.Close()
		s.Close()
		store, host, platform, api = origStore, origHost, origPlatform, origAPI
		instancesDir, ensureBackendFn, ensureBackendWithOptsFn, stopBackendFn = origInstDir, origEnsure, origEnsureOpts, origStop
		sessions, previewSessions, adminSessions = origSessions, origPreviewSessions, origAdminSessions
		provisionerStatusFn, provisionerExposedFn, instanceMetricsFn, instanceLogsFn, syncSSHPolicyFn = origProvStatus, origProvExposed, origMetrics, origLogs, origSyncSSH
	}
	return s, vosSrv, cleanup
}

func exchangeWorkspaceUser(t *testing.T, code, sub string) (ticket, handle, roamHost string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"code": code, "verifier": strings.Repeat("v", 48), "sub": sub})
	req := httptest.NewRequest(http.MethodPost, platform+base+"exchange", bytes.NewReader(body))
	req.Header.Set("Origin", platform)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	portal(w, req)
	if w.Code != 200 {
		t.Fatalf("workspace exchange %s failed: %d", sub, w.Code)
	}
	var out map[string]string
	json.NewDecoder(w.Body).Decode(&out)
	return out["ticket"], out["handle"], out["roam_host"]
}

func TestAdminRBACBoundaryLimitsUpgradeAndAuditRetention(t *testing.T) {
	s, _, cleanup := setupP015Env(t)
	defer cleanup()

	// Provision Alice's instance first.
	_, _, _ = exchangeWorkspaceUser(t, "alice", "sub-alice")
	aliceInst, ok, _ := s.getBySubDigest(digestSub("sub-alice"))
	if !ok {
		t.Fatal("alice instance missing")
	}

	// 1. Normal user MUST be denied admin exchange and admin APIs.
	body, _ := json.Marshal(map[string]string{"code": "alice", "verifier": strings.Repeat("v", 48), "sub": "sub-alice"})
	req := httptest.NewRequest(http.MethodPost, platform+base+"admin/exchange", bytes.NewReader(body))
	req.Header.Set("Origin", platform)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	portal(w, req)
	if w.Code != 403 {
		t.Fatalf("normal user must get 403 on admin exchange, got %d", w.Code)
	}

	// Direct API call without admin handle -> 403.
	w = httptest.NewRecorder()
	portal(w, httptest.NewRequest(http.MethodGet, platform+base+"admin/api/instances", nil))
	if w.Code != 403 {
		t.Fatalf("unauthenticated admin API must return 403, got %d", w.Code)
	}

	// 2. Admin user succeeds.
	adminBody, _ := json.Marshal(map[string]string{"code": "admin", "verifier": strings.Repeat("v", 48), "sub": "sub-admin"})
	req = httptest.NewRequest(http.MethodPost, platform+base+"admin/exchange", bytes.NewReader(adminBody))
	req.Header.Set("Origin", platform)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	portal(w, req)
	if w.Code != 200 {
		t.Fatalf("admin exchange failed: %d", w.Code)
	}
	var adminOut map[string]string
	json.NewDecoder(w.Body).Decode(&adminOut)
	adminHandle := adminOut["handle"]

	// List instances.
	req = httptest.NewRequest(http.MethodGet, platform+base+"admin/api/instances", nil)
	req.Header.Set("X-Admin-Handle", adminHandle)
	w = httptest.NewRecorder()
	portal(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), aliceInst.ComposeProject) {
		t.Fatalf("admin list instances failed: %d %s", w.Code, w.Body.String())
	}

	// Busy instance upgrade returns 409 unless forced.
	instanceMetricsFn = func(_ instanceRecord) instanceMetricsView {
		return instanceMetricsView{Reachable: true, Busy: true, ActiveTasks: 2}
	}
	upgBody, _ := json.Marshal(map[string]any{"project": aliceInst.ComposeProject, "force": false})
	req = httptest.NewRequest(http.MethodPost, platform+base+"admin/api/instances/upgrade", bytes.NewReader(upgBody))
	req.Header.Set("Origin", platform)
	req.Header.Set("X-Admin-Handle", adminHandle)
	w = httptest.NewRecorder()
	portal(w, req)
	if w.Code != 409 {
		t.Fatalf("busy instance upgrade must return 409, got %d", w.Code)
	}

	// Force upgrade succeeds.
	upgForce, _ := json.Marshal(map[string]any{"project": aliceInst.ComposeProject, "force": true})
	req = httptest.NewRequest(http.MethodPost, platform+base+"admin/api/instances/upgrade", bytes.NewReader(upgForce))
	req.Header.Set("Origin", platform)
	req.Header.Set("X-Admin-Handle", adminHandle)
	w = httptest.NewRecorder()
	portal(w, req)
	if w.Code != 200 {
		t.Fatalf("force upgrade failed: %d", w.Code)
	}

	// Update resource limits.
	limBody, _ := json.Marshal(map[string]any{"project": aliceInst.ComposeProject, "cpu_limit": 4.0, "mem_limit_mb": 4096, "pids_limit": 512, "apply_now": false})
	req = httptest.NewRequest(http.MethodPost, platform+base+"admin/api/instances/limits", bytes.NewReader(limBody))
	req.Header.Set("Origin", platform)
	req.Header.Set("X-Admin-Handle", adminHandle)
	w = httptest.NewRecorder()
	portal(w, req)
	if w.Code != 200 {
		t.Fatalf("limits update failed: %d", w.Code)
	}
	updatedInst, _, _ := s.getByProject(aliceInst.ComposeProject)
	if updatedInst.CPULimit != 4.0 || updatedInst.MemLimitMB != 4096 || updatedInst.PidsLimit != 512 {
		t.Fatalf("limits not persisted: %+v", updatedInst)
	}

	// Logs redaction check.
	gwSysLog.add("info", "test", "leaked Bearer abcdef123456 token=xyz999 secret=topsecret")
	req = httptest.NewRequest(http.MethodGet, platform+base+"admin/api/logs?project="+aliceInst.ComposeProject, nil)
	req.Header.Set("X-Admin-Handle", adminHandle)
	w = httptest.NewRecorder()
	portal(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "abcdef123456") || strings.Contains(w.Body.String(), "topsecret") {
		t.Fatalf("logs not redacted: %s", w.Body.String())
	}

	// Audit redaction + 30-day pruning check.
	now := time.Now().UTC()
	_ = s.recordAuditAt(now.Add(-31*24*time.Hour), "old", "old", "admin", "old.action", "", "ok", map[string]any{"secret": "nope", "safe": "yes"})
	_ = s.recordAuditAt(now.Add(-5*24*time.Hour), "recent", "recent", "admin", "recent.action", "", "ok", map[string]any{"token": "nope", "password": "p", "safe": "ok"})
	pruned, err := s.pruneAuditLogs(now, 30)
	if err != nil || pruned != 1 {
		t.Fatalf("expected 1 pruned audit row, got %d err=%v", pruned, err)
	}
	req = httptest.NewRequest(http.MethodGet, platform+base+"admin/api/audit?action=recent.action", nil)
	req.Header.Set("X-Admin-Handle", adminHandle)
	w = httptest.NewRecorder()
	portal(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "nope") || !strings.Contains(w.Body.String(), "recent.action") {
		t.Fatalf("audit query failed or leaked sensitive keys: %d %s", w.Code, w.Body.String())
	}
}

func TestExternalDirectoryIsolationAndRevocation(t *testing.T) {
	s, _, cleanup := setupP015Env(t)
	defer cleanup()

	_, aliceHandle, _ := exchangeWorkspaceUser(t, "alice", "sub-alice")
	aliceInst, _, _ := s.getBySubDigest(digestSub("sub-alice"))

	var redeploys atomic.Int32
	ensureBackendWithOptsFn = func(_ context.Context, inst instanceRecord, redeploy bool) error {
		if redeploy {
			redeploys.Add(1)
		}
		dir := inst.socketDir(legacyBridgeDir, instancesDir)
		_ = os.MkdirAll(dir, 0700)
		_ = os.WriteFile(filepath.Join(dir, "web"), nil, 0600)
		_ = os.WriteFile(filepath.Join(dir, "control"), nil, 0600)
		return nil
	}

	roTrue := true
	roFalse := false
	currentExposed := exposedListDTO{
		ExposedPath: "/share/vol1/apps/com.ictrek.vi-roam/exposed",
		Items: []exposedGrantDTO{
			{GrantID: "g-alice-rw", TargetKind: "user_directory", VolumeUUID: "vol1", Permission: "rw", Source: "/share/vol1/users/alice/data", Mounted: true, RO: &roFalse, UserID: "sub-alice"},
			{GrantID: "g-bob-rw", TargetKind: "user_directory", VolumeUUID: "vol1", Permission: "rw", Source: "/share/vol1/users/bob/data", Mounted: true, RO: &roFalse, UserID: "sub-bob"},
			{GrantID: "g-pub-ro", TargetKind: "public_directory", VolumeUUID: "vol1", Permission: "ro", Source: "/share/vol1/public/docs", Mounted: true, RO: &roTrue, PublicDirectoryUUID: "pd-1"},
		},
	}
	provisionerExposedFn = func(_ context.Context) (exposedListDTO, error) {
		return currentExposed, nil
	}

	callMounts := func(vals url.Values) *httptest.ResponseRecorder {
		vals.Set("handle", aliceHandle)
		req := httptest.NewRequest(http.MethodPost, platform+base+"mounts", strings.NewReader(vals.Encode()))
		req.Header.Set("Origin", platform)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		portal(w, req)
		return w
	}

	// Alice lists mounts: MUST see g-alice-rw and g-pub-ro, NEVER g-bob-rw!
	w := callMounts(url.Values{"action": {"list"}})
	if w.Code != 200 || strings.Contains(w.Body.String(), "g-bob-rw") || !strings.Contains(w.Body.String(), "g-alice-rw") {
		t.Fatalf("mount isolation failed: %d %s", w.Code, w.Body.String())
	}

	// Alice trying to mount Bob's directory -> 403!
	w = callMounts(url.Values{"action": {"mount"}, "grant_id": {"g-bob-rw"}, "mode": {"ro"}})
	if w.Code != 403 {
		t.Fatalf("cross-user mount must return 403, got %d", w.Code)
	}

	// Alice trying to mount ro-only public dir as rw -> 403!
	w = callMounts(url.Values{"action": {"mount"}, "grant_id": {"g-pub-ro"}, "mode": {"rw"}})
	if w.Code != 403 {
		t.Fatalf("rw on ro-only admin grant must return 403, got %d", w.Code)
	}

	// Alice mounts public dir with default mode (ro) -> 200 and redeploys instance.
	w = callMounts(url.Values{"action": {"mount"}, "grant_id": {"g-pub-ro"}})
	if w.Code != 200 || redeploys.Load() != 1 {
		t.Fatalf("default ro mount failed: code=%d redeploys=%d", w.Code, redeploys.Load())
	}
	mounts, _ := s.listMounts(aliceInst.ComposeProject)
	if len(mounts) != 1 || mounts[0].Mode != "ro" || mounts[0].Slot != "ro1" {
		t.Fatalf("unexpected mount record: %+v", mounts)
	}

	// Admin revokes g-pub-ro in VOS -> next reconcile immediately removes it and redeploys!
	currentExposed.Items = currentExposed.Items[:2]
	w = callMounts(url.Values{"action": {"list"}})
	if w.Code != 200 || redeploys.Load() != 2 {
		t.Fatalf("revoked VOS grant did not reconcile/redeploy: code=%d redeploys=%d", w.Code, redeploys.Load())
	}
	mounts, _ = s.listMounts(aliceInst.ComposeProject)
	if len(mounts) != 0 {
		t.Fatalf("revoked mount still persisted: %+v", mounts)
	}
}

func TestPreviewOriginIsolationSharingAndImmediateRevocation(t *testing.T) {
	_, _, cleanup := setupP015Env(t)
	defer cleanup()

	_, aliceHandle, _ := exchangeWorkspaceUser(t, "alice", "sub-alice")

	callPV := func(vals url.Values) *httptest.ResponseRecorder {
		vals.Set("handle", aliceHandle)
		req := httptest.NewRequest(http.MethodPost, platform+base+"previews", strings.NewReader(vals.Encode()))
		req.Header.Set("Origin", platform)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		portal(w, req)
		return w
	}

	// Reserved internal port (43127) must be rejected.
	if w := callPV(url.Values{"action": {"create"}, "port": {"43127"}}); w.Code != 400 {
		t.Fatalf("reserved port must be rejected, got %d", w.Code)
	}

	// Valid dev port 3000 succeeds on isolated -preview.local origin.
	w := callPV(url.Values{"action": {"create"}, "port": {"3000"}, "title": {"Frontend"}})
	if w.Code != 200 {
		t.Fatalf("create preview failed: %d", w.Code)
	}
	var created struct {
		Preview previewRecord `json:"preview"`
	}
	json.NewDecoder(w.Body).Decode(&created)
	pv := created.Preview
	if !strings.Contains(pv.PreviewHost, "-preview.local:1180") || !allowedWorkspaceDNS(pv.dnsName()) {
		t.Fatalf("unexpected preview host: %s", pv.PreviewHost)
	}

	exchangePV := func(code, sub string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"code": code, "verifier": strings.Repeat("v", 48), "sub": sub, "preview_id": pv.ID})
		req := httptest.NewRequest(http.MethodPost, platform+base+"preview-exchange", bytes.NewReader(b))
		req.Header.Set("Origin", platform)
		req.Header.Set("Content-Type", "application/json")
		rw := httptest.NewRecorder()
		portal(rw, req)
		return rw
	}

	// Unshared Bob is denied (403).
	if rw := exchangePV("bob", "sub-bob"); rw.Code != 403 {
		t.Fatalf("unshared user must get 403, got %d", rw.Code)
	}

	// Alice shares with Bob.
	if w := callPV(url.Values{"action": {"share"}, "id": {pv.ID}, "guest_username": {"bob"}}); w.Code != 200 {
		t.Fatalf("share preview failed: %d", w.Code)
	}
	// Bob now succeeds and gets an active preview lease.
	bobEx := exchangePV("bob", "sub-bob")
	if bobEx.Code != 200 {
		t.Fatalf("shared user bob exchange failed: %d", bobEx.Code)
	}
	var bobGrant struct {
		Ticket string `json:"ticket"`
		Handle string `json:"handle"`
	}
	json.NewDecoder(bobEx.Body).Decode(&bobGrant)
	leaseID := previewTickets.get(bobGrant.Ticket, false)
	lease := previewSessions.current(leaseID)
	if lease == nil {
		t.Fatal("expected active preview lease for bob")
	}

	// Charlie is still denied (403).
	if rw := exchangePV("charlie", "sub-charlie"); rw.Code != 403 {
		t.Fatalf("unshared charlie must get 403, got %d", rw.Code)
	}

	// Alice revokes Bob -> active lease context MUST cancel immediately and re-exchange returns 403.
	if w := callPV(url.Values{"action": {"unshare"}, "id": {pv.ID}, "guest_username": {"bob"}}); w.Code != 200 {
		t.Fatalf("unshare failed: %d", w.Code)
	}
	if lease.ctx.Err() == nil || previewSessions.current(leaseID) != nil {
		t.Fatal("revoked preview lease was not immediately cancelled")
	}
	if rw := exchangePV("bob", "sub-bob"); rw.Code != 403 {
		t.Fatalf("revoked bob must get 403 on retry, got %d", rw.Code)
	}
}

func TestCollaborationRolesRiskGuardSSHRestrictionAndRevocation(t *testing.T) {
	_, _, cleanup := setupP015Env(t)
	defer cleanup()

	_, aliceHandle, _ := exchangeWorkspaceUser(t, "alice", "sub-alice")

	var lastSSHRestricted atomic.Bool
	syncSSHPolicyFn = func(_ instanceRecord, restricted bool) error {
		lastSSHRestricted.Store(restricted)
		return nil
	}

	callCollab := func(handle string, vals url.Values) *httptest.ResponseRecorder {
		vals.Set("handle", handle)
		req := httptest.NewRequest(http.MethodPost, platform+base+"collab", strings.NewReader(vals.Encode()))
		req.Header.Set("Origin", platform)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		portal(w, req)
		return w
	}

	// 1. Inviting participant without risk_confirmed MUST return 428.
	if w := callCollab(aliceHandle, url.Values{"action": {"invite"}, "guest_username": {"bob"}, "role": {"participant"}}); w.Code != 428 {
		t.Fatalf("participant invite without risk confirmation must return 428, got %d", w.Code)
	}

	// 2. Default Viewer invite succeeds and automatically restricts SSH (allow_ssh defaults to false).
	w := callCollab(aliceHandle, url.Values{"action": {"invite"}, "guest_username": {"bob"}})
	if w.Code != 200 {
		t.Fatalf("default viewer invite failed: %d", w.Code)
	}
	if !lastSSHRestricted.Load() {
		t.Fatal("expected SSH to be restricted when active collaboration has allow_ssh=false")
	}
	var invOut struct {
		Collaboration collaborationRecord `json:"collaboration"`
	}
	json.NewDecoder(w.Body).Decode(&invOut)
	col := invOut.Collaboration
	if col.Role != "viewer" || col.AllowSSH {
		t.Fatalf("unexpected default collaboration: %+v", col)
	}

	// 3. Uninvited Charlie gets 403 on collab-exchange.
	joinCollab := func(code, sub string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"code": code, "verifier": strings.Repeat("v", 48), "sub": sub, "collab_id": col.ID})
		req := httptest.NewRequest(http.MethodPost, platform+base+"collab-exchange", bytes.NewReader(b))
		req.Header.Set("Origin", platform)
		req.Header.Set("Content-Type", "application/json")
		rw := httptest.NewRecorder()
		portal(rw, req)
		return rw
	}
	if rw := joinCollab("charlie", "sub-charlie"); rw.Code != 403 {
		t.Fatalf("uninvited charlie must get 403, got %d", rw.Code)
	}

	// 4. Invited Bob joins and gets a guest lease.
	bobJoin := joinCollab("bob", "sub-bob")
	if bobJoin.Code != 200 {
		t.Fatalf("bob collab join failed: %d", bobJoin.Code)
	}
	var bobData struct {
		Ticket   string `json:"ticket"`
		Handle   string `json:"handle"`
		RoamHost string `json:"roam_host"`
	}
	json.NewDecoder(bobJoin.Body).Decode(&bobData)
	guestLease, _, guestCtx := sessions.byHandleLease(bobData.Handle)
	if guestLease == nil || !guestLease.isGuest || guestLease.collabRole != "viewer" {
		t.Fatalf("unexpected guest lease: %+v", guestLease)
	}

	// Guest lease CANNOT call owner-only endpoints (/collab, /mounts, /previews, /scheduler).
	if w := callCollab(bobData.Handle, url.Values{"action": {"list"}}); w.Code != 401 {
		t.Fatalf("guest lease must not manage collaborations, got %d", w.Code)
	}

	// Viewer guest cannot send mutating POST requests to the workspace.
	mutReq := httptest.NewRequest(http.MethodPost, "https://"+bobData.RoamHost+"/api/mutate", strings.NewReader("{}"))
	mutReq.TLS.ServerName = strings.Split(bobData.RoamHost, ":")[0]
	mutReq.Header.Set("Origin", "https://"+bobData.RoamHost)
	mutReq.AddCookie(&http.Cookie{Name: gate + "-g1", Value: guestLease.id})
	mutW := httptest.NewRecorder()
	workspace(mutW, mutReq)
	if mutW.Code != 403 {
		t.Fatalf("viewer guest POST must be blocked with 403, got %d", mutW.Code)
	}

	// 5. Alice revokes Bob -> active guest context cancels immediately, SSH restriction lifts, running_tasks reported!
	instanceMetricsFn = func(_ instanceRecord) instanceMetricsView {
		return instanceMetricsView{Reachable: true, Busy: true, ActiveTasks: 1}
	}
	revW := callCollab(aliceHandle, url.Values{"action": {"revoke"}, "id": {col.ID}})
	if revW.Code != 200 {
		t.Fatalf("collab revoke failed: %d", revW.Code)
	}
	var revRes struct {
		Revoked      bool `json:"revoked"`
		RunningTasks int  `json:"running_tasks"`
	}
	json.NewDecoder(revW.Body).Decode(&revRes)
	if !revRes.Revoked || revRes.RunningTasks != 1 {
		t.Fatalf("unexpected revoke response: %+v", revRes)
	}
	if guestCtx.Err() == nil {
		t.Fatal("revoked guest lease context was not cancelled immediately")
	}
	if lastSSHRestricted.Load() {
		t.Fatal("SSH restriction should be lifted once no restricted collaborations remain")
	}
	if rw := joinCollab("bob", "sub-bob"); rw.Code != 403 {
		t.Fatalf("revoked bob must get 403 on retry, got %d", rw.Code)
	}
}
