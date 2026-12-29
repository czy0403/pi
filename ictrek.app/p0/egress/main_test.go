package main

import (
	"net"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestPolicy(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:192.168.1.35", "192.168.1.35", "10.0.0.1", "172.20.0.1", "169.254.169.254", "100.64.0.1", "224.0.0.1"} {
		if public(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	if !public(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("public")
	}
	policy.limit = 2
	if change("internet") || !change("internal") {
		t.Fatal("limit")
	}
	a, b := net.Pipe()
	defer b.Close()
	policy.active[a] = 2
	if !change("isolated") {
		t.Fatal("change")
	}
	if _, e := b.Read(make([]byte, 1)); e == nil {
		t.Fatal("did not close")
	}
}

func TestProxyRejectsNonPublicTargets(t *testing.T) {
	policy.limit = 3
	if !change("internet") {
		t.Fatal("mode")
	}
	for _, url := range []string{"http://127.0.0.1/", "http://v-router:8080/api/v1/api-keys", "http://169.254.169.254/", "http://[::1]/"} {
		w := httptest.NewRecorder()
		tunnel(w, httptest.NewRequest("GET", url, nil))
		if w.Code != 403 {
			t.Fatalf("unexpected response %d", w.Code)
		}
	}
}
