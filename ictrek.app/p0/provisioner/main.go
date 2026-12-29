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
	"strings"
	"sync"
	"time"
)

const (
	appID           = "com.ictrek.vi-roam"
	projectTemplate = "vi-roam-instance"
)

var (
	projectPattern = regexp.MustCompile(`^vr-[a-f0-9]{24}$`)
	hostPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,120}[a-z0-9]:[0-9]{2,5}$`)
)

type provisioner struct {
	apiBase      string
	tokenFile    string
	instancesDir string
	httpClient   *http.Client
	pollWait     time.Duration

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newProvisioner(apiBase, tokenFile string) *provisioner {
	return &provisioner{
		apiBase:      strings.TrimRight(apiBase, "/"),
		tokenFile:    tokenFile,
		instancesDir: os.Getenv("INSTANCES_DIR"),
		httpClient:   &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		pollWait:     time.Second,
		locks:        make(map[string]*sync.Mutex),
	}
}

func (p *provisioner) prepareBridgeDir(project string) error {
	if p.instancesDir == "" || !projectPattern.MatchString(project) {
		return nil
	}
	projDir := filepath.Join(p.instancesDir, project)
	runDir := filepath.Join(projDir, "run")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		return err
	}
	// Create run/ BEFORE chowning projDir away from uid 0 (no CAP_DAC_OVERRIDE).
	// If projDir is already owned by 1000:1000, uid 1000 services create run/ directly.
	if err := os.MkdirAll(runDir, 0700); err == nil {
		_ = os.Chmod(runDir, 0700)
		_ = os.Chown(runDir, 1000, 1000)
	}
	_ = os.Chmod(projDir, 0755)
	if err := os.Chown(projDir, 1000, 1000); err != nil && os.Geteuid() == 0 {
		return err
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

type projectStatusView struct {
	Found          bool   `json:"found"`
	State          string `json:"state"`
	AggregateState string `json:"aggregate_state"`
	Healthy        bool   `json:"healthy"`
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
			AppID string `json:"app_id"`
			State string `json:"state"`
		} `json:"instance"`
		Runtime struct {
			AggregateState string `json:"aggregate_state"`
			Containers     []struct {
				State  string `json:"state"`
				Health string `json:"health"`
			} `json:"containers"`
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
	view.AggregateState = detail.Runtime.AggregateState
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

func (p *provisioner) ensure(ctx context.Context, project, roamHost, platformHost string) (bool, error) {
	mu := p.lockFor(project)
	mu.Lock()
	defer mu.Unlock()

	if err := p.prepareBridgeDir(project); err != nil {
		return false, fmt.Errorf("prepare bridge dir: %w", err)
	}

	st, err := p.status(ctx, project)
	if err != nil {
		return false, err
	}
	if st.Found {
		if st.State == "deployed" && st.AggregateState == "running" {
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
				st, err = p.status(ctx, project)
				if err != nil {
					return false, err
				}
			}
			if st.Found && st.State == "deployed" && st.AggregateState == "running" {
				return false, nil
			}
		}
		if st.Found && st.State == "deployed" && st.AggregateState == "absent" {
			// After an app upgrade containers may briefly recreate; wait briefly before re-deploying.
			for range 10 {
				select {
				case <-ctx.Done():
					return false, ctx.Err()
				case <-time.After(p.pollWait):
				}
				st, err = p.status(ctx, project)
				if err != nil {
					return false, err
				}
				if st.Found && st.State == "deployed" && st.AggregateState == "running" {
					return false, nil
				}
			}
		}
		if st.Found {
			if err := p.removeProject(ctx, project); err != nil {
				return false, err
			}
		}
	}

	envVars := map[string]string{
		"ROAM_HOST": roamHost,
	}
	if platformHost != "" {
		envVars["PLATFORM_HOST"] = platformHost
	}
	env, code, err := p.callVOS(ctx, http.MethodPost, "/v1000/app/projects/deploy_async", map[string]any{
		"app_id":               appID,
		"project_name":         projectTemplate,
		"compose_project_name": project,
		"env_vars":             envVars,
		"health_timeout_secs":  180,
	})
	if err != nil {
		return false, err
	}
	if code != http.StatusOK || env.Code != 0 {
		return false, fmt.Errorf("deploy_async failed: http=%d code=%d", code, env.Code)
	}
	if err := p.waitDeployed(ctx, project); err != nil {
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
		var req struct {
			Project      string `json:"project"`
			RoamHost     string `json:"roam_host"`
			PlatformHost string `json:"platform_host"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil ||
			!projectPattern.MatchString(req.Project) ||
			!hostPattern.MatchString(req.RoamHost) ||
			(req.PlatformHost != "" && !hostPattern.MatchString(req.PlatformHost)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		created, err := p.ensure(r.Context(), req.Project, req.RoamHost, req.PlatformHost)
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
