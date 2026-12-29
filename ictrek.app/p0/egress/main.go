// Separate unprivileged process. Only Unix sockets are exposed to the isolated instance.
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
var policy = struct {
	sync.Mutex
	limit, selected int
	active          map[net.Conn]int
}{active: make(map[net.Conn]int)}

func change(mode string) bool {
	policy.Lock()
	defer policy.Unlock()
	level := modes[mode]
	if level == 0 || level > policy.limit {
		return false
	}
	policy.selected = level
	for conn, required := range policy.active {
		if level < required {
			conn.Close()
		}
	}
	return true
}
func dial(ctx context.Context, addr string) (net.Conn, error) {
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
		policy.Lock()
		allowed := policy.selected == 3
		policy.Unlock()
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
	return trackedDial(ctx, addr, level)
}

func trackedDial(ctx context.Context, addr string, level int) (net.Conn, error) {
	policy.Lock()
	allowed := level <= policy.selected
	policy.Unlock()
	if !allowed {
		return nil, net.InvalidAddrError(addr)
	}
	conn, e := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp4", addr)
	if e != nil {
		return nil, e
	}
	policy.Lock()
	defer policy.Unlock()
	if level > policy.selected {
		conn.Close()
		return nil, net.InvalidAddrError(addr)
	}
	policy.active[conn] = level
	return &tracked{conn}, nil
}

type tracked struct{ net.Conn }

func (c *tracked) Close() error {
	policy.Lock()
	delete(policy.active, c.Conn)
	policy.Unlock()
	return c.Conn.Close()
}

var plainHTTP = &httputil.ReverseProxy{
	Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme = "http"
		p.Out.URL.Host = p.In.URL.Host
		p.Out.Host = p.In.URL.Host
		p.Out.Header.Del("Proxy-Authorization")
	},
	Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		return dial(ctx, addr)
	}},
	ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { http.Error(w, "denied or unreachable", 403) },
}

func tunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != "CONNECT" && r.URL.Scheme == "http" && r.URL.Host != "" && r.URL.User == nil && r.Header.Get("Upgrade") == "" {
		plainHTTP.ServeHTTP(w, r)
		return
	}
	if r.Method != "CONNECT" || r.Host == "v-router:8080" {
		http.Error(w, "denied", 403)
		return
	}
	upstream, err := dial(r.Context(), r.Host)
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
func serve(name string, handler http.HandlerFunc) {
	path := "/bridge/run/" + name
	os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal((&http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 32768}).Serve(listener))
}
func main() {
	policy.limit = modes[os.Getenv("NETWORK_LIMIT")]
	if !change(os.Getenv("NETWORK_LIMIT")) {
		log.Fatal("invalid mode")
	}
	const pref = "/bridge/run/selected-mode"
	if file, err := os.OpenRoot("/bridge/run"); err == nil {
		defer file.Close()
		if st, err := file.Lstat("selected-mode"); err == nil && st.Mode().IsRegular() && st.Size() < 12 {
			if value, err := file.ReadFile("selected-mode"); err == nil && modes[string(value)] < policy.limit {
				if !change(string(value)) {
					change("isolated")
				}
			}
		}
	}
	go serve("out", tunnel)
	var updates sync.Mutex
	go serve("mode", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			updates.Lock()
			defer updates.Unlock()
			mode := strings.TrimPrefix(r.URL.Path, "/")
			if modes[mode] == 0 || modes[mode] > policy.limit {
				w.WriteHeader(403)
				return
			}
			tmp, e := os.CreateTemp("/bridge/run", "policy-")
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
			change(mode)
		}
		policy.Lock()
		defer policy.Unlock()
		for k, v := range modes {
			if v == policy.selected {
				fmt.Fprint(w, k)
			}
		}
	})
	transport := &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		if addr != "v-router:8080" {
			return nil, net.InvalidAddrError(addr)
		}
		return trackedDial(ctx, addr, 1)
	}, DisableKeepAlives: true, ResponseHeaderTimeout: 5 * time.Minute}
	serve("scheduler", func(w http.ResponseWriter, r *http.Request) {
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
	})
}
