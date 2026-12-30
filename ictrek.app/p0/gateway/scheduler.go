// Only the VOS-origin toolbar can request a personal Key. Never return it to the page.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	schedulerLocksMu sync.Mutex
	schedulerLocks   = make(map[string]*sync.Mutex)
)
var uuidPattern = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")

func schedulerLockFor(key string) *sync.Mutex {
	schedulerLocksMu.Lock()
	defer schedulerLocksMu.Unlock()
	m := schedulerLocks[key]
	if m == nil {
		m = &sync.Mutex{}
		schedulerLocks[key] = m
	}
	return m
}

type bindingView struct {
	Available bool   `json:"available"`
	Status    string `json:"status"`
	Disabled  bool   `json:"disabled"`
	Bound     bool   `json:"bound"`
	Managed   string `json:"managed"`
	Expires   string `json:"expires"`
	Count     int    `json:"count"`
}

func schedulerAppState(token string) string {
	baseAPI := strings.TrimSuffix(strings.TrimRight(api, "/"), "/oauth2")
	if baseAPI == "" {
		return "unavailable"
	}
	req, err := http.NewRequest("GET", baseAPI+"/app/detail?app_id=com.ictrek.v-scheduler", nil)
	if err != nil {
		return "unavailable"
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := vos.Do(req)
	if err != nil {
		return "unavailable"
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "unavailable"
	}
	var detail struct {
		Code int `json:"code"`
		Data struct {
			State string `json:"state"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&detail) != nil {
		return "unavailable"
	}
	if detail.Code == 0 && detail.Data.State == "installed" {
		return "stopped"
	}
	if detail.Code == 10067 || (detail.Data.State != "" && detail.Data.State != "installed") {
		return "not_installed"
	}
	return "unavailable"
}

func instanceAction(inst instanceRecord, data map[string]string) (bindingView, error) {
	var state bindingView
	data["kind"] = "scheduler"
	body, _ := json.Marshal(data)
	client := controlClientFor(inst, 40*time.Second)
	res, err := client.Post("http://instance/scheduler", "application/json", bytes.NewReader(body))
	if err != nil {
		return state, err
	}
	defer res.Body.Close()
	var view struct {
		Bound, Disabled  bool
		Managed, Expires string
		Rows             []json.RawMessage
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&view) != nil {
		return state, fmt.Errorf("binding failed")
	}
	state.Bound = view.Bound
	state.Disabled = view.Disabled
	state.Count = len(view.Rows)
	if uuidPattern.MatchString(view.Managed) {
		state.Managed = view.Managed
	}
	if exp, err := time.Parse(time.RFC3339, view.Expires); err == nil {
		state.Expires = exp.Format(time.RFC3339)
	}
	return state, nil
}
func keyAction(token, method, path string, out interface{}) error {
	var payload io.Reader
	if method == "POST" {
		payload = strings.NewReader(`{"name":"Vi Roam","expires_in_days":90}`)
	}
	req, err := http.NewRequest(method, "http://v-router:8080/api/v1/api-keys"+path, payload)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := vos.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("scheduler rejected request")
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
	}
	return nil
}
func schedulerAuthorization(w http.ResponseWriter, r *http.Request) {
	if _, ok := resolvePortalOrigin(r); !ok {
		w.WriteHeader(403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	handle := r.PostFormValue("handle")
	l, _, _ := sessions.byHandleLease(handle)
	if l == nil || l.isGuest {
		w.WriteHeader(401)
		return
	}
	mu := schedulerLockFor(l.subDigest)
	mu.Lock()
	defer mu.Unlock()
	l, token, lifetime := sessions.currentLease(l.id)
	if l == nil || lifetime == nil {
		w.WriteHeader(401)
		return
	}
	info, ok := authorizedFor(token, l.sub)
	if !ok {
		if info.Disabled {
			handleAccountDisabled(l.subDigest, l.instance.ComposeProject)
		}
		w.WriteHeader(401)
		return
	}
	inst := l.instance
	state, err := instanceAction(inst, map[string]string{"action": "status"})
	if err != nil {
		w.WriteHeader(503)
		return
	}
	action := r.PostFormValue("action")
	if action != "status" {
		old := state.Managed
		if r.PostFormValue("id") != old || state.Bound && old == "" {
			w.WriteHeader(409)
			return
		}
		if old != "" {
			var list struct{ Keys []struct{ ID, Name string } }
			if keyAction(token, "GET", "", &list) != nil {
				w.WriteHeader(503)
				return
			}
			found := false
			for _, k := range list.Keys {
				if k.ID == old && k.Name == "Vi Roam" {
					found = true
				}
			}
			if !found {
				w.WriteHeader(409)
				return
			}
		}
		switch action {
		case "connect":
			var created struct {
				Secret string `json:"api_key"`
				Key    struct {
					ID      string
					Expires string `json:"expires_at"`
				}
			}
			if keyAction(token, "POST", "", &created) != nil || created.Secret == "" || !uuidPattern.MatchString(created.Key.ID) {
				w.WriteHeader(502)
				return
			}
			if lifetime.Err() != nil {
				keyAction(token, "DELETE", "/"+created.Key.ID, nil)
				w.WriteHeader(401)
				return
			}
			state, err = instanceAction(inst, map[string]string{"action": "bind", "key": created.Secret, "managed": created.Key.ID, "previous": old, "expires": created.Key.Expires})
			if err != nil {
				keyAction(token, "DELETE", "/"+created.Key.ID, nil)
				w.WriteHeader(502)
				return
			}
			if old != "" && keyAction(token, "DELETE", "/"+old, nil) != nil {
				w.WriteHeader(502)
				return
			}
			if store != nil {
				store.recordAudit(l.subDigest, info.Username, "owner", "model.bind", inst.ComposeProject, "ok", map[string]any{"managed_id": created.Key.ID})
			}
		case "revoke":
			if old == "" || keyAction(token, "DELETE", "/"+old, nil) != nil {
				w.WriteHeader(502)
				return
			}
			state, err = instanceAction(inst, map[string]string{"action": "unbind", "previous": old})
			if err != nil {
				w.WriteHeader(502)
				return
			}
			if store != nil {
				store.recordAudit(l.subDigest, info.Username, "owner", "model.revoke", inst.ComposeProject, "ok", map[string]any{"managed_id": old})
			}
		default:
			w.WriteHeader(400)
			return
		}
	}
	if action != "status" || keyAction(token, "GET", "", nil) == nil {
		state.Available = true
		state.Status = "ready"
	} else {
		state.Available = false
		state.Status = schedulerAppState(token)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(state)
}
