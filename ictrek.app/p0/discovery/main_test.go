package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	dns "golang.org/x/net/dns/dnsmessage"
)

func TestMatches(t *testing.T) {
	pattern, err := buildPattern("m112-roam.local")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host     string
		kind     dns.Type
		response bool
		want     bool
	}{
		{"M112-ROAM.local.", dns.TypeA, false, true},
		{"m112-roam.local.", dns.TypeALL, false, true},
		{"m112-0123abcd-roam.local.", dns.TypeA, false, true},
		{"M112-F81F12DE-ROAM.local.", dns.TypeA, false, true},
		{"m112-preview.local.", dns.TypeA, false, true},
		{"m112-0123abcd-preview.local.", dns.TypeA, false, true},
		{"M112-F81F12DE-PREVIEW.local.", dns.TypeA, false, true},
		{"m112-0123abcd-other.local.", dns.TypeA, false, false},
		{"m112-short-roam.local.", dns.TypeA, false, false},
		{"m112-0123abcd-extra-roam.local.", dns.TypeA, false, false},
		{"other-0123abcd-roam.local.", dns.TypeA, false, false},
		{"m112.local.", dns.TypeA, false, false},
		{"m112-roam.local.", dns.TypeAAAA, false, false},
		{"m112-roam.local.", dns.TypeA, true, false},
	} {
		m := dns.Message{Header: dns.Header{Response: tc.response}, Questions: []dns.Question{{
			Name: dns.MustNewName(tc.host), Type: tc.kind, Class: dns.ClassINET | 0x8000,
		}}}
		packet, err := m.Pack()
		if err != nil {
			t.Fatal(tc, err)
		}
		got := len(matchedNames(packet, pattern)) > 0
		if got != tc.want || len(matchedNames(packet[:8], pattern)) > 0 {
			t.Fatalf("%+v: got %v want %v", tc, got, tc.want)
		}
	}
}

func TestResolveRoamDNS(t *testing.T) {
	dir := t.TempDir()
	devFile := filepath.Join(dir, "device-id")
	if err := os.WriteFile(devFile, []byte("8B0D13\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := resolveRoamDNS("tc207-roam.local", "ignored", devFile, "box"); got != "tc207-roam.local" {
		t.Fatalf("explicit ROAM_DNS: got %q", got)
	}
	if got := resolveRoamDNS("", "m112", devFile, "box"); got != "m112-roam.local" {
		t.Fatalf("explicit prefix: got %q", got)
	}
	if got := resolveRoamDNS("", "", devFile, "box"); got != "vr-8b0d13-roam.local" {
		t.Fatalf("device-id fallback: got %q", got)
	}
	if got := resolveRoamDNS("", "", filepath.Join(dir, "missing"), "E1001NX_0F43C4.local"); got != "e1001nx-0f43c4-roam.local" {
		t.Fatalf("hostname fallback: got %q", got)
	}
	if got := resolveRoamDNS("", "", filepath.Join(dir, "missing"), "!!!"); got != "vi-roam.local" {
		t.Fatalf("ultimate fallback: got %q", got)
	}
}

func TestSelectLANBindingsAndWriteMeta(t *testing.T) {
	ifaces := []net.Interface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback | net.FlagMulticast},
		{Name: "docker0", Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast},
		{Name: "br-980f1aa461e5", Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast},
		{Name: "wg0", Flags: net.FlagUp | net.FlagPointToPoint},
		{Name: "eth1", Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast},
		{Name: "eno1", Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast},
	}
	addrMap := map[string][]net.Addr{
		"lo":              {&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}},
		"docker0":         {&net.IPNet{IP: net.IPv4(172, 17, 0, 1), Mask: net.CIDRMask(16, 32)}},
		"br-980f1aa461e5": {&net.IPNet{IP: net.IPv4(172, 20, 0, 1), Mask: net.CIDRMask(16, 32)}},
		"wg0":             {&net.IPNet{IP: net.IPv4(10, 8, 0, 15), Mask: net.CIDRMask(24, 32)}},
		"eth1":            {&net.IPNet{IP: net.IPv4(10, 0, 2, 15), Mask: net.CIDRMask(24, 32)}},
		"eno1":            {&net.IPNet{IP: net.IPv4(192, 168, 1, 201), Mask: net.CIDRMask(24, 32)}},
	}
	addrsFn := func(i net.Interface) ([]net.Addr, error) { return addrMap[i.Name], nil }

	bindings := selectLANBindings(ifaces, addrsFn, "")
	if len(bindings) != 2 || bindings[0].ip.String() != "192.168.1.201" || bindings[1].ip.String() != "10.0.2.15" {
		t.Fatalf("unexpected auto bindings: %+v", bindings)
	}

	explicit := selectLANBindings(ifaces, addrsFn, "10.0.2.15")
	if len(explicit) != 1 || explicit[0].ip.String() != "10.0.2.15" {
		t.Fatalf("unexpected explicit binding: %+v", explicit)
	}

	metaDir := t.TempDir()
	if err := writeHostLANIPs(metaDir, bindings); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(metaDir, "host-lan-ips"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "192.168.1.201\n10.0.2.15\n" {
		t.Fatalf("unexpected host-lan-ips content: %q", string(raw))
	}
}
