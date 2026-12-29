// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// A successful empty range query alone cannot distinguish idle clusters from missing rules.
func accountingStatus(parent context.Context) string {
	ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
	defer cancel()
	endpoint := strings.TrimRight(os.Getenv("DOUHENG_AI_PROMETHEUS"), "/")
	if endpoint == "" {
		return "unconfigured"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/v1/rules?type=record", nil)
	if err != nil {
		return "unknown"
	}
	res, err := transport.Do(req)
	if err != nil {
		return "unknown"
	}
	defer res.Body.Close()
	var result struct {
		Status string
		Data   struct {
			Groups []struct {
				Interval float64
				Rules    []struct{ Name, Health string }
			}
		}
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&result) != nil || result.Status != "success" || result.Data.Groups == nil {
		return "unknown"
	}
	missing := map[string]bool{"douheng:gpu_cards": true, "douheng:gpu_util": true, "douheng:gpu_observed": true, "douheng:gpu_busy": true, "douheng:gpu_idle": true}
	for _, g := range result.Data.Groups {
		for _, r := range g.Rules {
			if !missing[r.Name] {
				continue
			}
			if r.Health == "err" || r.Health == "bad" {
				return "unhealthy"
			}
			if g.Interval != 60 {
				return "interval"
			}
			if r.Health != "ok" {
				return "unknown"
			}
			delete(missing, r.Name)
		}
	}
	if len(missing) == 5 {
		return "missing"
	}
	if len(missing) > 0 {
		return "partial"
	}
	return "ready"
}
