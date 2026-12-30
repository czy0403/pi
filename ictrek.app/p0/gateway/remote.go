package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type portalRemoteCtxKey struct{}

// withRemotePortalAllowed marks requests arriving on the web-internal (:1182 -> :8082)
// portal listener so only internal relay traffic can activate remote platform origins.
// Requests arriving on the LAN (:1180 -> :8080) portal listener never carry this flag.
func withRemotePortalAllowed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), portalRemoteCtxKey{}, true)))
	})
}

func remotePortal(w http.ResponseWriter, r *http.Request) {
	withRemotePortalAllowed(http.HandlerFunc(portal)).ServeHTTP(w, r)
}

func portalAllowsRemote(r *http.Request) bool {
	allowed, _ := r.Context().Value(portalRemoteCtxKey{}).(bool)
	return allowed
}

var (
	remoteDeviceIDRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	remoteHex8Re       = regexp.MustCompile(`^[a-f0-9]{8}$`)
	remoteDomainRe     = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+$`)
	roamDNSPrefixClean = regexp.MustCompile(`[^a-z0-9-]+`)
	roamHostPortRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,120}[a-z0-9]:[0-9]{2,5}$`)
)

const defaultRemoteDomainsCSV = "d.ictrek.com,d.vivibit.com,d.cd220.ictrek.internal"

// Configured VOS remote relay and dynamic LAN discovery parameters.
// When remoteDeviceID is empty, remote entry is disabled and only LAN platform is accepted.
var (
	remoteDeviceID  = normalizeRemoteDeviceID(os.Getenv("REMOTE_DEVICE_ID"))
	remoteDomains   = parseRemoteDomains(os.Getenv("REMOTE_DOMAINS"))
	vosExternalPort = envOr("VOS_EXTERNAL_PORT", "1180")
	runtimeMetaDir  = envOr("RUNTIME_META_DIR", "/meta")

	lanOriginMu         sync.RWMutex
	lastLANPlatformOrig string

	lanIPsCacheMu      sync.Mutex
	lanIPsCache        []string
	lanIPsCacheSet     map[string]bool
	lanIPsCacheChecked time.Time
)

func initPlatformFromEnv(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	v = strings.TrimSuffix(v, "/")
	if strings.HasPrefix(strings.ToLower(v), "https://") {
		return v
	}
	v = strings.TrimPrefix(v, "http://")
	return "https://" + v
}

func normalizeRemoteDeviceID(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if !remoteDeviceIDRe.MatchString(v) {
		return ""
	}
	return v
}

func readDeviceIDFile(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return normalizeRemoteDeviceID(string(raw))
}

func sanitizeRoamPrefix(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(s, '.'); idx > 0 {
		s = s[:idx]
	}
	s = roamDNSPrefixClean.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	return s
}

func deriveDefaultRoamHost(explicitHost, prefix, devID, hostname, extPort string) string {
	if h := strings.ToLower(strings.TrimSpace(explicitHost)); roamHostPortRe.MatchString(h) {
		return h
	}
	if strings.TrimSpace(extPort) == "" {
		extPort = "1180"
	}
	if p := sanitizeRoamPrefix(prefix); p != "" {
		return net.JoinHostPort(p+"-roam.local", extPort)
	}
	if devID != "" {
		if p := sanitizeRoamPrefix("vr-" + devID); p != "" {
			return net.JoinHostPort(p+"-roam.local", extPort)
		}
	}
	if p := sanitizeRoamPrefix(hostname); p != "" {
		return net.JoinHostPort(p+"-roam.local", extPort)
	}
	return net.JoinHostPort("vi-roam.local", extPort)
}

// initRuntimeConfig resolves device-specific identity at container startup so the
// application package itself never embeds a single host's IP, hostname, or device ID.
func initRuntimeConfig() {
	vosExternalPort = envOr("VOS_EXTERNAL_PORT", "1180")
	runtimeMetaDir = envOr("RUNTIME_META_DIR", "/meta")
	platform = initPlatformFromEnv(os.Getenv("PLATFORM_HOST"))

	if devID := normalizeRemoteDeviceID(os.Getenv("REMOTE_DEVICE_ID")); devID != "" {
		remoteDeviceID = devID
	} else {
		remoteDeviceID = readDeviceIDFile(envOr("DEVICE_ID_FILE", "/etc/vos/device-id"))
	}
	if rawDomains, ok := os.LookupEnv("REMOTE_DOMAINS"); ok {
		remoteDomains = parseRemoteDomains(rawDomains)
	} else {
		remoteDomains = parseRemoteDomains(defaultRemoteDomainsCSV)
	}
	hostname, _ := os.Hostname()
	host = deriveDefaultRoamHost(
		os.Getenv("ROAM_HOST"),
		os.Getenv("ROAM_DNS_PREFIX"),
		remoteDeviceID,
		hostname,
		vosExternalPort,
	)
}

func readHostLANIPs() ([]string, map[string]bool) {
	lanIPsCacheMu.Lock()
	defer lanIPsCacheMu.Unlock()
	if time.Since(lanIPsCacheChecked) < 5*time.Second && lanIPsCacheSet != nil {
		return lanIPsCache, lanIPsCacheSet
	}
	var list []string
	set := make(map[string]bool)
	if strings.TrimSpace(runtimeMetaDir) != "" {
		if raw, err := os.ReadFile(filepath.Join(runtimeMetaDir, "host-lan-ips")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				s := strings.TrimSpace(line)
				if addr, err := netip.ParseAddr(s); err == nil && addr.Is4() && addr.IsPrivate() {
					ipStr := addr.String()
					if !set[ipStr] {
						set[ipStr] = true
						list = append(list, ipStr)
					}
				}
			}
		}
	}
	lanIPsCache = list
	lanIPsCacheSet = set
	lanIPsCacheChecked = time.Now()
	return list, set
}

func resetHostLANIPsCache() {
	lanIPsCacheMu.Lock()
	lanIPsCache = nil
	lanIPsCacheSet = nil
	lanIPsCacheChecked = time.Time{}
	lanIPsCacheMu.Unlock()
}

func rememberLANPlatformOrigin(origin string) {
	if origin == "" {
		return
	}
	lanOriginMu.Lock()
	lastLANPlatformOrig = origin
	lanOriginMu.Unlock()
}

func rememberedLANPlatformOrigin() string {
	lanOriginMu.RLock()
	defer lanOriginMu.RUnlock()
	return lastLANPlatformOrig
}

func defaultLANPlatformOrigin() string {
	if platform != "" {
		return platform
	}
	if last := rememberedLANPlatformOrigin(); last != "" {
		return last
	}
	if ips, _ := readHostLANIPs(); len(ips) > 0 {
		return "https://" + net.JoinHostPort(ips[0], vosExternalPort)
	}
	return ""
}

func isWorkspaceOrPreviewLocalHost(hostname string) bool {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	return strings.HasSuffix(lower, "-roam.local") || strings.HasSuffix(lower, "-preview.local")
}

// isAllowedLANPlatformOrigin validates an https:// LAN VOS platform Origin.
// When explicit PLATFORM_HOST is configured, only that exact origin is allowed.
// In universal auto mode (PLATFORM_HOST empty), accepts only this device's verified
// LAN IPv4 addresses (from discovery's private runtime-meta volume), loopback, or
// non-workspace .local hostnames on the VOS HTTPS gateway port.
func isAllowedLANPlatformOrigin(origin, reqHost string) (string, bool) {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return "", false
	}
	if platform != "" {
		if origin == platform {
			return platform, true
		}
		return "", false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if reqHost != "" && !strings.EqualFold(u.Host, strings.TrimSpace(reqHost)) {
		return "", false
	}
	port := u.Port()
	if port != "" && port != "443" && port != vosExternalPort {
		return "", false
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if hostname == "" || isWorkspaceOrPreviewLocalHost(hostname) {
		return "", false
	}
	if hostname == "localhost" || hostname == "127.0.0.1" {
		return "https://" + strings.ToLower(u.Host), true
	}
	if addr, err := netip.ParseAddr(hostname); err == nil {
		if !addr.Is4() || !addr.IsPrivate() {
			return "", false
		}
		ips, ipSet := readHostLANIPs()
		if len(ips) > 0 {
			if !ipSet[addr.String()] {
				return "", false
			}
		}
		return "https://" + strings.ToLower(u.Host), true
	}
	if strings.HasSuffix(hostname, ".local") && !strings.Contains(hostname, "..") {
		return "https://" + strings.ToLower(u.Host), true
	}
	return "", false
}

func resolveLANOriginFromReferer(r *http.Request) string {
	ref := strings.TrimSpace(r.Header.Get("Referer"))
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	if orig, ok := isAllowedLANPlatformOrigin("https://"+u.Host, ""); ok {
		return orig
	}
	return ""
}

func parseRemoteDomains(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, part := range strings.Split(raw, ",") {
		d := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), ".")))
		if d == "" || seen[d] || !remoteDomainRe.MatchString(d) {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

type platformContext struct {
	Origin       string // e.g. "https://192.168.1.35:1180" or "https://0f44a2.d.ictrek.com"
	IsRemote     bool
	DeviceID     string // e.g. "0f44a2" when IsRemote
	RemoteDomain string // e.g. "d.ictrek.com" when IsRemote
}

func (p platformContext) cspTarget() string {
	if p.IsRemote && p.RemoteDomain != "" {
		return "https://*." + p.RemoteDomain
	}
	return workspaceCSPOrigin()
}

func (p platformContext) workspaceHostFor(inst instanceRecord) string {
	if p.IsRemote && p.DeviceID != "" && p.RemoteDomain != "" && len(inst.SubDigest) >= 8 {
		return deriveRemoteWorkspaceHost(p.DeviceID, inst.SubDigest, p.RemoteDomain)
	}
	return inst.RoamHost
}

func (p platformContext) previewHostFor(pv previewRecord) string {
	if p.IsRemote && p.DeviceID != "" && p.RemoteDomain != "" && len(pv.OwnerSubDigest) >= 8 {
		return deriveRemotePreviewHost(p.DeviceID, pv.OwnerSubDigest, p.RemoteDomain)
	}
	return pv.PreviewHost
}

func deriveRemoteWorkspaceHost(deviceID, subDigest, domain string) string {
	return fmt.Sprintf("%s--r-%s.%s", strings.ToLower(deviceID), strings.ToLower(subDigest[:8]), strings.ToLower(domain))
}

func deriveRemotePreviewHost(deviceID, subDigest, domain string) string {
	return fmt.Sprintf("%s--p-%s.%s", strings.ToLower(deviceID), strings.ToLower(subDigest[:8]), strings.ToLower(domain))
}

func stripDefaultHTTPSPort(hostPort string) string {
	h := strings.ToLower(strings.TrimSpace(hostPort))
	if name, port, err := net.SplitHostPort(h); err == nil && port == "443" {
		return name
	}
	return h
}

func matchRemotePlatformHost(rawHost string) (deviceID, domain string, ok bool) {
	if remoteDeviceID == "" || len(remoteDomains) == 0 {
		return "", "", false
	}
	h := stripDefaultHTTPSPort(rawHost)
	for _, d := range remoteDomains {
		if h == remoteDeviceID+"."+d {
			return remoteDeviceID, d, true
		}
	}
	return "", "", false
}

func hasTrustedRelayHeaders(r *http.Request) bool {
	if remoteDeviceID == "" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("X-VOS-Device-Id")), remoteDeviceID) {
		return false
	}
	// vos-console DeviceGateway terminates public HTTPS and forwards over yamux to
	// device Traefik web-internal (:1182, plain HTTP without forwardedHeaders.trustedIPs),
	// which rewrites X-Forwarded-Proto to "http" (and "ws" on WebSocket Upgrade requests).
	// Still requires exact X-VOS-Device-Id and strict https:// Origin on every browser API call.
	proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if strings.EqualFold(proto, "https") || strings.EqualFold(proto, "http") {
		return true
	}
	if r.Header.Get("Upgrade") != "" && (strings.EqualFold(proto, "wss") || strings.EqualFold(proto, "ws")) {
		return true
	}
	return false
}

// resolvePortalOrigin validates the request's Origin header against either the configured/discovered
// LAN platform origin or a verified VOS remote relay platform origin (<device-id>.d.<domain>).
func resolvePortalOrigin(r *http.Request) (platformContext, bool) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return platformContext{}, false
	}
	if !portalAllowsRemote(r) {
		if lanOrig, ok := isAllowedLANPlatformOrigin(origin, r.Host); ok {
			rememberLANPlatformOrigin(lanOrig)
			return platformContext{Origin: lanOrig, IsRemote: false}, true
		}
		return platformContext{}, false
	}
	if platform != "" && origin == platform {
		return platformContext{Origin: platform, IsRemote: false}, true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return platformContext{}, false
	}
	if !hasTrustedRelayHeaders(r) {
		return platformContext{}, false
	}
	devID, domain, ok := matchRemotePlatformHost(u.Host)
	if !ok {
		return platformContext{}, false
	}
	// If Host header is set on a portal request, ensure Origin matches Host.
	if reqHost := stripDefaultHTTPSPort(r.Host); reqHost != "" && reqHost != devID+"."+domain {
		return platformContext{}, false
	}
	return platformContext{
		Origin:       "https://" + devID + "." + domain,
		IsRemote:     true,
		DeviceID:     devID,
		RemoteDomain: domain,
	}, true
}

// resolvePortalContext resolves platformContext for GET/document portal requests that may
// not carry an Origin header. Never widens trust beyond configured/discovered LAN or verified relay host.
func resolvePortalContext(r *http.Request) platformContext {
	if ctx, ok := resolvePortalOrigin(r); ok {
		return ctx
	}
	if portalAllowsRemote(r) && hasTrustedRelayHeaders(r) {
		if devID, domain, ok := matchRemotePlatformHost(r.Host); ok {
			return platformContext{
				Origin:       "https://" + devID + "." + domain,
				IsRemote:     true,
				DeviceID:     devID,
				RemoteDomain: domain,
			}
		}
	}
	if !portalAllowsRemote(r) && strings.TrimSpace(r.Host) != "" {
		if lanOrig, ok := isAllowedLANPlatformOrigin("https://"+strings.TrimSpace(r.Host), r.Host); ok {
			rememberLANPlatformOrigin(lanOrig)
			return platformContext{Origin: lanOrig, IsRemote: false}
		}
	}
	return platformContext{Origin: defaultLANPlatformOrigin(), IsRemote: false}
}

type remoteSubHost struct {
	Kind         string // "r" (workspace) or "p" (preview)
	SubPrefix    string // 8-char lowercase hex
	DeviceID     string
	Domain       string
	ExternalHost string // e.g. "0f44a2--r-f81f12de.d.ictrek.com"
	ParentOrigin string // e.g. "https://0f44a2.d.ictrek.com"
}

// Parses <device-id>--(r|p)-<8hex>.<domain> arriving via vos-console relay on :1182 -> :8081.
func parseRemoteSubHost(rawHost string) (remoteSubHost, bool) {
	if remoteDeviceID == "" || len(remoteDomains) == 0 {
		return remoteSubHost{}, false
	}
	h := stripDefaultHTTPSPort(rawHost)
	for _, d := range remoteDomains {
		suffix := "." + d
		if !strings.HasSuffix(h, suffix) {
			continue
		}
		label := strings.TrimSuffix(h, suffix)
		if label == "" || strings.Contains(label, ".") {
			return remoteSubHost{}, false
		}
		prefix := remoteDeviceID + "--"
		if !strings.HasPrefix(label, prefix) {
			return remoteSubHost{}, false
		}
		rest := strings.TrimPrefix(label, prefix)
		var kind, hexPart string
		if strings.HasPrefix(rest, "r-") {
			kind = "r"
			hexPart = strings.TrimPrefix(rest, "r-")
		} else if strings.HasPrefix(rest, "p-") {
			kind = "p"
			hexPart = strings.TrimPrefix(rest, "p-")
		} else {
			return remoteSubHost{}, false
		}
		if !remoteHex8Re.MatchString(hexPart) {
			return remoteSubHost{}, false
		}
		return remoteSubHost{
			Kind:         kind,
			SubPrefix:    hexPart,
			DeviceID:     remoteDeviceID,
			Domain:       d,
			ExternalHost: h,
			ParentOrigin: "https://" + remoteDeviceID + "." + d,
		}, true
	}
	return remoteSubHost{}, false
}

// trustedPlatformOriginsCSV builds the comma-separated list of trusted VOS origins
// passed to instances' vos-frame plugin (PLATFORM_ORIGINS).
func trustedPlatformOriginsCSV() string {
	seen := make(map[string]bool)
	var origins []string
	add := func(o string) {
		o = strings.TrimSpace(o)
		if o == "" || seen[o] || len(origins) >= 8 {
			return
		}
		seen[o] = true
		origins = append(origins, o)
	}
	add(platform)
	add(rememberedLANPlatformOrigin())
	if ips, _ := readHostLANIPs(); len(ips) > 0 {
		for _, ip := range ips {
			add("https://" + net.JoinHostPort(ip, vosExternalPort))
		}
	}
	if remoteDeviceID != "" {
		for _, d := range remoteDomains {
			add("https://" + remoteDeviceID + "." + d)
		}
	}
	return strings.Join(origins, ",")
}

// Rewrite ONLY the frame-ancestors CSP directive for proxied instance responses when
// serving over a verified parent origin so legacy instances and new instances both
// embed cleanly under the exact active VOS origin without weakening other CSP directives.
func rewriteFrameAncestorsCSP(csp, allowedOrigin string) string {
	if allowedOrigin == "" {
		return csp
	}
	if strings.TrimSpace(csp) == "" {
		return "frame-ancestors " + allowedOrigin
	}
	parts := strings.Split(csp, ";")
	replaced := false
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		lower := strings.ToLower(trimmed)
		if lower == "frame-ancestors" || strings.HasPrefix(lower, "frame-ancestors ") {
			parts[i] = " frame-ancestors " + allowedOrigin
			replaced = true
		}
	}
	if !replaced {
		parts = append(parts, " frame-ancestors "+allowedOrigin)
	}
	return strings.TrimSpace(strings.Join(parts, ";"))
}

// rewriteInstanceCSP adapts a Pi Roam instance's response CSP when accessed through a
// verified external remote sub-origin (externalHost != targetHost):
//   - Rewrites exact self-origin source tokens https://<targetHost> and wss://<targetHost>
//     (e.g. script-src https://<host>/_chord/web/ and connect-src 'self' wss://<host>)
//     to externalHost so browsers load Chord scripts and WebSocket strictly from the active sub-origin.
//   - Converges frame-ancestors to the verified parentOrigin.
//   - Preserves every other directive, nonce, hash, and 'none'/'self' restriction untouched.
func rewriteInstanceCSP(csp, targetHost, externalHost, allowedParentOrigin string) string {
	out := csp
	if out != "" && targetHost != "" && externalHost != "" && !strings.EqualFold(externalHost, targetHost) {
		out = replaceCSPOriginToken(out, "https://"+targetHost, "https://"+externalHost)
		out = replaceCSPOriginToken(out, "wss://"+targetHost, "wss://"+externalHost)
	}
	return rewriteFrameAncestorsCSP(out, allowedParentOrigin)
}

func replaceCSPOriginToken(csp, fromOrigin, toOrigin string) string {
	lowerCSP := strings.ToLower(csp)
	lowerFrom := strings.ToLower(fromOrigin)
	if !strings.Contains(lowerCSP, lowerFrom) {
		return csp
	}
	var b strings.Builder
	b.Grow(len(csp) + 32)
	i := 0
	n := len(csp)
	m := len(lowerFrom)
	for i < n {
		idx := strings.Index(lowerCSP[i:], lowerFrom)
		if idx < 0 {
			b.WriteString(csp[i:])
			break
		}
		pos := i + idx
		end := pos + m
		// Match only at CSP token boundaries (start/whitespace/semicolon before;
		// end/whitespace/semicolon/slash after) so partial host prefixes never match.
		beforeOK := pos == 0 || csp[pos-1] == ' ' || csp[pos-1] == '\t' || csp[pos-1] == ';'
		afterOK := end == n || csp[end] == ' ' || csp[end] == '\t' || csp[end] == ';' || csp[end] == '/'
		if beforeOK && afterOK {
			b.WriteString(csp[i:pos])
			b.WriteString(toOrigin)
			i = end
		} else {
			b.WriteString(csp[i : pos+1])
			i = pos + 1
		}
	}
	return b.String()
}
