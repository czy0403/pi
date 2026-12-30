package main

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed admin.html
var adminPage []byte

type adminAuthResult struct {
	User     userInfoResult
	IsAdmin  bool
	RoleName string
}

// Authoritative admin check: queries /v1000/oauth2/userinfo AND /v1000/me/permissions.
// Normal users without is_super_admin, platform:app:manage, or com.ictrek.vi-roam:admin:manage are rejected.
func fetchAdminAuth(token string) adminAuthResult {
	info := fetchUserInfo(token)
	if !info.OK || !info.Enabled {
		return adminAuthResult{User: info}
	}
	baseAPI := strings.TrimSuffix(strings.TrimRight(api, "/"), "/oauth2")
	if baseAPI == "" {
		return adminAuthResult{User: info}
	}
	req, err := http.NewRequest(http.MethodGet, baseAPI+"/me/permissions", nil)
	if err != nil {
		return adminAuthResult{User: info}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := vos.Do(req)
	if err != nil {
		return adminAuthResult{User: info}
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		// Fallback only when /me/permissions is absent on an older VOS server.
		if info.RoleCode == "system_admin" {
			return adminAuthResult{User: info, IsAdmin: true, RoleName: "system_admin"}
		}
		return adminAuthResult{User: info}
	}
	if res.StatusCode != http.StatusOK {
		return adminAuthResult{User: info}
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			IsSuperAdmin    bool     `json:"is_super_admin"`
			PermissionCodes []string `json:"permission_codes"`
			RoleCodes       []string `json:"role_codes"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&env) != nil || env.Code != 0 {
		return adminAuthResult{User: info}
	}
	if env.Data.IsSuperAdmin {
		return adminAuthResult{User: info, IsAdmin: true, RoleName: "system_admin"}
	}
	for _, code := range env.Data.PermissionCodes {
		if code == "platform:app:manage" || code == "com.ictrek.vi-roam:admin:manage" || code == "com.ictrek.vi-roam:admin:*" {
			return adminAuthResult{User: info, IsAdmin: true, RoleName: code}
		}
	}
	return adminAuthResult{User: info}
}

type adminLease struct {
	handle    string
	sub       string
	subDigest string
	username  string
	role      string
	creds     credentials
	until     time.Time
	refreshAt time.Time
}

type adminRegistry struct {
	mu     sync.Mutex
	leases map[string]*adminLease
}

var adminSessions = &adminRegistry{leases: make(map[string]*adminLease)}

func (r *adminRegistry) start(c credentials, info userInfoResult, role string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	ttl := time.Duration(c.Expires) * time.Second
	l := &adminLease{
		handle:    rand.Text(),
		sub:       info.Sub,
		subDigest: digestSub(info.Sub),
		username:  info.Username,
		role:      role,
		creds:     c,
		refreshAt: now.Add(ttl - min(ttl/2, 2*time.Minute)),
		until:     now.Add(min(10*time.Minute, ttl)),
	}
	r.leases[l.handle] = l
	return l.handle
}

func (r *adminRegistry) revoke(handle string) {
	r.mu.Lock()
	delete(r.leases, handle)
	r.mu.Unlock()
}

func (r *adminRegistry) prune() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for k, l := range r.leases {
		if !now.Before(l.until) {
			delete(r.leases, k)
		}
	}
}

// Verifies the admin handle and re-checks live VOS admin permissions.
func (r *adminRegistry) authenticate(handle string) (*adminLease, bool) {
	if handle == "" {
		return nil, false
	}
	r.mu.Lock()
	l := r.leases[handle]
	if l == nil || !time.Now().Before(l.until) {
		delete(r.leases, handle)
		r.mu.Unlock()
		return nil, false
	}
	creds := l.creds
	expectedSub := l.sub
	rotate := !time.Now().Before(l.refreshAt) && creds.Refresh != ""
	r.mu.Unlock()

	if rotate {
		next, _, ok := obtain(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {creds.Refresh}}, expectedSub)
		if !ok {
			r.revoke(handle)
			return nil, false
		}
		creds = next
	}
	auth := fetchAdminAuth(creds.Access)
	if !auth.IsAdmin || auth.User.Sub != expectedSub {
		r.revoke(handle)
		return nil, false
	}
	r.mu.Lock()
	cur := r.leases[handle]
	if cur != l {
		r.mu.Unlock()
		return nil, false
	}
	now := time.Now()
	if rotate {
		cur.creds = creds
		ttl := time.Duration(creds.Expires) * time.Second
		cur.refreshAt = now.Add(ttl - min(ttl/2, 2*time.Minute))
		cur.until = now.Add(min(10*time.Minute, ttl))
	} else {
		cur.until = now.Add(10 * time.Minute)
	}
	copyLease := *cur
	r.mu.Unlock()
	return &copyLease, true
}

type provisionerStatusView struct {
	Found          bool   `json:"found"`
	State          string `json:"state"`
	AggregateState string `json:"aggregate_state"`
	Healthy        bool   `json:"healthy"`
	Image          string `json:"image"`
	DeployedAt     string `json:"deployed_at"`
}

type instanceMetricsView struct {
	Reachable   bool    `json:"reachable"`
	Version     string  `json:"version,omitempty"`
	MemUsedMB   float64 `json:"mem_used_mb"`
	MemLimitMB  float64 `json:"mem_limit_mb"`
	CPUUsageSec float64 `json:"cpu_usage_sec"`
	PidsCurrent int     `json:"pids_current"`
	PidsMax     int     `json:"pids_max"`
	Busy        bool    `json:"busy"`
	ActiveTasks int     `json:"active_tasks"`
	UptimeSec   int64   `json:"uptime_sec"`
}

var (
	provisionerStatusFn = callProvisionerStatus
	instanceMetricsFn   = fetchInstanceMetrics
	instanceLogsFn      = fetchInstanceLogs
)

func callProvisionerStatus(ctx context.Context, project string) (provisionerStatusView, error) {
	var out provisionerStatusView
	client := &http.Client{
		Transport: unixTransport(provisionerSock, 15*time.Second),
		Timeout:   15 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://provisioner/status?project="+url.QueryEscape(project), nil)
	if err != nil {
		return out, err
	}
	res, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return out, nil
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out)
	return out, nil
}

func fetchInstanceMetrics(inst instanceRecord) instanceMetricsView {
	var out instanceMetricsView
	res, err := controlClientFor(inst, 4*time.Second).Get("http://instance/metrics")
	if err != nil {
		return out
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return out
	}
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&out) == nil {
		out.Reachable = true
	}
	return out
}

func fetchInstanceLogs(inst instanceRecord) []sysLogEntry {
	res, err := controlClientFor(inst, 4*time.Second).Get("http://instance/logs")
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	var payload struct {
		Entries []sysLogEntry `json:"entries"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 256*1024)).Decode(&payload) != nil {
		return nil
	}
	for i := range payload.Entries {
		payload.Entries[i].Message = redactText(payload.Entries[i].Message)
	}
	return payload.Entries
}

func handleAdminRoutes(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != base+"admin" && !strings.HasPrefix(path, base+"admin/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "strict-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'self'; style-src 'self'; script-src 'unsafe-inline'; font-src 'self'; connect-src 'self'")

	switch r.Method + " " + path {
	case "GET " + base + "admin":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(adminPage)
		return true

	case "POST " + base + "admin/exchange":
		if _, ok := resolvePortalOrigin(r); !ok || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		var data struct {
			Code, Verifier, Sub string
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&data) != nil || data.Code == "" || len(data.Verifier) < 43 || data.Sub == "" {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		authCreds, info, ok := obtain(url.Values{
			"grant_type":    {"authorization_code"},
			"redirect_uri":  {"https://app.vos-platform.internal/callback"},
			"code":          {data.Code},
			"code_verifier": {data.Verifier},
		}, data.Sub)
		if !ok {
			if store != nil {
				store.recordAudit(digestSub(data.Sub), "", "user", "auth.denied", "", "denied", map[string]any{"surface": "admin", "reason": "oidc_failed"})
			}
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		adminCheck := fetchAdminAuth(authCreds.Access)
		if !adminCheck.IsAdmin {
			if store != nil {
				store.recordAudit(digestSub(info.Sub), info.Username, info.RoleCode, "auth.denied", "", "denied", map[string]any{"surface": "admin", "reason": "not_admin"})
			}
			gwSysLog.add("warn", "admin", "non-admin user denied admin access (sub=%s)", digestSub(info.Sub)[:12])
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		handle := adminSessions.start(authCreds, info, adminCheck.RoleName)
		if store != nil {
			store.recordAudit(digestSub(info.Sub), info.Username, adminCheck.RoleName, "admin.login", "", "ok", nil)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"handle":   handle,
			"username": info.Username,
			"role":     adminCheck.RoleName,
		})
		return true

	case "POST " + base + "admin/leave":
		if _, ok := resolvePortalOrigin(r); !ok {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		adminSessions.revoke(r.PostFormValue("handle"))
		w.WriteHeader(http.StatusNoContent)
		return true
	}

	// All /admin/api/* endpoints require a verified LAN or remote VOS Origin and an active admin handle.
	if !strings.HasPrefix(path, base+"admin/api/") {
		http.NotFound(w, r)
		return true
	}
	if r.Header.Get("Origin") != "" {
		if _, ok := resolvePortalOrigin(r); !ok {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
	}
	if r.Method != http.MethodGet {
		if _, ok := resolvePortalOrigin(r); !ok {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
	}
	admin, ok := adminSessions.authenticate(r.Header.Get("X-Admin-Handle"))
	if !ok {
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	if store == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}

	switch r.Method + " " + path {
	case "GET " + base + "admin/api/instances":
		handleAdminListInstances(w, r, admin)
	case "POST " + base + "admin/api/instances/start":
		handleAdminStartInstance(w, r, admin)
	case "POST " + base + "admin/api/instances/stop":
		handleAdminStopInstance(w, r, admin)
	case "POST " + base + "admin/api/instances/upgrade":
		handleAdminUpgradeInstance(w, r, admin)
	case "POST " + base + "admin/api/instances/limits":
		handleAdminUpdateLimits(w, r, admin)
	case "GET " + base + "admin/api/logs":
		handleAdminLogs(w, r, admin)
	case "GET " + base + "admin/api/audit":
		handleAdminAudit(w, r, admin)
	default:
		http.NotFound(w, r)
	}
	return true
}

func handleAdminListInstances(w http.ResponseWriter, r *http.Request, _ *adminLease) {
	records, err := store.listInstances()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	type adminInstanceView struct {
		instanceRecord
		Runtime   provisionerStatusView `json:"runtime"`
		Metrics   instanceMetricsView   `json:"metrics"`
		MountCnt  int                   `json:"mount_count"`
		CollabCnt int                   `json:"collab_count"`
	}
	out := make([]adminInstanceView, 0, len(records))
	for _, rec := range records {
		rt, _ := provisionerStatusFn(r.Context(), rec.ComposeProject)
		if rt.Image != "" && rt.Image != rec.ImageVersion {
			_ = store.setImageVersion(rec.ComposeProject, rt.Image)
			rec.ImageVersion = rt.Image
		}
		var metrics instanceMetricsView
		if rt.AggregateState == "running" || rec.Status == "active" {
			metrics = instanceMetricsFn(rec)
		}
		mounts, _ := store.listMounts(rec.ComposeProject)
		collabs, _ := store.listCollaborationsByOwner(rec.SubDigest)
		activeCollabs := 0
		for _, c := range collabs {
			if c.Status == "active" {
				activeCollabs++
			}
		}
		out = append(out, adminInstanceView{
			instanceRecord: rec,
			Runtime:        rt,
			Metrics:        metrics,
			MountCnt:       len(mounts),
			CollabCnt:      activeCollabs,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"instances": out})
}

func handleAdminStartInstance(w http.ResponseWriter, r *http.Request, admin *adminLease) {
	var body struct {
		Project string `json:"project"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || body.Project == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	rec, ok, err := store.getByProject(body.Project)
	if err != nil || !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	mu := lockForSubject(rec.SubDigest)
	mu.Lock()
	defer mu.Unlock()
	if err := ensureInstanceWithConfig(r.Context(), rec, false); err != nil {
		store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.start", rec.ComposeProject, "failed", nil)
		gwSysLog.add("error", "admin", "start %s failed: %v", rec.ComposeProject, err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	_ = store.setStatus(rec.SubDigest, "active")
	store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.start", rec.ComposeProject, "ok", nil)
	gwSysLog.add("info", "admin", "started instance %s", rec.ComposeProject)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "active"})
}

func handleAdminStopInstance(w http.ResponseWriter, r *http.Request, admin *adminLease) {
	var body struct {
		Project string `json:"project"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || body.Project == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	rec, ok, err := store.getByProject(body.Project)
	if err != nil || !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	mu := lockForSubject(rec.SubDigest)
	mu.Lock()
	defer mu.Unlock()
	sessions.revokeProject(rec.ComposeProject)
	previewSessions.revokeProject(rec.ComposeProject)
	if err := stopBackendFn(r.Context(), rec.ComposeProject); err != nil {
		store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.stop", rec.ComposeProject, "failed", nil)
		gwSysLog.add("error", "admin", "stop %s failed: %v", rec.ComposeProject, err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	_ = store.setStatus(rec.SubDigest, "stopped")
	store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.stop", rec.ComposeProject, "ok", nil)
	gwSysLog.add("info", "admin", "stopped instance %s (volumes preserved)", rec.ComposeProject)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "stopped"})
}

func handleAdminUpgradeInstance(w http.ResponseWriter, r *http.Request, admin *adminLease) {
	var body struct {
		Project string `json:"project"`
		Force   bool   `json:"force"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || body.Project == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	rec, ok, err := store.getByProject(body.Project)
	if err != nil || !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !body.Force {
		metrics := instanceMetricsFn(rec)
		if metrics.Reachable && metrics.Busy {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]any{
				"busy":         true,
				"active_tasks": metrics.ActiveTasks,
				"message":      "instance has active tasks; wait until idle or confirm force upgrade",
			})
			return
		}
	}
	mu := lockForSubject(rec.SubDigest)
	mu.Lock()
	defer mu.Unlock()
	if err := ensureInstanceWithConfig(r.Context(), rec, true); err != nil {
		store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.upgrade", rec.ComposeProject, "failed", map[string]any{"force": body.Force})
		gwSysLog.add("error", "admin", "upgrade %s failed: %v", rec.ComposeProject, err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	_ = store.setStatus(rec.SubDigest, "active")
	if rt, err := provisionerStatusFn(r.Context(), rec.ComposeProject); err == nil && rt.Image != "" {
		_ = store.setImageVersion(rec.ComposeProject, rt.Image)
	}
	store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.upgrade", rec.ComposeProject, "ok", map[string]any{"force": body.Force})
	gwSysLog.add("info", "admin", "upgraded instance %s", rec.ComposeProject)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "upgraded"})
}

func handleAdminUpdateLimits(w http.ResponseWriter, r *http.Request, admin *adminLease) {
	var body struct {
		Project    string  `json:"project"`
		CPULimit   float64 `json:"cpu_limit"`
		MemLimitMB int     `json:"mem_limit_mb"`
		PidsLimit  int     `json:"pids_limit"`
		ApplyNow   bool    `json:"apply_now"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body) != nil || body.Project == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if body.CPULimit < 0.5 || body.CPULimit > 32 || body.MemLimitMB < 256 || body.MemLimitMB > 65536 || body.PidsLimit < 64 || body.PidsLimit > 4096 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	rec, ok, err := store.getByProject(body.Project)
	if err != nil || !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err := store.updateLimits(rec.ComposeProject, body.CPULimit, body.MemLimitMB, body.PidsLimit); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	rec.CPULimit = body.CPULimit
	rec.MemLimitMB = body.MemLimitMB
	rec.PidsLimit = body.PidsLimit
	if body.ApplyNow && rec.Status == "active" {
		mu := lockForSubject(rec.SubDigest)
		mu.Lock()
		err := ensureInstanceWithConfig(r.Context(), rec, true)
		mu.Unlock()
		if err != nil {
			store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.limits.update", rec.ComposeProject, "apply_failed", map[string]any{
				"cpu_limit": body.CPULimit, "mem_limit_mb": body.MemLimitMB, "pids_limit": body.PidsLimit,
			})
			w.WriteHeader(http.StatusBadGateway)
			return
		}
	}
	store.recordAudit(admin.subDigest, admin.username, admin.role, "instance.limits.update", rec.ComposeProject, "ok", map[string]any{
		"cpu_limit": body.CPULimit, "mem_limit_mb": body.MemLimitMB, "pids_limit": body.PidsLimit, "apply_now": body.ApplyNow,
	})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "updated"})
}

func handleAdminLogs(w http.ResponseWriter, r *http.Request, admin *adminLease) {
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var instLogs []sysLogEntry
	if project != "" {
		if rec, ok, err := store.getByProject(project); err == nil && ok {
			instLogs = instanceLogsFn(rec)
		}
	}
	if instLogs == nil {
		instLogs = []sysLogEntry{}
	}
	store.recordAudit(admin.subDigest, admin.username, admin.role, "admin.logs.read", project, "ok", nil)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"gateway_logs":  gwSysLog.recent(limit),
		"instance_logs": instLogs,
	})
}

func handleAdminAudit(w http.ResponseWriter, r *http.Request, _ *adminLease) {
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	entries, err := store.listAuditLogs(action, project, limit)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"retention_days": auditRetentionDays,
		"entries":        entries,
	})
}

func buildEnsureExtMounts(project string) []extSlotPayload {
	if store == nil {
		return nil
	}
	mounts, err := store.listMounts(project)
	if err != nil || len(mounts) == 0 {
		return nil
	}
	out := make([]extSlotPayload, 0, len(mounts))
	for _, m := range mounts {
		out = append(out, extSlotPayload{
			Slot: m.Slot,
			Src:  m.HostPath,
			Name: m.Label,
		})
	}
	return out
}

func ensureInstanceWithConfig(ctx context.Context, inst instanceRecord, redeploy bool) error {
	if !redeploy && ensureBackendFn != nil {
		if err := ensureBackendFn(ctx, inst); err != nil {
			return err
		}
		return waitInstanceSockets(ctx, inst, 20*time.Second)
	}
	if err := ensureBackendWithOptsFn(ctx, inst, redeploy); err != nil {
		return err
	}
	return waitInstanceSockets(ctx, inst, 20*time.Second)
}

type extSlotPayload struct {
	Slot string `json:"slot"`
	Src  string `json:"src"`
	Name string `json:"name"`
}

var ensureBackendWithOptsFn = callProvisionerEnsureWithOpts

func callProvisionerEnsureWithOpts(ctx context.Context, inst instanceRecord, redeploy bool) error {
	cpus, memMB, pids := inst.normalizedLimits()
	payload := map[string]any{
		"project":          inst.ComposeProject,
		"roam_host":        inst.RoamHost,
		"platform_host":    strings.TrimPrefix(defaultLANPlatformOrigin(), "https://"),
		"platform_origins": trustedPlatformOriginsCSV(),
		"cpus":             cpus,
		"mem_limit_mb":     memMB,
		"pids_limit":       pids,
		"ext_mounts":       buildEnsureExtMounts(inst.ComposeProject),
		"redeploy":         redeploy,
	}
	body, _ := json.Marshal(payload)
	client := &http.Client{
		Transport: unixTransport(provisionerSock, 210*time.Second),
		Timeout:   210 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://provisioner/ensure", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return io.ErrUnexpectedEOF
	}
	return nil
}
