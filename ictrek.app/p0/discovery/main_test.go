package main

import (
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
