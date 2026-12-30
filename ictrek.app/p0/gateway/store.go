package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	defaultCPULimit   = 2.0
	defaultMemLimitMB = 3072
	defaultPidsLimit  = 256
	auditRetentionDays = 30
)

type instanceRecord struct {
	SubDigest      string  `json:"sub_digest"`
	OwnerUsername  string  `json:"owner_username"`
	ComposeProject string  `json:"compose_project"`
	RoamHost       string  `json:"roam_host"`
	BridgeMode     string  `json:"bridge_mode"` // "legacy" or "project"
	Status         string  `json:"status"`      // "active", "provisioning", "disabled", "stopped"
	ImageVersion   string  `json:"image_version"`
	CPULimit       float64 `json:"cpu_limit"`
	MemLimitMB     int     `json:"mem_limit_mb"`
	PidsLimit      int     `json:"pids_limit"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
}

func (r instanceRecord) socketDir(legacyDir, instancesDir string) string {
	if r.BridgeMode == "legacy" {
		return filepath.Join(legacyDir, "run")
	}
	return filepath.Join(instancesDir, r.ComposeProject, "run")
}

func (r instanceRecord) dnsName() string {
	h, _, err := net.SplitHostPort(r.RoamHost)
	if err != nil {
		return r.RoamHost
	}
	return h
}

func (r instanceRecord) normalizedLimits() (float64, int, int) {
	cpus := r.CPULimit
	if cpus <= 0 {
		cpus = defaultCPULimit
	}
	mem := r.MemLimitMB
	if mem <= 0 {
		mem = defaultMemLimitMB
	}
	pids := r.PidsLimit
	if pids <= 0 {
		pids = defaultPidsLimit
	}
	return cpus, mem, pids
}

type auditEntry struct {
	ID             int64          `json:"id"`
	Timestamp      string         `json:"ts"`
	ActorSubDigest string         `json:"actor_sub_digest"`
	ActorUsername  string         `json:"actor_username"`
	ActorRole      string         `json:"actor_role"`
	Action         string         `json:"action"`
	TargetProject  string         `json:"target_project"`
	Result         string         `json:"result"`
	Detail         map[string]any `json:"detail,omitempty"`
}

type mountRecord struct {
	ID             string `json:"id"`
	SubDigest      string `json:"sub_digest"`
	ComposeProject string `json:"compose_project"`
	GrantID        string `json:"grant_id"`
	Slot           string `json:"slot"` // ro1, ro2, rw1, rw2
	Label          string `json:"label"`
	TargetKind     string `json:"target_kind"`
	HostPath       string `json:"host_path"`
	Mode           string `json:"mode"` // ro, rw
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type previewRecord struct {
	ID             string               `json:"id"`
	OwnerSubDigest string               `json:"owner_sub_digest"`
	OwnerUsername  string               `json:"owner_username"`
	ComposeProject string               `json:"compose_project"`
	PreviewHost    string               `json:"preview_host"`
	Port           int                  `json:"port"`
	Title          string               `json:"title"`
	Enabled        bool                 `json:"enabled"`
	Shares         []previewShareRecord `json:"shares"`
	CreatedAt      string               `json:"created_at"`
	UpdatedAt      string               `json:"updated_at"`
}

func (p previewRecord) dnsName() string {
	h, _, err := net.SplitHostPort(p.PreviewHost)
	if err != nil {
		return p.PreviewHost
	}
	return h
}

type previewShareRecord struct {
	PreviewID     string `json:"preview_id"`
	GuestSub      string `json:"guest_sub"`
	GuestUsername string `json:"guest_username"`
	CreatedAt     string `json:"created_at"`
}

type collaborationRecord struct {
	ID             string `json:"id"`
	OwnerSubDigest string `json:"owner_sub_digest"`
	OwnerUsername  string `json:"owner_username"`
	ComposeProject string `json:"compose_project"`
	RoamHost       string `json:"roam_host"`
	GuestSub       string `json:"guest_sub"`
	GuestUsername  string `json:"guest_username"`
	Role           string `json:"role"`      // "viewer", "participant", "editor"
	AllowSSH       bool   `json:"allow_ssh"` // default false
	Status         string `json:"status"`    // "active", "revoked"
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

func digestSub(sub string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(sub)))
}

func deriveUserHost(defaultHost, subDigest string) (string, error) {
	name, port, err := net.SplitHostPort(defaultHost)
	if err != nil || name == "" || port == "" {
		return "", fmt.Errorf("invalid default ROAM_HOST %q", defaultHost)
	}
	short := subDigest[:8]
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, "-roam.local") {
		prefix := strings.TrimSuffix(lower, "-roam.local")
		if prefix == "" {
			prefix = "vi"
		}
		if len(prefix) > 40 {
			prefix = prefix[:40]
		}
		return net.JoinHostPort(fmt.Sprintf("%s-%s-roam.local", prefix, short), port), nil
	}
	if strings.HasSuffix(lower, ".local") {
		prefix := strings.TrimSuffix(lower, ".local")
		if len(prefix) > 40 {
			prefix = prefix[:40]
		}
		return net.JoinHostPort(fmt.Sprintf("%s-%s.local", prefix, short), port), nil
	}
	if idx := strings.IndexByte(lower, '.'); idx > 0 {
		return net.JoinHostPort("p-"+short+lower[idx:], port), nil
	}
	return "", fmt.Errorf("unsupported ROAM_HOST format %q", defaultHost)
}

func derivePreviewHost(defaultHost, subDigest string) (string, error) {
	name, port, err := net.SplitHostPort(defaultHost)
	if err != nil || name == "" || port == "" {
		return "", fmt.Errorf("invalid default ROAM_HOST %q", defaultHost)
	}
	short := subDigest[:8]
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, "-roam.local") {
		prefix := strings.TrimSuffix(lower, "-roam.local")
		if prefix == "" {
			prefix = "vi"
		}
		if len(prefix) > 36 {
			prefix = prefix[:36]
		}
		return net.JoinHostPort(fmt.Sprintf("%s-%s-preview.local", prefix, short), port), nil
	}
	if strings.HasSuffix(lower, ".local") {
		prefix := strings.TrimSuffix(lower, ".local")
		if len(prefix) > 36 {
			prefix = prefix[:36]
		}
		return net.JoinHostPort(fmt.Sprintf("%s-%s-preview.local", prefix, short), port), nil
	}
	if idx := strings.IndexByte(lower, '.'); idx > 0 {
		return net.JoinHostPort("pv-"+short+lower[idx:], port), nil
	}
	return "", fmt.Errorf("unsupported ROAM_HOST format %q", defaultHost)
}

// Fail closed if persistent storage is missing or read-only.
func verifyStorageDir(dir string) error {
	if dir == "" {
		return errors.New("state directory is not configured")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("state directory unavailable: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("state path %q is not a directory", dir)
	}
	probe, err := os.CreateTemp(dir, ".storage-check-*")
	if err != nil {
		return fmt.Errorf("state directory not writable: %w", err)
	}
	name := probe.Name()
	if _, err := probe.WriteString("ok"); err != nil {
		probe.Close()
		os.Remove(name)
		return fmt.Errorf("state directory write failed: %w", err)
	}
	if err := probe.Sync(); err != nil {
		probe.Close()
		os.Remove(name)
		return fmt.Errorf("state directory sync failed: %w", err)
	}
	if err := probe.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("state directory close failed: %w", err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("state directory cleanup failed: %w", err)
	}
	return nil
}

type instanceStore struct {
	db *sql.DB
}

func openStore(stateDir string) (*instanceStore, error) {
	if err := verifyStorageDir(stateDir); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(stateDir, "gateway.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	var check string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		db.Close()
		return nil, fmt.Errorf("sqlite integrity check failed: %q err=%v", check, err)
	}
	const schema = `
CREATE TABLE IF NOT EXISTS instances (
	sub_digest TEXT PRIMARY KEY,
	owner_username TEXT NOT NULL DEFAULT '',
	compose_project TEXT NOT NULL UNIQUE,
	roam_host TEXT NOT NULL UNIQUE,
	bridge_mode TEXT NOT NULL,
	status TEXT NOT NULL,
	image_version TEXT NOT NULL DEFAULT '',
	cpu_limit REAL NOT NULL DEFAULT 2,
	mem_limit_mb INTEGER NOT NULL DEFAULT 3072,
	pids_limit INTEGER NOT NULL DEFAULT 256,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_instances_roam_host ON instances(roam_host);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	actor_sub_digest TEXT NOT NULL,
	actor_username TEXT NOT NULL DEFAULT '',
	actor_role TEXT NOT NULL,
	action TEXT NOT NULL,
	target_project TEXT NOT NULL DEFAULT '',
	result TEXT NOT NULL,
	detail_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_ts ON audit_logs(ts);
CREATE INDEX IF NOT EXISTS idx_audit_logs_action ON audit_logs(action);
CREATE INDEX IF NOT EXISTS idx_audit_logs_target ON audit_logs(target_project);

CREATE TABLE IF NOT EXISTS instance_mounts (
	id TEXT PRIMARY KEY,
	sub_digest TEXT NOT NULL,
	compose_project TEXT NOT NULL,
	grant_id TEXT NOT NULL,
	slot TEXT NOT NULL,
	label TEXT NOT NULL,
	target_kind TEXT NOT NULL,
	host_path TEXT NOT NULL,
	mode TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(compose_project, slot),
	UNIQUE(compose_project, grant_id)
);
CREATE INDEX IF NOT EXISTS idx_mounts_project ON instance_mounts(compose_project);

CREATE TABLE IF NOT EXISTS previews (
	id TEXT PRIMARY KEY,
	owner_sub_digest TEXT NOT NULL,
	owner_username TEXT NOT NULL DEFAULT '',
	compose_project TEXT NOT NULL,
	preview_host TEXT NOT NULL,
	port INTEGER NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(compose_project, port)
);
CREATE INDEX IF NOT EXISTS idx_previews_host ON previews(preview_host);
CREATE INDEX IF NOT EXISTS idx_previews_owner ON previews(owner_sub_digest);

CREATE TABLE IF NOT EXISTS preview_shares (
	preview_id TEXT NOT NULL,
	guest_sub TEXT NOT NULL DEFAULT '',
	guest_username TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY(preview_id, guest_username),
	FOREIGN KEY(preview_id) REFERENCES previews(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS collaborations (
	id TEXT PRIMARY KEY,
	owner_sub_digest TEXT NOT NULL,
	owner_username TEXT NOT NULL DEFAULT '',
	compose_project TEXT NOT NULL,
	roam_host TEXT NOT NULL,
	guest_sub TEXT NOT NULL DEFAULT '',
	guest_username TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'viewer',
	allow_ssh INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'active',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(compose_project, guest_username)
);
CREATE INDEX IF NOT EXISTS idx_collab_owner ON collaborations(owner_sub_digest);
CREATE INDEX IF NOT EXISTS idx_collab_project ON collaborations(compose_project);
`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	s := &instanceStore{db: db}
	// Idempotent column migrations for databases created prior to p0.15.
	migrations := []struct {
		col string
		ddl string
	}{
		{"owner_username", "ALTER TABLE instances ADD COLUMN owner_username TEXT NOT NULL DEFAULT ''"},
		{"cpu_limit", "ALTER TABLE instances ADD COLUMN cpu_limit REAL NOT NULL DEFAULT 2"},
		{"mem_limit_mb", "ALTER TABLE instances ADD COLUMN mem_limit_mb INTEGER NOT NULL DEFAULT 3072"},
		{"pids_limit", "ALTER TABLE instances ADD COLUMN pids_limit INTEGER NOT NULL DEFAULT 256"},
	}
	for _, m := range migrations {
		if err := s.ensureColumn("instances", m.col, m.ddl); err != nil {
			db.Close()
			return nil, fmt.Errorf("migrate instances.%s: %w", m.col, err)
		}
	}
	return s, nil
}

func (s *instanceStore) ensureColumn(table, col, ddl string) error {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if strings.EqualFold(name, col) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.db.Exec(ddl)
	return err
}

func (s *instanceStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

const instanceSelectCols = `sub_digest, owner_username, compose_project, roam_host, bridge_mode, status, image_version, cpu_limit, mem_limit_mb, pids_limit, created_at, updated_at`

func scanInstance(scan func(dest ...any) error) (instanceRecord, error) {
	var rec instanceRecord
	err := scan(
		&rec.SubDigest, &rec.OwnerUsername, &rec.ComposeProject, &rec.RoamHost,
		&rec.BridgeMode, &rec.Status, &rec.ImageVersion,
		&rec.CPULimit, &rec.MemLimitMB, &rec.PidsLimit,
		&rec.CreatedAt, &rec.UpdatedAt,
	)
	return rec, err
}

func (s *instanceStore) seedLegacyOwner(ownerDigest, legacyHost string) error {
	if len(ownerDigest) != 64 || legacyHost == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	project := "vr-" + ownerDigest[:24]
	if _, err := s.db.Exec(
		`INSERT OR IGNORE INTO instances (sub_digest, owner_username, compose_project, roam_host, bridge_mode, status, image_version, cpu_limit, mem_limit_mb, pids_limit, created_at, updated_at)
		 VALUES (?, '', ?, ?, 'project', 'active', '', ?, ?, ?, ?, ?)`,
		ownerDigest, project, legacyHost, defaultCPULimit, defaultMemLimitMB, defaultPidsLimit, now, now,
	); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE instances SET bridge_mode = 'project', updated_at = ? WHERE sub_digest = ? AND bridge_mode = 'legacy'`, now, ownerDigest)
	return err
}

func (s *instanceStore) getBySubDigest(subDigest string) (instanceRecord, bool, error) {
	rec, err := scanInstance(s.db.QueryRow(
		`SELECT `+instanceSelectCols+` FROM instances WHERE sub_digest = ?`, subDigest,
	).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, false, nil
	}
	return rec, err == nil, err
}

func (s *instanceStore) getByProject(project string) (instanceRecord, bool, error) {
	rec, err := scanInstance(s.db.QueryRow(
		`SELECT `+instanceSelectCols+` FROM instances WHERE compose_project = ?`, project,
	).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, false, nil
	}
	return rec, err == nil, err
}

func (s *instanceStore) getByHost(roamHost string) (instanceRecord, bool, error) {
	rec, err := scanInstance(s.db.QueryRow(
		`SELECT `+instanceSelectCols+` FROM instances WHERE lower(roam_host) = lower(?)`, roamHost,
	).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, false, nil
	}
	return rec, err == nil, err
}

func (s *instanceStore) getByDNS(dnsName string) (instanceRecord, bool, error) {
	rows, err := s.db.Query(`SELECT ` + instanceSelectCols + ` FROM instances`)
	if err != nil {
		return instanceRecord{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		rec, err := scanInstance(rows.Scan)
		if err != nil {
			return instanceRecord{}, false, err
		}
		if strings.EqualFold(rec.dnsName(), dnsName) {
			return rec, true, nil
		}
	}
	return instanceRecord{}, false, rows.Err()
}

// getBySubPrefix looks up a single instance by its 8-char lowercase hex sub_digest prefix.
// Fails closed if zero or more than one instance matches.
func (s *instanceStore) getBySubPrefix(hex8 string) (instanceRecord, bool, error) {
	if !remoteHex8Re.MatchString(hex8) {
		return instanceRecord{}, false, nil
	}
	rows, err := s.db.Query(
		`SELECT `+instanceSelectCols+` FROM instances WHERE substr(lower(sub_digest), 1, 8) = ? LIMIT 2`,
		strings.ToLower(hex8),
	)
	if err != nil {
		return instanceRecord{}, false, err
	}
	defer rows.Close()
	var matched instanceRecord
	count := 0
	for rows.Next() {
		rec, err := scanInstance(rows.Scan)
		if err != nil {
			return instanceRecord{}, false, err
		}
		matched = rec
		count++
	}
	if err := rows.Err(); err != nil {
		return instanceRecord{}, false, err
	}
	if count != 1 {
		return instanceRecord{}, false, nil
	}
	return matched, true, nil
}

func (s *instanceStore) hasPreviewByOwnerPrefix(hex8 string) bool {
	if !remoteHex8Re.MatchString(hex8) {
		return false
	}
	var cnt int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM previews WHERE enabled = 1 AND substr(lower(owner_sub_digest), 1, 8) = ?`,
		strings.ToLower(hex8),
	).Scan(&cnt)
	return err == nil && cnt > 0
}

func (s *instanceStore) listInstances() ([]instanceRecord, error) {
	rows, err := s.db.Query(`SELECT ` + instanceSelectCols + ` FROM instances ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []instanceRecord
	for rows.Next() {
		rec, err := scanInstance(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *instanceStore) allocateForUser(subDigest, defaultHost string) (instanceRecord, bool, error) {
	if rec, ok, err := s.getBySubDigest(subDigest); err != nil || ok {
		return rec, false, err
	}
	userHost, err := deriveUserHost(defaultHost, subDigest)
	if err != nil {
		return instanceRecord{}, false, err
	}
	project := "vr-" + subDigest[:24]
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		`INSERT OR IGNORE INTO instances (sub_digest, owner_username, compose_project, roam_host, bridge_mode, status, image_version, cpu_limit, mem_limit_mb, pids_limit, created_at, updated_at)
		 VALUES (?, '', ?, ?, 'project', 'provisioning', '', ?, ?, ?, ?, ?)`,
		subDigest, project, userHost, defaultCPULimit, defaultMemLimitMB, defaultPidsLimit, now, now,
	)
	if err != nil {
		return instanceRecord{}, false, err
	}
	n, _ := res.RowsAffected()
	rec, ok, err := s.getBySubDigest(subDigest)
	if err != nil || !ok {
		return rec, false, fmt.Errorf("failed to load allocated instance: %w", err)
	}
	return rec, n > 0, nil
}

func (s *instanceStore) setStatus(subDigest, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`UPDATE instances SET status = ?, updated_at = ? WHERE sub_digest = ?`, status, now, subDigest)
	return err
}

func (s *instanceStore) setOwnerUsername(subDigest, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`UPDATE instances SET owner_username = ?, updated_at = ? WHERE sub_digest = ? AND owner_username != ?`, username, now, subDigest, username)
	return err
}

func (s *instanceStore) updateLimits(project string, cpus float64, memMB, pids int) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		`UPDATE instances SET cpu_limit = ?, mem_limit_mb = ?, pids_limit = ?, updated_at = ? WHERE compose_project = ?`,
		cpus, memMB, pids, now, project,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *instanceStore) setImageVersion(project, version string) error {
	if version == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`UPDATE instances SET image_version = ?, updated_at = ? WHERE compose_project = ?`, version, now, project)
	return err
}

// ===== Audit Logs (30-day retention, strict redaction) =====

var forbiddenAuditKeys = map[string]bool{
	"token": true, "access_token": true, "refresh_token": true, "api_key": true,
	"secret": true, "password": true, "key": true, "private_key": true, "ssh_key": true,
	"cookie": true, "body": true, "content": true, "prompt": true, "message_body": true,
	"source_code": true, "terminal": true, "stdout": true, "stderr": true, "code_verifier": true,
}

func sanitizeAuditDetail(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" || forbiddenAuditKeys[lk] || strings.Contains(lk, "secret") || strings.Contains(lk, "token") || strings.Contains(lk, "password") || strings.Contains(lk, "private") {
			continue
		}
		switch val := v.(type) {
		case string:
			out[k] = redactText(val)
		case int, int64, float64, bool:
			out[k] = val
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *instanceStore) recordAuditAt(ts time.Time, actorSubDigest, actorUsername, actorRole, action, targetProject, result string, detail map[string]any) error {
	if s == nil || s.db == nil {
		return nil
	}
	clean := sanitizeAuditDetail(detail)
	detailJSON := "{}"
	if len(clean) > 0 {
		if b, err := json.Marshal(clean); err == nil {
			detailJSON = string(b)
		}
	}
	_, err := s.db.Exec(
		`INSERT INTO audit_logs (ts, actor_sub_digest, actor_username, actor_role, action, target_project, result, detail_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ts.UTC().Format(time.RFC3339Nano), actorSubDigest, strings.TrimSpace(actorUsername), actorRole, action, targetProject, result, detailJSON,
	)
	return err
}

func (s *instanceStore) recordAudit(actorSubDigest, actorUsername, actorRole, action, targetProject, result string, detail map[string]any) {
	if err := s.recordAuditAt(time.Now().UTC(), actorSubDigest, actorUsername, actorRole, action, targetProject, result, detail); err != nil {
		gwSysLog.add("warn", "audit", "record audit %s failed: %v", action, err)
	}
}

func (s *instanceStore) listAuditLogs(action, targetProject string, limit int) ([]auditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var conds []string
	var args []any
	if action != "" {
		conds = append(conds, "action = ?")
		args = append(args, action)
	}
	if targetProject != "" {
		conds = append(conds, "target_project = ?")
		args = append(args, targetProject)
	}
	q := `SELECT id, ts, actor_sub_digest, actor_username, actor_role, action, target_project, result, detail_json FROM audit_logs`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]auditEntry, 0)
	for rows.Next() {
		var e auditEntry
		var detailJSON string
		if err := rows.Scan(&e.ID, &e.Timestamp, &e.ActorSubDigest, &e.ActorUsername, &e.ActorRole, &e.Action, &e.TargetProject, &e.Result, &detailJSON); err != nil {
			return nil, err
		}
		if detailJSON != "" && detailJSON != "{}" {
			_ = json.Unmarshal([]byte(detailJSON), &e.Detail)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *instanceStore) pruneAuditLogs(now time.Time, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = auditRetentionDays
	}
	cutoff := now.UTC().Add(-time.Duration(retentionDays) * 24 * time.Hour).Format(time.RFC3339Nano)
	res, err := s.db.Exec(`DELETE FROM audit_logs WHERE ts < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ===== External Directory Mounts (ADR-0005) =====

func (s *instanceStore) listMounts(project string) ([]mountRecord, error) {
	rows, err := s.db.Query(
		`SELECT id, sub_digest, compose_project, grant_id, slot, label, target_kind, host_path, mode, created_at, updated_at
		 FROM instance_mounts WHERE compose_project = ? ORDER BY slot ASC`, project,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]mountRecord, 0)
	for rows.Next() {
		var m mountRecord
		if err := rows.Scan(&m.ID, &m.SubDigest, &m.ComposeProject, &m.GrantID, &m.Slot, &m.Label, &m.TargetKind, &m.HostPath, &m.Mode, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *instanceStore) upsertMount(m mountRecord) (mountRecord, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if m.ID == "" {
		m.ID = "mnt_" + strings.ToLower(rand.Text()[:12])
	}
	m.CreatedAt = now
	m.UpdatedAt = now
	_, err := s.db.Exec(
		`INSERT INTO instance_mounts (id, sub_digest, compose_project, grant_id, slot, label, target_kind, host_path, mode, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(compose_project, grant_id) DO UPDATE SET
		   slot = excluded.slot,
		   label = excluded.label,
		   host_path = excluded.host_path,
		   mode = excluded.mode,
		   updated_at = excluded.updated_at`,
		m.ID, m.SubDigest, m.ComposeProject, m.GrantID, m.Slot, m.Label, m.TargetKind, m.HostPath, m.Mode, m.CreatedAt, m.UpdatedAt,
	)
	return m, err
}

func (s *instanceStore) deleteMount(project, grantID string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM instance_mounts WHERE compose_project = ? AND grant_id = ?`, project, grantID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ===== Previews & Preview Shares (ADR-0011, ADR-0013) =====

func (s *instanceStore) upsertPreview(ownerSubDigest, ownerUsername, project, previewHost string, port int, title string) (previewRecord, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	id := "pv_" + strings.ToLower(rand.Text()[:12])
	_, err := s.db.Exec(
		`INSERT INTO previews (id, owner_sub_digest, owner_username, compose_project, preview_host, port, title, enabled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
		 ON CONFLICT(compose_project, port) DO UPDATE SET
		   title = excluded.title,
		   enabled = 1,
		   updated_at = excluded.updated_at`,
		id, ownerSubDigest, ownerUsername, project, previewHost, port, title, now, now,
	)
	if err != nil {
		return previewRecord{}, err
	}
	var gotID string
	if err := s.db.QueryRow(`SELECT id FROM previews WHERE compose_project = ? AND port = ?`, project, port).Scan(&gotID); err != nil {
		return previewRecord{}, err
	}
	rec, ok, err := s.getPreview(gotID)
	if err != nil || !ok {
		return previewRecord{}, fmt.Errorf("reload preview: %w", err)
	}
	return rec, nil
}

func (s *instanceStore) getPreview(id string) (previewRecord, bool, error) {
	var rec previewRecord
	var enabled int
	err := s.db.QueryRow(
		`SELECT id, owner_sub_digest, owner_username, compose_project, preview_host, port, title, enabled, created_at, updated_at
		 FROM previews WHERE id = ?`, id,
	).Scan(&rec.ID, &rec.OwnerSubDigest, &rec.OwnerUsername, &rec.ComposeProject, &rec.PreviewHost, &rec.Port, &rec.Title, &enabled, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, false, nil
	}
	if err != nil {
		return rec, false, err
	}
	rec.Enabled = enabled != 0
	shares, err := s.listPreviewShares(rec.ID)
	if err != nil {
		return rec, false, err
	}
	rec.Shares = shares
	return rec, true, nil
}

func (s *instanceStore) getPreviewByHost(previewHost string) (previewRecord, bool, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM previews WHERE lower(preview_host) = lower(?) AND enabled = 1 ORDER BY updated_at DESC LIMIT 1`, previewHost).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return previewRecord{}, false, nil
	}
	if err != nil {
		return previewRecord{}, false, err
	}
	return s.getPreview(id)
}

func (s *instanceStore) hasPreviewDNS(dnsName string) bool {
	rows, err := s.db.Query(`SELECT DISTINCT preview_host FROM previews WHERE enabled = 1`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil {
			hostOnly, _, err := net.SplitHostPort(h)
			if err != nil {
				hostOnly = h
			}
			if strings.EqualFold(hostOnly, dnsName) {
				return true
			}
		}
	}
	return false
}

func (s *instanceStore) listPreviewsByOwner(ownerSubDigest string) ([]previewRecord, error) {
	rows, err := s.db.Query(`SELECT id FROM previews WHERE owner_sub_digest = ? ORDER BY created_at DESC`, ownerSubDigest)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]previewRecord, 0, len(ids))
	for _, id := range ids {
		if rec, ok, err := s.getPreview(id); err == nil && ok {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (s *instanceStore) listSharedPreviewsForUser(guestSub, guestUsername string) ([]previewRecord, error) {
	rows, err := s.db.Query(
		`SELECT DISTINCT p.id FROM previews p
		 INNER JOIN preview_shares ps ON ps.preview_id = p.id
		 WHERE p.enabled = 1 AND ((ps.guest_sub != '' AND ps.guest_sub = ?) OR (ps.guest_sub = '' AND lower(ps.guest_username) = lower(?)))`,
		guestSub, guestUsername,
	)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]previewRecord, 0, len(ids))
	for _, id := range ids {
		if rec, ok, err := s.getPreview(id); err == nil && ok {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (s *instanceStore) deletePreview(ownerSubDigest, previewID string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM previews WHERE id = ? AND owner_sub_digest = ?`, previewID, ownerSubDigest)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *instanceStore) listPreviewShares(previewID string) ([]previewShareRecord, error) {
	rows, err := s.db.Query(`SELECT preview_id, guest_sub, guest_username, created_at FROM preview_shares WHERE preview_id = ? ORDER BY created_at ASC`, previewID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]previewShareRecord, 0)
	for rows.Next() {
		var r previewShareRecord
		if err := rows.Scan(&r.PreviewID, &r.GuestSub, &r.GuestUsername, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *instanceStore) addPreviewShare(previewID, guestSub, guestUsername string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO preview_shares (preview_id, guest_sub, guest_username, created_at) VALUES (?, ?, ?, ?)`,
		previewID, guestSub, strings.TrimSpace(guestUsername), now,
	)
	return err
}

func (s *instanceStore) removePreviewShare(previewID, guestUsername string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM preview_shares WHERE preview_id = ? AND lower(guest_username) = lower(?)`, previewID, strings.TrimSpace(guestUsername))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Check preview access and bind guest_sub on first match by username to prevent same-name hijacking.
func (s *instanceStore) checkPreviewAccess(previewID, userSub, username string) (previewRecord, bool, error) {
	rec, ok, err := s.getPreview(previewID)
	if err != nil || !ok || !rec.Enabled {
		return rec, false, err
	}
	if digestSub(userSub) == rec.OwnerSubDigest {
		return rec, true, nil
	}
	for _, sh := range rec.Shares {
		if sh.GuestSub != "" && sh.GuestSub == userSub {
			return rec, true, nil
		}
		if sh.GuestSub == "" && username != "" && strings.EqualFold(sh.GuestUsername, username) {
			_, _ = s.db.Exec(`UPDATE preview_shares SET guest_sub = ? WHERE preview_id = ? AND lower(guest_username) = lower(?) AND guest_sub = ''`, userSub, previewID, sh.GuestUsername)
			return rec, true, nil
		}
	}
	return rec, false, nil
}

// ===== Workspace Collaborations (ADR-0013, ADR-0014) =====

func (s *instanceStore) upsertCollaboration(c collaborationRecord) (collaborationRecord, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if c.ID == "" {
		c.ID = "col_" + strings.ToLower(rand.Text()[:12])
	}
	if c.Role == "" {
		c.Role = "viewer"
	}
	allowSSH := 0
	if c.AllowSSH {
		allowSSH = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO collaborations (id, owner_sub_digest, owner_username, compose_project, roam_host, guest_sub, guest_username, role, allow_ssh, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)
		 ON CONFLICT(compose_project, guest_username) DO UPDATE SET
		   role = excluded.role,
		   allow_ssh = excluded.allow_ssh,
		   status = 'active',
		   guest_sub = CASE WHEN excluded.guest_sub != '' THEN excluded.guest_sub ELSE collaborations.guest_sub END,
		   updated_at = excluded.updated_at`,
		c.ID, c.OwnerSubDigest, c.OwnerUsername, c.ComposeProject, c.RoamHost, c.GuestSub, strings.TrimSpace(c.GuestUsername), c.Role, allowSSH, now, now,
	)
	if err != nil {
		return collaborationRecord{}, err
	}
	var gotID string
	if err := s.db.QueryRow(`SELECT id FROM collaborations WHERE compose_project = ? AND lower(guest_username) = lower(?)`, c.ComposeProject, strings.TrimSpace(c.GuestUsername)).Scan(&gotID); err != nil {
		return collaborationRecord{}, err
	}
	rec, ok, err := s.getCollaboration(gotID)
	if err != nil || !ok {
		return collaborationRecord{}, fmt.Errorf("reload collaboration: %w", err)
	}
	return rec, nil
}

func scanCollaboration(scan func(dest ...any) error) (collaborationRecord, error) {
	var c collaborationRecord
	var allowSSH int
	err := scan(&c.ID, &c.OwnerSubDigest, &c.OwnerUsername, &c.ComposeProject, &c.RoamHost, &c.GuestSub, &c.GuestUsername, &c.Role, &allowSSH, &c.Status, &c.CreatedAt, &c.UpdatedAt)
	c.AllowSSH = allowSSH != 0
	return c, err
}

func (s *instanceStore) getCollaboration(id string) (collaborationRecord, bool, error) {
	c, err := scanCollaboration(s.db.QueryRow(
		`SELECT id, owner_sub_digest, owner_username, compose_project, roam_host, guest_sub, guest_username, role, allow_ssh, status, created_at, updated_at
		 FROM collaborations WHERE id = ?`, id,
	).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

func (s *instanceStore) listCollaborationsByOwner(ownerSubDigest string) ([]collaborationRecord, error) {
	rows, err := s.db.Query(
		`SELECT id, owner_sub_digest, owner_username, compose_project, roam_host, guest_sub, guest_username, role, allow_ssh, status, created_at, updated_at
		 FROM collaborations WHERE owner_sub_digest = ? ORDER BY created_at DESC`, ownerSubDigest,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]collaborationRecord, 0)
	for rows.Next() {
		c, err := scanCollaboration(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *instanceStore) listCollaborationsForGuest(guestSub, guestUsername string) ([]collaborationRecord, error) {
	rows, err := s.db.Query(
		`SELECT id, owner_sub_digest, owner_username, compose_project, roam_host, guest_sub, guest_username, role, allow_ssh, status, created_at, updated_at
		 FROM collaborations WHERE status = 'active' AND ((guest_sub != '' AND guest_sub = ?) OR (guest_sub = '' AND lower(guest_username) = lower(?)))
		 ORDER BY created_at DESC`, guestSub, guestUsername,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]collaborationRecord, 0)
	for rows.Next() {
		c, err := scanCollaboration(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *instanceStore) updateCollaboration(ownerSubDigest, id, role string, allowSSH bool) (collaborationRecord, bool, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	sshFlag := 0
	if allowSSH {
		sshFlag = 1
	}
	res, err := s.db.Exec(
		`UPDATE collaborations SET role = ?, allow_ssh = ?, updated_at = ? WHERE id = ? AND owner_sub_digest = ? AND status = 'active'`,
		role, sshFlag, now, id, ownerSubDigest,
	)
	if err != nil {
		return collaborationRecord{}, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return collaborationRecord{}, false, nil
	}
	return s.getCollaboration(id)
}

func (s *instanceStore) revokeCollaboration(ownerSubDigest, id string) (collaborationRecord, bool, error) {
	rec, ok, err := s.getCollaboration(id)
	if err != nil || !ok || rec.OwnerSubDigest != ownerSubDigest {
		return rec, false, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.Exec(`UPDATE collaborations SET status = 'revoked', updated_at = ? WHERE id = ? AND owner_sub_digest = ?`, now, id, ownerSubDigest)
	if err != nil {
		return rec, false, err
	}
	rec.Status = "revoked"
	rec.UpdatedAt = now
	return rec, true, nil
}

func (s *instanceStore) checkCollaborationAccess(id, userSub, username string) (collaborationRecord, bool, error) {
	rec, ok, err := s.getCollaboration(id)
	if err != nil || !ok || rec.Status != "active" {
		return rec, false, err
	}
	if rec.GuestSub != "" && rec.GuestSub == userSub {
		return rec, true, nil
	}
	if rec.GuestSub == "" && username != "" && strings.EqualFold(rec.GuestUsername, username) {
		_, _ = s.db.Exec(`UPDATE collaborations SET guest_sub = ? WHERE id = ? AND guest_sub = ''`, userSub, id)
		rec.GuestSub = userSub
		return rec, true, nil
	}
	return rec, false, nil
}

// Returns true if the project has any active collaboration where SSH is NOT explicitly allowed.
func (s *instanceStore) shouldRestrictSSH(project string) (bool, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM collaborations WHERE compose_project = ? AND status = 'active' AND allow_ssh = 0`, project).Scan(&count)
	return count > 0, err
}
