package main

import (
	"crypto/tls"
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
	for _, path := range []string{"/", "/chord", "/sw.js", "/_pilot/start"} {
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
	v := vault{items: make(map[string]grant)}
	a, b := v.put("one", time.Minute), v.put("two", time.Minute)
	r := httptest.NewRequest("GET", "https://pilot/", nil)
	r.AddCookie(&http.Cookie{Name: gate + "-one", Value: a})
	r.AddCookie(&http.Cookie{Name: gate + "-two", Value: b})
	if id, _ := v.active(r); id != b {
		t.Fatal("new grant missing")
	}
	v.get(b, true)
	if id, _ := v.active(r); id != a {
		t.Fatal("closing second window revoked first")
	}
	v.get(a, true)
	if _, token := v.active(r); token != "" {
		t.Fatal("all windows closed")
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
