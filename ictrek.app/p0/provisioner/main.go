// Isolated VOS subproject provisioner for Vi Roam.
// Holds read-only access to VOS_APP_CONTEXT_PATH/access-token and serves only
// Gateway over a private Unix socket. Never mounted into user instances.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	appID                  = "com.ictrek.vi-roam"
	defaultProjectTemplate = "vi-roam-instance"
)

var (
	projectPattern       = regexp.MustCompile(`^vr-[a-f0-9]{24}$`)
	templateNamePattern  = regexp.MustCompile(`^[a-z0-9][-a-z0-9]*$`)
	hostPattern          = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,120}[a-z0-9]:[0-9]{2,5}$`)
	originItemPattern    = regexp.MustCompile(`^https://[a-z0-9][a-z0-9.-]{0,120}[a-z0-9](:[0-9]{2,5})?$`)
	mountNamePattern     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

func validPlatformOriginsCSV(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > 1024 {
		return false
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 8 {
		return false
	}
	for _, p := range parts {
		if !originItemPattern.MatchString(strings.ToLower(strings.TrimSpace(p))) {
			return false
		}
	}
	return true
}

type provisioner struct {
	apiBase         string
	tokenFile       string
	instancesDir    string
	projectTemplate string
	httpClient      *http.Client
	pollWait        time.Duration

	mu    sync.Mutex
	dirMu sync.Mutex
	locks map[string]*sync.Mutex
}

func resolveProjectTemplate(raw string) string {
	v := strings.TrimSpace(raw)
	if templateNamePattern.MatchString(v) {
		return v
	}
	return defaultProjectTemplate
}

func newProvisioner(apiBase, tokenFile string) *provisioner {
	return &provisioner{
		apiBase:         strings.TrimRight(apiBase, "/"),
		tokenFile:       tokenFile,
		instancesDir:    os.Getenv("INSTANCES_DIR"),
		projectTemplate: resolveProjectTemplate(os.Getenv("PROJECT_TEMPLATE")),
		httpClient:      &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		pollWait:        time.Second,
		locks:           make(map[string]*sync.Mutex),
	}
}

func (p *provisioner) prepareBridgeDir(project string) error {
	if p.instancesDir == "" || !projectPattern.MatchString(project) {
		return nil
	}
	p.dirMu.Lock()
	defer p.dirMu.Unlock()

	projDir := filepath.Join(p.instancesDir, project)
	runDir := filepath.Join(projDir, "run")
	emptyExtDir := filepath.Join(projDir, "empty-ext")
	isRoot := os.Geteuid() == 0

	if err := os.MkdirAll(projDir, 0755); err != nil {
		if isRoot && errors.Is(err, os.ErrPermission) {
			// Provisioner holds CAP_CHOWN without CAP_DAC_OVERRIDE; temporarily own
			// instancesDir while creating a new per-user project directory.
			if chownErr := os.Chown(p.instancesDir, 0, 0); chownErr != nil {
				return fmt.Errorf("chown instances dir: %w", chownErr)
			}
			defer func() { _ = os.Chown(p.instancesDir, 1000, 1000) }()
			if err2 := os.MkdirAll(projDir, 0755); err2 != nil {
				return fmt.Errorf("mkdir project dir: %w", err2)
			}
		} else {
			return err
		}
	}

	if isRoot {
		// Temporarily own projDir (which may already be 1000:1000 from earlier releases)
		// so uid 0 without CAP_DAC_OVERRIDE can create/repair run/ and empty-ext/.
		if err := os.Chown(projDir, 0, 0); err != nil {
			return fmt.Errorf("chown project dir for prep: %w", err)
		}
		defer func() { _ = os.Chown(projDir, 1000, 1000) }()
		_ = os.Chmod(projDir, 0755)
	}

	if err := os.MkdirAll(runDir, 0700); err != nil {
		return fmt.Errorf("mkdir run dir: %w", err)
	}
	if isRoot {
		_ = os.Chown(runDir, 0, 0)
	}
	_ = os.Chmod(runDir, 0700)
	if isRoot {
		if err := os.Chown(runDir, 1000, 1000); err != nil {
			return fmt.Errorf("chown run dir: %w", err)
		}
	}

	// empty-ext is owned by 0:0 mode 0555 so uid 1000 cannot write to ungranted rw fallback slots.
	if err := os.MkdirAll(emptyExtDir, 0555); err != nil {
		return fmt.Errorf("mkdir empty-ext dir: %w", err)
	}
	if isRoot {
		if err := os.Chown(emptyExtDir, 0, 0); err != nil {
			return fmt.Errorf("chown empty-ext dir: %w", err)
		}
	}
	if err := os.Chmod(emptyExtDir, 0555); err != nil {
		return fmt.Errorf("chmod empty-ext dir: %w", err)
	}

	_ = os.Chmod(projDir, 0755)
	if isRoot {
		if err := os.Chown(projDir, 1000, 1000); err != nil {
			return fmt.Errorf("restore project dir owner: %w", err)
		}
	}
	return nil
}

func (p *provisioner) repairExistingDirs() {
	if p.instancesDir == "" {
		return
	}
	entries, err := os.ReadDir(p.instancesDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && projectPattern.MatchString(e.Name()) {
			if err := p.prepareBridgeDir(e.Name()); err != nil {
				log.Printf("repair bridge dir %s: %v", e.Name(), err)
			}
		}
	}
}

func (p *provisioner) lockFor(project string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.locks[project]
	if m == nil {
		m = &sync.Mutex{}
		p.locks[project] = m
	}
	return m
}

// Always read the token fresh from disk so platform token rotation takes effect immediately.
func (p *provisioner) readToken() (string, error) {
	raw, err := os.ReadFile(p.tokenFile)
	if err != nil {
		return "", fmt.Errorf("context token unavailable")
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", fmt.Errorf("context token empty")
	}
	return tok, nil
}

type apiEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (p *provisioner) callVOS(ctx context.Context, method, path string, body any) (apiEnvelope, int, error) {
	var env apiEnvelope
	tok, err := p.readToken()
	if err != nil {
		return env, 0, err
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return env, 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.apiBase+path, reader)
	if err != nil {
		return env, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := p.httpClient.Do(req)
	if err != nil {
		return env, 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return env, res.StatusCode, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &env)
	}
	return env, res.StatusCode, nil
}

type projectContainerView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Service string `json:"service"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Health  string `json:"health"`
}

type projectStatusView struct {
	Found          bool                   `json:"found"`
	State          string                 `json:"state"`
	AggregateState string                 `json:"aggregate_state"`
	Healthy        bool                   `json:"healthy"`
	Image          string                 `json:"image,omitempty"`
	DeployedAt     string                 `json:"deployed_at,omitempty"`
	Containers     []projectContainerView `json:"containers,omitempty"`
}

type projectListItem struct {
	ComposeProjectName string `json:"compose_project_name"`
	State              string `json:"state"`
	DeployedAt         string `json:"deployed_at,omitempty"`
	CreateTime         string `json:"create_time,omitempty"`
	UpdatedAt          string `json:"updated_at,omitempty"`
}

func (p *provisioner) listProjects(ctx context.Context) ([]projectListItem, error) {
	env, code, err := p.callVOS(ctx, http.MethodGet, "/v1000/app/projects/list?app_id="+url.QueryEscape(appID), nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK || env.Code != 0 {
		return nil, fmt.Errorf("projects list failed: http=%d code=%d", code, env.Code)
	}
	var items []projectListItem
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &items); err != nil {
			return nil, err
		}
	}
	if items == nil {
		items = []projectListItem{}
	}
	return items, nil
}

type exposedGrantItem struct {
	GrantID             string `json:"grant_id"`
	TargetKind          string `json:"target_kind"`
	VolumeUUID          string `json:"volume_uuid"`
	Permission          string `json:"permission"`
	Source              string `json:"source"`
	Mounted             bool   `json:"mounted"`
	RO                  *bool  `json:"ro"`
	UserID              string `json:"user_id,omitempty"`
	PublicDirectoryUUID string `json:"public_directory_uuid,omitempty"`
}

type exposedListView struct {
	ExposedPath string             `json:"exposed_path"`
	Items       []exposedGrantItem `json:"items"`
}

func (p *provisioner) listExposed(ctx context.Context) (exposedListView, error) {
	var out exposedListView
	out.Items = []exposedGrantItem{}
	env, code, err := p.callVOS(ctx, http.MethodGet, "/v1000/app/exposed_path/list?app_id="+url.QueryEscape(appID), nil)
	if err != nil {
		return out, err
	}
	// 10208 = ExposedAppNotGranted (normal when admin hasn't granted any external folder yet).
	if env.Code == 10208 || env.Code == 10204 {
		return out, nil
	}
	if code != http.StatusOK || env.Code != 0 {
		return out, fmt.Errorf("exposed list failed: http=%d code=%d", code, env.Code)
	}
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &out); err != nil {
			return out, err
		}
	}
	if out.Items == nil {
		out.Items = []exposedGrantItem{}
	}
	return out, nil
}

func (p *provisioner) status(ctx context.Context, project string) (projectStatusView, error) {
	var view projectStatusView
	env, code, err := p.callVOS(ctx, http.MethodGet, "/v1000/app/projects/status?compose_project_name="+url.QueryEscape(project), nil)
	if err != nil {
		return view, err
	}
	if env.Code == 10226 || code == http.StatusNotFound {
		return view, nil
	}
	if code != http.StatusOK || env.Code != 0 {
		return view, fmt.Errorf("status failed: http=%d code=%d", code, env.Code)
	}
	var detail struct {
		Instance struct {
			AppID      string `json:"app_id"`
			State      string `json:"state"`
			DeployedAt string `json:"deployed_at"`
		} `json:"instance"`
		Runtime struct {
			AggregateState string                 `json:"aggregate_state"`
			Containers     []projectContainerView `json:"containers"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(env.Data, &detail); err != nil {
		return view, err
	}
	if detail.Instance.AppID != "" && detail.Instance.AppID != appID {
		return view, fmt.Errorf("project owned by another app")
	}
	view.Found = true
	view.State = detail.Instance.State
	view.DeployedAt = detail.Instance.DeployedAt
	view.AggregateState = detail.Runtime.AggregateState
	view.Containers = detail.Runtime.Containers
	if len(detail.Runtime.Containers) > 0 {
		view.Image = detail.Runtime.Containers[0].Image
	}
	if detail.Runtime.AggregateState == "running" && len(detail.Runtime.Containers) > 0 {
		allHealthy := true
		for _, c := range detail.Runtime.Containers {
			if c.State != "running" || (c.Health != "" && c.Health != "healthy") {
				allHealthy = false
				break
			}
		}
		view.Healthy = allHealthy
	}
	return view, nil
}

func (p *provisioner) waitDeployed(ctx context.Context, project string) error {
	deadline := time.NewTimer(190 * time.Second)
	defer deadline.Stop()
	for {
		st, err := p.status(ctx, project)
		if err != nil {
			return err
		}
		if st.Found {
			if st.State == "deployed" && st.AggregateState == "running" {
				return nil
			}
			if st.State == "failed" {
				return errors.New("project deploy failed")
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("deploy timeout")
		case <-time.After(p.pollWait):
		}
	}
}

func (p *provisioner) waitRemoved(ctx context.Context, project string) error {
	deadline := time.NewTimer(120 * time.Second)
	defer deadline.Stop()
	for {
		st, err := p.status(ctx, project)
		if err != nil {
			return err
		}
		if !st.Found {
			return nil
		}
		if st.State == "failed" {
			return errors.New("project remove failed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("remove timeout")
		case <-time.After(p.pollWait):
		}
	}
}

func (p *provisioner) removeProject(ctx context.Context, project string) error {
	env, code, err := p.callVOS(ctx, http.MethodPost, "/v1000/app/projects/remove_async", map[string]any{
		"compose_project_name": project,
		"remove_volumes":       false, // Never delete user data volumes.
	})
	if err != nil {
		return err
	}
	if env.Code == 10226 {
		return nil
	}
	if code != http.StatusOK || env.Code != 0 {
		return fmt.Errorf("remove_async failed: http=%d code=%d", code, env.Code)
	}
	return p.waitRemoved(ctx, project)
}

type extSlotSpec struct {
	Slot string `json:"slot"` // ro1, ro2, rw1, rw2
	Src  string `json:"src"`
	Name string `json:"name"`
}

type ensureRequest struct {
	Project         string        `json:"project"`
	RoamHost        string        `json:"roam_host"`
	PlatformHost    string        `json:"platform_host"`
	PlatformOrigins string        `json:"platform_origins,omitempty"`
	CPUs            float64       `json:"cpus,omitempty"`
	MemLimitMB      int           `json:"mem_limit_mb,omitempty"`
	PidsLimit       int           `json:"pids_limit,omitempty"`
	ExtMounts       []extSlotSpec `json:"ext_mounts,omitempty"`
	Redeploy        bool          `json:"redeploy,omitempty"`
}

func validateExtMountPath(src string) bool {
	if src == "" || !strings.HasPrefix(src, "/") || strings.Contains(src, "..") || strings.ContainsAny(src, "\r\n\x00:") {
		return false
	}
	// Never allow mounting the root exposed directory itself or system paths.
	cleaned := filepath.Clean(src)
	if cleaned != src || strings.HasSuffix(cleaned, "/exposed") || cleaned == "/" {
		return false
	}
	return true
}

func buildDeployEnv(req ensureRequest) (map[string]string, error) {
	envVars := map[string]string{
		"ROAM_HOST": req.RoamHost,
	}
	if req.PlatformHost != "" {
		envVars["PLATFORM_HOST"] = req.PlatformHost
	}
	if req.PlatformOrigins != "" {
		envVars["PLATFORM_ORIGINS"] = req.PlatformOrigins
	}
	if req.CPUs > 0 {
		if req.CPUs < 0.5 || req.CPUs > 32 {
			return nil, errors.New("invalid cpus limit")
		}
		envVars["INSTANCE_CPUS"] = strconv.FormatFloat(req.CPUs, 'f', -1, 64)
	}
	if req.MemLimitMB > 0 {
		if req.MemLimitMB < 256 || req.MemLimitMB > 65536 {
			return nil, errors.New("invalid mem_limit_mb")
		}
		envVars["INSTANCE_MEM_LIMIT"] = fmt.Sprintf("%dm", req.MemLimitMB)
	}
	if req.PidsLimit > 0 {
		if req.PidsLimit < 64 || req.PidsLimit > 4096 {
			return nil, errors.New("invalid pids_limit")
		}
		envVars["INSTANCE_PIDS_LIMIT"] = strconv.Itoa(req.PidsLimit)
	}
	slotMap := map[string][2]string{
		"ro1": {"EXT_RO_1_SRC", "EXT_RO_1_NAME"},
		"ro2": {"EXT_RO_2_SRC", "EXT_RO_2_NAME"},
		"rw1": {"EXT_RW_1_SRC", "EXT_RW_1_NAME"},
		"rw2": {"EXT_RW_2_SRC", "EXT_RW_2_NAME"},
	}
	for _, m := range req.ExtMounts {
		keys, ok := slotMap[m.Slot]
		if !ok || !validateExtMountPath(m.Src) || !mountNamePattern.MatchString(m.Name) {
			return nil, fmt.Errorf("invalid ext mount slot=%q", m.Slot)
		}
		envVars[keys[0]] = m.Src
		envVars[keys[1]] = m.Name
	}
	return envVars, nil
}

func (p *provisioner) ensure(ctx context.Context, req ensureRequest) (bool, error) {
	mu := p.lockFor(req.Project)
	mu.Lock()
	defer mu.Unlock()

	if err := p.prepareBridgeDir(req.Project); err != nil {
		return false, fmt.Errorf("prepare bridge dir: %w", err)
	}
	envVars, err := buildDeployEnv(req)
	if err != nil {
		return false, err
	}

	st, err := p.status(ctx, req.Project)
	if err != nil {
		return false, err
	}
	if st.Found {
		if !req.Redeploy && st.State == "deployed" && st.AggregateState == "running" {
			return false, nil
		}
		if st.State == "deploying" {
			deadline := time.NewTimer(180 * time.Second)
			defer deadline.Stop()
			for st.State == "deploying" {
				select {
				case <-ctx.Done():
					return false, ctx.Err()
				case <-deadline.C:
					return false, errors.New("deploying timeout")
				case <-time.After(p.pollWait):
				}
				st, err = p.status(ctx, req.Project)
				if err != nil {
					return false, err
				}
			}
			if !req.Redeploy && st.Found && st.State == "deployed" && st.AggregateState == "running" {
				return false, nil
			}
		}
		if !req.Redeploy && st.Found && st.State == "deployed" && st.AggregateState == "absent" {
			for range 10 {
				select {
				case <-ctx.Done():
					return false, ctx.Err()
				case <-time.After(p.pollWait):
				}
				st, err = p.status(ctx, req.Project)
				if err != nil {
					return false, err
				}
				if st.Found && st.State == "deployed" && st.AggregateState == "running" {
					return false, nil
				}
			}
		}
		if st.Found {
			if err := p.removeProject(ctx, req.Project); err != nil {
				return false, err
			}
		}
	}

	env, code, err := p.callVOS(ctx, http.MethodPost, "/v1000/app/projects/deploy_async", map[string]any{
		"app_id":               appID,
		"project_name":         p.projectTemplate,
		"compose_project_name": req.Project,
		"env_vars":             envVars,
		"health_timeout_secs":  180,
	})
	if err != nil {
		return false, err
	}
	if code != http.StatusOK || env.Code != 0 {
		return false, fmt.Errorf("deploy_async failed: http=%d code=%d", code, env.Code)
	}
	if err := p.waitDeployed(ctx, req.Project); err != nil {
		return false, err
	}
	return true, nil
}

func (p *provisioner) stop(ctx context.Context, project string) error {
	mu := p.lockFor(project)
	mu.Lock()
	defer mu.Unlock()
	return p.removeProject(ctx, project)
}

func (p *provisioner) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if _, err := p.readToken(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "ok")
	})
	mux.HandleFunc("GET /list", func(w http.ResponseWriter, r *http.Request) {
		items, err := p.listProjects(r.Context())
		if err != nil {
			log.Printf("list projects: %v", err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	mux.HandleFunc("GET /exposed", func(w http.ResponseWriter, r *http.Request) {
		view, err := p.listExposed(r.Context())
		if err != nil {
			log.Printf("list exposed: %v", err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(view)
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		project := r.URL.Query().Get("project")
		if !projectPattern.MatchString(project) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		st, err := p.status(r.Context(), project)
		if err != nil {
			log.Printf("status %s: %v", project, err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("POST /ensure", func(w http.ResponseWriter, r *http.Request) {
		var req ensureRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil ||
			!projectPattern.MatchString(req.Project) ||
			!hostPattern.MatchString(req.RoamHost) ||
			(req.PlatformHost != "" && !hostPattern.MatchString(req.PlatformHost)) ||
			!validPlatformOriginsCSV(req.PlatformOrigins) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		created, err := p.ensure(r.Context(), req)
		if err != nil {
			log.Printf("ensure %s: %v", req.Project, err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"state": "ready", "created": created})
	})
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Project string `json:"project"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil ||
			!projectPattern.MatchString(req.Project) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := p.stop(r.Context(), req.Project); err != nil {
			log.Printf("stop %s: %v", req.Project, err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"state": "stopped"})
	})
	return mux
}

func main() {
	apiBase := os.Getenv("VOS_PLATFORM_API")
	if apiBase == "" {
		log.Fatal("VOS_PLATFORM_API is required")
	}
	tokenFile := os.Getenv("VOS_CONTEXT_TOKEN_FILE")
	if tokenFile == "" {
		tokenFile = "/var/lib/vos-context/access-token"
	}
	sockPath := os.Getenv("PROVISIONER_SOCK")
	if sockPath == "" {
		sockPath = "/prov/provisioner.sock"
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Fatal(err)
	}
	// Private volume is mounted only into provisioner and gateway (uid 1000).
	if err := os.Chmod(sockPath, 0666); err != nil {
		log.Fatal(err)
	}
	p := newProvisioner(apiBase, tokenFile)
	p.repairExistingDirs()
	srv := &http.Server{
		Handler:           p.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Fatal(srv.Serve(ln))
}
