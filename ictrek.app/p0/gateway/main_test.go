package main

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOneUse(t *testing.T) {
	v := vault{items: make(map[string]grant)}
	id := v.put("session", time.Minute)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			if v.get(id, true) != "" {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || v.get(v.put("expired", -time.Second), false) != "" {
		t.Fatal("ticket reuse or expiry")
	}
}
func TestInstanceBoundary(t *testing.T) {
	native := "Bearer " + strings.Repeat("a", 16) + "." + strings.Repeat("b", 43)
	for _, value := range []string{native, "Bearer header.payload.signature", "Basic test"} {
		r := httptest.NewRequest("GET", "https://pilot/", nil)
		r.Header.Set("Authorization", value)
		r.AddCookie(&http.Cookie{Name: gate, Value: "private"})
		out := r.Clone(r.Context())
		proxy.Rewrite(&httputil.ProxyRequest{In: r, Out: out})
		if (out.Header.Get("Authorization") != "") != (value == native) || out.Header.Get("Cookie") != "" {
			t.Fatal("credential boundary")
		}
	}
}
func TestDenied(t *testing.T) {
	for _, path := range []string{"/", "/chord", "/sw.js", "/_pilot/start"} {
		r := httptest.NewRequest("GET", "https://pilot"+path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		workspace(w, r)
		if w.Code != 401 && w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestIndependentGrants(t *testing.T) {
	v := vault{items: make(map[string]grant)}
	a, b := v.put("one", time.Minute), v.put("two", time.Minute)
	r := httptest.NewRequest("GET", "https://pilot/", nil)
	r.AddCookie(&http.Cookie{Name: gate + "-one", Value: a})
	r.AddCookie(&http.Cookie{Name: gate + "-two", Value: b})
	if id, _ := v.active(r); id != b {
		t.Fatal("new grant missing")
	}
	v.get(b, true)
	if id, _ := v.active(r); id != a {
		t.Fatal("closing second window revoked first")
	}
	v.get(a, true)
	if _, token := v.active(r); token != "" {
		t.Fatal("all windows closed")
	}
}
