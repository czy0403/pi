package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type instanceRecord struct {
	SubDigest      string
	ComposeProject string
	RoamHost       string
	BridgeMode     string // "legacy" (/bridge/run) or "project" (/instances/<compose_project>/run)
	Status         string // "active", "provisioning", "disabled"
	ImageVersion   string
	CreatedAt      string
	UpdatedAt      string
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
	// Controlled multi-label domain: replace first label with p-<short>.
	if idx := strings.IndexByte(lower, '.'); idx > 0 {
		return net.JoinHostPort("p-"+short+lower[idx:], port), nil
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
	compose_project TEXT NOT NULL UNIQUE,
	roam_host TEXT NOT NULL UNIQUE,
	bridge_mode TEXT NOT NULL,
	status TEXT NOT NULL,
	image_version TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_instances_roam_host ON instances(roam_host);
`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	return &instanceStore{db: db}, nil
}

func (s *instanceStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *instanceStore) seedLegacyOwner(ownerDigest, legacyHost string) error {
	if len(ownerDigest) != 64 || legacyHost == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	project := "vr-" + ownerDigest[:24]
	if _, err := s.db.Exec(
		`INSERT OR IGNORE INTO instances (sub_digest, compose_project, roam_host, bridge_mode, status, image_version, created_at, updated_at)
		 VALUES (?, ?, ?, 'project', 'active', '', ?, ?)`,
		ownerDigest, project, legacyHost, now, now,
	); err != nil {
		return err
	}
	// Migrate any earlier pilot row from legacy named volume to per-instance project dir.
	_, err := s.db.Exec(`UPDATE instances SET bridge_mode = 'project', updated_at = ? WHERE sub_digest = ? AND bridge_mode = 'legacy'`, now, ownerDigest)
	return err
}

func (s *instanceStore) getBySubDigest(subDigest string) (instanceRecord, bool, error) {
	var rec instanceRecord
	err := s.db.QueryRow(
		`SELECT sub_digest, compose_project, roam_host, bridge_mode, status, image_version, created_at, updated_at
		 FROM instances WHERE sub_digest = ?`, subDigest,
	).Scan(&rec.SubDigest, &rec.ComposeProject, &rec.RoamHost, &rec.BridgeMode, &rec.Status, &rec.ImageVersion, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, false, nil
	}
	return rec, err == nil, err
}

func (s *instanceStore) getByHost(roamHost string) (instanceRecord, bool, error) {
	var rec instanceRecord
	err := s.db.QueryRow(
		`SELECT sub_digest, compose_project, roam_host, bridge_mode, status, image_version, created_at, updated_at
		 FROM instances WHERE lower(roam_host) = lower(?)`, roamHost,
	).Scan(&rec.SubDigest, &rec.ComposeProject, &rec.RoamHost, &rec.BridgeMode, &rec.Status, &rec.ImageVersion, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, false, nil
	}
	return rec, err == nil, err
}

func (s *instanceStore) getByDNS(dnsName string) (instanceRecord, bool, error) {
	rows, err := s.db.Query(
		`SELECT sub_digest, compose_project, roam_host, bridge_mode, status, image_version, created_at, updated_at FROM instances`,
	)
	if err != nil {
		return instanceRecord{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var rec instanceRecord
		if err := rows.Scan(&rec.SubDigest, &rec.ComposeProject, &rec.RoamHost, &rec.BridgeMode, &rec.Status, &rec.ImageVersion, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return instanceRecord{}, false, err
		}
		if strings.EqualFold(rec.dnsName(), dnsName) {
			return rec, true, nil
		}
	}
	return instanceRecord{}, false, rows.Err()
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
		`INSERT OR IGNORE INTO instances (sub_digest, compose_project, roam_host, bridge_mode, status, image_version, created_at, updated_at)
		 VALUES (?, ?, ?, 'project', 'provisioning', '', ?, ?)`,
		subDigest, project, userHost, now, now,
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
