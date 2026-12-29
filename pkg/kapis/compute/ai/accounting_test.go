package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestAccountingStatus(t *testing.T) {
	old := os.Getenv("DOUHENG_AI_PROMETHEUS")
	defer os.Setenv("DOUHENG_AI_PROMETHEUS", old)
	for _, want := range []string{"missing", "unknown", "partial", "unhealthy", "interval", "ready"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if want == "unknown" || r.URL.RequestURI() != "/api/v1/rules?type=record" {
				w.WriteHeader(403)
				return
			}
			rules := []map[string]string{}
			for _, k := range []string{"cards", "util", "observed", "idle", "busy"} {
				if want == "missing" || want == "partial" && k == "idle" {
					continue
				}
				health := "ok"
				if want == "unhealthy" {
					health = "err"
				}
				rules = append(rules, map[string]string{"name": "douheng:gpu_" + k, "health": health})
			}
			interval := 60
			if want == "interval" {
				interval = 30
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": map[string]interface{}{"groups": []interface{}{map[string]interface{}{"interval": interval, "rules": rules}}}})
		}))
		os.Setenv("DOUHENG_AI_PROMETHEUS", srv.URL+"/")
		got := accountingStatus(context.Background())
		srv.Close()
		if got != want {
			t.Errorf("got %s want %s", got, want)
		}
	}
}
