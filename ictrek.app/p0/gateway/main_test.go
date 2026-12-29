package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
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
	for _, value := range []string{native, "Bearer header.payload.signature", "Basic test"} {
		r := httptest.NewRequest("GET", "https://pilot/", nil)
		r.Header.Set("Authorization", value)
		r.AddCookie(&http.Cookie{Name: gate, Value: "private"})
		r.AddCookie(&http.Cookie{Name: "platform", Value: "private"})
		out := r.Clone(r.Context())
		proxy.Rewrite(&httputil.ProxyRequest{In: r, Out: out})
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

func TestEndpointIsolation(t *testing.T) {
	original := host
	host = "pilot.test:1180"
	defer func() { host = original }()
	t.Setenv("ROAM_TLS_DIR", "")
	cert := workspaceCertificate()
	if _, err := cert(&tls.ClientHelloInfo{ServerName: "other.test"}); err == nil {
		t.Fatal("wrong SNI accepted")
	}
	if _, err := cert(&tls.ClientHelloInfo{ServerName: "pilot.test"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		sni, origin string
		code        int
	}{
		{"pilot.test", platform, 204}, {"other.test", platform, 421}, {"pilot.test", "https://other.test", 403},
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
	if err := proxy.ModifyResponse(resp); err != nil || resp.Header.Get("Set-Cookie") != "" {
		t.Fatal("cookie leaked")
	}
}

func TestIndependentGrants(t *testing.T) {
	v := newRegistry()
	a, ha := v.start(credentials{Access: "one", Expires: 300})
	b, hb := v.start(credentials{Access: "two", Expires: 300})
	r := httptest.NewRequest("GET", "https://pilot/", nil)
	r.AddCookie(&http.Cookie{Name: gate + "-one", Value: a})
	r.AddCookie(&http.Cookie{Name: gate + "-two", Value: b})
	if id, _ := v.active(r); id != b {
		t.Fatal("new grant missing")
	}
	v.leave(hb)
	if id, _ := v.active(r); id != a {
		t.Fatal("closing second window revoked first")
	}
	v.leave(ha)
	if _, token := v.active(r); token != "" {
		t.Fatal("all windows closed")
	}
}

func TestLeaseExpiryAndAccountChange(t *testing.T) {
	t.Setenv("OWNER_DIGEST", fmt.Sprintf("%x", sha256.Sum256([]byte("owner"))))
	s := newRegistry()
	for _, expired := range []bool{true, false} {
		id, handle := s.start(credentials{Access: "old", Expires: 240})
		_, ctx := s.current(id)
		sub := "other"
		if expired {
			s.byID[id].until = time.Now().Add(-time.Second)
			sub = "owner"
		}
		if ok, _ := s.renew(handle, sub); ok {
			t.Fatal("reused expired or mismatched session")
		}
		s.prune()
		if token, _ := s.current(id); token != "" || ctx.Err() == nil {
			t.Fatal("lifetime still active")
		}
	}
}

func TestLeaseRotation(t *testing.T) {
	t.Setenv("OWNER_DIGEST", fmt.Sprintf("%x", sha256.Sum256([]byte("owner"))))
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
	id, handle := s.start(credentials{Access: "old", Refresh: "r1", Expires: 240})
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

func TestPortalAssets(t *testing.T) {
	original := host
	host = "pilot.test:1180"
	defer func() { host = original }()

	page := httptest.NewRecorder()
	portal(page, httptest.NewRequest("GET", "https://platform"+base, nil))
	if page.Code != 200 || page.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatal("page", page.Code, page.Header().Get("Content-Type"))
	}
	html := page.Body.String()
	if !strings.Contains(html, `href="gateway.css"`) || strings.Contains(html, "P0-C") {
		t.Fatal("page does not use the gateway design")
	}
	csp := page.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "style-src 'self'") || strings.Contains(csp, "style-src 'unsafe-inline'") ||
		!strings.Contains(csp, "font-src 'self'") {
		t.Fatal("asset policy", csp)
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
