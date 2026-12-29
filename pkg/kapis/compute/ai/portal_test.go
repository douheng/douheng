package ai

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPortalExchange(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("session leaked")
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	host := "dev-1.studio.example.com"
	target, _ := url.Parse(server.URL)
	key := []byte(nonce())
	h := portal(host, key, target)
	open := func(ticket string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "https://"+host+"/_ps/open", strings.NewReader(url.Values{"ticket": {ticket}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	payload := strconv.FormatInt(time.Now().Unix()+45, 10) + "." + nonce()
	ticket := payload + "." + signature(key, host, payload)
	if open(ticket+"x").Code != 403 {
		t.Fatal("invalid ticket accepted")
	}
	w := open(ticket)
	if w.Code != 303 || open(ticket).Code != 403 {
		t.Fatal("expected a single exchange")
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly {
		t.Fatal("cookie flags")
	}
	for _, test := range []struct {
		cookie   bool
		origin   string
		expected int
	}{{false, "", 403}, {true, "https://other.example.com", 403}, {true, "", 204}} {
		r := httptest.NewRequest("GET", "https://"+host+"/", nil)
		if test.cookie {
			r.AddCookie(cookie)
		}
		r.Header.Set("Origin", test.origin)
		r.Header.Set("Authorization", "test")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != test.expected {
			t.Fatalf("got %d", w.Code)
		}
	}
}
func TestCatalogScope(t *testing.T) {
	cfg := settings{Projects: []string{"a", "b"}, Runtimes: []runtimeImage{{ID: "lab", Image: "repo.local/dev/lab:1", Arch: "arm64", Tool: "jupyterlab", Device: "npu", Projects: []string{"a"}}}, Profiles: []profile{{ID: "dev", Title: "dev", Enabled: true, Runtime: "lab", CPU: 2, Memory: 4, Size: 20, Cards: 1}}}
	if err := cfg.validateCatalog(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := cfg.resolve("dev", "b"); ok {
		t.Fatal("project mismatch")
	}
	cfg.Profiles[0].Cards = 0
	if cfg.validateCatalog() == nil {
		t.Fatal("NPU without cards")
	}
	cfg.Projects = []string{"b"}
	cfg.restrictCatalog()
	if len(cfg.Profiles)+len(cfg.Runtimes) != 0 {
		t.Fatal("hidden image visible")
	}
}
