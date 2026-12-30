package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type exposedGrantDTO struct {
	GrantID             string `json:"grant_id"`
	TargetKind          string `json:"target_kind"`
	VolumeUUID          string `json:"volume_uuid"`
	Permission          string `json:"permission"` // "ro" or "rw"
	Source              string `json:"source"`
	Mounted             bool   `json:"mounted"`
	RO                  *bool  `json:"ro"`
	UserID              string `json:"user_id,omitempty"`
	PublicDirectoryUUID string `json:"public_directory_uuid,omitempty"`
}

type exposedListDTO struct {
	ExposedPath string            `json:"exposed_path"`
	Items       []exposedGrantDTO `json:"items"`
}

var provisionerExposedFn = callProvisionerExposed

func callProvisionerExposed(ctx context.Context) (exposedListDTO, error) {
	var out exposedListDTO
	out.Items = []exposedGrantDTO{}
	client := &http.Client{
		Transport: unixTransport(provisionerSock, 15*time.Second),
		Timeout:   15 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://provisioner/exposed", nil)
	if err != nil {
		return out, err
	}
	res, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return out, fmt.Errorf("provisioner exposed returned %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&out); err != nil {
		return out, err
	}
	if out.Items == nil {
		out.Items = []exposedGrantDTO{}
	}
	return out, nil
}

var mountLabelSanitizeRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func deriveMountLabel(item exposedGrantDTO) string {
	baseName := filepath.Base(strings.TrimRight(item.Source, "/"))
	if item.TargetKind == "user_directory" {
		// /share/<vol>/users/<username>/data -> user-<username>
		parent := filepath.Base(filepath.Dir(strings.TrimRight(item.Source, "/")))
		if parent != "" && parent != "." && parent != "/" {
			baseName = "user-" + parent
		}
	} else if item.TargetKind == "public_directory" {
		if baseName != "" {
			baseName = "public-" + baseName
		}
	}
	clean := strings.Trim(mountLabelSanitizeRe.ReplaceAllString(baseName, "-"), "-.")
	if clean == "" {
		clean = "ext-" + item.GrantID[:min(8, len(item.GrantID))]
	}
	if len(clean) > 48 {
		clean = clean[:48]
	}
	return clean
}

// Compute the exact single-directory path inside VOS_APP_EXPOSED_PATH.
// Never returns exposedRoot itself; rejects any path traversal.
func resolveExposedTargetPath(exposedRoot, source string) (string, error) {
	exposedRoot = filepath.Clean(strings.TrimSpace(exposedRoot))
	source = filepath.Clean(strings.TrimSpace(source))
	if exposedRoot == "" || exposedRoot == "/" || !strings.HasPrefix(exposedRoot, "/") {
		return "", errors.New("invalid exposed root")
	}
	if !strings.HasPrefix(source, "/share/") {
		return "", errors.New("source outside /share")
	}
	rel := strings.TrimPrefix(source, "/share/")
	if rel == "" || strings.Contains(rel, "..") || strings.HasPrefix(rel, "/") {
		return "", errors.New("invalid relative path")
	}
	full := filepath.Clean(filepath.Join(exposedRoot, rel))
	if full == exposedRoot || !strings.HasPrefix(full, exposedRoot+"/") {
		return "", errors.New("path escapes exposed root")
	}
	return full, nil
}

// Returns only the VOS exposed grants that this specific user is allowed to select.
// A user may NEVER see or mount another user's user_directory.
func filterGrantsForUser(list exposedListDTO, userSub string) []exposedGrantDTO {
	out := make([]exposedGrantDTO, 0)
	for _, item := range list.Items {
		if !item.Mounted || item.GrantID == "" {
			continue
		}
		switch item.TargetKind {
		case "user_directory":
			if item.UserID != "" && item.UserID == userSub {
				out = append(out, item)
			}
		case "public_directory":
			out = append(out, item)
		}
	}
	return out
}

func pickMountSlot(existing []mountRecord, grantID, mode string) (string, error) {
	used := make(map[string]string, len(existing))
	for _, m := range existing {
		if m.GrantID == grantID && m.Mode == mode {
			return m.Slot, nil
		}
		if m.GrantID != grantID {
			used[m.Slot] = m.GrantID
		}
	}
	candidates := []string{"ro1", "ro2"}
	if mode == "rw" {
		candidates = []string{"rw1", "rw2"}
	}
	for _, c := range candidates {
		if _, taken := used[c]; !taken {
			return c, nil
		}
	}
	return "", fmt.Errorf("no free %s mount slots (max 2)", mode)
}

// Reconcile stored mounts against live VOS exposed grants. If an admin revoked a grant in VOS,
// immediately remove it from SQLite and redeploy the instance so access is revoked cleanly.
func reconcileInstanceMounts(ctx context.Context, inst instanceRecord, userSub, username string, exposed exposedListDTO) ([]mountRecord, bool, error) {
	allowed := filterGrantsForUser(exposed, userSub)
	allowedMap := make(map[string]exposedGrantDTO, len(allowed))
	for _, g := range allowed {
		allowedMap[g.GrantID] = g
	}
	current, err := store.listMounts(inst.ComposeProject)
	if err != nil {
		return nil, false, err
	}
	changed := false
	for _, m := range current {
		g, stillAllowed := allowedMap[m.GrantID]
		// Also revoke rw if admin downgraded VOS grant to ro.
		if !stillAllowed || (m.Mode == "rw" && g.Permission != "rw") {
			if removed, _ := store.deleteMount(inst.ComposeProject, m.GrantID); removed {
				changed = true
				store.recordAudit(inst.SubDigest, username, "system", "dir.revoke", inst.ComposeProject, "ok", map[string]any{
					"grant_id": m.GrantID, "label": m.Label, "reason": "vos_grant_revoked_or_downgraded",
				})
			}
		}
	}
	if changed {
		mu := lockForSubject(inst.SubDigest)
		mu.Lock()
		err := ensureInstanceWithConfig(ctx, inst, true)
		mu.Unlock()
		if err != nil {
			return current, true, err
		}
		current, err = store.listMounts(inst.ComposeProject)
		return current, true, err
	}
	return current, false, nil
}

func handleExternalMounts(w http.ResponseWriter, r *http.Request) {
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
	exposed, err := provisionerExposedFn(r.Context())
	if err != nil {
		gwSysLog.add("warn", "mounts", "list exposed failed: %v", err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	allowed := filterGrantsForUser(exposed, info.Sub)
	action := r.PostFormValue("action")

	switch action {
	case "", "list":
		mounted, reconciled, err := reconcileInstanceMounts(r.Context(), inst, info.Sub, info.Username, exposed)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		type availableGrantView struct {
			GrantID    string `json:"grant_id"`
			TargetKind string `json:"target_kind"`
			Label      string `json:"label"`
			Permission string `json:"permission"` // max allowed by admin ("ro" or "rw")
			Mounted    bool   `json:"mounted"`
			ActiveMode string `json:"active_mode,omitempty"`
			Slot       string `json:"slot,omitempty"`
		}
		mountedByGrant := make(map[string]mountRecord, len(mounted))
		for _, m := range mounted {
			mountedByGrant[m.GrantID] = m
		}
		availViews := make([]availableGrantView, 0, len(allowed))
		for _, g := range allowed {
			v := availableGrantView{
				GrantID:    g.GrantID,
				TargetKind: g.TargetKind,
				Label:      deriveMountLabel(g),
				Permission: g.Permission,
			}
			if m, ok := mountedByGrant[g.GrantID]; ok {
				v.Mounted = true
				v.ActiveMode = m.Mode
				v.Slot = m.Slot
			}
			availViews = append(availViews, v)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"available":  availViews,
			"mounted":    mounted,
			"reconciled": reconciled,
		})

	case "mount":
		grantID := strings.TrimSpace(r.PostFormValue("grant_id"))
		mode := strings.TrimSpace(r.PostFormValue("mode"))
		if mode == "" {
			mode = "ro" // ADR-0005: default read-only
		}
		if mode != "ro" && mode != "rw" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var target *exposedGrantDTO
		for i := range allowed {
			if allowed[i].GrantID == grantID {
				target = &allowed[i]
				break
			}
		}
		if target == nil {
			store.recordAudit(inst.SubDigest, info.Username, "owner", "dir.grant", inst.ComposeProject, "denied", map[string]any{"grant_id": grantID, "reason": "not_authorized"})
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if mode == "rw" && target.Permission != "rw" {
			store.recordAudit(inst.SubDigest, info.Username, "owner", "dir.grant", inst.ComposeProject, "denied", map[string]any{"grant_id": grantID, "reason": "admin_grant_ro_only"})
			w.WriteHeader(http.StatusForbidden)
			return
		}
		hostPath, err := resolveExposedTargetPath(exposed.ExposedPath, target.Source)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		existing, err := store.listMounts(inst.ComposeProject)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		slot, err := pickMountSlot(existing, grantID, mode)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		label := deriveMountLabel(*target)
		rec, err := store.upsertMount(mountRecord{
			SubDigest:      inst.SubDigest,
			ComposeProject: inst.ComposeProject,
			GrantID:        grantID,
			Slot:           slot,
			Label:          label,
			TargetKind:     target.TargetKind,
			HostPath:       hostPath,
			Mode:           mode,
		})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		mu := lockForSubject(inst.SubDigest)
		mu.Lock()
		deployErr := ensureInstanceWithConfig(r.Context(), inst, true)
		mu.Unlock()
		if deployErr != nil {
			_, _ = store.deleteMount(inst.ComposeProject, grantID)
			store.recordAudit(inst.SubDigest, info.Username, "owner", "dir.grant", inst.ComposeProject, "failed", map[string]any{"grant_id": grantID, "mode": mode})
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		store.recordAudit(inst.SubDigest, info.Username, "owner", "dir.grant", inst.ComposeProject, "ok", map[string]any{
			"grant_id": grantID, "label": label, "mode": mode, "slot": slot,
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"mount": rec})

	case "unmount":
		grantID := strings.TrimSpace(r.PostFormValue("grant_id"))
		if grantID == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		removed, err := store.deleteMount(inst.ComposeProject, grantID)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if removed {
			mu := lockForSubject(inst.SubDigest)
			mu.Lock()
			deployErr := ensureInstanceWithConfig(r.Context(), inst, true)
			mu.Unlock()
			if deployErr != nil {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			store.recordAudit(inst.SubDigest, info.Username, "owner", "dir.revoke", inst.ComposeProject, "ok", map[string]any{"grant_id": grantID})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"removed": removed})

	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}
