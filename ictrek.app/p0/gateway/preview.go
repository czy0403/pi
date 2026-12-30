package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const previewCookiePrefix = "__Host-roamPreview-"

// Reserved internal instance ports that must NEVER be exposed as dev previews.
var reservedPreviewPorts = map[int]bool{
	43127: true, // Pi Roam server
	43128: true, // local forwarder
	43129: true, // egress proxy relay
	43130: true, // scheduler relay
}

func validPreviewPort(port int) bool {
	return port >= 1024 && port <= 65535 && !reservedPreviewPorts[port]
}

type previewLease struct {
	id             string
	handle         string
	previewID      string
	composeProject string
	previewHost    string
	platformOrigin string
	port           int
	userSub        string
	username       string
	creds          credentials
	until          time.Time
	ctx            context.Context
	cancel         context.CancelFunc
}

type previewRegistry struct {
	mu       sync.Mutex
	byID     map[string]*previewLease
	byHandle map[string]*previewLease
}

var previewSessions = &previewRegistry{
	byID:     make(map[string]*previewLease),
	byHandle: make(map[string]*previewLease),
}

var previewTickets = vault{items: make(map[string]grant)}

func (r *previewRegistry) start(c credentials, info userInfoResult, pv previewRecord) (string, string) {
	return r.startForHost(c, info, pv, pv.PreviewHost, defaultLANPlatformOrigin())
}

func (r *previewRegistry) startForHost(c credentials, info userInfoResult, pv previewRecord, externalHost, platformOrigin string) (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if externalHost == "" {
		externalHost = pv.PreviewHost
	}
	if platformOrigin == "" {
		platformOrigin = defaultLANPlatformOrigin()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ttl := time.Duration(c.Expires) * time.Second
	l := &previewLease{
		id:             rand.Text(),
		handle:         rand.Text(),
		previewID:      pv.ID,
		composeProject: pv.ComposeProject,
		previewHost:    externalHost,
		platformOrigin: platformOrigin,
		port:           pv.Port,
		userSub:        info.Sub,
		username:       info.Username,
		creds:          c,
		until:          time.Now().Add(min(leaseTTL, ttl)),
		ctx:            ctx,
		cancel:         cancel,
	}
	r.byID[l.id] = l
	r.byHandle[l.handle] = l
	return l.id, l.handle
}

func (r *previewRegistry) removeLocked(l *previewLease) {
	delete(r.byID, l.id)
	delete(r.byHandle, l.handle)
	l.cancel()
}

func (r *previewRegistry) leave(handle string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.byHandle[handle]; l != nil {
		r.removeLocked(l)
	}
}

func (r *previewRegistry) revokePreview(previewID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.byID {
		if l.previewID == previewID {
			r.removeLocked(l)
		}
	}
}

func (r *previewRegistry) revokePreviewGuest(previewID, guestUsername string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.byID {
		if l.previewID == previewID && strings.EqualFold(l.username, guestUsername) {
			r.removeLocked(l)
		}
	}
}

func (r *previewRegistry) revokeProject(project string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.byID {
		if l.composeProject == project {
			r.removeLocked(l)
		}
	}
}

func (r *previewRegistry) prune() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for _, l := range r.byID {
		if !now.Before(l.until) {
			r.removeLocked(l)
		}
	}
}

func (r *previewRegistry) current(id string) *previewLease {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.byID[id]; l != nil && time.Now().Before(l.until) {
		return l
	}
	return nil
}

func (r *previewRegistry) activeForHost(req *http.Request, targetHost string) *previewLease {
	cookies := req.Cookies()
	for i := len(cookies) - 1; i >= 0; i-- {
		c := cookies[i]
		if strings.HasPrefix(c.Name, previewCookiePrefix) {
			if l := r.current(c.Value); l != nil && strings.EqualFold(l.previewHost, targetHost) {
				return l
			}
		}
	}
	return nil
}

func (r *previewRegistry) renew(handle, sub string) bool {
	r.mu.Lock()
	l := r.byHandle[handle]
	if l == nil || !time.Now().Before(l.until) || l.userSub != sub {
		if l != nil {
			r.removeLocked(l)
		}
		r.mu.Unlock()
		return false
	}
	creds := l.creds
	previewID := l.previewID
	username := l.username
	r.mu.Unlock()

	info, ok := authorizedFor(creds.Access, sub)
	if !ok {
		r.leave(handle)
		return false
	}
	if store != nil {
		if _, allowed, err := store.checkPreviewAccess(previewID, info.Sub, username); err != nil || !allowed {
			r.leave(handle)
			return false
		}
	}
	r.mu.Lock()
	if cur := r.byHandle[handle]; cur == l {
		cur.until = time.Now().Add(leaseTTL)
		r.mu.Unlock()
		return true
	}
	r.mu.Unlock()
	return false
}

// Owner management API for previews (POST /app/com.ictrek.vi-roam/previews).
func handlePreviewManage(w http.ResponseWriter, r *http.Request) {
	if _, ok := resolvePortalOrigin(r); !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if store == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	handle := r.PostFormValue("handle")
	l, token, _ := sessions.byHandleLease(handle)
	if l == nil || l.isGuest {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	info, ok := authorizedFor(token, l.sub)
	if !ok {
		if info.Disabled {
			handleAccountDisabled(l.subDigest, l.instance.ComposeProject)
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	inst := l.instance
	action := r.PostFormValue("action")

	switch action {
	case "", "list":
		owned, err := store.listPreviewsByOwner(inst.SubDigest)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		sharedWithMe, _ := store.listSharedPreviewsForUser(info.Sub, info.Username)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"owned":          owned,
			"shared_with_me": sharedWithMe,
		})

	case "create":
		port, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("port")))
		if err != nil || !validPreviewPort(port) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		title := strings.TrimSpace(r.PostFormValue("title"))
		if title == "" {
			title = fmt.Sprintf("Port %d", port)
		}
		if len(title) > 64 {
			title = title[:64]
		}
		pvHost, err := derivePreviewHost(host, inst.SubDigest)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		rec, err := store.upsertPreview(inst.SubDigest, info.Username, inst.ComposeProject, pvHost, port, title)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		store.recordAudit(inst.SubDigest, info.Username, "owner", "preview.create", inst.ComposeProject, "ok", map[string]any{
			"preview_id": rec.ID, "port": port, "preview_host": pvHost,
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"preview": rec})

	case "delete":
		id := strings.TrimSpace(r.PostFormValue("id"))
		if id == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		deleted, err := store.deletePreview(inst.SubDigest, id)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if deleted {
			previewSessions.revokePreview(id)
			store.recordAudit(inst.SubDigest, info.Username, "owner", "preview.revoke", inst.ComposeProject, "ok", map[string]any{"preview_id": id, "scope": "all"})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"deleted": deleted})

	case "share":
		id := strings.TrimSpace(r.PostFormValue("id"))
		guestUser := strings.TrimSpace(r.PostFormValue("guest_username"))
		if id == "" || guestUser == "" || strings.EqualFold(guestUser, info.Username) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		pv, ok, err := store.getPreview(id)
		if err != nil || !ok || pv.OwnerSubDigest != inst.SubDigest {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := store.addPreviewShare(id, "", guestUser); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		store.recordAudit(inst.SubDigest, info.Username, "owner", "preview.share", inst.ComposeProject, "ok", map[string]any{
			"preview_id": id, "guest_username": guestUser,
		})
		updated, _, _ := store.getPreview(id)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"preview": updated})

	case "unshare":
		id := strings.TrimSpace(r.PostFormValue("id"))
		guestUser := strings.TrimSpace(r.PostFormValue("guest_username"))
		if id == "" || guestUser == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		pv, ok, err := store.getPreview(id)
		if err != nil || !ok || pv.OwnerSubDigest != inst.SubDigest {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		removed, err := store.removePreviewShare(id, guestUser)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if removed {
			previewSessions.revokePreviewGuest(id, guestUser)
			store.recordAudit(inst.SubDigest, info.Username, "owner", "preview.revoke", inst.ComposeProject, "ok", map[string]any{
				"preview_id": id, "guest_username": guestUser,
			})
		}
		updated, _, _ := store.getPreview(id)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"preview": updated, "removed": removed})

	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// Handles VOS-origin preview exchange/renew/leave and entry HTML (/app/com.ictrek.vi-roam/preview/<id>).
func handlePreviewPortal(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPost && path == base+"previews":
		handlePreviewManage(w, r)
		return true

	case r.Method == http.MethodPost && path == base+"preview-exchange":
		originCtx, originOK := resolvePortalOrigin(r)
		if !originOK || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		if store == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		var data struct {
			Code      string `json:"code"`
			Verifier  string `json:"verifier"`
			Sub       string `json:"sub"`
			PreviewID string `json:"preview_id"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&data) != nil ||
			data.Code == "" || len(data.Verifier) < 43 || data.Sub == "" || data.PreviewID == "" {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		authCreds, info, ok := obtain(url.Values{
			"grant_type":    {"authorization_code"},
			"redirect_uri":  {"https://app.vos-platform.internal/callback"},
			"code":          {data.Code},
			"code_verifier": {data.Verifier},
		}, data.Sub)
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		pv, allowed, err := store.checkPreviewAccess(data.PreviewID, info.Sub, info.Username)
		if err != nil || !allowed {
			store.recordAudit(digestSub(info.Sub), info.Username, "user", "auth.denied", pv.ComposeProject, "denied", map[string]any{
				"surface": "preview", "preview_id": data.PreviewID,
			})
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		externalHost := originCtx.previewHostFor(pv)
		id, handle := previewSessions.startForHost(authCreds, info, pv, externalHost, originCtx.Origin)
		ticket := previewTickets.put(id, 30*time.Second)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"ticket":       ticket,
			"handle":       handle,
			"preview_host": externalHost,
			"is_remote":    originCtx.IsRemote,
			"port":         pv.Port,
			"title":        pv.Title,
		})
		return true

	case r.Method == http.MethodPost && path == base+"preview-renew":
		if _, ok := resolvePortalOrigin(r); !ok {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if !previewSessions.renew(r.PostFormValue("handle"), r.PostFormValue("sub")) {
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case r.Method == http.MethodPost && path == base+"preview-leave":
		if _, ok := resolvePortalOrigin(r); !ok {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		previewSessions.leave(r.PostFormValue("handle"))
		w.WriteHeader(http.StatusNoContent)
		return true

	case r.Method == http.MethodGet && strings.HasPrefix(path, base+"preview/"):
		id := strings.TrimPrefix(path, base+"preview/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return true
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, previewLaunchHTML, html.EscapeString(id))
		return true
	}
	return false
}

func previewProxyFor(inst instanceRecord, targetHost string, port int) *httputil.ReverseProxy {
	sockPath := filepath.Join(inst.socketDir(legacyBridgeDir, instancesDir), "preview")
	return &httputil.ReverseProxy{
		Transport: unixTransport(sockPath, 20*time.Second),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme = "http"
			p.Out.URL.Host = "preview"
			p.Out.Host = targetHost
			p.Out.Header.Set("X-Vi-Roam-Preview-Port", strconv.Itoa(port))
			p.Out.Header.Del("Authorization")
			p.Out.Header.Del("Cookie")
			p.Out.Header.Del("Proxy-Authorization")
		},
		ModifyResponse: func(res *http.Response) error {
			res.Header.Del("Set-Cookie")
			return nil
		},
	}
}

// Serves isolated preview traffic on :8443 for <prefix>-<8hex>-preview.local:1180.
// Never shares cookies or origin with VOS platform or user workspaces.
func handlePreviewHost(w http.ResponseWriter, r *http.Request) bool {
	if store == nil {
		return false
	}
	hostOnly := strings.ToLower(r.Host)
	if !strings.Contains(hostOnly, "-preview.local") && !strings.HasPrefix(hostOnly, "pv-") {
		return false
	}
	fallbackOrigin := defaultLANPlatformOrigin()
	if refOrig := resolveLANOriginFromReferer(r); refOrig != "" {
		fallbackOrigin = refOrig
	}
	if r.TLS == nil || !store.hasPreviewDNS(r.TLS.ServerName) {
		w.Header().Set("Cache-Control", "no-store")
		if fallbackOrigin != "" {
			w.Header().Set("Content-Security-Policy", "frame-ancestors "+fallbackOrigin)
		} else {
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(http.StatusMisdirectedRequest)
		return true
	}
	servePreviewRequest(w, r, r.Host, fallbackOrigin, false)
	return true
}

// Serves isolated preview traffic on :8081 for <device-id>--p-<8hex>.d.<domain> via vos-console relay.
func handleRemotePreviewHost(w http.ResponseWriter, r *http.Request, sub remoteSubHost) {
	if store == nil || !store.hasPreviewByOwnerPrefix(sub.SubPrefix) {
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}
	servePreviewRequest(w, r, sub.ExternalHost, sub.ParentOrigin, true)
}

func servePreviewRequest(w http.ResponseWriter, r *http.Request, externalHost, parentOrigin string, remoteMode bool) {
	w.Header().Set("Cache-Control", "no-store")
	if parentOrigin != "" {
		w.Header().Set("Content-Security-Policy", "frame-ancestors "+parentOrigin)
	} else {
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.URL.Path == "/_preview/reachable" {
		origin := r.Header.Get("Origin")
		allowedOrigin := parentOrigin
		if !remoteMode {
			lanOrig, ok := isAllowedLANPlatformOrigin(origin, "")
			if r.Method != http.MethodGet || !ok {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			allowedOrigin = lanOrig
			rememberLANPlatformOrigin(lanOrig)
		} else if r.Method != http.MethodGet || origin != parentOrigin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
		w.Header().Set("Vary", "Origin")
		if remoteMode {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path == "/_preview/start" {
		origin := r.Header.Get("Origin")
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if remoteMode {
			if origin != parentOrigin {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		} else if _, ok := isAllowedLANPlatformOrigin(origin, ""); !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		id := previewTickets.get(r.PostFormValue("ticket"), true)
		l := previewSessions.current(id)
		if l == nil || !strings.EqualFold(l.previewHost, externalHost) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if l.platformOrigin != "" && origin != l.platformOrigin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if _, allowed, err := store.checkPreviewAccess(l.previewID, l.userSub, l.username); err != nil || !allowed {
			previewSessions.leave(l.handle)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:        previewCookiePrefix + rand.Text(),
			Value:       id,
			Path:        "/",
			Secure:      true,
			HttpOnly:    true,
			SameSite:    http.SameSiteNoneMode,
			Partitioned: true,
		})
		w.Header().Set("Location", "https://"+externalHost+"/")
		w.WriteHeader(http.StatusSeeOther)
		return
	}

	l := previewSessions.activeForHost(r, externalHost)
	if l == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if l.platformOrigin != "" {
		w.Header().Set("Content-Security-Policy", "frame-ancestors "+l.platformOrigin)
	}
	info, ok := authorizedFor(l.creds.Access, l.userSub)
	if !ok {
		previewSessions.leave(l.handle)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	pv, allowed, err := store.checkPreviewAccess(l.previewID, info.Sub, l.username)
	if err != nil || !allowed || !validPreviewPort(pv.Port) {
		previewSessions.leave(l.handle)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	inst, found, err := store.getByProject(pv.ComposeProject)
	if err != nil || !found {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(l.ctx, cancel)
	defer stop()
	defer cancel()
	r = r.WithContext(ctx)
	if r.Header.Get("Upgrade") != "" {
		if !strings.EqualFold(r.Header.Get("Origin"), "https://"+externalHost) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		leaseID := l.id
		previewID := l.previewID
		userSub := l.userSub
		username := l.username
		go func() {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					cur := previewSessions.current(leaseID)
					if cur == nil {
						cancel()
						return
					}
					if _, ok := authorizedFor(cur.creds.Access, userSub); !ok {
						previewSessions.leave(cur.handle)
						cancel()
						return
					}
					if _, stillAllowed, err := store.checkPreviewAccess(previewID, userSub, username); err != nil || !stillAllowed {
						previewSessions.leave(cur.handle)
						cancel()
						return
					}
				}
			}
		}()
	}
	previewProxyFor(inst, externalHost, pv.Port).ServeHTTP(w, r)
}

const previewLaunchHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>Vi Roam · Preview</title>
<link rel="stylesheet" href="../gateway.css">
</head>
<body>
<main class="entry" id="entry"><div class="entry__inner">
  <div class="entry__copy">
    <p class="entry__eyebrow">Vi Roam Preview</p>
    <h1 id="title">正在验证预览访问权限…</h1>
    <p class="entry__description" id="desc">仅已授权的 VOS 用户可访问此独立预览源。</p>
  </div>
  <div class="entry__actions"><button class="button button--primary" id="open" type="button">打开预览</button></div>
  <p class="status" id="status" role="status"></p>
</div></main>
<header class="session-bar" id="bar" hidden>
  <span class="session-bar__title" id="bar-title">Vi Roam Preview</span>
  <span class="session-bar__meta" id="bar-host"></span>
  <button class="quiet-button session-bar__leave" id="leave" type="button">关闭预览</button>
</header>
<iframe id="pv-frame" name="pv-frame" title="Preview" hidden></iframe>
<script>
const previewId = %q;
const base = "/app/com.ictrek.vi-roam/";
const b64 = (bytes) => btoa(String.fromCharCode(...bytes)).replaceAll("+","-").replaceAll("/","_").replaceAll("=","");
const rnd = () => b64(crypto.getRandomValues(new Uint8Array(32)));
const entry = document.querySelector("#entry"), bar = document.querySelector("#bar"), frame = document.querySelector("#pv-frame");
const status = document.querySelector("#status"), openBtn = document.querySelector("#open");
let activeGrant = null;
function stopGrant(){
  if(!activeGrant) return;
  clearTimeout(activeGrant.timer);
  navigator.sendBeacon(base+"preview-leave", new URLSearchParams({handle: activeGrant.handle}));
  activeGrant = null;
  frame.hidden = true; bar.hidden = true; entry.hidden = false;
  status.textContent = "预览已关闭。";
}
document.querySelector("#leave").onclick = stopGrant;
window.addEventListener("pagehide", stopGrant);
async function openPreview(){
  openBtn.disabled = true; status.textContent = "正在验证 VOS 身份…"; status.dataset.tone = "neutral";
  try {
    const vos = await new Promise((resolve) => {
      if (window.vos_platform) return resolve(window.vos_platform);
      const t0 = Date.now();
      const iv = setInterval(() => {
        if (window.vos_platform) { clearInterval(iv); resolve(window.vos_platform); }
        else if (Date.now() - t0 >= 3000) { clearInterval(iv); resolve(null); }
      }, 50);
    });
    if(!vos) throw Error("请在 VOS 中打开此预览链接。");
    const { user } = await vos.getState();
    if(!user?.sub) throw Error("未登录 VOS。");
    const verifier = rnd(), state = rnd();
    const reply = await vos.api.v1000.oauth2.authorize({
      client_id:"com.ictrek.vi-roam", response_type:"code", scope:"openid profile",
      state, nonce:rnd(), code_challenge_method:"S256",
      code_challenge: b64(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier))))
    });
    if(reply.state !== state || !reply.code) throw Error("授权取消。");
    const res = await fetch(base+"preview-exchange", {
      method:"POST", headers:{"Content-Type":"application/json"},
      body: JSON.stringify({code:reply.code, verifier, sub:user.sub, preview_id:previewId})
    });
    if(!res.ok) throw Error(res.status === 403 ? "无权访问此预览（可能已被撤销或未获分享）。" : "预览不可用。");
    const data = await res.json();
    document.querySelector("#bar-title").textContent = data.title || "Vi Roam Preview";
    document.querySelector("#bar-host").textContent = data.preview_host;
    entry.hidden = true; bar.hidden = false; frame.hidden = false;
    const f = document.createElement("form");
    f.method = "POST"; f.action = "https://" + data.preview_host + "/_preview/start"; f.target = frame.name;
    const inp = document.createElement("input"); inp.type="hidden"; inp.name="ticket"; inp.value=data.ticket;
    f.append(inp); document.body.append(f); f.submit(); f.remove();
    const grant = { handle: data.handle, sub: user.sub, timer: null };
    activeGrant = grant;
    const tick = async () => {
      if(activeGrant !== grant) return;
      const r = await fetch(base+"preview-renew", {method:"POST", body:new URLSearchParams({handle:grant.handle, sub:grant.sub})});
      if(r.status !== 204){ stopGrant(); status.textContent = "预览访问已失效或被撤销。"; status.dataset.tone = "error"; return; }
      grant.timer = setTimeout(tick, 20000);
    };
    grant.timer = setTimeout(tick, 20000);
  } catch (e) {
    status.textContent = e?.message || "无法打开预览。"; status.dataset.tone = "error";
  } finally {
    openBtn.disabled = false;
  }
}
openBtn.onclick = openPreview;
</script>
</body></html>`
