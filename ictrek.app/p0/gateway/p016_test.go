package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withRemoteConfig(t *testing.T, lanPlatform, lanRoam, devID, domains string) func() {
	t.Helper()
	origPlatform, origHost := platform, host
	origDevID, origDomains := remoteDeviceID, remoteDomains
	platform = lanPlatform
	host = lanRoam
	remoteDeviceID = normalizeRemoteDeviceID(devID)
	remoteDomains = parseRemoteDomains(domains)
	return func() {
		platform = origPlatform
		host = origHost
		remoteDeviceID = origDevID
		remoteDomains = origDomains
	}
}

func TestRemotePortalOriginValidation(t *testing.T) {
	defer withRemoteConfig(t, "https://192.168.1.35:1180", "m112-roam.local:1180", "0f44a2", "d.ictrek.com,d.cd220.ictrek.internal")()

	// LAN origin passes without relay headers.
	rLan := httptest.NewRequest("POST", "https://192.168.1.35:1180"+base+"leave", nil)
	rLan.Header.Set("Origin", "https://192.168.1.35:1180")
	ctx, ok := resolvePortalOrigin(rLan)
	if !ok || ctx.IsRemote || ctx.Origin != "https://192.168.1.35:1180" {
		t.Fatalf("LAN origin failed: ok=%v ctx=%+v", ok, ctx)
	}

	// Verified remote origin on LAN (:8080, without remote portal context) MUST be rejected
	// even if relay headers are spoofed by a LAN client.
	rRemSpoof := httptest.NewRequest("POST", "http://0f44a2.d.ictrek.com"+base+"leave", nil)
	rRemSpoof.Host = "0f44a2.d.ictrek.com"
	rRemSpoof.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	rRemSpoof.Header.Set("X-Forwarded-Proto", "https")
	rRemSpoof.Header.Set("X-VOS-Device-Id", "0f44a2")
	if _, ok := resolvePortalOrigin(rRemSpoof); ok {
		t.Fatal("LAN portal (:8080) must reject spoofed remote relay headers")
	}

	// Verified remote origin passes on web-internal remote portal (:8082) when relay headers and Host match.
	rRem := rRemSpoof.WithContext(context.WithValue(rRemSpoof.Context(), portalRemoteCtxKey{}, true))
	ctx, ok = resolvePortalOrigin(rRem)
	if !ok || !ctx.IsRemote || ctx.Origin != "https://0f44a2.d.ictrek.com" || ctx.RemoteDomain != "d.ictrek.com" {
		t.Fatalf("remote origin failed: ok=%v ctx=%+v", ok, ctx)
	}

	// Verified remote origin also passes via VOS Traefik web-internal (:1182) which
	// overwrites X-Forwarded-Proto to http while preserving X-VOS-Device-Id.
	rRem1182 := httptest.NewRequest("POST", "http://0f44a2.d.ictrek.com"+base+"leave", nil)
	rRem1182 = rRem1182.WithContext(context.WithValue(rRem1182.Context(), portalRemoteCtxKey{}, true))
	rRem1182.Host = "0f44a2.d.ictrek.com"
	rRem1182.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	rRem1182.Header.Set("X-Forwarded-Proto", "http")
	rRem1182.Header.Set("X-VOS-Device-Id", "0f44a2")
	ctx1182, ok1182 := resolvePortalOrigin(rRem1182)
	if !ok1182 || !ctx1182.IsRemote || ctx1182.Origin != "https://0f44a2.d.ictrek.com" {
		t.Fatalf("remote origin via Traefik :1182 failed: ok=%v ctx=%+v", ok1182, ctx1182)
	}

	// WebSocket Upgrade through Traefik web-internal (:1182) carries X-Forwarded-Proto: ws/wss.
	wsHdrReq := httptest.NewRequest("GET", "http://0f44a2--r-f81f12de.d.ictrek.com/chord", nil)
	wsHdrReq.Host = "0f44a2--r-f81f12de.d.ictrek.com"
	wsHdrReq.Header.Set("Upgrade", "websocket")
	wsHdrReq.Header.Set("X-Forwarded-Proto", "ws")
	wsHdrReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	if !hasTrustedRelayHeaders(wsHdrReq) {
		t.Fatal("expected Traefik WebSocket X-Forwarded-Proto: ws to be trusted with matching X-VOS-Device-Id")
	}
	// Non-upgrade request with X-Forwarded-Proto: ws must be rejected.
	wsHdrReq.Header.Del("Upgrade")
	if hasTrustedRelayHeaders(wsHdrReq) {
		t.Fatal("expected non-upgrade X-Forwarded-Proto: ws to be rejected")
	}

	// Negative cases must all fail closed.
	negatives := []struct {
		name, host, origin, proto, devID string
	}{
		{"missing device header", "0f44a2.d.ictrek.com", "https://0f44a2.d.ictrek.com", "https", ""},
		{"wrong device header", "0f44a2.d.ictrek.com", "https://0f44a2.d.ictrek.com", "https", "deadbe"},
		{"missing proto header", "0f44a2.d.ictrek.com", "https://0f44a2.d.ictrek.com", "", "0f44a2"},
		{"http origin scheme", "0f44a2.d.ictrek.com", "http://0f44a2.d.ictrek.com", "http", "0f44a2"},
		{"untrusted domain", "0f44a2.evil.com", "https://0f44a2.evil.com", "https", "0f44a2"},
		{"host origin mismatch", "other.d.ictrek.com", "https://0f44a2.d.ictrek.com", "https", "0f44a2"},
		{"subhost cannot act as portal", "0f44a2--r-f81f12de.d.ictrek.com", "https://0f44a2--r-f81f12de.d.ictrek.com", "https", "0f44a2"},
	}
	for _, tc := range negatives {
		req := httptest.NewRequest("POST", "http://"+tc.host+base+"leave", nil)
		req = req.WithContext(context.WithValue(req.Context(), portalRemoteCtxKey{}, true))
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		if tc.proto != "" {
			req.Header.Set("X-Forwarded-Proto", tc.proto)
		}
		if tc.devID != "" {
			req.Header.Set("X-VOS-Device-Id", tc.devID)
		}
		if _, ok := resolvePortalOrigin(req); ok {
			t.Fatalf("expected reject for %s", tc.name)
		}
	}

	// Empty REMOTE_DEVICE_ID disables remote access entirely.
	remoteDeviceID = ""
	if _, ok := resolvePortalOrigin(rRem); ok {
		t.Fatal("expected remote disabled when REMOTE_DEVICE_ID empty")
	}
}

func TestRemoteSubHostParsing(t *testing.T) {
	defer withRemoteConfig(t, "https://192.168.1.35:1180", "m112-roam.local:1180", "0f44a2", "d.ictrek.com")()

	sub, ok := parseRemoteSubHost("0f44a2--r-f81f12de.d.ictrek.com:443")
	if !ok || sub.Kind != "r" || sub.SubPrefix != "f81f12de" || sub.ExternalHost != "0f44a2--r-f81f12de.d.ictrek.com" || sub.ParentOrigin != "https://0f44a2.d.ictrek.com" {
		t.Fatalf("unexpected workspace parse: ok=%v sub=%+v", ok, sub)
	}
	pv, ok := parseRemoteSubHost("0f44a2--p-f81f12de.d.ictrek.com")
	if !ok || pv.Kind != "p" || pv.SubPrefix != "f81f12de" || pv.ParentOrigin != "https://0f44a2.d.ictrek.com" {
		t.Fatalf("unexpected preview parse: ok=%v sub=%+v", ok, pv)
	}

	for _, bad := range []string{
		"0f44a2.d.ictrek.com",
		"sub.0f44a2--r-f81f12de.d.ictrek.com",
		"deadbe--r-f81f12de.d.ictrek.com",
		"0f44a2--x-f81f12de.d.ictrek.com",
		"0f44a2--r-zzzzzzzz.d.ictrek.com",
		"0f44a2--r-f81f12de.evil.com",
	} {
		if _, ok := parseRemoteSubHost(bad); ok {
			t.Fatalf("expected reject for %q", bad)
		}
	}
}

func TestRewriteFrameAncestorsCSP(t *testing.T) {
	in := "default-src 'none'; script-src https://m112-roam.local:1180/_chord/web/ 'nonce-abc==' 'wasm-unsafe-eval'; connect-src 'self' wss://m112-roam.local:1180; base-uri 'none'; frame-ancestors https://192.168.1.35:1180; worker-src 'self'"
	got := rewriteInstanceCSP(in, "m112-roam.local:1180", "0f44a2--r-f81f12de.d.ictrek.com", "https://0f44a2.d.ictrek.com")
	if !strings.Contains(got, "default-src 'none'") || !strings.Contains(got, "'nonce-abc=='") || !strings.Contains(got, "base-uri 'none'") || !strings.Contains(got, "worker-src 'self'") {
		t.Fatalf("other CSP directives altered: %q", got)
	}
	if strings.Contains(got, "m112-roam.local") || strings.Contains(got, "192.168.1.35") {
		t.Fatalf("LAN origins leaked in remote CSP: %q", got)
	}
	if !strings.Contains(got, "script-src https://0f44a2--r-f81f12de.d.ictrek.com/_chord/web/ 'nonce-abc=='") {
		t.Fatalf("script-src origin not rewritten: %q", got)
	}
	if !strings.Contains(got, "connect-src 'self' wss://0f44a2--r-f81f12de.d.ictrek.com;") {
		t.Fatalf("connect-src wss origin not rewritten: %q", got)
	}
	if !strings.Contains(got, "frame-ancestors https://0f44a2.d.ictrek.com") {
		t.Fatalf("frame-ancestors not replaced: %q", got)
	}
}

func startMockInstanceSockets(t *testing.T, sockDir string) (cleanup func(), lastReq *http.Header, lastHost *string) {
	t.Helper()
	if err := os.MkdirAll(sockDir, 0700); err != nil {
		t.Fatal(err)
	}
	var capturedHeader http.Header
	var capturedHost string

	webSock := filepath.Join(sockDir, "web")
	webLn, err := net.Listen("unix", webSock)
	if err != nil {
		t.Fatal(err)
	}
	webSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedHeader = r.Header.Clone()
		capturedHost = r.Host
		w.Header().Set("Set-Cookie", "leaked=1")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src https://m112-roam.local:1180/_chord/web/ 'nonce-test'; connect-src 'self' wss://m112-roam.local:1180; frame-ancestors https://192.168.1.35:1180")
		w.WriteHeader(200)
		io.WriteString(w, "pi-roam-ok")
	})}
	go webSrv.Serve(webLn)

	ctrlSock := filepath.Join(sockDir, "control")
	ctrlLn, err := net.Listen("unix", ctrlSock)
	if err != nil {
		t.Fatal(err)
	}
	ctrlSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			io.WriteString(w, "/_pi-roam/sign-in?t=mock")
			return
		}
		w.WriteHeader(200)
	})}
	go ctrlSrv.Serve(ctrlLn)

	pvSock := filepath.Join(sockDir, "preview")
	pvLn, err := net.Listen("unix", pvSock)
	if err != nil {
		t.Fatal(err)
	}
	pvSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "pv_leak=1")
		w.WriteHeader(200)
		io.WriteString(w, "preview-port="+r.Header.Get("X-Vi-Roam-Preview-Port"))
	})}
	go pvSrv.Serve(pvLn)

	return func() {
		webSrv.Close()
		ctrlSrv.Close()
		pvSrv.Close()
	}, &capturedHeader, &capturedHost
}

func TestDualEntryWorkspacePreviewAdminAndIsolation(t *testing.T) {
	defer withRemoteConfig(t, "https://192.168.1.35:1180", "m112-roam.local:1180", "0f44a2", "d.ictrek.com")()

	origStore := store
	origAPI := api
	origInstancesDir := instancesDir
	origEnsure := ensureBackendFn
	origEnsureOpts := ensureBackendWithOptsFn
	origSyncSSH := syncSSHPolicyFn
	origSessions := sessions
	origPvSessions := previewSessions
	origAdminSessions := adminSessions
	defer func() {
		store = origStore
		api = origAPI
		instancesDir = origInstancesDir
		ensureBackendFn = origEnsure
		ensureBackendWithOptsFn = origEnsureOpts
		syncSSHPolicyFn = origSyncSSH
		sessions = origSessions
		previewSessions = origPvSessions
		adminSessions = origAdminSessions
	}()

	stateDir := t.TempDir()
	s, err := openStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	store = s
	instancesDir = t.TempDir()
	sessions = newRegistry()
	previewSessions = &previewRegistry{byID: make(map[string]*previewLease), byHandle: make(map[string]*previewLease)}
	adminSessions = &adminRegistry{leases: make(map[string]*adminLease)}
	syncSSHPolicyFn = func(instanceRecord, bool) error { return nil }

	// Seed User A and User B mock sockets.
	subA := "user-a-p016"
	subB := "user-b-p016"
	digA := digestSub(subA)
	digB := digestSub(subB)
	projA := "vr-" + digA[:24]
	projB := "vr-" + digB[:24]
	cleanA, lastHdrA, lastHostA := startMockInstanceSockets(t, filepath.Join(instancesDir, projA, "run"))
	defer cleanA()
	cleanB, _, _ := startMockInstanceSockets(t, filepath.Join(instancesDir, projB, "run"))
	defer cleanB()

	if err := store.seedLegacyOwner(digA, "m112-roam.local:1180"); err != nil {
		t.Fatal(err)
	}
	ensureBackendFn = func(context.Context, instanceRecord) error { return nil }
	ensureBackendWithOptsFn = func(context.Context, instanceRecord, bool) error { return nil }

	// Mock VOS OAuth2 + /me/permissions.
	vosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_ = r.ParseForm()
			code := r.PostFormValue("code")
			tok := "tok-a"
			if code == "code-b" {
				tok = "tok-b"
			} else if code == "code-admin" {
				tok = "tok-admin"
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "refresh_token": "ref-" + tok, "expires_in": 240})
		case "/oauth2/userinfo":
			auth := r.Header.Get("Authorization")
			switch auth {
			case "Bearer tok-a":
				json.NewEncoder(w).Encode(map[string]any{"sub": subA, "preferred_username": "alice", "role_code": "normal_user", "enable": 1})
			case "Bearer tok-b":
				json.NewEncoder(w).Encode(map[string]any{"sub": subB, "preferred_username": "bob", "role_code": "normal_user", "enable": 1})
			case "Bearer tok-admin":
				json.NewEncoder(w).Encode(map[string]any{"sub": "admin-sub", "preferred_username": "admin", "role_code": "system_admin", "enable": 1})
			default:
				w.WriteHeader(401)
			}
		case "/me/permissions":
			if r.Header.Get("Authorization") == "Bearer tok-admin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"is_super_admin": true}})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"is_super_admin": false, "permission_codes": []string{}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer vosSrv.Close()
	api = vosSrv.URL + "/oauth2"

	verifier := strings.Repeat("v", 48)

	// 1. User A logs in on LAN.
	exLanReq := httptest.NewRequest("POST", "https://192.168.1.35:1180"+base+"exchange", bytes.NewBufferString(`{"code":"code-a","verifier":"`+verifier+`","sub":"`+subA+`"}`))
	exLanReq.Header.Set("Origin", "https://192.168.1.35:1180")
	exLanReq.Header.Set("Content-Type", "application/json")
	exLanRes := httptest.NewRecorder()
	portal(exLanRes, exLanReq)
	if exLanRes.Code != 200 {
		t.Fatalf("LAN exchange status=%d", exLanRes.Code)
	}
	var lanEx struct {
		Ticket   string `json:"ticket"`
		Handle   string `json:"handle"`
		RoamHost string `json:"roam_host"`
		IsRemote bool   `json:"is_remote"`
	}
	_ = json.Unmarshal(exLanRes.Body.Bytes(), &lanEx)
	if lanEx.IsRemote || lanEx.RoamHost != "m112-roam.local:1180" {
		t.Fatalf("unexpected LAN exchange: %+v", lanEx)
	}

	// Start LAN session cookie.
	lanStartReq := httptest.NewRequest("POST", "https://m112-roam.local:1180/_pilot/start", strings.NewReader(url.Values{"ticket": {lanEx.Ticket}}.Encode()))
	lanStartReq.Host = "m112-roam.local:1180"
	lanStartReq.TLS = &tls.ConnectionState{ServerName: "m112-roam.local"}
	lanStartReq.Header.Set("Origin", "https://192.168.1.35:1180")
	lanStartReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	lanStartRes := httptest.NewRecorder()
	workspace(lanStartRes, lanStartReq)
	if lanStartRes.Code != 303 {
		t.Fatalf("LAN start status=%d", lanStartRes.Code)
	}
	lanCookie := lanStartRes.Result().Cookies()[0]

	// 2. Same User A logs in from another device via Remote Relay (:8082).
	// First verify LAN portal (:8080) rejects spoofed remote exchange with 403.
	spoofLanEx := httptest.NewRequest("POST", "https://0f44a2.d.ictrek.com"+base+"exchange", bytes.NewBufferString(`{"code":"code-a","verifier":"`+verifier+`","sub":"`+subA+`"}`))
	spoofLanEx.Host = "0f44a2.d.ictrek.com"
	spoofLanEx.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	spoofLanEx.Header.Set("X-Forwarded-Proto", "https")
	spoofLanEx.Header.Set("X-VOS-Device-Id", "0f44a2")
	spoofLanEx.Header.Set("Content-Type", "application/json")
	spoofLanRes := httptest.NewRecorder()
	portal(spoofLanRes, spoofLanEx)
	if spoofLanRes.Code != 403 {
		t.Fatalf("LAN portal (:8080) must reject spoofed remote exchange, got %d", spoofLanRes.Code)
	}

	exRemReq := httptest.NewRequest("POST", "http://0f44a2.d.ictrek.com"+base+"exchange", bytes.NewBufferString(`{"code":"code-a","verifier":"`+verifier+`","sub":"`+subA+`"}`))
	exRemReq.Host = "0f44a2.d.ictrek.com"
	exRemReq.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	exRemReq.Header.Set("X-Forwarded-Proto", "https")
	exRemReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	exRemReq.Header.Set("Content-Type", "application/json")
	exRemRes := httptest.NewRecorder()
	remotePortal(exRemRes, exRemReq)
	if exRemRes.Code != 200 {
		t.Fatalf("Remote exchange status=%d", exRemRes.Code)
	}
	var remEx struct {
		Ticket   string `json:"ticket"`
		Handle   string `json:"handle"`
		RoamHost string `json:"roam_host"`
		IsRemote bool   `json:"is_remote"`
	}
	_ = json.Unmarshal(exRemRes.Body.Bytes(), &remEx)
	expectedRemHostA := "0f44a2--r-" + digA[:8] + ".d.ictrek.com"
	if !remEx.IsRemote || remEx.RoamHost != expectedRemHostA {
		t.Fatalf("unexpected remote exchange: %+v want=%s", remEx, expectedRemHostA)
	}

	// Check remote /_pilot/reachable CORS + credentials headers.
	reachReq := httptest.NewRequest("GET", "http://"+expectedRemHostA+"/_pilot/reachable", nil)
	reachReq.Host = expectedRemHostA
	reachReq.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	reachReq.Header.Set("X-Forwarded-Proto", "https")
	reachReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	reachRes := httptest.NewRecorder()
	remoteWorkspace(reachRes, reachReq)
	if reachRes.Code != 204 || reachRes.Header().Get("Access-Control-Allow-Origin") != "https://0f44a2.d.ictrek.com" || reachRes.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("remote reachable failed: code=%d hdr=%v", reachRes.Code, reachRes.Header())
	}

	// Missing relay header on remote workspace must fail closed with 421.
	badRelayReq := httptest.NewRequest("GET", "http://"+expectedRemHostA+"/", nil)
	badRelayReq.Host = expectedRemHostA
	badRelayRes := httptest.NewRecorder()
	remoteWorkspace(badRelayRes, badRelayReq)
	if badRelayRes.Code != 421 {
		t.Fatalf("expected 421 without relay headers, got %d", badRelayRes.Code)
	}

	// Start remote session cookie via :8081 remoteWorkspace.
	remStartReq := httptest.NewRequest("POST", "http://"+expectedRemHostA+"/_pilot/start", strings.NewReader(url.Values{"ticket": {remEx.Ticket}}.Encode()))
	remStartReq.Host = expectedRemHostA
	remStartReq.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	remStartReq.Header.Set("X-Forwarded-Proto", "https")
	remStartReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	remStartReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	remStartRes := httptest.NewRecorder()
	remoteWorkspace(remStartRes, remStartReq)
	if remStartRes.Code != 303 || remStartRes.Header().Get("Location") != "https://"+expectedRemHostA+"/_pi-roam/sign-in?t=mock" {
		t.Fatalf("remote start failed: code=%d loc=%q", remStartRes.Code, remStartRes.Header().Get("Location"))
	}
	remCookieA := remStartRes.Result().Cookies()[0]

	// 3. Proxy request through remoteWorkspace -> verifies Host/Origin rewrite, Cookie strip, CSP frame-ancestors rewrite.
	proxyReq := httptest.NewRequest("POST", "http://"+expectedRemHostA+"/api/test", nil)
	proxyReq.Host = expectedRemHostA
	proxyReq.Header.Set("Origin", "https://"+expectedRemHostA)
	proxyReq.Header.Set("X-Forwarded-Proto", "https")
	proxyReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	proxyReq.AddCookie(remCookieA)
	proxyReq.AddCookie(&http.Cookie{Name: "vos_device_session", Value: "secret-console-jwt"})
	proxyRes := httptest.NewRecorder()
	remoteWorkspace(proxyRes, proxyReq)
	if proxyRes.Code != 200 || proxyRes.Body.String() != "pi-roam-ok" {
		t.Fatalf("remote proxy failed: code=%d body=%q", proxyRes.Code, proxyRes.Body.String())
	}
	if *lastHostA != "m112-roam.local:1180" {
		t.Fatalf("expected rewritten Host=m112-roam.local:1180, got %q", *lastHostA)
	}
	if lastHdrA.Get("Origin") != "https://m112-roam.local:1180" {
		t.Fatalf("expected rewritten Origin=https://m112-roam.local:1180, got %q", lastHdrA.Get("Origin"))
	}
	if lastHdrA.Get("Cookie") != "" {
		t.Fatalf("cookie leaked to instance: %q", lastHdrA.Get("Cookie"))
	}
	if proxyRes.Header().Get("Set-Cookie") != "" {
		t.Fatalf("instance Set-Cookie leaked")
	}
	gotCSP := proxyRes.Header().Get("Content-Security-Policy")
	if !strings.Contains(gotCSP, "frame-ancestors https://0f44a2.d.ictrek.com") ||
		!strings.Contains(gotCSP, "script-src https://"+expectedRemHostA+"/_chord/web/") ||
		!strings.Contains(gotCSP, "connect-src 'self' wss://"+expectedRemHostA) ||
		strings.Contains(gotCSP, "m112-roam.local") {
		t.Fatalf("unexpected remote CSP: %q", gotCSP)
	}

	// 4. Cross-surface isolation: LAN cookie rejected on remote host, remote cookie rejected on LAN host.
	replayLanOnRem := httptest.NewRequest("GET", "http://"+expectedRemHostA+"/_chord/web/base", nil)
	replayLanOnRem.Host = expectedRemHostA
	replayLanOnRem.Header.Set("X-Forwarded-Proto", "https")
	replayLanOnRem.Header.Set("X-VOS-Device-Id", "0f44a2")
	replayLanOnRem.AddCookie(lanCookie)
	replayLanOnRemRes := httptest.NewRecorder()
	remoteWorkspace(replayLanOnRemRes, replayLanOnRem)
	if replayLanOnRemRes.Code != 401 {
		t.Fatalf("LAN cookie accepted on remote host: %d", replayLanOnRemRes.Code)
	}

	replayRemOnLan := httptest.NewRequest("GET", "https://m112-roam.local:1180/_chord/web/base", nil)
	replayRemOnLan.Host = "m112-roam.local:1180"
	replayRemOnLan.TLS = &tls.ConnectionState{ServerName: "m112-roam.local"}
	replayRemOnLan.AddCookie(remCookieA)
	replayRemOnLanRes := httptest.NewRecorder()
	workspace(replayRemOnLanRes, replayRemOnLan)
	if replayRemOnLanRes.Code != 401 {
		t.Fatalf("remote cookie accepted on LAN host: %d", replayRemOnLanRes.Code)
	}

	// 5. User B remote login gets distinct remote host and cannot access User A's remote host.
	exRemB := httptest.NewRequest("POST", "http://0f44a2.d.ictrek.com"+base+"exchange", bytes.NewBufferString(`{"code":"code-b","verifier":"`+verifier+`","sub":"`+subB+`"}`))
	exRemB.Host = "0f44a2.d.ictrek.com"
	exRemB.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	exRemB.Header.Set("X-Forwarded-Proto", "https")
	exRemB.Header.Set("X-VOS-Device-Id", "0f44a2")
	exRemB.Header.Set("Content-Type", "application/json")
	exRemBRes := httptest.NewRecorder()
	remotePortal(exRemBRes, exRemB)
	if exRemBRes.Code != 200 {
		t.Fatalf("User B remote exchange status=%d", exRemBRes.Code)
	}
	var remB struct {
		Ticket   string `json:"ticket"`
		Handle   string `json:"handle"`
		RoamHost string `json:"roam_host"`
	}
	_ = json.Unmarshal(exRemBRes.Body.Bytes(), &remB)
	expectedRemHostB := "0f44a2--r-" + digB[:8] + ".d.ictrek.com"
	if remB.RoamHost != expectedRemHostB || expectedRemHostB == expectedRemHostA {
		t.Fatalf("unexpected User B remote host: %+v", remB)
	}
	// User B submits ticket to User A's remote host -> 403.
	crossTicketReq := httptest.NewRequest("POST", "http://"+expectedRemHostA+"/_pilot/start", strings.NewReader(url.Values{"ticket": {remB.Ticket}}.Encode()))
	crossTicketReq.Host = expectedRemHostA
	crossTicketReq.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	crossTicketReq.Header.Set("X-Forwarded-Proto", "https")
	crossTicketReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	crossTicketReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	crossTicketRes := httptest.NewRecorder()
	remoteWorkspace(crossTicketRes, crossTicketReq)
	if crossTicketRes.Code != 403 {
		t.Fatalf("cross-user remote ticket expected 403, got %d", crossTicketRes.Code)
	}

	// 6. Independent LAN leave does not disconnect remote session.
	leaveLan := httptest.NewRequest("POST", "https://192.168.1.35:1180"+base+"leave", strings.NewReader(url.Values{"handle": {lanEx.Handle}}.Encode()))
	leaveLan.Header.Set("Origin", "https://192.168.1.35:1180")
	leaveLan.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	leaveLanRes := httptest.NewRecorder()
	portal(leaveLanRes, leaveLan)
	if leaveLanRes.Code != 204 {
		t.Fatalf("LAN leave status=%d", leaveLanRes.Code)
	}
	stillAliveReq := httptest.NewRequest("GET", "http://"+expectedRemHostA+"/_chord/web/base", nil)
	stillAliveReq.Host = expectedRemHostA
	stillAliveReq.Header.Set("X-Forwarded-Proto", "https")
	stillAliveReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	stillAliveReq.AddCookie(remCookieA)
	stillAliveRes := httptest.NewRecorder()
	remoteWorkspace(stillAliveRes, stillAliveReq)
	if stillAliveRes.Code != 200 {
		t.Fatalf("remote session dropped after LAN leave: %d", stillAliveRes.Code)
	}

	// 7. Remote preview creation, exchange, isolated origin, and unshare revocation.
	pvCreate := httptest.NewRequest("POST", "http://0f44a2.d.ictrek.com"+base+"previews", strings.NewReader(url.Values{"handle": {remEx.Handle}, "action": {"create"}, "port": {"3000"}, "title": {"DevApp"}}.Encode()))
	pvCreate.Host = "0f44a2.d.ictrek.com"
	pvCreate.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	pvCreate.Header.Set("X-Forwarded-Proto", "https")
	pvCreate.Header.Set("X-VOS-Device-Id", "0f44a2")
	pvCreate.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pvCreateRes := httptest.NewRecorder()
	remotePortal(pvCreateRes, pvCreate)
	if pvCreateRes.Code != 200 {
		t.Fatalf("remote preview create status=%d", pvCreateRes.Code)
	}
	var pvCreated struct {
		Preview previewRecord `json:"preview"`
	}
	_ = json.Unmarshal(pvCreateRes.Body.Bytes(), &pvCreated)

	pvExReq := httptest.NewRequest("POST", "http://0f44a2.d.ictrek.com"+base+"preview-exchange", bytes.NewBufferString(`{"code":"code-a","verifier":"`+verifier+`","sub":"`+subA+`","preview_id":"`+pvCreated.Preview.ID+`"}`))
	pvExReq.Host = "0f44a2.d.ictrek.com"
	pvExReq.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	pvExReq.Header.Set("X-Forwarded-Proto", "https")
	pvExReq.Header.Set("X-VOS-Device-Id", "0f44a2")
	pvExReq.Header.Set("Content-Type", "application/json")
	pvExRes := httptest.NewRecorder()
	remotePortal(pvExRes, pvExReq)
	if pvExRes.Code != 200 {
		t.Fatalf("remote preview exchange status=%d", pvExRes.Code)
	}
	var pvEx struct {
		Ticket      string `json:"ticket"`
		PreviewHost string `json:"preview_host"`
		IsRemote    bool   `json:"is_remote"`
	}
	_ = json.Unmarshal(pvExRes.Body.Bytes(), &pvEx)
	expectedPvHost := "0f44a2--p-" + digA[:8] + ".d.ictrek.com"
	if !pvEx.IsRemote || pvEx.PreviewHost != expectedPvHost {
		t.Fatalf("unexpected remote preview exchange: %+v", pvEx)
	}

	pvStart := httptest.NewRequest("POST", "http://"+expectedPvHost+"/_preview/start", strings.NewReader(url.Values{"ticket": {pvEx.Ticket}}.Encode()))
	pvStart.Host = expectedPvHost
	pvStart.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	pvStart.Header.Set("X-Forwarded-Proto", "https")
	pvStart.Header.Set("X-VOS-Device-Id", "0f44a2")
	pvStart.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pvStartRes := httptest.NewRecorder()
	remoteWorkspace(pvStartRes, pvStart)
	if pvStartRes.Code != 303 {
		t.Fatalf("remote preview start status=%d", pvStartRes.Code)
	}
	pvCookie := pvStartRes.Result().Cookies()[0]

	pvGet := httptest.NewRequest("GET", "http://"+expectedPvHost+"/", nil)
	pvGet.Host = expectedPvHost
	pvGet.Header.Set("X-Forwarded-Proto", "https")
	pvGet.Header.Set("X-VOS-Device-Id", "0f44a2")
	pvGet.AddCookie(pvCookie)
	pvGetRes := httptest.NewRecorder()
	remoteWorkspace(pvGetRes, pvGet)
	if pvGetRes.Code != 200 || pvGetRes.Body.String() != "preview-port=3000" || pvGetRes.Header().Get("Set-Cookie") != "" {
		t.Fatalf("remote preview proxy failed: code=%d body=%q", pvGetRes.Code, pvGetRes.Body.String())
	}

	// Workspace cookie cannot access preview host, preview cookie cannot access workspace host.
	pvWithWorkCookie := httptest.NewRequest("GET", "http://"+expectedPvHost+"/", nil)
	pvWithWorkCookie.Host = expectedPvHost
	pvWithWorkCookie.Header.Set("X-Forwarded-Proto", "https")
	pvWithWorkCookie.Header.Set("X-VOS-Device-Id", "0f44a2")
	pvWithWorkCookie.AddCookie(remCookieA)
	pvWithWorkRes := httptest.NewRecorder()
	remoteWorkspace(pvWithWorkRes, pvWithWorkCookie)
	if pvWithWorkRes.Code != 401 {
		t.Fatalf("workspace cookie accepted on remote preview host: %d", pvWithWorkRes.Code)
	}

	// 8. Remote admin exchange works from verified remote platform origin.
	admEx := httptest.NewRequest("POST", "http://0f44a2.d.ictrek.com"+base+"admin/exchange", bytes.NewBufferString(`{"code":"code-admin","verifier":"`+verifier+`","sub":"admin-sub"}`))
	admEx.Host = "0f44a2.d.ictrek.com"
	admEx.Header.Set("Origin", "https://0f44a2.d.ictrek.com")
	admEx.Header.Set("X-Forwarded-Proto", "https")
	admEx.Header.Set("X-VOS-Device-Id", "0f44a2")
	admEx.Header.Set("Content-Type", "application/json")
	admExRes := httptest.NewRecorder()
	remotePortal(admExRes, admEx)
	if admExRes.Code != 200 {
		t.Fatalf("remote admin exchange status=%d", admExRes.Code)
	}
}
