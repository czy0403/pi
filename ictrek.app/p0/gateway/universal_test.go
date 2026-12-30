package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeConfigDiscoveryFromDeviceID(t *testing.T) {
	origPlatform, origHost := platform, host
	origDevID, origDomains := remoteDeviceID, remoteDomains
	origPort, origMeta := vosExternalPort, runtimeMetaDir
	defer func() {
		platform, host = origPlatform, origHost
		remoteDeviceID, remoteDomains = origDevID, origDomains
		vosExternalPort, runtimeMetaDir = origPort, origMeta
		resetHostLANIPsCache()
	}()

	dir := t.TempDir()
	devFile := filepath.Join(dir, "device-id")
	if err := os.WriteFile(devFile, []byte("8B0D13\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLATFORM_HOST", "")
	t.Setenv("ROAM_HOST", "")
	t.Setenv("ROAM_DNS_PREFIX", "")
	t.Setenv("REMOTE_DEVICE_ID", "")
	t.Setenv("DEVICE_ID_FILE", devFile)
	t.Setenv("VOS_EXTERNAL_PORT", "1180")
	t.Setenv("RUNTIME_META_DIR", dir)

	initRuntimeConfig()

	if platform != "" {
		t.Fatalf("expected empty platform in universal mode, got %q", platform)
	}
	if remoteDeviceID != "8b0d13" {
		t.Fatalf("expected device id 8b0d13, got %q", remoteDeviceID)
	}
	if host != "vr-8b0d13-roam.local:1180" {
		t.Fatalf("expected auto roam host vr-8b0d13-roam.local:1180, got %q", host)
	}
	if len(remoteDomains) == 0 {
		t.Fatalf("expected default remote domains to be populated")
	}
}

func TestDynamicLANPlatformOriginValidation(t *testing.T) {
	origPlatform, origPort, origMeta := platform, vosExternalPort, runtimeMetaDir
	origLast := rememberedLANPlatformOrigin()
	defer func() {
		platform, vosExternalPort, runtimeMetaDir = origPlatform, origPort, origMeta
		lanOriginMu.Lock()
		lastLANPlatformOrig = origLast
		lanOriginMu.Unlock()
		resetHostLANIPsCache()
	}()

	metaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(metaDir, "host-lan-ips"), []byte("192.168.1.201\n10.0.2.15\n"), 0644); err != nil {
		t.Fatal(err)
	}
	platform = ""
	vosExternalPort = "1180"
	runtimeMetaDir = metaDir
	resetHostLANIPsCache()

	// Matching host LAN IP passes.
	if orig, ok := isAllowedLANPlatformOrigin("https://192.168.1.201:1180", "192.168.1.201:1180"); !ok || orig != "https://192.168.1.201:1180" {
		t.Fatalf("expected host LAN IP to pass, got ok=%v orig=%q", ok, orig)
	}
	if orig, ok := isAllowedLANPlatformOrigin("https://10.0.2.15:1180", "10.0.2.15:1180"); !ok || orig != "https://10.0.2.15:1180" {
		t.Fatalf("expected secondary host LAN IP to pass, got ok=%v orig=%q", ok, orig)
	}
	// Non-workspace .local hostname on VOS port passes.
	if orig, ok := isAllowedLANPlatformOrigin("https://vos-box.local:1180", "vos-box.local:1180"); !ok || orig != "https://vos-box.local:1180" {
		t.Fatalf("expected .local VOS host to pass, got ok=%v orig=%q", ok, orig)
	}

	// Reject mismatches, other LAN IPs, public IPs, DNS rebinding domains, wrong ports, and workspace hosts.
	for _, tc := range []struct {
		name, origin, reqHost string
	}{
		{"host mismatch CSRF", "https://192.168.1.201:1180", "10.0.2.15:1180"},
		{"other LAN IP not on this host", "https://192.168.1.99:1180", "192.168.1.99:1180"},
		{"public IP", "https://8.8.8.8:1180", "8.8.8.8:1180"},
		{"DNS rebinding domain", "https://evil.example.com:1180", "evil.example.com:1180"},
		{"plain http", "http://192.168.1.201:1180", "192.168.1.201:1180"},
		{"wrong port", "https://192.168.1.201:8443", "192.168.1.201:8443"},
		{"workspace local host cannot act as platform", "https://vr-8b0d13-roam.local:1180", "vr-8b0d13-roam.local:1180"},
		{"preview local host cannot act as platform", "https://vr-8b0d13-0123abcd-preview.local:1180", "vr-8b0d13-0123abcd-preview.local:1180"},
	} {
		if orig, ok := isAllowedLANPlatformOrigin(tc.origin, tc.reqHost); ok {
			t.Fatalf("%s: expected reject, got ok orig=%q", tc.name, orig)
		}
	}
}

func TestDynamicLANWorkspaceHandshake(t *testing.T) {
	origPlatform, origHost := platform, host
	origDevID, origDomains := remoteDeviceID, remoteDomains
	origPort, origMeta := vosExternalPort, runtimeMetaDir
	origStore, origAPI, origInstancesDir := store, api, instancesDir
	origEnsure, origSyncSSH := ensureBackendFn, syncSSHPolicyFn
	origSessions := sessions
	origLast := rememberedLANPlatformOrigin()
	defer func() {
		platform, host = origPlatform, origHost
		remoteDeviceID, remoteDomains = origDevID, origDomains
		vosExternalPort, runtimeMetaDir = origPort, origMeta
		store, api, instancesDir = origStore, origAPI, origInstancesDir
		ensureBackendFn, syncSSHPolicyFn = origEnsure, origSyncSSH
		sessions = origSessions
		lanOriginMu.Lock()
		lastLANPlatformOrig = origLast
		lanOriginMu.Unlock()
		resetHostLANIPsCache()
	}()

	metaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(metaDir, "host-lan-ips"), []byte("192.168.1.201\n"), 0644); err != nil {
		t.Fatal(err)
	}
	platform = ""
	host = "vr-8b0d13-roam.local:1180"
	remoteDeviceID = "8b0d13"
	remoteDomains = []string{"d.ictrek.com"}
	vosExternalPort = "1180"
	runtimeMetaDir = metaDir
	lanOriginMu.Lock()
	lastLANPlatformOrig = ""
	lanOriginMu.Unlock()
	resetHostLANIPsCache()

	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	store = s
	sockRoot, err := os.MkdirTemp("", "vr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockRoot)
	instancesDir = sockRoot
	sessions = newRegistry()
	syncSSHPolicyFn = func(instanceRecord, bool) error { return nil }

	subA := "user-universal-a"
	subDigestA := digestSub(subA)
	projA := "vr-" + subDigestA[:24]
	cleanupSock, _, _ := startMockInstanceSockets(t, filepath.Join(instancesDir, projA, "run"))
	defer cleanupSock()
	ensureBackendFn = func(context.Context, instanceRecord) error { return nil }

	vosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-a", "refresh_token": "ref-a", "expires_in": 240})
		case "/userinfo":
			json.NewEncoder(w).Encode(map[string]any{"sub": subA, "preferred_username": "alice", "role_code": "user", "enable": 1})
		default:
			w.WriteHeader(404)
		}
	}))
	defer vosSrv.Close()
	api = vosSrv.URL

	// Exchange over dynamic LAN origin 192.168.1.201:1180 with PLATFORM_HOST empty.
	exBody := `{"code":"c1","verifier":"` + strings.Repeat("v", 43) + `","sub":"` + subA + `"}`
	exReq := httptest.NewRequest("POST", "https://192.168.1.201:1180"+base+"exchange", bytes.NewBufferString(exBody))
	exReq.Host = "192.168.1.201:1180"
	exReq.Header.Set("Content-Type", "application/json")
	exReq.Header.Set("Origin", "https://192.168.1.201:1180")
	exW := httptest.NewRecorder()
	portal(exW, exReq)
	if exW.Code != 200 {
		t.Fatalf("dynamic LAN exchange failed: code=%d", exW.Code)
	}
	var exOut struct {
		Ticket   string `json:"ticket"`
		RoamHost string `json:"roam_host"`
		IsRemote bool   `json:"is_remote"`
	}
	if err := json.NewDecoder(exW.Body).Decode(&exOut); err != nil {
		t.Fatal(err)
	}
	expectedHost := "vr-8b0d13-" + subDigestA[:8] + "-roam.local:1180"
	if exOut.IsRemote || exOut.RoamHost != expectedHost {
		t.Fatalf("unexpected roam_host=%q is_remote=%v want=%q", exOut.RoamHost, exOut.IsRemote, expectedHost)
	}
	dnsName := "vr-8b0d13-" + subDigestA[:8] + "-roam.local"

	// /_pilot/reachable accepts the discovered host LAN origin and rejects foreign origin.
	reachOK := httptest.NewRequest("GET", "https://"+expectedHost+"/_pilot/reachable", nil)
	reachOK.Host = expectedHost
	reachOK.TLS = &tls.ConnectionState{ServerName: dnsName}
	reachOK.Header.Set("Origin", "https://192.168.1.201:1180")
	rwOK := httptest.NewRecorder()
	workspace(rwOK, reachOK)
	if rwOK.Code != 204 || rwOK.Header().Get("Access-Control-Allow-Origin") != "https://192.168.1.201:1180" {
		t.Fatalf("reachable failed: code=%d acao=%q", rwOK.Code, rwOK.Header().Get("Access-Control-Allow-Origin"))
	}

	reachBad := httptest.NewRequest("GET", "https://"+expectedHost+"/_pilot/reachable", nil)
	reachBad.Host = expectedHost
	reachBad.TLS = &tls.ConnectionState{ServerName: dnsName}
	reachBad.Header.Set("Origin", "https://evil.example.com:1180")
	rwBad := httptest.NewRecorder()
	workspace(rwBad, reachBad)
	if rwBad.Code != 403 {
		t.Fatalf("expected 403 for untrusted origin on reachable, got %d", rwBad.Code)
	}

	// /_pilot/start sets cookie and redirects, then workspace proxies with dynamic frame-ancestors.
	startForm := url.Values{"ticket": {exOut.Ticket}}.Encode()
	startReq := httptest.NewRequest("POST", "https://"+expectedHost+"/_pilot/start", strings.NewReader(startForm))
	startReq.Host = expectedHost
	startReq.TLS = &tls.ConnectionState{ServerName: dnsName}
	startReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	startReq.Header.Set("Origin", "https://192.168.1.201:1180")
	startW := httptest.NewRecorder()
	workspace(startW, startReq)
	if startW.Code != 303 {
		t.Fatalf("/_pilot/start failed: %d", startW.Code)
	}
	cookies := startW.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected workspace session cookie")
	}

	getReq := httptest.NewRequest("GET", "https://"+expectedHost+"/_chord/web/base", nil)
	getReq.Host = expectedHost
	getReq.TLS = &tls.ConnectionState{ServerName: dnsName}
	getReq.AddCookie(cookies[0])
	getW := httptest.NewRecorder()
	workspace(getW, getReq)
	if getW.Code != 200 {
		t.Fatalf("workspace proxy failed: %d", getW.Code)
	}
	if csp := getW.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors https://192.168.1.201:1180") {
		t.Fatalf("expected dynamic LAN frame-ancestors in CSP, got %q", csp)
	}
	if csv := trustedPlatformOriginsCSV(); !strings.Contains(csv, "https://192.168.1.201:1180") || !strings.Contains(csv, "https://8b0d13.d.ictrek.com") {
		t.Fatalf("unexpected trustedPlatformOriginsCSV: %q", csv)
	}
}
