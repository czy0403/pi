package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOneUse(t *testing.T) {
	v := vault{items: make(map[string]grant)}
	id := v.put("session", time.Minute)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			if v.get(id, true) != "" {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || v.get(v.put("expired", -time.Second), false) != "" {
		t.Fatal("ticket reuse or expiry")
	}
}

func TestInstanceBoundary(t *testing.T) {
	native := "Bearer " + strings.Repeat("a", 16) + "." + strings.Repeat("b", 43)
	rewrite := rewriteInstanceRequest("pilot.test:1180")
	for _, value := range []string{native, "Bearer header.payload.signature", "Basic test"} {
		r := httptest.NewRequest("GET", "https://pilot/", nil)
		r.Header.Set("Authorization", value)
		r.AddCookie(&http.Cookie{Name: gate, Value: "private"})
		r.AddCookie(&http.Cookie{Name: "platform", Value: "private"})
		out := r.Clone(r.Context())
		rewrite(&httputil.ProxyRequest{In: r, Out: out})
		if (out.Header.Get("Authorization") != "") != (value == native) || out.Header.Get("Cookie") != "" {
			t.Fatal("credential boundary")
		}
	}
}

func TestDenied(t *testing.T) {
	original := host
	host = "pilot.test:1180"
	defer func() { host = original }()
	for _, path := range []string{"/", "/chord", "/_chord/web/base", "/_pi-roam/signed-in", "/sw.js/", "/sw.js?x=1", "/%73w.js", "/_pilot/start"} {
		r := httptest.NewRequest("GET", "https://pilot"+path, nil)
		r.Host = host
		r.TLS.ServerName = "pilot.test"
		w := httptest.NewRecorder()
		workspace(w, r)
		if w.Code != 401 && w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestPublicWorker(t *testing.T) {
	original := host
	host = "pilot.test:1180"
	defer func() { host = original }()
	if fmt.Sprintf("%x", sha256.Sum256(publicWorker)) != "5587a85ebd8560a92773ddb1b18d3347de434bea0dbbbed5a891d182aa06c496" {
		t.Fatal("verify worker against the Pi Roam release before updating the pin")
	}
	for _, c := range []struct {
		method, sni, origin, upgrade string
		code                         int
	}{
		{"GET", "pilot.test", "", "", 200},
		{"GET", "pilot.test", "https://" + host, "", 200},
		{"GET", "other.test", "", "", 421},
		{"POST", "pilot.test", "", "", 403},
		{"GET", "pilot.test", "https://other.test", "", 403},
		{"GET", "pilot.test", "", "websocket", 403},
	} {
		r := httptest.NewRequest(c.method, "https://"+host+"/sw.js", nil)
		r.TLS.ServerName = c.sni
		r.Header.Set("Origin", c.origin)
		r.Header.Set("Upgrade", c.upgrade)
		w := httptest.NewRecorder()
		workspace(w, r)
		if w.Code != c.code || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(c, w.Code)
		}
		if w.Code == 200 && (!bytes.Equal(w.Body.Bytes(), publicWorker) ||
			w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" ||
			w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("X-Content-Type-Options") != "nosniff") {
			t.Fatal("unexpected worker content or headers")
		}
	}
}

func TestExpiredNavigation(t *testing.T) {
	original, originalPlatform := host, platform
	host = "pilot.local:1180"
	platform = "https://platform.local:1180"
	defer func() { host, platform = original, originalPlatform }()
	for _, dest := range []string{"document", "empty"} {
		r := httptest.NewRequest("GET", "https://"+host+"/", nil)
		r.TLS.ServerName = "pilot.local"
		r.Header.Set("Sec-Fetch-Dest", dest)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		workspace(w, r)
		if dest == "document" {
			if w.Code != 303 || w.Header().Get("Location") != platform+base+"standalone" {
				t.Fatal("direct navigation must return to VOS")
			}
		} else if w.Code != 401 || !strings.Contains(w.Body.String(), "重新登录") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("expired navigation must not cache or expose the workspace")
		}
	}
}

func TestCertificateNavigation(t *testing.T) {
	original, originalPlatform := host, platform
	host, platform = "pilot.local:1180", "https://platform.local:1180"
	defer func() { host, platform = original, originalPlatform }()
	for _, c := range []struct {
		method, dest, sni string
		code              int
	}{
		{"GET", "document", "pilot.local", 303},
		{"GET", "empty", "pilot.local", 403},
		{"POST", "document", "pilot.local", 403},
		{"GET", "document", "other.local", 421},
	} {
		r := httptest.NewRequest(c.method, "https://"+host+"/_pilot/certificate?next=https://other.local", nil)
		r.TLS.ServerName = c.sni
		r.Header.Set("Sec-Fetch-Dest", c.dest)
		w := httptest.NewRecorder()
		workspace(w, r)
		if w.Header().Get("Content-Security-Policy") != "frame-ancestors "+platform || w.Header().Get("X-Frame-Options") != "" {
			t.Fatal("only the configured VOS origin may embed the workspace")
		}
		if w.Code != c.code || w.Header().Get("Set-Cookie") != "" {
			t.Fatal(c, w.Code)
		}
		if w.Code == 303 {
			redirect := w.Header().Get("Location")
			if redirect != platform+base+"certificate-ready" {
				t.Fatal(redirect)
			}
			page := httptest.NewRecorder()
			portal(page, httptest.NewRequest("GET", redirect, nil))
			if page.Code != 200 || page.Header().Get("Cache-Control") != "no-store" || !strings.Contains(page.Body.String(), "切回原页面") {
				t.Fatal("missing return instructions")
			}
		}
	}
}

func TestEndpointIsolationAndPersistentCA(t *testing.T) {
	original := host
	host = "m112-roam.local:1180"
	defer func() { host = original }()

	stateDir := t.TempDir()
	tm1, err := newTLSManager(stateDir, "")
	if err != nil {
		t.Fatal(err)
	}
	// Reloading from same stateDir must reuse the exact same persistent CA.
	tm2, err := newTLSManager(stateDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tm1.caCertPEM(), tm2.caCertPEM()) {
		t.Fatal("CA did not persist across restart")
	}

	certFn := tm2.getCertificate(func(dnsName string) bool {
		return dnsName == "m112-roam.local" || dnsName == "m112-a1b2c3d4-roam.local"
	})
	if _, err := certFn(&tls.ClientHelloInfo{ServerName: "other.local"}); err == nil {
		t.Fatal("wrong SNI accepted")
	}
	leafCert, err := certFn(&tls.ClientHelloInfo{ServerName: "m112-a1b2c3d4-roam.local"})
	if err != nil || len(leafCert.Certificate) != 2 {
		t.Fatalf("leaf cert chain error: err=%v len=%d", err, len(leafCert.Certificate))
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(tm2.caCertPEM()) {
		t.Fatal("invalid CA PEM")
	}
	if _, err := leafCert.Leaf.Verify(x509.VerifyOptions{DNSName: "m112-a1b2c3d4-roam.local", Roots: pool}); err != nil {
		t.Fatalf("leaf cert did not verify under persistent CA: %v", err)
	}

	origPlatform := platform
	platform = "https://192.168.1.35:1180"
	defer func() { platform = origPlatform }()

	for _, c := range []struct {
		sni, origin string
		code        int
	}{
		{"m112-roam.local", platform, 204}, {"other.local", platform, 421}, {"m112-roam.local", "https://other.local", 403},
	} {
		r := httptest.NewRequest("GET", "https://"+host+"/_pilot/reachable", nil)
		r.TLS.ServerName = c.sni
		r.Header.Set("Origin", c.origin)
		w := httptest.NewRecorder()
		workspace(w, r)
		if w.Code != c.code {
			t.Fatal(c, w.Code)
		}
	}
	resp := &http.Response{Header: http.Header{"Set-Cookie": {"test=x; Domain=test"}}}
	if err := stripInstanceCookies(resp); err != nil || resp.Header.Get("Set-Cookie") != "" {
		t.Fatal("cookie leaked")
	}
}

func TestIndependentGrants(t *testing.T) {
	v := newRegistry()
	inst := instanceRecord{RoamHost: "pilot.local:1180", ComposeProject: "vr-0123456789abcdef01234567"}
	a, ha := v.start(credentials{Access: "one", Expires: 300}, "user-a", inst)
	b, hb := v.start(credentials{Access: "two", Expires: 300}, "user-a", inst)
	r := httptest.NewRequest("GET", "https://pilot.local:1180/", nil)
	r.AddCookie(&http.Cookie{Name: gate + "-one", Value: a})
	r.AddCookie(&http.Cookie{Name: gate + "-two", Value: b})
	if l, _, _ := v.activeForHost(r, "pilot.local:1180"); l == nil || l.id != b {
		t.Fatal("new grant missing")
	}
	// Cross-host cookie check must reject User A's cookie on User B's host.
	if l, _, _ := v.activeForHost(r, "other.local:1180"); l != nil {
		t.Fatal("cross-host cookie accepted")
	}
	v.leave(hb)
	if l, _, _ := v.activeForHost(r, "pilot.local:1180"); l == nil || l.id != a {
		t.Fatal("closing second window revoked first")
	}
	v.leave(ha)
	if _, token, _ := v.activeForHost(r, "pilot.local:1180"); token != "" {
		t.Fatal("all windows closed")
	}
}

func TestLeaseExpiryAndAccountChange(t *testing.T) {
	s := newRegistry()
	inst := instanceRecord{RoamHost: "m112-roam.local:1180", ComposeProject: "vr-0123456789abcdef01234567"}
	for _, expired := range []bool{true, false} {
		id, handle := s.start(credentials{Access: "old", Expires: 240}, "owner", inst)
		_, _, ctx := s.currentLease(id)
		sub := "other"
		if expired {
			s.byID[id].until = time.Now().Add(-time.Second)
			sub = "owner"
		}
		if ok, _ := s.renew(handle, sub); ok {
			t.Fatal("reused expired or mismatched session")
		}
		s.prune()
		if _, token, _ := s.currentLease(id); token != "" || ctx.Err() == nil {
			t.Fatal("lifetime still active")
		}
	}
}

func TestLeaseRotation(t *testing.T) {
	old := api
	defer func() { api = old }()
	waiting, resume := make(chan struct{}), make(chan struct{})
	var rotations atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userinfo":
			fmt.Fprint(w, `{"sub":"owner","enable":1}`)
		case "/token":
			n := rotations.Add(1)
			if r.PostFormValue("grant_type") != "refresh_token" || r.PostFormValue("client_id") != clientID ||
				r.PostFormValue("refresh_token") != fmt.Sprint("r", n) {
				t.Error("incorrect rotation")
			}
			if n == 2 {
				close(waiting)
				<-resume
			}
			fmt.Fprintf(w, `{"access_token":"new","refresh_token":"r%d","expires_in":240}`, n+1)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	api = server.URL
	s := newRegistry()
	inst := instanceRecord{RoamHost: "m112-roam.local:1180", ComposeProject: "vr-0123456789abcdef01234567"}
	id, handle := s.start(credentials{Access: "old", Refresh: "r1", Expires: 240}, "owner", inst)
	s.byID[id].until = time.Now().Add(time.Second)
	if ok, rotated := s.renew(handle, "owner"); !ok || rotated || time.Until(s.byID[id].until) < time.Minute {
		t.Fatal("renewal failed")
	}
	s.byID[id].refreshAt = time.Now()
	if ok, rotated := s.renew(handle, "owner"); !ok || !rotated || s.byID[id].Access != "new" {
		t.Fatal("token not replaced")
	}
	s.byID[id].refreshAt = time.Now()
	done := make(chan bool, 1)
	go func() { ok, _ := s.renew(handle, "owner"); done <- ok }()
	<-waiting
	s.leave(handle)
	close(resume)
	if <-done || len(s.byID) != 0 || len(s.byHandle) != 0 {
		t.Fatal("renewal resurrected a revoked session")
	}
}

func TestMultiUserAllocationIsolationAndDisableStop(t *testing.T) {
	origStore, origHost, origPlatform, origAPI := store, host, platform, api
	origInstDir, origEnsure, origStop := instancesDir, ensureBackendFn, stopBackendFn
	origSessions := sessions
	defer func() {
		store, host, platform, api = origStore, origHost, origPlatform, origAPI
		instancesDir, ensureBackendFn, stopBackendFn = origInstDir, origEnsure, origStop
		sessions = origSessions
	}()

	host = "m112-roam.local:1180"
	platform = "https://192.168.1.35:1180"
	instancesDir = t.TempDir()
	sessions = newRegistry()

	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	store = s

	ownerA := "sub-user-a-01"
	userB := "sub-user-b-02"
	userBRecreated := "sub-user-b-recreated-03"
	if err := store.seedLegacyOwner(digestSub(ownerA), host); err != nil {
		t.Fatal(err)
	}

	var bEnabled atomic.Bool
	bEnabled.Store(true)
	vosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			code := r.PostFormValue("code")
			fmt.Fprintf(w, `{"access_token":"tok-%s","refresh_token":"ref-%s","expires_in":240}`, code, code)
		case "/userinfo":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			switch tok {
			case "tok-codeA":
				fmt.Fprintf(w, `{"sub":%q,"enable":1}`, ownerA)
			case "tok-codeB":
				en := 0
				if bEnabled.Load() {
					en = 1
				}
				fmt.Fprintf(w, `{"sub":%q,"enable":%d}`, userB, en)
			case "tok-codeB2":
				fmt.Fprintf(w, `{"sub":%q,"enable":1}`, userBRecreated)
			default:
				w.WriteHeader(401)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer vosSrv.Close()
	api = vosSrv.URL

	var ensureCalls atomic.Int32
	ensureBackendFn = func(_ context.Context, inst instanceRecord) error {
		ensureCalls.Add(1)
		dir := inst.socketDir(legacyBridgeDir, instancesDir)
		os.MkdirAll(dir, 0700)
		os.WriteFile(filepath.Join(dir, "web"), nil, 0600)
		os.WriteFile(filepath.Join(dir, "control"), nil, 0600)
		return nil
	}
	stoppedCh := make(chan string, 4)
	stopBackendFn = func(_ context.Context, project string) error {
		stoppedCh <- project
		return nil
	}

	exchangeUser := func(code, sub string) (ticket, handle, roamHost string) {
		body, _ := json.Marshal(map[string]string{
			"code":     code,
			"verifier": strings.Repeat("v", 48),
			"sub":      sub,
		})
		req := httptest.NewRequest(http.MethodPost, platform+base+"exchange", bytes.NewReader(body))
		req.Header.Set("Origin", platform)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		portal(w, req)
		if w.Code != 200 {
			t.Fatalf("exchange %s failed: %d", sub, w.Code)
		}
		var out map[string]string
		json.NewDecoder(w.Body).Decode(&out)
		return out["ticket"], out["handle"], out["roam_host"]
	}

	// Legacy owner A reuses m112-roam.local and ensures its project instance.
	tA, _, hA := exchangeUser("codeA", ownerA)
	if hA != host || ensureCalls.Load() != 1 {
		t.Fatalf("legacy owner A mismatch: host=%s calls=%d", hA, ensureCalls.Load())
	}

	// User B gets its own unique origin and project.
	_, hBHandle, hB := exchangeUser("codeB", userB)
	if hB == hA || !strings.HasPrefix(hB, "m112-") || !strings.HasSuffix(hB, "-roam.local:1180") {
		t.Fatalf("unexpected user B host: %s", hB)
	}
	if ensureCalls.Load() != 2 {
		t.Fatalf("expected 2 ensure calls total, got %d", ensureCalls.Load())
	}

	// Cross-user ticket redemption: User A's ticket MUST be rejected on User B's host!
	crossReq := httptest.NewRequest(http.MethodPost, "https://"+hB+"/_pilot/start", strings.NewReader(url.Values{"ticket": {tA}}.Encode()))
	crossReq.Header.Set("Origin", platform)
	crossReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	crossReq.TLS.ServerName = strings.Split(hB, ":")[0]
	crossW := httptest.NewRecorder()
	workspace(crossW, crossReq)
	if crossW.Code != 403 {
		t.Fatalf("cross-user ticket redemption was not rejected: %d", crossW.Code)
	}

	// Recreated same-name user with new sub gets distinct project & host (never inherits User B).
	_, _, hB2 := exchangeUser("codeB2", userBRecreated)
	if hB2 == hB || hB2 == hA {
		t.Fatalf("recreated user collided with old origin: %s", hB2)
	}
	recB, _, _ := store.getBySubDigest(digestSub(userB))
	recB2, _, _ := store.getBySubDigest(digestSub(userBRecreated))
	if recB.ComposeProject == recB2.ComposeProject {
		t.Fatal("recreated user inherited old compose project")
	}

	// Disabling User B immediately fails renew, revokes lease, and triggers stop (preserving volumes).
	bEnabled.Store(false)
	renewReq := httptest.NewRequest(http.MethodPost, platform+base+"renew", strings.NewReader(url.Values{"handle": {hBHandle}, "sub": {userB}}.Encode()))
	renewReq.Header.Set("Origin", platform)
	renewReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	renewW := httptest.NewRecorder()
	portal(renewW, renewReq)
	if renewW.Code != 401 {
		t.Fatalf("disabled user renew must return 401, got %d", renewW.Code)
	}
	select {
	case stopped := <-stoppedCh:
		if stopped != recB.ComposeProject {
			t.Fatalf("stopped wrong project: %s != %s", stopped, recB.ComposeProject)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disabled user instance was not stopped")
	}
}

func TestStorageGuardFailsClosed(t *testing.T) {
	if _, err := openStore(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing storage directory must fail closed")
	}
	f := filepath.Join(t.TempDir(), "not-a-dir")
	os.WriteFile(f, []byte("x"), 0600)
	if _, err := openStore(f); err == nil {
		t.Fatal("file path as storage directory must fail closed")
	}
}

func TestPortalAssetsAndNoCADownloadEndpoint(t *testing.T) {
	original, origTLS := host, tlsMgr
	host = "m112-roam.local:1180"
	defer func() { host, tlsMgr = original, origTLS }()

	tm, err := newTLSManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	tlsMgr = tm

	page := httptest.NewRecorder()
	portal(page, httptest.NewRequest("GET", "https://platform"+base, nil))
	if page.Code != 200 || page.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatal("page", page.Code, page.Header().Get("Content-Type"))
	}
	html := page.Body.String()
	if !strings.Contains(html, `href="gateway.css"`) || strings.Contains(html, "P0-C") || strings.Contains(html, "ca.crt") {
		t.Fatal("page does not use the gateway design or still exposes ca.crt")
	}
	csp := page.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "style-src 'self'") || strings.Contains(csp, "style-src 'unsafe-inline'") ||
		!strings.Contains(csp, "font-src 'self'") || !strings.Contains(csp, "https://*.local:1180") {
		t.Fatal("asset policy", csp)
	}

	ca := httptest.NewRecorder()
	portal(ca, httptest.NewRequest("GET", "https://platform"+base+"ca.crt", nil))
	if ca.Code != 404 {
		t.Fatalf("ca.crt must not be exposed, got %d", ca.Code)
	}

	styles := httptest.NewRecorder()
	portal(styles, httptest.NewRequest("GET", "https://platform"+base+"gateway.css", nil))
	if styles.Code != 200 || styles.Header().Get("Content-Type") != "text/css; charset=utf-8" ||
		!strings.Contains(styles.Body.String(), "--semantic-color-background-canvas") ||
		!strings.Contains(styles.Body.String(), "NiphraSans-latin.woff2") {
		t.Fatal("styles", styles.Code, styles.Header().Get("Content-Type"))
	}

	font := httptest.NewRecorder()
	portal(font, httptest.NewRequest("GET", "https://platform"+base+"fonts/NiphraSans-latin.woff2", nil))
	if font.Code != 200 || font.Header().Get("Content-Type") != "font/woff2" || font.Body.Len() < 1000 {
		t.Fatal("font", font.Code, font.Header().Get("Content-Type"), font.Body.Len())
	}
}
