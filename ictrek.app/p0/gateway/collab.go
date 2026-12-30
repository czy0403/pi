package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

func validCollabRole(role string) bool {
	return role == "viewer" || role == "participant" || role == "editor"
}

var syncSSHPolicyFn = pushInstanceSSHPolicy

// Pushes the SSH restriction flag to the per-instance egress ssh-policy socket.
// When any active shared session has allow_ssh=false, egress blocks all outbound SSH.
func pushInstanceSSHPolicy(inst instanceRecord, restricted bool) error {
	sockPath := filepath.Join(inst.socketDir(legacyBridgeDir, instancesDir), "ssh-policy")
	client := &http.Client{
		Transport: unixTransport(sockPath, 5*time.Second),
		Timeout:   5 * time.Second,
	}
	action := "/allow"
	if restricted {
		action = "/restrict"
	}
	res, err := client.Post("http://egress"+action, "text/plain", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("egress ssh-policy returned %d", res.StatusCode)
	}
	return nil
}

func reconcileInstanceSSHPolicy(inst instanceRecord) {
	if store == nil {
		return
	}
	restrict, err := store.shouldRestrictSSH(inst.ComposeProject)
	if err != nil {
		return
	}
	if err := syncSSHPolicyFn(inst, restrict); err != nil {
		gwSysLog.add("warn", "collab", "sync ssh policy for %s (restrict=%v) failed: %v", inst.ComposeProject, restrict, err)
	}
}

type collabRevokeInstanceResult struct {
	CancelledQueued int  `json:"cancelled_queued"`
	RunningTasks    int  `json:"running_tasks"`
	Busy            bool `json:"busy"`
}

func notifyInstanceCollabRevoke(inst instanceRecord, collabID string) collabRevokeInstanceResult {
	var out collabRevokeInstanceResult
	body, _ := json.Marshal(map[string]string{"collab_id": collabID})
	res, err := controlClientFor(inst, 5*time.Second).Post("http://instance/collab/revoke", "application/json", bytes.NewReader(body))
	if err != nil {
		// Fall back to /metrics to check running tasks.
		m := instanceMetricsFn(inst)
		out.RunningTasks = m.ActiveTasks
		out.Busy = m.Busy
		return out
	}
	defer res.Body.Close()
	_ = json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&out)
	return out
}

func notifyInstanceStopTasks(inst instanceRecord) bool {
	res, err := controlClientFor(inst, 8*time.Second).Post("http://instance/tasks/stop", "application/json", strings.NewReader("{}"))
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// Owner management API for workspace collaborations (POST /app/com.ictrek.vi-roam/collab).
func handleCollabManage(w http.ResponseWriter, r *http.Request) {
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
		owned, err := store.listCollaborationsByOwner(inst.SubDigest)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		invitedTo, _ := store.listCollaborationsForGuest(info.Sub, info.Username)
		sshRestricted, _ := store.shouldRestrictSSH(inst.ComposeProject)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"owned":          owned,
			"invited_to":     invitedTo,
			"ssh_restricted": sshRestricted,
		})

	case "invite":
		guestUser := strings.TrimSpace(r.PostFormValue("guest_username"))
		role := strings.TrimSpace(r.PostFormValue("role"))
		if role == "" {
			role = "viewer" // ADR-0014: default Viewer
		}
		allowSSH := r.PostFormValue("allow_ssh") == "true"
		riskConfirmed := r.PostFormValue("risk_confirmed") == "true"
		if guestUser == "" || strings.EqualFold(guestUser, info.Username) || !validCollabRole(role) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// ADR-0014: Elevating to participant or higher requires explicit owner risk acknowledgement.
		if role != "viewer" && !riskConfirmed {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			json.NewEncoder(w).Encode(map[string]any{
				"risk_required": true,
				"message":       "Granting participant or higher role allows the invitee to modify files, run commands via the agent, and consume your instance model quota.",
			})
			return
		}
		rec, err := store.upsertCollaboration(collaborationRecord{
			OwnerSubDigest: inst.SubDigest,
			OwnerUsername:  info.Username,
			ComposeProject: inst.ComposeProject,
			RoamHost:       inst.RoamHost,
			GuestUsername:  guestUser,
			Role:           role,
			AllowSSH:       allowSSH,
		})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		reconcileInstanceSSHPolicy(inst)
		store.recordAudit(inst.SubDigest, info.Username, "owner", "collab.invite", inst.ComposeProject, "ok", map[string]any{
			"collab_id": rec.ID, "guest_username": guestUser, "role": role, "allow_ssh": allowSSH,
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"collaboration": rec})

	case "update":
		id := strings.TrimSpace(r.PostFormValue("id"))
		role := strings.TrimSpace(r.PostFormValue("role"))
		allowSSH := r.PostFormValue("allow_ssh") == "true"
		riskConfirmed := r.PostFormValue("risk_confirmed") == "true"
		if id == "" || !validCollabRole(role) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if role != "viewer" && !riskConfirmed {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			json.NewEncoder(w).Encode(map[string]any{
				"risk_required": true,
				"message":       "Elevating role above viewer requires explicit risk confirmation.",
			})
			return
		}
		rec, updated, err := store.updateCollaboration(inst.SubDigest, id, role, allowSSH)
		if err != nil || !updated {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Update any live guest lease's role immediately.
		sessions.updateCollabRole(id, role)
		reconcileInstanceSSHPolicy(inst)
		store.recordAudit(inst.SubDigest, info.Username, "owner", "collab.role_change", inst.ComposeProject, "ok", map[string]any{
			"collab_id": id, "guest_username": rec.GuestUsername, "role": role, "allow_ssh": allowSSH,
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"collaboration": rec})

	case "revoke":
		id := strings.TrimSpace(r.PostFormValue("id"))
		if id == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		rec, revoked, err := store.revokeCollaboration(inst.SubDigest, id)
		if err != nil || !revoked {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Immediately disconnect the revoked participant's active HTTP/WebSocket leases.
		sessions.revokeCollab(id)
		// Cancel queued requests and check running tasks so owner can decide whether to stop them.
		instState := notifyInstanceCollabRevoke(inst, id)
		reconcileInstanceSSHPolicy(inst)
		store.recordAudit(inst.SubDigest, info.Username, "owner", "collab.revoke", inst.ComposeProject, "ok", map[string]any{
			"collab_id": id, "guest_username": rec.GuestUsername, "running_tasks": instState.RunningTasks,
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"revoked":          true,
			"cancelled_queued": instState.CancelledQueued,
			"running_tasks":    instState.RunningTasks,
			"busy":             instState.Busy,
		})

	case "stop_tasks":
		stopped := notifyInstanceStopTasks(inst)
		store.recordAudit(inst.SubDigest, info.Username, "owner", "collab.stop_tasks", inst.ComposeProject, "ok", map[string]any{"stopped": stopped})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"stopped": stopped})

	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func handleCollabPortal(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPost && path == base+"collab":
		handleCollabManage(w, r)
		return true

	case r.Method == http.MethodPost && path == base+"collab-exchange":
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
			Code     string `json:"code"`
			Verifier string `json:"verifier"`
			Sub      string `json:"sub"`
			CollabID string `json:"collab_id"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&data) != nil ||
			data.Code == "" || len(data.Verifier) < 43 || data.Sub == "" || data.CollabID == "" {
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
		col, allowed, err := store.checkCollaborationAccess(data.CollabID, info.Sub, info.Username)
		if err != nil || !allowed {
			store.recordAudit(digestSub(info.Sub), info.Username, "user", "auth.denied", col.ComposeProject, "denied", map[string]any{
				"surface": "collab", "collab_id": data.CollabID,
			})
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		inst, found, err := store.getByProject(col.ComposeProject)
		if err != nil || !found || inst.Status != "active" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		reconcileInstanceSSHPolicy(inst)
		externalHost := originCtx.workspaceHostFor(inst)
		id, handle := sessions.startCollabForHost(authCreds, info.Sub, inst, externalHost, originCtx.Origin, col.ID, col.Role)
		store.recordAudit(digestSub(info.Sub), info.Username, "guest:"+col.Role, "auth.login", inst.ComposeProject, "ok", map[string]any{
			"collab_id": col.ID, "role": col.Role, "remote": originCtx.IsRemote,
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"ticket":    tickets.put(id, 30*time.Second),
			"handle":    handle,
			"roam_host": externalHost,
			"is_remote": originCtx.IsRemote,
			"role":      col.Role,
			"owner":     col.OwnerUsername,
		})
		return true

	case r.Method == http.MethodGet && strings.HasPrefix(path, base+"collab/"):
		id := strings.TrimPrefix(path, base+"collab/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return true
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, collabLaunchHTML, html.EscapeString(id))
		return true
	}
	return false
}

// Enforce Viewer read-only guard at Gateway level for guest sessions.
func isViewerBlockedRequest(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	// Allow pilot sign-in bootstrap only.
	if r.URL.Path == "/_pilot/start" {
		return false
	}
	return true
}

const collabLaunchHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>Vi Roam · Shared Workspace</title>
<link rel="stylesheet" href="../gateway.css">
</head>
<body>
<main class="entry" id="entry"><div class="entry__inner">
  <div class="entry__copy">
    <p class="entry__eyebrow">Vi Roam Collaboration</p>
    <h1>加入共享工作区</h1>
    <p class="entry__description">共享会话遵循所有者授予的角色与安全边界，使用所属实例的模型配额。</p>
  </div>
  <div class="entry__actions"><button class="button button--primary" id="join" type="button">使用 VOS 加入</button></div>
  <p class="status" id="status" role="status"></p>
</div></main>
<header class="session-bar" id="bar" hidden>
  <span class="session-bar__title" id="bar-title">Vi Roam · Shared</span>
  <span class="session-bar__meta" id="bar-role"></span>
  <button class="quiet-button session-bar__leave" id="leave" type="button">退出共享会话</button>
</header>
<iframe id="col-frame" name="col-frame" title="Shared Workspace" hidden></iframe>
<script>
const collabId = %q;
const base = "/app/com.ictrek.vi-roam/";
const b64 = (bytes) => btoa(String.fromCharCode(...bytes)).replaceAll("+","-").replaceAll("/","_").replaceAll("=","");
const rnd = () => b64(crypto.getRandomValues(new Uint8Array(32)));
const entry = document.querySelector("#entry"), bar = document.querySelector("#bar"), frame = document.querySelector("#col-frame");
const status = document.querySelector("#status"), joinBtn = document.querySelector("#join");
let activeGrant = null;
function stopGrant(){
  if(!activeGrant) return;
  clearTimeout(activeGrant.timer);
  navigator.sendBeacon(base+"leave", new URLSearchParams({handle: activeGrant.handle}));
  activeGrant = null;
  frame.hidden = true; bar.hidden = true; entry.hidden = false;
  status.textContent = "已退出共享工作区。";
}
document.querySelector("#leave").onclick = stopGrant;
window.addEventListener("pagehide", stopGrant);
async function joinCollab(){
  joinBtn.disabled = true; status.textContent = "正在验证 VOS 身份与协作权限…"; status.dataset.tone = "neutral";
  try {
    const vos = await new Promise((resolve) => {
      if (window.vos_platform) return resolve(window.vos_platform);
      const t0 = Date.now();
      const iv = setInterval(() => {
        if (window.vos_platform) { clearInterval(iv); resolve(window.vos_platform); }
        else if (Date.now() - t0 >= 3000) { clearInterval(iv); resolve(null); }
      }, 50);
    });
    if(!vos) throw Error("请在 VOS 中打开此协作链接。");
    const { user } = await vos.getState();
    if(!user?.sub) throw Error("未登录 VOS。");
    const verifier = rnd(), state = rnd();
    const reply = await vos.api.v1000.oauth2.authorize({
      client_id:"com.ictrek.vi-roam", response_type:"code", scope:"openid profile",
      state, nonce:rnd(), code_challenge_method:"S256",
      code_challenge: b64(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier))))
    });
    if(reply.state !== state || !reply.code) throw Error("授权取消。");
    const res = await fetch(base+"collab-exchange", {
      method:"POST", headers:{"Content-Type":"application/json"},
      body: JSON.stringify({code:reply.code, verifier, sub:user.sub, collab_id:collabId})
    });
    if(!res.ok) throw Error(res.status === 403 ? "无权进入此共享工作区（邀请不存在或已被撤销）。" : "目标工作台不可用。");
    const data = await res.json();
    document.querySelector("#bar-role").textContent = (data.owner ? data.owner + " · " : "") + data.role;
    entry.hidden = true; bar.hidden = false; frame.hidden = false;
    const f = document.createElement("form");
    f.method = "POST"; f.action = "https://" + data.roam_host + "/_pilot/start"; f.target = frame.name;
    const inp = document.createElement("input"); inp.type="hidden"; inp.name="ticket"; inp.value=data.ticket;
    f.append(inp); document.body.append(f); f.submit(); f.remove();
    const grant = { handle: data.handle, sub: user.sub, timer: null };
    activeGrant = grant;
    const tick = async () => {
      if(activeGrant !== grant) return;
      const r = await fetch(base+"renew", {method:"POST", body:new URLSearchParams({handle:grant.handle, sub:grant.sub})});
      if(r.status !== 204){ stopGrant(); status.textContent = "共享访问权限已失效或被撤销。"; status.dataset.tone = "error"; return; }
      grant.timer = setTimeout(tick, 20000);
    };
    grant.timer = setTimeout(tick, 20000);
  } catch (e) {
    status.textContent = e?.message || "无法加入共享工作区。"; status.dataset.tone = "error";
  } finally {
    joinBtn.disabled = false;
  }
}
joinBtn.onclick = joinCollab;
</script>
</body></html>`
