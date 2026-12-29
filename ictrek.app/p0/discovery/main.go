// Device-bound IPv4 pilot. Only answer for one pre-allocated LAN name.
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

func matches(packet []byte, name dns.Name) bool {
	var p dns.Parser
	h, err := p.Start(packet)
	if err != nil || h.Response || h.OpCode != 0 {
		return false
	}
	for {
		q, err := p.Question()
		if err != nil {
			return false
		}
		if q.Class&0x7fff == dns.ClassINET && (q.Type == dns.TypeA || q.Type == dns.TypeALL) && strings.EqualFold(q.Name.String(), name.String()) {
			return true
		}
	}
}

func main() {
	host := os.Getenv("ROAM_DNS")
	ip := net.ParseIP(os.Getenv("LAN_IP")).To4()
	if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,56}-roam\.local$`).MatchString(host) || !ip.IsPrivate() {
		log.Fatal("invalid LAN address or hostname")
	}
	name := dns.MustNewName(host + ".")
	interfaces, err := net.Interfaces()
	if err != nil {
		log.Fatal(err)
	}
	for _, iface := range interfaces {
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			if lan, ok := addr.(*net.IPNet); ok && lan.IP.Equal(ip) && iface.Flags&net.FlagMulticast != 0 {
				serve(&iface, lan, name)
				return
			}
		}
	}
	log.Fatal("LAN address not assigned")
}

func serve(iface *net.Interface, lan *net.IPNet, name dns.Name) {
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
	reply := dns.Message{
		Header: dns.Header{Response: true, Authoritative: true},
		Answers: []dns.Resource{{
			Header: dns.ResourceHeader{Name: name, Class: dns.ClassINET | 0x8000, TTL: 60},
			Body:   &dns.AResource{A: [4]byte(lan.IP.To4())},
		}},
	}
	data, err := reply.Pack()
	if err != nil {
		log.Fatal(err)
	}
	log.Print("publishing ", name.String(), " on ", iface.Name)
	announce := func() {
		if _, err := conn.WriteToUDP(data, group); err != nil {
			log.Fatal(err)
		}
	}
	announce()
	var last time.Time
	var buf [2048]byte
	for {
		n, from, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			log.Fatal(err)
		}
		if lan.Contains(from.IP) && time.Since(last) >= time.Second && matches(buf[:n], name) {
			announce()
			last = time.Now()
		}
	}
}
