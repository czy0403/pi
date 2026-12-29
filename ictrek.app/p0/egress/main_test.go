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
	p := newInstancePolicy(2, "")
	if p.change("internet") || !p.change("internal") {
		t.Fatal("limit")
	}
	a, b := net.Pipe()
	defer b.Close()
	p.active[a] = 2
	if !p.change("isolated") {
		t.Fatal("change")
	}
	if _, e := b.Read(make([]byte, 1)); e == nil {
		t.Fatal("did not close")
	}
}

func TestPerInstancePolicyIsolation(t *testing.T) {
	pA := newInstancePolicy(3, t.TempDir())
	pB := newInstancePolicy(3, t.TempDir())
	a1, a2 := net.Pipe()
	defer a2.Close()
	b1, b2 := net.Pipe()
	defer b2.Close()
	pA.active[a1] = 3
	pB.active[b1] = 3

	if !pA.change("isolated") {
		t.Fatal("user A should tighten to isolated")
	}
	if pB.currentName() != "internet" {
		t.Fatalf("user B policy changed unexpectedly: %s", pB.currentName())
	}
	if _, err := a2.Read(make([]byte, 1)); err == nil {
		t.Fatal("user A active connection was not closed")
	}
	// User B connection must remain open.
	done := make(chan error, 1)
	go func() {
		_, err := b1.Write([]byte("ok"))
		done <- err
	}()
	buf := make([]byte, 2)
	if n, err := b2.Read(buf); err != nil || n != 2 || string(buf) != "ok" {
		t.Fatalf("user B connection disrupted: n=%d err=%v", n, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("user B write failed: %v", err)
	}
}

func TestProxyRejectsNonPublicTargets(t *testing.T) {
	p := newInstancePolicy(3, "")
	if !p.change("internet") {
		t.Fatal("mode")
	}
	h := p.tunnelHandler()
	for _, url := range []string{"http://127.0.0.1/", "http://v-router:8080/api/v1/api-keys", "http://169.254.169.254/", "http://[::1]/"} {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("GET", url, nil))
		if w.Code != 403 {
			t.Fatalf("unexpected response %d", w.Code)
		}
	}
}
