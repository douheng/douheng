// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"
)

const relayURL = "http://alertmanager-main.kubesphere-monitoring-system.svc:9093/api/v2/alerts"

type relayStatus struct {
	Enabled bool  `json:"enabled"`
	Last    int64 `json:"last"`
	Failed  bool  `json:"failed"`
}
type relayAlert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	Start       time.Time         `json:"startsAt"`
	End         time.Time         `json:"endsAt"`
}

func pending(c cluster, t timeline, now int64) ([]relayAlert, []int) {
	var payload []relayAlert
	var indexes []int
	for i, a := range t.Events {
		end := a.End
		if !t.Relay.Enabled && end == 0 {
			end = now
		}
		if end != 0 && (!a.Sent || a.Resolved) {
			continue
		}
		level := "warning"
		if a.Kind == "missing" {
			level = "critical"
		}
		if end == 0 {
			end = now + 300
		}
		payload = append(payload, relayAlert{
			Labels:      map[string]string{"alertname": "DouHengNative_" + a.Kind, "cluster": c.Name, "member_uid": c.UID, "severity": level, "alerttype": "native", "rule_id": c.UID + "-" + a.Kind, "incident": time.Unix(a.Start, 0).UTC().Format(time.RFC3339)},
			Annotations: map[string]string{"summary": c.Name + " · " + map[string]string{"ram": "内存使用率超过阈值", "cpu": "CPU 使用率超过阈值", "missing": "节点指标缺失"}[a.Kind]},
			Start:       time.Unix(a.Start, 0).UTC(), End: time.Unix(end, 0).UTC()})
		indexes = append(indexes, i)
	}
	return payload, indexes
}

var alertClient = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (t *timeline) relay(ctx context.Context, c cluster) {
	now := time.Now().Unix()
	payload, ids := pending(c, *t, now)
	if len(ids) == 0 {
		return
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, relayURL, bytes.NewReader(b))
	t.Relay.Last = now
	t.Relay.Failed = true
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := alertClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	t.Relay.Failed = false
	for _, i := range ids {
		a := &t.Events[i]
		a.Sent = true
		a.Resolved = a.End != 0 || !t.Relay.Enabled
	}
}
