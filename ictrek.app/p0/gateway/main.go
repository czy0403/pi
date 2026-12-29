// Single-owner P0-D pilot. The VOS origin never serves instance content.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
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

var platform = "https://" + os.Getenv("PLATFORM_HOST")
var host = os.Getenv("ROAM_HOST")
var api = os.Getenv("VOS_API")
var vos = &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func socket(name string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", "/bridge/run/"+name)
	}, ResponseHeaderTimeout: 20 * time.Second}
}

var control = &http.Client{Transport: socket("control"), Timeout: 18 * time.Second, CheckRedirect: vos.CheckRedirect}

// Pi Roam 1.12 issues two base64url components (12 and 32 bytes).
// A platform JWT must never cross this boundary.
var piBearer = regexp.MustCompile(`^Bearer [A-Za-z0-9_-]{16}\.[A-Za-z0-9_-]{43}$`)

var proxy = &httputil.ReverseProxy{Transport: socket("web"), Rewrite: func(p *httputil.ProxyRequest) {
	p.Out.URL.Scheme = "http"
	p.Out.URL.Host = "instance"
	p.Out.Host = host
	if !piBearer.MatchString(p.In.Header.Get("Authorization")) || len(p.In.Header.Values("Authorization")) != 1 {
		p.Out.Header.Del("Authorization")
	}
	p.Out.Header.Del("Cookie")
	p.Out.Header.Del("Proxy-Authorization")
}, ModifyResponse: func(res *http.Response) error {
	// Native Pi sign-in uses a bearer token, never a platform or instance cookie.
	res.Header.Del("Set-Cookie")
	return nil
}}

func owner(sub string) bool {
	return sub != "" && fmt.Sprintf("%x", sha256.Sum256([]byte(sub))) == os.Getenv("OWNER_DIGEST")
}

func authorized(token string) bool {
	if token == "" {
		return false
	}
	r, err := http.NewRequest("GET", api+"/userinfo", nil)
	if err != nil {
		return false
	}
	r.Header.Set("Authorization", "Bearer "+token)
	res, err := vos.Do(r)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var user struct {
		Sub    string
		Enable int
	}
	return res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&user) == nil && user.Enable == 1 && owner(user.Sub)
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

func obtain(form url.Values) (credentials, bool) {
	form.Set("client_id", clientID)
	res, err := vos.PostForm(api+"/token", form)
	if err != nil {
		return credentials{}, false
	}
	defer res.Body.Close()
	var c credentials
	ok := res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&c) == nil &&
		c.Expires > 0 && c.Expires <= 86400 && c.Refresh != "" && authorized(c.Access)
	return c, ok
}

type lease struct {
	id, handle string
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
func (s *registry) start(c credentials) (string, string) {
	s.Lock()
	defer s.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	l := &lease{id: rand.Text(), handle: rand.Text(), ctx: ctx, cancel: cancel}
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
func (s *registry) prune() {
	s.Lock()
	defer s.Unlock()
	for _, l := range s.byID {
		if !time.Now().Before(l.until) {
			s.removeLocked(l)
		}
	}
}
func (s *registry) current(id string) (string, context.Context) {
	s.Lock()
	defer s.Unlock()
	if l := s.byID[id]; l != nil && time.Now().Before(l.until) {
		return l.Access, l.ctx
	}
	return "", nil
}

func (s *registry) renew(handle string, subject string) (bool, bool) {
	s.Lock()
	l := s.byHandle[handle]
	if l == nil || l.refreshing || !time.Now().Before(l.until) {
		s.Unlock()
		return false, false
	}
	if !owner(subject) {
		s.removeLocked(l)
		s.Unlock()
		return false, false
	}
	l.refreshing = true
	c := l.credentials
	now := time.Now()
	rotate := !now.Before(l.refreshAt)
	s.Unlock()
	var ok bool
	if rotate {
		c, ok = obtain(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.Refresh}})
	} else {
		ok = authorized(c.Access)
	}
	s.Lock()
	defer s.Unlock()
	// A simultaneous logout or expired heartbeat must win over a late token response.
	if s.byHandle[handle] != l {
		return false, false
	}
	l.refreshing = false
	if !ok || !time.Now().Before(l.until) {
		s.removeLocked(l)
		return false, false
	}
	if rotate {
		l.update(c, now)
	} else {
		l.until = now.Add(leaseTTL)
	}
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "strict-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'self'; style-src 'self'; script-src 'unsafe-inline'; font-src 'self'; connect-src 'self' https://"+host+"; frame-src https://"+host+"; form-action https://"+host)
	switch r.Method + " " + r.URL.Path {
	case "GET " + base + "certificate-ready":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Vi Roam</title><h1>已连接工作台</h1><p>请关闭此标签页或切回原页面。系统会自动重新检测并继续授权。</p></html>`)
	case "GET " + base + "standalone", "GET " + base + "callback":
		http.Redirect(w, r, platform+"/#/app/app-drawer/com.ictrek.vi-roam/workspace", http.StatusSeeOther)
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
		if r.Header.Get("Origin") != platform {
			w.WriteHeader(403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		sessions.leave(r.PostFormValue("handle"))
		w.WriteHeader(204)
	case "POST " + base + "scheduler":
		schedulerAuthorization(w, r)
	case "POST " + base + "renew":
		if r.Header.Get("Origin") != platform {
			w.WriteHeader(403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		ok, rotated := sessions.renew(r.PostFormValue("handle"), r.PostFormValue("sub"))
		if !ok {
			w.WriteHeader(401)
			return
		}
		if rotated {
			w.Header().Set("X-Roam-Renewal", "rotated")
		}
		w.WriteHeader(204)
	case "POST " + base + "exchange":
		if r.Header.Get("Origin") != platform || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(403)
			return
		}
		var data struct {
			Code, Verifier, Sub string
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&data) != nil || data.Code == "" || len(data.Verifier) < 43 {
			w.WriteHeader(400)
			return
		}
		if !owner(data.Sub) {
			w.WriteHeader(403)
			return
		}
		auth, ok := obtain(url.Values{"grant_type": {"authorization_code"}, "redirect_uri": {"https://app.vos-platform.internal/callback"}, "code": {data.Code}, "code_verifier": {data.Verifier}})
		if !ok {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		id, handle := sessions.start(auth)
		json.NewEncoder(w).Encode(map[string]string{"ticket": tickets.put(id, 30*time.Second), "handle": handle})
	default:
		http.NotFound(w, r)
	}
}

// Each window can release its own grant without overwriting another window's
// cookie. All live grants on this pilot are for the same pre-bound subject.
func (v *registry) active(r *http.Request) (string, string) {
	cookies := r.Cookies()
	for i := len(cookies) - 1; i >= 0; i-- {
		c := cookies[i]
		if strings.HasPrefix(c.Name, gate+"-") {
			if token, _ := v.current(c.Value); token != "" {
				return c.Value, token
			}
		}
	}
	return "", ""
}

func workspace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// Limit framing even if an instance omits its own CSP. Keep upstream policies intact.
	w.Header().Set("Content-Security-Policy", "frame-ancestors "+platform)
	if r.Host != host || r.TLS == nil || !strings.EqualFold(r.TLS.ServerName, strings.Split(host, ":")[0]) {
		w.WriteHeader(421)
		return
	}
	if r.URL.Path == "/_pilot/certificate" {
		// Show return instructions without initiating a second login.
		if r.Method != "GET" || r.Header.Get("Sec-Fetch-Dest") != "document" {
			w.WriteHeader(403)
			return
		}
		http.Redirect(w, r, platform+base+"certificate-ready", http.StatusSeeOther)
		return
	}
	if r.URL.Path == "/_pilot/reachable" {
		if r.Method != "GET" || r.Header.Get("Origin") != platform {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", platform)
		w.WriteHeader(204)
		return
	}
	if r.URL.Path == "/_pilot/start" {
		if r.Method != "POST" || r.Header.Get("Origin") != platform {
			w.WriteHeader(403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		id := tickets.get(r.PostFormValue("ticket"), true)
		token, _ := sessions.current(id)
		if !authorized(token) {
			w.WriteHeader(403)
			return
		}
		res, err := control.Post("http://instance/login", "text/plain", nil)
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
		if _, active := sessions.current(id); active == nil {
			w.WriteHeader(401)
			return
		}
		for _, cookie := range r.Cookies() {
			if strings.HasPrefix(cookie.Name, gate+"-") {
				if _, live := sessions.current(cookie.Value); live == nil {
					http.SetCookie(w, &http.Cookie{Name: cookie.Name, MaxAge: -1, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteNoneMode, Partitioned: true})
				}
			}
		}
		http.SetCookie(w, &http.Cookie{Name: gate + "-" + rand.Text(), Value: id, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteNoneMode, Partitioned: true})
		w.Header().Set("Location", "https://"+host+string(path))
		w.WriteHeader(303)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != "https://"+host {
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
	id, token := sessions.active(r)
	if token == "" {
		if r.Method == "GET" && r.URL.Path == "/" && r.Header.Get("Sec-Fetch-Dest") == "document" {
			http.Redirect(w, r, platform+base+"standalone", http.StatusSeeOther)
			return
		}
		// A worker-controlled navigation can reach us as a fetch rather than
		// a document. Keep 401 so the worker won't cache a signed-out shell.
		if r.Method == "GET" && (r.URL.Path == "/" || strings.Contains(r.Header.Get("Accept"), "text/html")) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.WriteHeader(401)
			fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Vi Roam</title><h1>工作台授权已结束</h1><p>可以关闭此窗口，或<a href="%s">使用 VOS 重新登录</a>。</p></html>`, html.EscapeString(platform+base+"standalone"))
			return
		}
		w.WriteHeader(401)
		return
	}
	if !authorized(token) {
		w.WriteHeader(403)
		return
	}
	_, lifetime := sessions.current(id)
	if lifetime == nil {
		w.WriteHeader(401)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(lifetime, cancel)
	defer stop()
	defer cancel()
	r = r.WithContext(ctx)
	if r.Header.Get("Upgrade") != "" {
		if r.Header.Get("Origin") != "https://"+host {
			w.WriteHeader(403)
			return
		}
		go func() {
			t := time.NewTicker(15 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					current, _ := sessions.current(id)
					if !authorized(current) {
						cancel()
						return
					}
				}
			}
		}()
	}
	proxy.ServeHTTP(w, r)
}

// The lab key lives only in memory. Renew its leaf without invalidating the
// isolated browser's public-key pin. A mounted pair is reloaded on each handshake.
func workspaceCertificate() func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	name, _, err := net.SplitHostPort(host)
	if err != nil || name == "" {
		log.Fatal("invalid workspace host")
	}
	dir := os.Getenv("ROAM_TLS_DIR")
	var mu sync.Mutex
	var current *tls.Certificate
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	return func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if !strings.EqualFold(hello.ServerName, name) {
			return nil, fmt.Errorf("unexpected workspace SNI")
		}
		if dir != "" {
			pair, err := tls.LoadX509KeyPair(dir+"/tls.crt", dir+"/tls.key")
			if err != nil {
				return nil, err
			}
			leaf, err := x509.ParseCertificate(pair.Certificate[0])
			now := time.Now()
			if err != nil || leaf.VerifyHostname(name) != nil || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
				return nil, fmt.Errorf("invalid workspace certificate")
			}
			return &pair, nil
		}
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if current != nil && now.Add(24*time.Hour).Before(current.Leaf.NotAfter) {
			return current, nil
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), DNSNames: []string{name}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(7 * 24 * time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			return nil, err
		}
		current = &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: tmpl}
		return current, nil
	}
}
func main() {
	go func() {
		for range time.Tick(5 * time.Second) {
			tickets.prune()
			sessions.prune()
		}
	}()
	s := &http.Server{Addr: ":8443", Handler: http.HandlerFunc(workspace), ReadHeaderTimeout: 5 * time.Second, TLSConfig: &tls.Config{GetCertificate: workspaceCertificate(), MinVersion: tls.VersionTLS12}}
	go func() { log.Fatal(s.ListenAndServeTLS("", "")) }()
	log.Fatal((&http.Server{Addr: ":8080", Handler: http.HandlerFunc(portal), ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}
