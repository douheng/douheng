// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"github.com/emicklei/go-restful/v3"
	core "k8s.io/api/core/v1"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"time"
)

type policy struct {
	Enabled     bool  `json:"enabled"`
	CPU         int64 `json:"cpu"`
	RAM         int64 `json:"ram"`
	Consecutive int   `json:"consecutive"`
}
type alarm struct {
	Sent         bool   `json:"sent,omitempty"`
	Resolved     bool   `json:"resolved,omitempty"`
	Closed       bool   `json:"closed"`
	Kind         string `json:"kind"`
	Start        int64  `json:"start"`
	End          int64  `json:"end"`
	Acknowledged string `json:"acknowledged"`
}
type changePolicy struct {
	Notify   *bool   `json:"notify"`
	Revision int64   `json:"revision"`
	Policy   *policy `json:"policy"`
	Ack      string  `json:"ack"`
	Start    int64   `json:"start"`
}

func (p policy) valid() bool {
	return p.CPU >= 1 && p.CPU <= 100 && p.RAM >= 1 && p.RAM <= 100 && p.Consecutive >= 1 && p.Consecutive <= 30
}
func breached(p point, r policy, key string) bool {
	switch key {
	case "cpu":
		return p.CPU >= r.CPU*100
	case "ram":
		return p.RAM >= r.RAM*100
	default:
		return p.Nodes == 0 || p.Nodes != p.Total
	}
}
func (t *timeline) evaluate() {
	r := t.Policy
	if !r.Enabled || !r.valid() || len(t.Points) == 0 {
		return
	}
	last := t.Points[len(t.Points)-1]
	for _, key := range []string{"cpu", "ram", "missing"} {
		if key != "missing" && (last.Nodes == 0 || last.Nodes != last.Total) {
			continue
		}
		active := false
		for i, a := range t.Events {
			if a.Kind == key && a.End == 0 {
				active = true
				if !breached(last, r, key) {
					t.Events[i].End = last.Time
					t.Revision++
				}
			}
		}
		if active || len(t.Points) < r.Consecutive {
			continue
		}
		run := t.Points[len(t.Points)-r.Consecutive:]
		hit := true
		for i, p := range run {
			if p.Time < t.Changed || !breached(p, r, key) || (key != "missing" && (p.Nodes == 0 || p.Nodes != p.Total)) || (i > 0 && p.Time/60 != run[i-1].Time/60+1) {
				hit = false
				break
			}
		}
		if hit {
			t.Events = append([]alarm{{Kind: key, Start: last.Time}}, t.Events...)
			t.Revision++
		}
	}
	for len(t.Events) > 100 {
		for i := len(t.Events) - 1; i >= 0; i-- {
			if t.Events[i].End != 0 {
				t.Events = append(t.Events[:i], t.Events[i+1:]...)
				break
			}
		}
	}
}
func (s *server) updateAlerts(ctx context.Context, r *restful.Request, sec *core.Secret) (interface{}, *problem) {
	var in changePolicy
	if !decode(r, &in) {
		return nil, fail(400, "告警请求格式错误")
	}
	cm, t, err := loadTrend(ctx, s.host, sec)
	if err != nil {
		return nil, fail(503, "读取告警失败")
	}
	if in.Revision != t.Revision {
		return nil, fail(409, "告警已变化，请刷新")
	}
	u, _ := req.UserFrom(ctx)
	if in.Notify != nil {
		c, ok := unpack(sec)
		if !ok || !s.allowed(ctx, "update", Resource+"/notifications", c.UID) {
			return nil, fail(403, "无通知管理权限")
		}
		if in.Policy != nil || in.Ack != "" {
			return nil, fail(400, "请单独更新通知设置")
		}
		t.Relay.Enabled = *in.Notify
	} else if in.Policy != nil {
		if !in.Policy.valid() || in.Ack != "" {
			return nil, fail(400, "阈值应为 1 至 100，连续次数应为 1 至 30")
		}
		if t.Policy == *in.Policy {
			return map[string]bool{"saved": true}, nil
		}
		t.Policy = *in.Policy
		t.Changed = time.Now().Unix() + 1
		for i, a := range t.Events {
			if a.End == 0 {
				t.Events[i].End = t.Changed - 1
				t.Events[i].Closed = true
			}
		}
	} else {
		found := false
		for i, a := range t.Events {
			if a.Kind == in.Ack && a.Start == in.Start && a.End == 0 && a.Acknowledged == "" {
				t.Events[i].Acknowledged = u.GetName()
				found = true
				break
			}
		}
		if !found {
			return nil, fail(409, "告警已处理或不存在")
		}
	}
	t.Revision++
	if saveTrend(ctx, s.host, cm, t) != nil {
		return nil, fail(409, "保存失败，请刷新后重试")
	}
	return map[string]bool{"saved": true}, nil
}
