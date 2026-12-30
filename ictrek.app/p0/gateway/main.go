// Multi-user Vi Roam Gateway. The VOS origin never serves instance content.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const base = "/app/com.ictrek.vi-roam/"
const clientID = "com.ictrek.vi-roam"
const gate = "__Host-roamPilot"

//go:embed index.html
var page []byte

//go:embed gateway.css
var gatewayStyles []byte

// Pinned copy of apps/roam/src/web/public/sw.js. Never source a public
// service worker from a running user instance.
//
//go:embed sw.js
var publicWorker []byte

//go:embed fonts/NiphraSans-latin.woff2
var niphraSans []byte

var platform = initPlatformFromEnv(os.Getenv("PLATFORM_HOST"))
var host = os.Getenv("ROAM_HOST")
var api = os.Getenv("VOS_API")
var legacyBridgeDir = envOr("LEGACY_BRIDGE_DIR", "/bridge")
var instancesDir = envOr("INSTANCES_DIR", "/instances")
var provisionerSock = envOr("PROVISIONER_SOCK", "/prov/provisioner.sock")

var vos = &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

var (
	store  *instanceStore
	tlsMgr *tlsManager

	provisionLocksMu sync.Mutex
	provisionLocks   = make(map[string]*sync.Mutex)

	// Overrideable in tests.
	ensureBackendFn = callProvisionerEnsure
	stopBackendFn   = callProvisionerStop
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func lockForSubject(subDigest string) *sync.Mutex {
	provisionLocksMu.Lock()
	defer provisionLocksMu.Unlock()
	m := provisionLocks[subDigest]
	if m == nil {
		m = &sync.Mutex{}
		provisionLocks[subDigest] = m
	}
	return m
}

func unixTransport(sockPath string, respTimeout time.Duration) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", sockPath)
		},
		ResponseHeaderTimeout: respTimeout,
	}
}

func controlClientFor(inst instanceRecord, timeout time.Duration) *http.Client {
	sockPath := filepath.Join(inst.socketDir(legacyBridgeDir, instancesDir), "control")
	return &http.Client{
		Transport:     unixTransport(sockPath, timeout),
		Timeout:       timeout,
		CheckRedirect: vos.CheckRedirect,
	}
}

// Pi Roam 1.12 issues two base64url components (12 and 32 bytes).
// A platform JWT must never cross this boundary.
var piBearer = regexp.MustCompile(`^Bearer [A-Za-z0-9_-]{16}\.[A-Za-z0-9_-]{43}$`)

func rewriteInstanceRequest(targetHost string) func(*httputil.ProxyRequest) {
	return rewriteInstanceRequestForExternal(targetHost, targetHost)
}

func rewriteInstanceRequestForExternal(targetHost, externalHost string) func(*httputil.ProxyRequest) {
	return func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme = "http"
		p.Out.URL.Host = "instance"
		p.Out.Host = targetHost
		if externalHost != "" && !strings.EqualFold(externalHost, targetHost) {
			extOrigin := "https://" + externalHost
			targetOrigin := "https://" + targetHost
			if strings.EqualFold(p.In.Header.Get("Origin"), extOrigin) {
				p.Out.Header.Set("Origin", targetOrigin)
			}
			if ref := p.In.Header.Get("Referer"); strings.HasPrefix(strings.ToLower(ref), strings.ToLower(extOrigin)+"/") {
				p.Out.Header.Set("Referer", targetOrigin+ref[len(extOrigin):])
			} else if strings.EqualFold(ref, extOrigin) {
				p.Out.Header.Set("Referer", targetOrigin)
			}
		}
		if !piBearer.MatchString(p.In.Header.Get("Authorization")) || len(p.In.Header.Values("Authorization")) != 1 {
			p.Out.Header.Del("Authorization")
		}
		p.Out.Header.Del("Cookie")
		p.Out.Header.Del("Proxy-Authorization")
	}
}

func stripInstanceCookies(res *http.Response) error {
	// Native Pi sign-in uses a bearer token, never a platform or instance cookie.
	res.Header.Del("Set-Cookie")
	return nil
}

func modifyInstanceResponse(targetHost, externalHost, parentOrigin string) func(*http.Response) error {
	return func(res *http.Response) error {
		if err := stripInstanceCookies(res); err != nil {
			return err
		}
		if externalHost != "" && !strings.EqualFold(externalHost, targetHost) {
			targetPrefix := "https://" + targetHost
			extPrefix := "https://" + externalHost
			if loc := res.Header.Get("Location"); strings.HasPrefix(strings.ToLower(loc), strings.ToLower(targetPrefix)) {
				rest := loc[len(targetPrefix):]
				if rest == "" || strings.HasPrefix(rest, "/") {
					res.Header.Set("Location", extPrefix+rest)
				}
			}
		}
		if parentOrigin != "" {
			if csp := res.Header.Get("Content-Security-Policy"); csp != "" {
				res.Header.Set("Content-Security-Policy", rewriteInstanceCSP(csp, targetHost, externalHost, parentOrigin))
			} else {
				res.Header.Set("Content-Security-Policy", "frame-ancestors "+parentOrigin)
			}
		}
		return nil
	}
}

func proxyFor(inst instanceRecord) *httputil.ReverseProxy {
	return proxyForExternal(inst, inst.RoamHost, defaultLANPlatformOrigin())
}

func proxyForExternal(inst instanceRecord, externalHost, parentOrigin string) *httputil.ReverseProxy {
	sockPath := filepath.Join(inst.socketDir(legacyBridgeDir, instancesDir), "web")
	return &httputil.ReverseProxy{
		Transport:      unixTransport(sockPath, 20*time.Second),
		Rewrite:        rewriteInstanceRequestForExternal(inst.RoamHost, externalHost),
		ModifyResponse: modifyInstanceResponse(inst.RoamHost, externalHost, parentOrigin),
	}
}

type userInfoResult struct {
	Sub      string
	Username string
	RoleCode string
	Enabled  bool
	Disabled bool // authoritatively disabled or deleted (enable!=1 or 401/403)
	OK       bool
}

func fetchUserInfo(token string) userInfoResult {
	if token == "" {
		return userInfoResult{}
	}
	r, err := http.NewRequest("GET", api+"/userinfo", nil)
	if err != nil {
		return userInfoResult{}
	}
	r.Header.Set("Authorization", "Bearer "+token)
	res, err := vos.Do(r)
	if err != nil {
		return userInfoResult{}
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return userInfoResult{Disabled: true}
	}
	if res.StatusCode != http.StatusOK {
		return userInfoResult{}
	}
	var user struct {
		Sub               string `json:"sub"`
		PreferredUsername string `json:"preferred_username"`
		RoleCode          string `json:"role_code"`
		Enable            int    `json:"enable"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&user) != nil || user.Sub == "" {
		return userInfoResult{}
	}
	if user.Enable != 1 {
		return userInfoResult{Sub: user.Sub, Username: user.PreferredUsername, RoleCode: user.RoleCode, Disabled: true}
	}
	return userInfoResult{Sub: user.Sub, Username: user.PreferredUsername, RoleCode: user.RoleCode, Enabled: true, OK: true}
}

func authorizedFor(token, expectedSub string) (userInfoResult, bool) {
	info := fetchUserInfo(token)
	if !info.OK || !info.Enabled {
		return info, false
	}
	if expectedSub != "" && info.Sub != expectedSub {
		return info, false
	}
	// If single-owner pilot mode is explicitly forced without a store (legacy unit tests), honor OWNER_DIGEST.
	if store == nil {
		if digest := os.Getenv("OWNER_DIGEST"); digest != "" && digestSub(info.Sub) != digest {
			return info, false
		}
	}
	return info, true
}

func callProvisionerEnsure(ctx context.Context, inst instanceRecord) error {
	return callProvisionerEnsureWithOpts(ctx, inst, false)
}

func callProvisionerStop(ctx context.Context, composeProject string) error {
	body, _ := json.Marshal(map[string]string{"project": composeProject})
	client := &http.Client{
		Transport: unixTransport(provisionerSock, 120*time.Second),
		Timeout:   120 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://provisioner/stop", bytes.NewReader(body))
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
		return fmt.Errorf("provisioner stop returned %d", res.StatusCode)
	}
	return nil
}

func waitInstanceSockets(ctx context.Context, inst instanceRecord, timeout time.Duration) error {
	dir := inst.socketDir(legacyBridgeDir, instancesDir)
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		_, errWeb := os.Stat(filepath.Join(dir, "web"))
		_, errCtrl := os.Stat(filepath.Join(dir, "control"))
		if errWeb == nil && errCtrl == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("instance sockets not ready")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func ensureUserInstance(ctx context.Context, info userInfoResult) (instanceRecord, error) {
	sub := info.Sub
	subDigest := digestSub(sub)
	if store == nil {
		return instanceRecord{
			SubDigest:      subDigest,
			OwnerUsername:  info.Username,
			ComposeProject: "vr-" + subDigest[:24],
			RoamHost:       host,
			BridgeMode:     "legacy",
			Status:         "active",
		}, nil
	}
	mu := lockForSubject(subDigest)
	mu.Lock()
	defer mu.Unlock()

	inst, created, err := store.allocateForUser(subDigest, host)
	if err != nil {
		return inst, err
	}
	if info.Username != "" && inst.OwnerUsername != info.Username {
		_ = store.setOwnerUsername(subDigest, info.Username)
		inst.OwnerUsername = info.Username
	}
	wasDisabledOrStopped := inst.Status == "disabled" || inst.Status == "stopped"
	if inst.BridgeMode == "project" {
		runDir := inst.socketDir(legacyBridgeDir, instancesDir)
		if err := os.MkdirAll(runDir, 0700); err != nil {
			return inst, fmt.Errorf("prepare instance bridge dir: %w", err)
		}
		if err := ensureBackendFn(ctx, inst); err != nil {
			return inst, err
		}
		if err := waitInstanceSockets(ctx, inst, 20*time.Second); err != nil {
			return inst, err
		}
	} else {
		if wasDisabledOrStopped {
			if err := ensureBackendFn(ctx, inst); err != nil {
				return inst, err
			}
			if err := waitInstanceSockets(ctx, inst, 20*time.Second); err != nil {
				return inst, err
			}
		}
	}
	if err := store.setStatus(subDigest, "active"); err != nil {
		return inst, err
	}
	inst.Status = "active"
	if created {
		store.recordAudit(subDigest, info.Username, "owner", "instance.create", inst.ComposeProject, "ok", map[string]any{"roam_host": inst.RoamHost})
		gwSysLog.add("info", "gateway", "provisioned instance %s", inst.ComposeProject)
	} else if wasDisabledOrStopped {
		store.recordAudit(subDigest, info.Username, "owner", "instance.recover", inst.ComposeProject, "ok", nil)
		gwSysLog.add("info", "gateway", "recovered instance %s", inst.ComposeProject)
	}
	reconcileInstanceSSHPolicy(inst)
	return inst, nil
}

func handleAccountDisabled(subDigest, composeProject string) {
	sessions.revokeSubject(subDigest)
	if composeProject != "" {
		sessions.revokeProject(composeProject)
		previewSessions.revokeProject(composeProject)
	}
	if store != nil {
		_ = store.setStatus(subDigest, "disabled")
		store.recordAudit(subDigest, "", "system", "auth.account_disabled", composeProject, "ok", nil)
	}
	if composeProject == "" || store == nil {
		return
	}
	go func() {
		mu := lockForSubject(subDigest)
		mu.Lock()
		defer mu.Unlock()
		// Re-check DB status so we don't stop an instance that was just re-enabled.
		if rec, ok, err := store.getBySubDigest(subDigest); err == nil && ok && rec.Status != "disabled" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := stopBackendFn(ctx, composeProject); err != nil {
			gwSysLog.add("error", "gateway", "stop disabled instance %s: %v", composeProject, err)
		}
	}()
}

func resolveInstanceByHost(reqHost string) (instanceRecord, bool) {
	if store != nil {
		if rec, ok, err := store.getByHost(reqHost); err == nil && ok {
			return rec, true
		}
		return instanceRecord{}, false
	}
	if reqHost == host && host != "" {
		return instanceRecord{
			RoamHost:   host,
			BridgeMode: "legacy",
			Status:     "active",
		}, true
	}
	return instanceRecord{}, false
}

func allowedWorkspaceDNS(dnsName string) bool {
	if store != nil {
		if _, ok, err := store.getByDNS(dnsName); err == nil && ok {
			return true
		}
		if store.hasPreviewDNS(dnsName) {
			return true
		}
	}
	defaultName, _, err := net.SplitHostPort(host)
	return err == nil && defaultName != "" && strings.EqualFold(dnsName, defaultName)
}

func workspaceCSPOrigin() string {
	name, port, err := net.SplitHostPort(host)
	if err != nil || name == "" || port == "" {
		return "https://" + host
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".local") {
		return fmt.Sprintf("https://*.local:%s", port)
	}
	if idx := strings.IndexByte(lower, '.'); idx > 0 {
		return fmt.Sprintf("https://*%s:%s", lower[idx:], port)
	}
	return "https://" + host
}

type grant struct {
	token string
	until time.Time
}
type vault struct {
	sync.Mutex
	items map[string]grant
}

func (v *vault) put(token string, ttl time.Duration) string {
	v.Lock()
	defer v.Unlock()
	id := rand.Text()
	v.items[id] = grant{token, time.Now().Add(ttl)}
	return id
}
func (v *vault) get(id string, consume bool) string {
	v.Lock()
	defer v.Unlock()
	g := v.items[id]
	if consume {
		delete(v.items, id)
	}
	if time.Now().Before(g.until) {
		return g.token
	}
	return ""
}

var tickets = vault{items: make(map[string]grant)}

// Only the VOS page holds the renewal handle. A workspace cookie cannot extend a lease.
const leaseTTL = 150 * time.Second

type credentials struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Expires int64  `json:"expires_in"`
}

func obtain(form url.Values, expectedSub string) (credentials, userInfoResult, bool) {
	form.Set("client_id", clientID)
	res, err := vos.PostForm(api+"/token", form)
	if err != nil {
		return credentials{}, userInfoResult{}, false
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&errBody)
		disabled := errBody.Error == "invalid_grant" || res.StatusCode == http.StatusForbidden
		return credentials{}, userInfoResult{Disabled: disabled}, false
	}
	var c credentials
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&c) != nil ||
		c.Expires <= 0 || c.Expires > 86400 || c.Refresh == "" {
		return credentials{}, userInfoResult{}, false
	}
	info, ok := authorizedFor(c.Access, expectedSub)
	return c, info, ok
}

type lease struct {
	id, handle     string
	sub            string
	subDigest      string
	instance       instanceRecord
	activeHost     string
	platformOrigin string
	isGuest        bool
	collabID       string
	collabRole     string
	credentials
	until, refreshAt time.Time
	refreshing       bool
	ctx              context.Context
	cancel           context.CancelFunc
}

type registry struct {
	sync.Mutex
	byID, byHandle map[string]*lease
}

func newRegistry() *registry {
	return &registry{byID: make(map[string]*lease), byHandle: make(map[string]*lease)}
}

var sessions = newRegistry()

func (l *lease) update(c credentials, now time.Time) {
	l.credentials = c
	ttl := time.Duration(c.Expires) * time.Second
	l.refreshAt = now.Add(ttl - min(ttl/2, 2*time.Minute))
	l.until = now.Add(min(leaseTTL, ttl))
}

func (s *registry) start(c credentials, sub string, inst instanceRecord) (string, string) {
	return s.startWithOptions(c, sub, inst, inst.RoamHost, defaultLANPlatformOrigin(), false, "", "")
}

func (s *registry) startForHost(c credentials, sub string, inst instanceRecord, activeHost, platformOrigin string) (string, string) {
	return s.startWithOptions(c, sub, inst, activeHost, platformOrigin, false, "", "")
}

func (s *registry) startCollab(c credentials, sub string, inst instanceRecord, collabID, role string) (string, string) {
	return s.startWithOptions(c, sub, inst, inst.RoamHost, defaultLANPlatformOrigin(), true, collabID, role)
}

func (s *registry) startCollabForHost(c credentials, sub string, inst instanceRecord, activeHost, platformOrigin, collabID, role string) (string, string) {
	return s.startWithOptions(c, sub, inst, activeHost, platformOrigin, true, collabID, role)
}

func (s *registry) startWithOptions(c credentials, sub string, inst instanceRecord, activeHost, platformOrigin string, isGuest bool, collabID, role string) (string, string) {
	s.Lock()
	defer s.Unlock()
	if activeHost == "" {
		activeHost = inst.RoamHost
	}
	if platformOrigin == "" {
		platformOrigin = defaultLANPlatformOrigin()
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &lease{
		id:             rand.Text(),
		handle:         rand.Text(),
		sub:            sub,
		subDigest:      digestSub(sub),
		instance:       inst,
		activeHost:     activeHost,
		platformOrigin: platformOrigin,
		isGuest:        isGuest,
		collabID:       collabID,
		collabRole:     role,
		ctx:            ctx,
		cancel:         cancel,
	}
	l.update(c, time.Now())
	s.byID[l.id], s.byHandle[l.handle] = l, l
	return l.id, l.handle
}

func (s *registry) removeLocked(l *lease) {
	delete(s.byID, l.id)
	delete(s.byHandle, l.handle)
	l.cancel()
}

func (s *registry) leave(handle string) {
	s.Lock()
	defer s.Unlock()
	if l := s.byHandle[handle]; l != nil {
		s.removeLocked(l)
	}
}

func (s *registry) revokeSubject(subDigest string) {
	s.Lock()
	defer s.Unlock()
	for _, l := range s.byID {
		if l.subDigest == subDigest {
			s.removeLocked(l)
		}
	}
}

func (s *registry) revokeProject(project string) {
	s.Lock()
	defer s.Unlock()
	for _, l := range s.byID {
		if l.instance.ComposeProject == project {
			s.removeLocked(l)
		}
	}
}

func (s *registry) revokeCollab(collabID string) {
	s.Lock()
	defer s.Unlock()
	for _, l := range s.byID {
		if l.collabID == collabID {
			s.removeLocked(l)
		}
	}
}

func (s *registry) updateCollabRole(collabID, role string) {
	s.Lock()
	defer s.Unlock()
	for _, l := range s.byID {
		if l.collabID == collabID {
			l.collabRole = role
		}
	}
}

func (s *registry) prune() {
	s.Lock()
	defer s.Unlock()
	for _, l := range s.byID {
		if !time.Now().Before(l.until) {
			s.removeLocked(l)
		}
	}
}

func (s *registry) currentLease(id string) (*lease, string, context.Context) {
	s.Lock()
	defer s.Unlock()
	if l := s.byID[id]; l != nil && time.Now().Before(l.until) {
		return l, l.Access, l.ctx
	}
	return nil, "", nil
}

func (s *registry) byHandleLease(handle string) (*lease, string, context.Context) {
	s.Lock()
	defer s.Unlock()
	if l := s.byHandle[handle]; l != nil && time.Now().Before(l.until) {
		return l, l.Access, l.ctx
	}
	return nil, "", nil
}

func (s *registry) renew(handle string, subject string) (bool, bool) {
	s.Lock()
	l := s.byHandle[handle]
	if l == nil || l.refreshing || !time.Now().Before(l.until) {
		s.Unlock()
		return false, false
	}
	if subject == "" || (l.sub != "" && subject != l.sub) {
		s.removeLocked(l)
		s.Unlock()
		return false, false
	}
	l.refreshing = true
	c := l.credentials
	expectedSub := l.sub
	subDigest := l.subDigest
	composeProject := l.instance.ComposeProject
	now := time.Now()
	rotate := !now.Before(l.refreshAt)
	s.Unlock()

	var ok bool
	var info userInfoResult
	if rotate {
		c, info, ok = obtain(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.Refresh}}, expectedSub)
	} else {
		info, ok = authorizedFor(c.Access, expectedSub)
	}
	s.Lock()
	if s.byHandle[handle] != l {
		s.Unlock()
		return false, false
	}
	l.refreshing = false
	if !ok || !time.Now().Before(l.until) {
		s.removeLocked(l)
		s.Unlock()
		if info.Disabled {
			handleAccountDisabled(subDigest, composeProject)
		}
		return false, false
	}
	if rotate {
		l.update(c, now)
	} else {
		l.until = now.Add(leaseTTL)
	}
	s.Unlock()
	return true, rotate
}

func (v *vault) prune() {
	v.Lock()
	defer v.Unlock()
	for k, g := range v.items {
		if time.Now().After(g.until) {
			delete(v.items, k)
		}
	}
}

func portal(w http.ResponseWriter, r *http.Request) {
	if handleAdminRoutes(w, r) {
		return
	}
	pctx := resolvePortalContext(r)
	cspTarget := pctx.cspTarget()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "strict-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'self'; style-src 'self'; script-src 'unsafe-inline'; font-src 'self'; connect-src 'self' "+cspTarget+"; frame-src "+cspTarget+"; form-action "+cspTarget)
	if handlePreviewPortal(w, r) || handleCollabPortal(w, r) {
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET " + base + "certificate-ready":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Vi Roam</title><h1>已连接工作台</h1><p>请关闭此标签页或切回原页面。系统会自动重新检测并继续授权。</p></html>`)
	case "GET " + base + "standalone", "GET " + base + "callback":
		target := "/#/app/app-drawer/com.ictrek.vi-roam/workspace"
		if pctx.Origin != "" {
			target = pctx.Origin + target
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	case "GET " + base:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, strings.ReplaceAll(string(page), "__ROAM_HOST__", host))
	case "GET " + base + "gateway.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(gatewayStyles)
	case "GET " + base + "fonts/NiphraSans-latin.woff2":
		w.Header().Set("Content-Type", "font/woff2")
		w.Write(niphraSans)
	case "POST " + base + "leave":
		if _, ok := resolvePortalOrigin(r); !ok {
			w.WriteHeader(403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		h := r.PostFormValue("handle")
		if l, _, _ := sessions.byHandleLease(h); l != nil && store != nil {
			store.recordAudit(l.subDigest, "", "user", "auth.logout", l.instance.ComposeProject, "ok", nil)
		}
		sessions.leave(h)
		w.WriteHeader(204)
	case "POST " + base + "scheduler":
		schedulerAuthorization(w, r)
	case "POST " + base + "mounts":
		handleExternalMounts(w, r)
	case "POST " + base + "renew":
		if _, ok := resolvePortalOrigin(r); !ok {
			w.WriteHeader(403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		h := r.PostFormValue("handle")
		if l, _, _ := sessions.byHandleLease(h); l != nil && l.isGuest && store != nil {
			if col, ok, err := store.getCollaboration(l.collabID); err != nil || !ok || col.Status != "active" {
				sessions.leave(h)
				w.WriteHeader(401)
				return
			}
		}
		ok, rotated := sessions.renew(h, r.PostFormValue("sub"))
		if !ok {
			w.WriteHeader(401)
			return
		}
		if rotated {
			w.Header().Set("X-Roam-Renewal", "rotated")
		}
		w.WriteHeader(204)
	case "POST " + base + "exchange":
		originCtx, originOK := resolvePortalOrigin(r)
		if !originOK || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(403)
			return
		}
		var data struct {
			Code, Verifier, Sub string
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&data) != nil || data.Code == "" || len(data.Verifier) < 43 || data.Sub == "" {
			w.WriteHeader(400)
			return
		}
		auth, info, ok := obtain(url.Values{"grant_type": {"authorization_code"}, "redirect_uri": {"https://app.vos-platform.internal/callback"}, "code": {data.Code}, "code_verifier": {data.Verifier}}, data.Sub)
		if !ok {
			if info.Disabled {
				if store != nil {
					if rec, exists, _ := store.getBySubDigest(digestSub(data.Sub)); exists {
						handleAccountDisabled(rec.SubDigest, rec.ComposeProject)
					}
				}
			}
			if store != nil {
				store.recordAudit(digestSub(data.Sub), "", "user", "auth.denied", "", "denied", map[string]any{"surface": "workspace"})
			}
			w.WriteHeader(403)
			return
		}
		inst, err := ensureUserInstance(r.Context(), info)
		if err != nil {
			gwSysLog.add("error", "gateway", "ensure instance failed: %v", err)
			w.WriteHeader(503)
			return
		}
		externalHost := originCtx.workspaceHostFor(inst)
		w.Header().Set("Content-Type", "application/json")
		id, handle := sessions.startForHost(auth, info.Sub, inst, externalHost, originCtx.Origin)
		if store != nil {
			store.recordAudit(digestSub(info.Sub), info.Username, "owner", "auth.login", inst.ComposeProject, "ok", map[string]any{
				"remote": originCtx.IsRemote,
			})
		}
		json.NewEncoder(w).Encode(map[string]any{
			"ticket":    tickets.put(id, 30*time.Second),
			"handle":    handle,
			"roam_host": externalHost,
			"is_remote": originCtx.IsRemote,
		})
	default:
		http.NotFound(w, r)
	}
}

// Each window can release its own grant without overwriting another window's
// cookie. Strictly match the target workspace host to enforce cross-user and LAN/remote isolation.
func (s *registry) activeForHost(r *http.Request, targetHost string) (*lease, string, context.Context) {
	cookies := r.Cookies()
	for i := len(cookies) - 1; i >= 0; i-- {
		c := cookies[i]
		if strings.HasPrefix(c.Name, gate+"-") {
			if l, token, ctx := s.currentLease(c.Value); token != "" {
				boundHost := l.activeHost
				if boundHost == "" {
					boundHost = l.instance.RoamHost
				}
				if strings.EqualFold(boundHost, targetHost) {
					return l, token, ctx
				}
			}
		}
	}
	return nil, "", nil
}

func workspace(w http.ResponseWriter, r *http.Request) {
	serveWorkspace(w, r, false)
}

func remoteWorkspace(w http.ResponseWriter, r *http.Request) {
	serveWorkspace(w, r, true)
}

func serveWorkspace(w http.ResponseWriter, r *http.Request, remoteMode bool) {
	var (
		inst         instanceRecord
		externalHost string
		parentOrigin string
	)
	if remoteMode {
		if !hasTrustedRelayHeaders(r) {
			w.WriteHeader(421)
			return
		}
		sub, ok := parseRemoteSubHost(r.Host)
		if !ok {
			w.WriteHeader(421)
			return
		}
		if sub.Kind == "p" {
			handleRemotePreviewHost(w, r, sub)
			return
		}
		if store == nil {
			w.WriteHeader(503)
			return
		}
		rec, known, err := store.getBySubPrefix(sub.SubPrefix)
		if err != nil || !known {
			w.WriteHeader(421)
			return
		}
		inst = rec
		externalHost = sub.ExternalHost
		parentOrigin = sub.ParentOrigin
	} else {
		if handlePreviewHost(w, r) {
			return
		}
		fallbackOrigin := defaultLANPlatformOrigin()
		if refOrig := resolveLANOriginFromReferer(r); refOrig != "" {
			fallbackOrigin = refOrig
		}
		w.Header().Set("Cache-Control", "no-store")
		// Limit framing even if an instance omits its own CSP. Keep upstream policies intact.
		if fallbackOrigin != "" {
			w.Header().Set("Content-Security-Policy", "frame-ancestors "+fallbackOrigin)
		} else {
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		}
		rec, known := resolveInstanceByHost(r.Host)
		if !known || r.TLS == nil || !strings.EqualFold(r.TLS.ServerName, rec.dnsName()) {
			w.WriteHeader(421)
			return
		}
		inst = rec
		externalHost = rec.RoamHost
		parentOrigin = fallbackOrigin
	}

	w.Header().Set("Cache-Control", "no-store")
	if parentOrigin != "" {
		w.Header().Set("Content-Security-Policy", "frame-ancestors "+parentOrigin)
	} else {
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	}
	if r.URL.Path == "/_pilot/certificate" {
		// Show return instructions without initiating a second login.
		if r.Method != "GET" || r.Header.Get("Sec-Fetch-Dest") != "document" {
			w.WriteHeader(403)
			return
		}
		http.Redirect(w, r, parentOrigin+base+"certificate-ready", http.StatusSeeOther)
		return
	}
	if r.URL.Path == "/_pilot/reachable" {
		origin := r.Header.Get("Origin")
		allowedOrigin := parentOrigin
		if !remoteMode {
			lanOrig, ok := isAllowedLANPlatformOrigin(origin, "")
			if r.Method != "GET" || !ok {
				w.WriteHeader(403)
				return
			}
			allowedOrigin = lanOrig
			rememberLANPlatformOrigin(lanOrig)
		} else if r.Method != "GET" || origin != parentOrigin {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
		w.Header().Set("Vary", "Origin")
		if remoteMode {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		w.WriteHeader(204)
		return
	}
	if r.URL.Path == "/_pilot/start" {
		origin := r.Header.Get("Origin")
		if r.Method != "POST" {
			w.WriteHeader(403)
			return
		}
		if remoteMode {
			if origin != parentOrigin {
				w.WriteHeader(403)
				return
			}
		} else {
			if _, ok := isAllowedLANPlatformOrigin(origin, ""); !ok {
				w.WriteHeader(403)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		id := tickets.get(r.PostFormValue("ticket"), true)
		l, token, _ := sessions.currentLease(id)
		boundHost := ""
		if l != nil {
			boundHost = l.activeHost
			if boundHost == "" {
				boundHost = l.instance.RoamHost
			}
		}
		if l == nil || !strings.EqualFold(boundHost, externalHost) || l.instance.ComposeProject != inst.ComposeProject {
			w.WriteHeader(403)
			return
		}
		if l.platformOrigin != "" && origin != l.platformOrigin {
			w.WriteHeader(403)
			return
		}
		if info, ok := authorizedFor(token, l.sub); !ok {
			if info.Disabled {
				handleAccountDisabled(l.subDigest, l.instance.ComposeProject)
			}
			w.WriteHeader(403)
			return
		}
		res, err := controlClientFor(inst, 18*time.Second).Post("http://instance/login", "text/plain", nil)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		defer res.Body.Close()
		path, err := io.ReadAll(io.LimitReader(res.Body, 4096))
		if err != nil || res.StatusCode != 200 || !strings.HasPrefix(string(path), "/") || strings.HasPrefix(string(path), "//") || strings.ContainsAny(string(path), "\\\r\n") {
			w.WriteHeader(503)
			return
		}
		if _, _, active := sessions.currentLease(id); active == nil {
			w.WriteHeader(401)
			return
		}
		for _, cookie := range r.Cookies() {
			if strings.HasPrefix(cookie.Name, gate+"-") {
				if _, _, live := sessions.currentLease(cookie.Value); live == nil {
					http.SetCookie(w, &http.Cookie{Name: cookie.Name, MaxAge: -1, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteNoneMode, Partitioned: true})
				}
			}
		}
		http.SetCookie(w, &http.Cookie{Name: gate + "-" + rand.Text(), Value: id, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteNoneMode, Partitioned: true})
		w.Header().Set("Location", "https://"+externalHost+string(path))
		w.WriteHeader(303)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, "https://"+externalHost) {
		w.WriteHeader(403)
		return
	}
	if f := r.Header.Get("Sec-Fetch-Site"); f == "cross-site" && r.Method != "GET" {
		w.WriteHeader(403)
		return
	}
	// Chrome may omit the partitioned session cookie on a worker update.
	// Only this immutable script is public. Its own requests still need a grant.
	if r.URL.Path == "/sw.js" {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/sw.js" || r.Header.Get("Upgrade") != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(publicWorker)
		return
	}
	l, token, lifetime := sessions.activeForHost(r, externalHost)
	if token == "" || l == nil || lifetime == nil {
		if r.Method == "GET" && r.URL.Path == "/" && r.Header.Get("Sec-Fetch-Dest") == "document" {
			http.Redirect(w, r, parentOrigin+base+"standalone", http.StatusSeeOther)
			return
		}
		// A worker-controlled navigation can reach us as a fetch rather than
		// a document. Keep 401 so the worker won't cache a signed-out shell.
		if r.Method == "GET" && (r.URL.Path == "/" || strings.Contains(r.Header.Get("Accept"), "text/html")) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.WriteHeader(401)
			fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Vi Roam</title><h1>工作台授权已结束</h1><p>可以关闭此窗口，或<a href="%s">使用 VOS 重新登录</a>。</p></html>`, html.EscapeString(parentOrigin+base+"standalone"))
			return
		}
		w.WriteHeader(401)
		return
	}
	if info, ok := authorizedFor(token, l.sub); !ok {
		if info.Disabled {
			handleAccountDisabled(l.subDigest, l.instance.ComposeProject)
		}
		w.WriteHeader(403)
		return
	}
	if l.isGuest {
		if store != nil {
			if col, ok, err := store.getCollaboration(l.collabID); err != nil || !ok || col.Status != "active" {
				sessions.revokeCollab(l.collabID)
				w.WriteHeader(403)
				return
			} else if col.Role == "viewer" && isViewerBlockedRequest(r) {
				w.WriteHeader(403)
				return
			}
		} else if l.collabRole == "viewer" && isViewerBlockedRequest(r) {
			w.WriteHeader(403)
			return
		}
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(lifetime, cancel)
	defer stop()
	defer cancel()
	r = r.WithContext(ctx)
	if r.Header.Get("Upgrade") != "" {
		if !strings.EqualFold(r.Header.Get("Origin"), "https://"+externalHost) {
			w.WriteHeader(403)
			return
		}
		leaseID := l.id
		expectedSub := l.sub
		subDigest := l.subDigest
		composeProject := l.instance.ComposeProject
		isGuest := l.isGuest
		collabID := l.collabID
		go func() {
			t := time.NewTicker(15 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					_, current, _ := sessions.currentLease(leaseID)
					if info, ok := authorizedFor(current, expectedSub); !ok {
						if info.Disabled {
							handleAccountDisabled(subDigest, composeProject)
						}
						cancel()
						return
					}
					if isGuest && store != nil {
						if col, ok, err := store.getCollaboration(collabID); err != nil || !ok || col.Status != "active" {
							sessions.revokeCollab(collabID)
							cancel()
							return
						}
					}
				}
			}
		}()
	}
	if l.platformOrigin != "" {
		parentOrigin = l.platformOrigin
	}
	w.Header().Del("Content-Security-Policy")
	proxyForExternal(inst, externalHost, parentOrigin).ServeHTTP(w, r)
}

func main() {
	initRuntimeConfig()
	stateDir := envOr("GATEWAY_STATE_DIR", "/state")
	s, err := openStore(stateDir)
	if err != nil {
		log.Fatalf("persistent storage unavailable: %v", err)
	}
	store = s
	if err := store.seedLegacyOwner(os.Getenv("OWNER_DIGEST"), host); err != nil {
		log.Fatalf("seed legacy owner: %v", err)
	}
	tm, err := newTLSManager(stateDir, os.Getenv("ROAM_TLS_DIR"))
	if err != nil {
		log.Fatalf("init tls: %v", err)
	}
	tlsMgr = tm

	_, _ = store.pruneAuditLogs(time.Now().UTC(), auditRetentionDays)
	gwSysLog.add("info", "gateway", "gateway started (host=%s remote_device=%s)", host, remoteDeviceID)

	go func() {
		pruneTick := 0
		for range time.Tick(5 * time.Second) {
			tickets.prune()
			previewTickets.prune()
			sessions.prune()
			previewSessions.prune()
			adminSessions.prune()
			pruneTick++
			if pruneTick >= 720 { // hourly audit retention cleanup (30 days)
				pruneTick = 0
				if n, err := store.pruneAuditLogs(time.Now().UTC(), auditRetentionDays); err == nil && n > 0 {
					gwSysLog.add("info", "audit", "pruned %d expired audit records", n)
				}
			}
		}
	}()
	srv := &http.Server{
		Addr:              ":8443",
		Handler:           http.HandlerFunc(workspace),
		ReadHeaderTimeout: 5 * time.Second,
		TLSConfig:         &tls.Config{GetCertificate: tlsMgr.getCertificate(allowedWorkspaceDNS), MinVersion: tls.VersionTLS12},
	}
	go func() { log.Fatal(srv.ListenAndServeTLS("", "")) }()
	remoteAddr := envOr("REMOTE_WORKSPACE_ADDR", ":8081")
	if remoteAddr != "" {
		remoteSrv := &http.Server{
			Addr:              remoteAddr,
			Handler:           http.HandlerFunc(remoteWorkspace),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() { log.Fatal(remoteSrv.ListenAndServe()) }()
	}
	remotePortalAddr := envOr("REMOTE_PORTAL_ADDR", ":8082")
	if remotePortalAddr != "" {
		remotePortalSrv := &http.Server{
			Addr:              remotePortalAddr,
			Handler:           http.HandlerFunc(remotePortal),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() { log.Fatal(remotePortalSrv.ListenAndServe()) }()
	}
	log.Fatal((&http.Server{Addr: ":8080", Handler: http.HandlerFunc(portal), ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}
