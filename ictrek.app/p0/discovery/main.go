// Auto-discovering IPv4 mDNS publisher. Answers only for this device's Vi Roam LAN names
// and publishes discovered host LAN IPv4 addresses into the private runtime-meta volume.
// The publisher has no access to the gateway's credentials or instance volumes.
package main

import (
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

var (
	roamDNSPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,56}-roam\.local$`)
	deviceIDPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	dnsPrefixSanitizer = regexp.MustCompile(`[^a-z0-9-]+`)
)

func buildPattern(host string) (*regexp.Regexp, error) {
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	prefix := strings.TrimSuffix(lower, "-roam.local")
	return regexp.Compile(`^` + regexp.QuoteMeta(prefix) + `(-[a-f0-9]{8})?-(roam|preview)\.local\.$`)
}

func sanitizeDNSPrefix(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(s, '.'); idx > 0 {
		s = s[:idx]
	}
	s = dnsPrefixSanitizer.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	return s
}

func readDeviceIDFromFile(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	v := strings.ToLower(strings.TrimSpace(string(raw)))
	if !deviceIDPattern.MatchString(v) {
		return ""
	}
	return v
}

// resolveRoamDNS determines the primary LAN mDNS hostname for this device.
// Priority: explicit ROAM_DNS > explicit ROAM_DNS_PREFIX > /etc/vos/device-id > hostname > "vi-roam.local".
func resolveRoamDNS(roamDNS, prefix, deviceIDFile, hostname string) string {
	if h := strings.ToLower(strings.TrimSpace(roamDNS)); roamDNSPattern.MatchString(h) {
		return h
	}
	if p := sanitizeDNSPrefix(prefix); p != "" {
		cand := p + "-roam.local"
		if roamDNSPattern.MatchString(cand) {
			return cand
		}
	}
	if devID := readDeviceIDFromFile(deviceIDFile); devID != "" {
		if p := sanitizeDNSPrefix("vr-" + devID); p != "" {
			cand := p + "-roam.local"
			if roamDNSPattern.MatchString(cand) {
				return cand
			}
		}
	}
	if p := sanitizeDNSPrefix(hostname); p != "" {
		cand := p + "-roam.local"
		if roamDNSPattern.MatchString(cand) {
			return cand
		}
	}
	return "vi-roam.local"
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || lower == "lo" {
		return true
	}
	for _, p := range []string{
		"docker", "br-", "veth", "virbr", "cni", "flannel",
		"podman", "kube", "wg", "tun", "tap", "tailscale", "zt", "dummy",
	} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

type lanBinding struct {
	iface net.Interface
	lan   *net.IPNet
	ip    net.IP
}

func ipPriority(ip net.IP) int {
	ip4 := ip.To4()
	if ip4 == nil {
		return 9
	}
	switch {
	case ip4[0] == 192 && ip4[1] == 168:
		return 0
	case ip4[0] == 10:
		return 1
	default:
		return 2
	}
}

func selectLANBindings(interfaces []net.Interface, addrsFn func(net.Interface) ([]net.Addr, error), explicitIP string) []lanBinding {
	var target net.IP
	if strings.TrimSpace(explicitIP) != "" {
		target = net.ParseIP(strings.TrimSpace(explicitIP)).To4()
		if target == nil || !target.IsPrivate() {
			return nil
		}
	}
	var out []lanBinding
	seen := make(map[string]bool)
	for _, iface := range interfaces {
		if target == nil {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 ||
				iface.Flags&net.FlagPointToPoint != 0 || iface.Flags&net.FlagMulticast == 0 {
				continue
			}
			if isVirtualInterface(iface.Name) {
				continue
			}
		} else if iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := addrsFn(iface)
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || !ip4.IsPrivate() {
				continue
			}
			if target != nil && !ip4.Equal(target) {
				continue
			}
			key := iface.Name + "|" + ip4.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, lanBinding{
				iface: iface,
				lan:   &net.IPNet{IP: ip4, Mask: ipNet.Mask},
				ip:    ip4,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		pi, pj := ipPriority(out[i].ip), ipPriority(out[j].ip)
		if pi != pj {
			return pi < pj
		}
		if out[i].iface.Name != out[j].iface.Name {
			return out[i].iface.Name < out[j].iface.Name
		}
		return out[i].ip.String() < out[j].ip.String()
	})
	return out
}

func writeHostLANIPs(metaDir string, bindings []lanBinding) error {
	if strings.TrimSpace(metaDir) == "" {
		return nil
	}
	var lines []string
	seen := make(map[string]bool)
	for _, b := range bindings {
		s := b.ip.String()
		if !seen[s] {
			seen[s] = true
			lines = append(lines, s)
		}
	}
	content := strings.Join(lines, "\n")
	if content != "" {
		content += "\n"
	}
	target := filepath.Join(metaDir, "host-lan-ips")
	tmp, err := os.CreateTemp(metaDir, ".lan-ips-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0644); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, target); err != nil {
		os.Remove(name)
		return err
	}
	return nil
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

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	hostname, _ := os.Hostname()
	host := resolveRoamDNS(
		os.Getenv("ROAM_DNS"),
		os.Getenv("ROAM_DNS_PREFIX"),
		envOr("DEVICE_ID_FILE", "/etc/vos/device-id"),
		hostname,
	)
	explicitIP := strings.TrimSpace(os.Getenv("LAN_IP"))
	if explicitIP != "" {
		ip := net.ParseIP(explicitIP).To4()
		if ip == nil || !ip.IsPrivate() {
			log.Fatal("invalid LAN_IP address")
		}
	}
	metaDir := envOr("RUNTIME_META_DIR", "/meta")
	pattern, err := buildPattern(host)
	if err != nil {
		log.Fatal(err)
	}
	primary := dns.MustNewName(strings.ToLower(host) + ".")

	var (
		mu      sync.Mutex
		serving = make(map[string]chan struct{})
	)

	reconcile := func() {
		ifaces, err := net.Interfaces()
		if err != nil {
			log.Printf("list interfaces: %v", err)
			return
		}
		bindings := selectLANBindings(ifaces, func(i net.Interface) ([]net.Addr, error) {
			return i.Addrs()
		}, explicitIP)
		if err := writeHostLANIPs(metaDir, bindings); err != nil {
			log.Printf("write host-lan-ips: %v", err)
		}
		desired := make(map[string]lanBinding, len(bindings))
		for _, b := range bindings {
			desired[b.iface.Name+"|"+b.ip.String()] = b
		}
		mu.Lock()
		for key, stop := range serving {
			if _, ok := desired[key]; !ok {
				close(stop)
				delete(serving, key)
			}
		}
		for key, b := range desired {
			if _, ok := serving[key]; ok {
				continue
			}
			stop := make(chan struct{})
			serving[key] = stop
			binding := b
			go func() {
				defer func() {
					mu.Lock()
					if serving[key] == stop {
						delete(serving, key)
					}
					mu.Unlock()
				}()
				serve(&binding.iface, binding.lan, primary, pattern, stop)
			}()
		}
		activeCount := len(serving)
		mu.Unlock()
		if activeCount == 0 {
			log.Printf("waiting for LAN interface (host=%s)", host)
		}
	}

	reconcile()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		reconcile()
	}
}

func serve(iface *net.Interface, lan *net.IPNet, primary dns.Name, pattern *regexp.Regexp, stop <-chan struct{}) {
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	conn, err := net.ListenMulticastUDP("udp4", iface, group)
	if err != nil {
		log.Printf("mDNS listen on %s (%s): %v", iface.Name, lan.IP, err)
		return
	}
	defer conn.Close()
	go func() {
		<-stop
		_ = conn.Close()
	}()
	raw, err := conn.SyscallConn()
	if err != nil {
		log.Printf("mDNS syscall conn on %s: %v", iface.Name, err)
		return
	}
	var optErr error
	err = raw.Control(func(fd uintptr) {
		optErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL, 255)
	})
	if err != nil || optErr != nil {
		log.Printf("mDNS multicast ttl on %s: %v %v", iface.Name, err, optErr)
		return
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
			return
		}
		if _, err := conn.WriteToUDP(data, group); err != nil {
			log.Printf("mDNS write on %s: %v", iface.Name, err)
		}
	}
	log.Printf("publishing %s (+ per-user slugs) on %s (%s)", primary.String(), iface.Name, lan.IP)
	announce(primary)
	last := make(map[string]time.Time)
	var buf [2048]byte
	for {
		n, from, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			select {
			case <-stop:
				return
			default:
				log.Printf("mDNS read on %s ended: %v", iface.Name, err)
				return
			}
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
