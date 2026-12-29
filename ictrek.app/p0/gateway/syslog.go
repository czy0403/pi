package main

import (
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
)

type sysLogEntry struct {
	Timestamp string `json:"ts"`
	Level     string `json:"level"`
	Component string `json:"component"`
	Message   string `json:"message"`
}

var (
	redactBearerRe  = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]+`)
	redactKVRe      = regexp.MustCompile(`(?i)\b(token|access_token|refresh_token|api_key|apikey|secret|password|passwd|cookie|set-cookie|ticket|code|code_verifier|authorization|private_key)\b\s*[:=]\s*[^\s,;"]+`)
	redactPEMRe     = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----.*?-----END [A-Z0-9 ]+-----`)
	redactQueryRe   = regexp.MustCompile(`(\?|&)(token|ticket|code|key|secret)=[^&\s]+`)
)

func redactText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = redactPEMRe.ReplaceAllString(s, "[REDACTED_PEM]")
	s = redactBearerRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = redactKVRe.ReplaceAllString(s, "${1}=[REDACTED]")
	s = redactQueryRe.ReplaceAllString(s, "${1}${2}=[REDACTED]")
	if len(s) > 400 {
		s = s[:400] + "..."
	}
	return s
}

type sysLogRing struct {
	mu      sync.Mutex
	max     int
	entries []sysLogEntry
}

var gwSysLog = &sysLogRing{max: 500}

func (r *sysLogRing) add(level, component, format string, args ...any) {
	msg := redactText(fmt.Sprintf(format, args...))
	if msg == "" {
		return
	}
	entry := sysLogEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Level:     level,
		Component: component,
		Message:   msg,
	}
	r.mu.Lock()
	if len(r.entries) >= r.max {
		copy(r.entries, r.entries[1:])
		r.entries[len(r.entries)-1] = entry
	} else {
		r.entries = append(r.entries, entry)
	}
	r.mu.Unlock()
	log.Printf("[%s][%s] %s", level, component, msg)
}

func (r *sysLogRing) recent(limit int) []sysLogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit > len(r.entries) {
		limit = len(r.entries)
	}
	start := len(r.entries) - limit
	out := make([]sysLogEntry, limit)
	for i := 0; i < limit; i++ {
		// newest first
		out[i] = r.entries[len(r.entries)-1-i]
	}
	_ = start
	return out
}
