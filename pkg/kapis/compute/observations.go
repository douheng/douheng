// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"github.com/emicklei/go-restful/v3"
	"github.com/prometheus/common/model"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"math"
	"os"
	"sort"
	"sync"
	"time"
)

type observation struct {
	at    int64
	count int32
}
type resolution struct {
	Target string `json:"target"`
	State  string `json:"state"`
	At     int64  `json:"at"`
	Since  int64  `json:"since"`
}
type opsState struct {
	mu       sync.Mutex
	samples  map[types.UID][]observation
	open     map[types.UID]resolution
	resolved []resolution
	start    int64
}

func (h *handler) samplePods(stop <-chan struct{}) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if pods, e := h.pods.List(labels.Everything()); e == nil {
				h.ops.snapshot(pods, time.Now())
			}
		}
	}
}

// Only count observed increments. Disappearing Pods are not proof of recovery.
func (s *opsState) snapshot(pods []*v1.Pod, now time.Time) (map[types.UID]int32, []resolution, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := now.Unix()
	if s.start == 0 {
		s.start = ts
	}
	recent := map[types.UID]int32{}
	samples := map[types.UID][]observation{}
	open := map[types.UID]resolution{}
	for _, p := range pods {
		if finished(p) || p.DeletionTimestamp != nil {
			continue
		}
		id := p.UID
		row := podStatus(p)
		a := s.samples[id]
		for len(a) > 0 && a[0].at < ts-600 {
			a = a[1:]
		}
		if len(a) > 0 && row.Restarts < a[len(a)-1].count {
			a = nil
		}
		if len(a) == 0 || ts-a[len(a)-1].at >= 55 {
			a = append(a, observation{ts, row.Restarts})
		}
		samples[id] = a
		recent[id] = row.Restarts - a[0].count
		if row.State != "Ready" {
			open[id] = resolution{p.Namespace + "/" + p.Name, row.State, 0, row.Since}
		} else if old, ok := s.open[id]; ok {
			old.At = ts
			s.resolved = append(s.resolved, old)
		}
	}
	s.samples = samples
	s.open = open
	for len(s.resolved) > 0 && (len(s.resolved) > 500 || s.resolved[0].At < ts-86400) {
		s.resolved = s.resolved[1:]
	}
	return recent, append([]resolution{}, s.resolved...), s.start
}
func (h *handler) events(r *restful.Request, w *restful.Response) {
	list, err := h.client.CoreV1().Events("").List(r.Request.Context(), meta.ListOptions{Limit: 1000, Continue: r.QueryParameter("continue")})
	if err != nil {
		fail(w, err)
		return
	}
	sort.SliceStable(list.Items, func(i, j int) bool { return eventTime(list.Items[i]).After(eventTime(list.Items[j])) })
	items := []map[string]interface{}{}
	for _, e := range list.Items {
		n := e.Count
		if e.Series != nil {
			n = e.Series.Count
		}
		items = append(items, map[string]interface{}{"id": e.UID, "time": eventTime(e), "namespace": e.Namespace, "kind": e.InvolvedObject.Kind, "name": e.InvolvedObject.Name, "type": e.Type, "reason": e.Reason, "message": e.Message, "count": n, "advice": explain(e.Reason, e.Message)})
	}
	_ = w.WriteEntity(map[string]interface{}{"items": items, "next": list.Continue})
}

type opsMetrics interface {
	OperationsSignals(context.Context, bool) (model.Vector, error)
}

func (h *handler) probes(r *restful.Request, w *restful.Response) {
	out := map[string]float64{}
	if b, e := os.ReadFile("/etc/douheng/operations-ca/ca.crt"); e == nil {
		for block, rest := pem.Decode(b); block != nil; block, rest = pem.Decode(rest) {
			if crt, e := x509.ParseCertificate(block.Bytes); e == nil && crt.IsCA {
				d := time.Until(crt.NotAfter).Hours() / 24
				if min, ok := out["ca"]; !ok || d < min {
					out["ca"] = d
				}
			}
		}
	}
	if h.metrics != nil {
		ctx, cancel := context.WithTimeout(r.Request.Context(), 5*time.Second)
		defer cancel()
		rows, err := h.metrics.OperationsSignals(ctx, r.QueryParameter("certOnly") == "true")
		if err != nil {
			out["monitorError"] = 1
			rows = nil
		}
		for _, v := range rows {
			n := float64(v.Value)
			if !math.IsNaN(n) && !math.IsInf(n, 0) {
				out[string(v.Metric["signal"])] = n
			}
		}
	}
	_ = w.WriteEntity(out)
}
