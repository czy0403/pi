// Single-owner P0-C pilot. The VOS origin never serves instance content.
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
	return res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&user) == nil && user.Enable == 1 && user.Sub != "" && fmt.Sprintf("%x", sha256.Sum256([]byte(user.Sub))) == os.Getenv("OWNER_DIGEST")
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
var revocations = vault{items: make(map[string]grant)}
var sessions = vault{items: make(map[string]grant)}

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
	case "GET " + base, "GET " + base + "callback", "GET " + base + "standalone":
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
		id := revocations.get(r.PostFormValue("handle"), true)
		sessions.get(id, true)
		w.WriteHeader(204)
	case "POST " + base + "exchange":
		if r.Header.Get("Origin") != platform || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(403)
			return
		}
		var data struct {
			Code, Verifier string
			Standalone     bool
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&data) != nil || data.Code == "" || len(data.Verifier) < 43 {
			w.WriteHeader(400)
			return
		}
		redirect := "https://app.vos-platform.internal/callback"
		if data.Standalone {
			redirect = platform + base + "callback"
		}
		res, err := vos.PostForm(api+"/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "code": {data.Code}, "code_verifier": {data.Verifier}})
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer res.Body.Close()
		var auth struct {
			Access string `json:"access_token"`
		}
		if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&auth) != nil || !authorized(auth.Access) {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		id := sessions.put(auth.Access, 15*time.Minute)
		json.NewEncoder(w).Encode(map[string]string{"ticket": tickets.put(id, 30*time.Second), "handle": revocations.put(id, 15*time.Minute)})
	default:
		http.NotFound(w, r)
	}
}

// Each window can release its own grant without overwriting another window's
// cookie. All live grants on this pilot are for the same pre-bound subject.
func (v *vault) active(r *http.Request) (string, string) {
	cookies := r.Cookies()
	for i := len(cookies) - 1; i >= 0; i-- {
		c := cookies[i]
		if strings.HasPrefix(c.Name, gate+"-") {
			if token := v.get(c.Value, false); token != "" {
				return c.Value, token
			}
		}
	}
	return "", ""
}

func workspace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Host != host || r.TLS == nil || !strings.EqualFold(r.TLS.ServerName, strings.Split(host, ":")[0]) {
		w.WriteHeader(421)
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
		token := sessions.get(id, false)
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
		http.SetCookie(w, &http.Cookie{Name: gate + "-" + rand.Text(), Value: id, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteNoneMode, Partitioned: true, MaxAge: 900})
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
	id, token := sessions.active(r)
	if token == "" {
		w.WriteHeader(401)
		return
	}
	if !authorized(token) {
		w.WriteHeader(403)
		return
	}
	if r.Header.Get("Upgrade") != "" {
		if r.Header.Get("Origin") != "https://"+host {
			w.WriteHeader(403)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			t := time.NewTicker(15 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if !authorized(sessions.get(id, false)) {
						cancel()
						return
					}
				}
			}
		}()
		r = r.WithContext(ctx)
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
		for range time.Tick(time.Minute) {
			tickets.prune()
			sessions.prune()
			revocations.prune()
		}
	}()
	s := &http.Server{Addr: ":8443", Handler: http.HandlerFunc(workspace), ReadHeaderTimeout: 5 * time.Second, TLSConfig: &tls.Config{GetCertificate: workspaceCertificate(), MinVersion: tls.VersionTLS12}}
	go func() { log.Fatal(s.ListenAndServeTLS("", "")) }()
	log.Fatal((&http.Server{Addr: ":8080", Handler: http.HandlerFunc(portal), ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}
