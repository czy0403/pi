// Device-bound IPv4 mDNS publisher. Answers only for this device's Vi Roam LAN names.
// The publisher has no access to the gateway's credentials or instance volumes.
package main

import (
	"log"
	"net"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

func buildPattern(host string) (*regexp.Regexp, error) {
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	prefix := strings.TrimSuffix(lower, "-roam.local")
	return regexp.Compile(`^` + regexp.QuoteMeta(prefix) + `(-[a-f0-9]{8})?-(roam|preview)\.local\.$`)
}

// matchedNames returns all queried hostnames matching this device's Vi Roam mDNS pattern.
func matchedNames(packet []byte, pattern *regexp.Regexp) []dns.Name {
	var p dns.Parser
	h, err := p.Start(packet)
	if err != nil || h.Response || h.OpCode != 0 {
		return nil
	}
	var out []dns.Name
	seen := make(map[string]struct{})
	for {
		q, err := p.Question()
		if err != nil {
			break
		}
		if q.Class&0x7fff == dns.ClassINET && (q.Type == dns.TypeA || q.Type == dns.TypeALL) {
			lower := strings.ToLower(q.Name.String())
			if pattern.MatchString(lower) {
				if _, dup := seen[lower]; !dup {
					seen[lower] = struct{}{}
					if n, err := dns.NewName(lower); err == nil {
						out = append(out, n)
					}
				}
			}
		}
	}
	return out
}

func main() {
	host := os.Getenv("ROAM_DNS")
	ip := net.ParseIP(os.Getenv("LAN_IP")).To4()
	if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,56}-roam\.local$`).MatchString(host) || !ip.IsPrivate() {
		log.Fatal("invalid LAN address or hostname")
	}
	pattern, err := buildPattern(host)
	if err != nil {
		log.Fatal(err)
	}
	primary := dns.MustNewName(strings.ToLower(host) + ".")
	interfaces, err := net.Interfaces()
	if err != nil {
		log.Fatal(err)
	}
	for _, iface := range interfaces {
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			if lan, ok := addr.(*net.IPNet); ok && lan.IP.Equal(ip) && iface.Flags&net.FlagMulticast != 0 {
				serve(&iface, lan, primary, pattern)
				return
			}
		}
	}
	log.Fatal("LAN address not assigned")
}

func serve(iface *net.Interface, lan *net.IPNet, primary dns.Name, pattern *regexp.Regexp) {
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	conn, err := net.ListenMulticastUDP("udp4", iface, group)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	raw, err := conn.SyscallConn()
	if err != nil {
		log.Fatal(err)
	}
	var optErr error
	err = raw.Control(func(fd uintptr) {
		optErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL, 255)
	})
	if err != nil || optErr != nil {
		log.Fatal(err, optErr)
	}
	ip4 := [4]byte(lan.IP.To4())
	announce := func(name dns.Name) {
		reply := dns.Message{
			Header: dns.Header{Response: true, Authoritative: true},
			Answers: []dns.Resource{{
				Header: dns.ResourceHeader{Name: name, Class: dns.ClassINET | 0x8000, TTL: 60},
				Body:   &dns.AResource{A: ip4},
			}},
		}
		data, err := reply.Pack()
		if err != nil {
			log.Fatal(err)
		}
		if _, err := conn.WriteToUDP(data, group); err != nil {
			log.Fatal(err)
		}
	}
	log.Print("publishing ", primary.String(), " (+ per-user slugs) on ", iface.Name)
	announce(primary)
	last := make(map[string]time.Time)
	var buf [2048]byte
	for {
		n, from, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			log.Fatal(err)
		}
		if !lan.Contains(from.IP) {
			continue
		}
		now := time.Now()
		for _, target := range matchedNames(buf[:n], pattern) {
			key := target.String()
			if now.Sub(last[key]) >= time.Second {
				announce(target)
				last[key] = now
				if len(last) > 256 {
					for k, ts := range last {
						if now.Sub(ts) > time.Minute {
							delete(last, k)
						}
					}
				}
			}
		}
	}
}
