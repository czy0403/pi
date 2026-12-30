package main

import (
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	p.active[a] = trackedMeta{level: 2}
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
	pA.active[a1] = trackedMeta{level: 3}
	pB.active[b1] = trackedMeta{level: 3}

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

func TestSSHRestrictionInSharedSession(t *testing.T) {
	p := newInstancePolicy(3, t.TempDir())
	sshConn, sshPeer := net.Pipe()
	defer sshPeer.Close()
	webConn, webPeer := net.Pipe()
	defer webPeer.Close()
	p.active[sshConn] = trackedMeta{level: 3, isSSH: true}
	p.active[webConn] = trackedMeta{level: 3, isSSH: false}

	h := p.sshPolicyHandler()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("POST", "/restrict", nil))
	if w.Code != 200 || !p.isSSHRestricted() {
		t.Fatalf("restrict failed: code=%d restricted=%v", w.Code, p.isSSHRestricted())
	}
	// Active SSH tunnel must close immediately.
	if _, err := sshPeer.Read(make([]byte, 1)); err == nil {
		t.Fatal("active SSH connection was not closed on restrict")
	}
	// Non-SSH connection stays open.
	done := make(chan error, 1)
	go func() {
		_, err := webConn.Write([]byte("hi"))
		done <- err
	}()
	buf := make([]byte, 2)
	if n, err := webPeer.Read(buf); err != nil || n != 2 || string(buf) != "hi" {
		t.Fatalf("non-SSH connection disrupted: %v", err)
	}
	<-done

	// New SSH dial attempts must be rejected while restricted.
	if _, err := p.dial(t.Context(), "ssh.github.com:443"); err == nil {
		t.Fatal("ssh.github.com:443 allowed while restricted")
	}
	if _, err := p.dial(t.Context(), "192.168.1.201:22"); err == nil {
		t.Fatal("port 22 allowed while restricted")
	}

	// Lifting restriction restores SSH allowed state.
	w = httptest.NewRecorder()
	h(w, httptest.NewRequest("POST", "/allow", nil))
	if w.Code != 200 || p.isSSHRestricted() {
		t.Fatalf("allow failed: code=%d restricted=%v", w.Code, p.isSSHRestricted())
	}
}

func TestInternalModeBlocksDynamicHostLANIP(t *testing.T) {
	metaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(metaDir, "host-lan-ips"), []byte("192.168.1.201\n10.0.2.15\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNTIME_META_DIR", metaDir)
	t.Setenv("LAN_IP", "")
	t.Setenv("INTERNAL_TARGETS", "192.168.1.201:1180,10.0.2.15:8080")

	hostLANIPsMu.Lock()
	hostLANIPsChecked = time.Time{}
	hostLANIPsMu.Unlock()

	p := newInstancePolicy(2, "")
	if _, err := p.dial(t.Context(), "192.168.1.201:1180"); err == nil {
		t.Fatal("host LAN IP 192.168.1.201 from runtime-meta should be blocked")
	}
	if _, err := p.dial(t.Context(), "10.0.2.15:8080"); err == nil {
		t.Fatal("host LAN IP 10.0.2.15 from runtime-meta should be blocked")
	}
}
