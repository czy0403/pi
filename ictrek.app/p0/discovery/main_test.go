package main

import (
	"testing"

	dns "golang.org/x/net/dns/dnsmessage"
)

func TestMatches(t *testing.T) {
	name := dns.MustNewName("m112-roam.local.")
	for _, tc := range []struct {
		host     string
		kind     dns.Type
		response bool
		want     bool
	}{
		{"M112-ROAM.local.", dns.TypeA, false, true},
		{"m112-roam.local.", dns.TypeALL, false, true},
		{"m112.local.", dns.TypeA, false, false},
		{"m112-roam.local.", dns.TypeAAAA, false, false},
		{"m112-roam.local.", dns.TypeA, true, false},
	} {
		m := dns.Message{Header: dns.Header{Response: tc.response}, Questions: []dns.Question{{
			Name: dns.MustNewName(tc.host), Type: tc.kind, Class: dns.ClassINET | 0x8000,
		}}}
		packet, err := m.Pack()
		if err != nil || matches(packet, name) != tc.want || matches(packet[:8], name) {
			t.Fatal(tc, err)
		}
	}
}
