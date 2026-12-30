package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKeyRequestsRequirePortalLease(t *testing.T) {
	origPlatform := platform
	platform = "https://192.168.1.35:1180"
	defer func() { platform = origPlatform }()
	for _, tc := range []struct {
		origin string
		status int
	}{{"https://wrong.invalid", 403}, {platform, 401}} {
		r := httptest.NewRequest(http.MethodPost, base+"scheduler", strings.NewReader("action=connect&handle=expired"))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		portal(w, r)
		if w.Code != tc.status || w.Body.Len() != 0 {
			t.Fatalf("unexpected response %d", w.Code)
		}
	}
}

func TestSchedulerAppStateDistinguishesStoppedAndNotInstalled(t *testing.T) {
	origAPI := api
	origClient := vos
	defer func() {
		api = origAPI
		vos = origClient
	}()

	var body string
	var status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1000/app/detail" || r.URL.Query().Get("app_id") != "com.ictrek.v-scheduler" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	api = srv.URL + "/v1000/oauth2"
	vos = srv.Client()

	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{200, `{"code":0,"data":{"state":"installed"}}`, "stopped"},
		{200, `{"code":10067,"msg":"应用未安装"}`, "not_installed"},
		{200, `{"code":0,"data":{"state":"uninstalled"}}`, "not_installed"},
		{403, `{"code":403}`, "unavailable"},
	} {
		status = tc.status
		body = tc.body
		if got := schedulerAppState("tok"); got != tc.want {
			t.Fatalf("body=%s: got %q, want %q", tc.body, got, tc.want)
		}
	}
}
