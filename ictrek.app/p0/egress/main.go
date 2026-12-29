// Separate unprivileged process. Only per-instance Unix sockets are exposed to isolated instances.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var denied = []string{"0.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3"}

func public(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range denied {
		if netip.MustParsePrefix(prefix).Contains(ip) {
			return false
		}
	}
	return true
}

var modes = map[string]int{"isolated": 1, "internal": 2, "internet": 3}
var instanceDirPattern = regexp.MustCompile(`^vr-[a-f0-9]{24}$`)

type instancePolicy struct {
	mu       sync.Mutex
	updates  sync.Mutex
	limit    int
	selected int
	active   map[net.Conn]int
	dir      string
}

func newInstancePolicy(limit int, dir string) *instancePolicy {
	p := &instancePolicy{
		limit:    limit,
		selected: limit,
		active:   make(map[net.Conn]int),
		dir:      dir,
	}
	if dir != "" {
		if root, err := os.OpenRoot(dir); err == nil {
			defer root.Close()
			if st, err := root.Lstat("selected-mode"); err == nil && st.Mode().IsRegular() && st.Size() < 12 {
				if value, err := root.ReadFile("selected-mode"); err == nil && modes[string(value)] < p.limit {
					if !p.change(string(value)) {
						p.change("isolated")
					}
				}
			}
		}
	}
	return p
}

func (p *instancePolicy) change(mode string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	level := modes[mode]
	if level == 0 || level > p.limit {
		return false
	}
	p.selected = level
	for conn, required := range p.active {
		if level < required {
			conn.Close()
		}
	}
	return true
}

func (p *instancePolicy) currentName() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, v := range modes {
		if v == p.selected {
			return k
		}
	}
	return "isolated"
}

func (p *instancePolicy) dial(ctx context.Context, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	level := 3
	if strings.Contains(","+os.Getenv("INTERNAL_TARGETS")+",", ","+addr+",") && !strings.ContainsAny(addr, ",/ ") {
		// Administrator supplies individual private IPv4 endpoints only.
		ip, e := netip.ParseAddr(host)
		if e != nil || !ip.Is4() || !ip.IsPrivate() || netip.MustParsePrefix("172.16.0.0/12").Contains(ip) || host == os.Getenv("LAN_IP") {
			return nil, net.InvalidAddrError(addr)
		}
		level = 2
	} else {
		if port != "443" && port != "80" {
			return nil, net.InvalidAddrError(addr)
		}
		p.mu.Lock()
		allowed := p.selected == 3
		p.mu.Unlock()
		if !allowed {
			return nil, net.InvalidAddrError(addr)
		}
		ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if e != nil || len(ips) == 0 {
			return nil, net.InvalidAddrError(addr)
		}
		for _, ip := range ips {
			if !public(ip.Unmap()) {
				return nil, net.InvalidAddrError(addr)
			}
		}
		addr = net.JoinHostPort(ips[0].Unmap().String(), port)
	}
	return p.trackedDial(ctx, addr, level)
}

func (p *instancePolicy) trackedDial(ctx context.Context, addr string, level int) (net.Conn, error) {
	p.mu.Lock()
	allowed := level <= p.selected
	p.mu.Unlock()
	if !allowed {
		return nil, net.InvalidAddrError(addr)
	}
	conn, e := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp4", addr)
	if e != nil {
		return nil, e
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if level > p.selected {
		conn.Close()
		return nil, net.InvalidAddrError(addr)
	}
	p.active[conn] = level
	return &tracked{Conn: conn, policy: p}, nil
}

type tracked struct {
	net.Conn
	policy *instancePolicy
}

func (c *tracked) Close() error {
	c.policy.mu.Lock()
	delete(c.policy.active, c.Conn)
	c.policy.mu.Unlock()
	return c.Conn.Close()
}

func (p *instancePolicy) plainHTTPProxy() *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = pr.In.URL.Host
			pr.Out.Host = pr.In.URL.Host
			pr.Out.Header.Del("Proxy-Authorization")
		},
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return p.dial(ctx, addr)
			},
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { http.Error(w, "denied or unreachable", 403) },
	}
}

func (p *instancePolicy) tunnelHandler() http.HandlerFunc {
	plainHTTP := p.plainHTTPProxy()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" && r.URL.Scheme == "http" && r.URL.Host != "" && r.URL.User == nil && r.Header.Get("Upgrade") == "" {
			plainHTTP.ServeHTTP(w, r)
			return
		}
		if r.Method != "CONNECT" || r.Host == "v-router:8080" {
			http.Error(w, "denied", 403)
			return
		}
		upstream, err := p.dial(r.Context(), r.Host)
		if err != nil {
			http.Error(w, "denied or unreachable", 403)
			return
		}
		defer upstream.Close()
		client, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		fmt.Fprint(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { io.Copy(upstream, b.Reader); upstream.Close() }()
		io.Copy(client, upstream)
	}
}

func (p *instancePolicy) modeHandler() http.HandlerFunc {
	pref := filepath.Join(p.dir, "selected-mode")
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			p.updates.Lock()
			defer p.updates.Unlock()
			mode := strings.TrimPrefix(r.URL.Path, "/")
			if modes[mode] == 0 || modes[mode] > p.limit {
				w.WriteHeader(403)
				return
			}
			tmp, e := os.CreateTemp(p.dir, "policy-")
			if e != nil {
				w.WriteHeader(503)
				return
			}
			_, e = tmp.WriteString(mode)
			if tmp.Close() != nil || e != nil || os.Rename(tmp.Name(), pref) != nil {
				os.Remove(tmp.Name())
				w.WriteHeader(503)
				return
			}
			p.change(mode)
		}
		fmt.Fprint(w, p.currentName())
	}
}

func (p *instancePolicy) schedulerHandler() http.HandlerFunc {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if addr != "v-router:8080" {
				return nil, net.InvalidAddrError(addr)
			}
			return p.trackedDial(ctx, addr, 1)
		},
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: 5 * time.Minute,
	}
	return func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		read := r.Method == "GET" && (path == "/api/v1/auth/me" || path == "/api/v1/models" || path == "/v1/models")
		if !read && !(path == "/v1/chat/completions" && r.Method == "POST") {
			w.WriteHeader(403)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(401)
			return
		}
		req, e := http.NewRequestWithContext(r.Context(), r.Method, "http://v-router:8080"+path, r.Body)
		if e != nil {
			w.WriteHeader(400)
			return
		}
		req.Header.Set("Authorization", r.Header.Get("Authorization"))
		req.Header.Set("Content-Type", "application/json")
		res, e := transport.RoundTrip(req)
		if e != nil {
			w.WriteHeader(503)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
	}
}

type egressManager struct {
	mu      sync.Mutex
	limit   int
	running map[string]*instancePolicy
}

func newEgressManager(limit int) *egressManager {
	return &egressManager{
		limit:   limit,
		running: make(map[string]*instancePolicy),
	}
}

func serveUnix(path string, handler http.HandlerFunc) error {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	go func() {
		if err := (&http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			MaxHeaderBytes:    32768,
		}).Serve(ln); err != nil {
			log.Printf("egress listener %s exited: %v", path, err)
		}
	}()
	return nil
}

func (m *egressManager) ensureDir(dir string) error {
	m.mu.Lock()
	if m.running[dir] != nil {
		m.mu.Unlock()
		return nil
	}
	p := newInstancePolicy(m.limit, dir)
	m.running[dir] = p
	m.mu.Unlock()

	if err := serveUnix(filepath.Join(dir, "out"), p.tunnelHandler()); err != nil {
		m.mu.Lock()
		delete(m.running, dir)
		m.mu.Unlock()
		return err
	}
	if err := serveUnix(filepath.Join(dir, "mode"), p.modeHandler()); err != nil {
		return err
	}
	if err := serveUnix(filepath.Join(dir, "scheduler"), p.schedulerHandler()); err != nil {
		return err
	}
	log.Printf("egress attached %s (limit=%d selected=%s)", dir, m.limit, p.currentName())
	return nil
}

func (m *egressManager) scanInstances(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !instanceDirPattern.MatchString(e.Name()) {
			continue
		}
		runDir := filepath.Join(root, e.Name(), "run")
		_ = os.MkdirAll(runDir, 0700)
		if st, err := os.Stat(runDir); err == nil && st.IsDir() {
			if err := m.ensureDir(runDir); err != nil {
				log.Printf("egress attach %s: %v", runDir, err)
			}
		}
	}
}

func main() {
	limit := modes[os.Getenv("NETWORK_LIMIT")]
	if limit == 0 {
		log.Fatal("invalid mode")
	}
	mgr := newEgressManager(limit)

	if legacyDir := os.Getenv("LEGACY_BRIDGE_DIR"); legacyDir != "" {
		legacyRun := filepath.Join(legacyDir, "run")
		if st, err := os.Stat(legacyRun); err == nil && st.IsDir() {
			if err := mgr.ensureDir(legacyRun); err != nil {
				log.Fatalf("legacy egress attach: %v", err)
			}
		}
	}

	instancesRoot := os.Getenv("INSTANCES_DIR")
	if instancesRoot == "" {
		instancesRoot = "/instances"
	}
	mgr.scanInstances(instancesRoot)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		mgr.scanInstances(instancesRoot)
	}
}
