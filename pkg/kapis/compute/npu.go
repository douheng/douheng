// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/common/model"
	v1 "k8s.io/api/core/v1"
	"kubesphere.io/kubesphere/pkg/computeagent"
)

type npuReader interface {
	NPUInventory(context.Context) (model.Vector, error)
}

// A page requests assignments per node. Share the raw scrape, never cache
// the ownership decision (containers can restart between requests).
type npuCache struct {
	reader npuReader
	mu     sync.Mutex
	until  time.Time
	rows   model.Vector
}

func (c *npuCache) snapshot(ctx context.Context) model.Vector {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.until) {
		return c.rows
	}
	if ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := c.reader.NPUInventory(ctx)
	c.until = time.Now().Add(15 * time.Second)
	c.rows = nil
	if err == nil {
		c.rows = rows
	}
	return c.rows
}

func (h *handler) enrichNPU(ctx context.Context, node string, pods []*v1.Pod, r *computeagent.Report) {
	if h.npu.reader == nil {
		return
	}
	mergeNPU(node, pods, r, h.npu.snapshot(ctx), time.Now())
}

func mergeNPU(node string, pods []*v1.Pod, r *computeagent.Report, rows model.Vector, now time.Time) {
	active := map[string]*v1.Pod{}
	for _, p := range pods {
		if p.Spec.NodeName == node && p.DeletionTimestamp == nil && p.Status.Phase == v1.PodRunning {
			active[p.Namespace+"/"+p.Name] = p
		}
	}
	cards := map[string]computeagent.NPUCard{}
	badSerial := map[string]bool{}
	owners := map[string]computeagent.Allocation{}
	agent := map[string]computeagent.Allocation{}
	for _, a := range r.Allocations {
		if a.DeviceID != "" {
			agent[a.DeviceID] = a
		}
	}
	for _, s := range rows {
		m := s.Metric
		at := time.UnixMilli(int64(float64(s.Value) * 1000))
		if string(m["node"]) != node || now.Sub(at) > 90*time.Second || at.After(now.Add(5*time.Second)) {
			continue
		}
		serial := m["dh_metric"] == "npu_chip_info_serial_number"
		index := string(m["npuID"])
		if serial {
			index = string(m["id"])
		} else if m["dh_metric"] != "npu_container_info" {
			continue
		}
		i, err := strconv.ParseUint(index, 10, 32)
		if err != nil || strconv.FormatUint(i, 10) != index {
			continue
		}
		id := "npu-" + index
		card := cards[id]
		if serial {
			sn := strings.TrimSpace(string(m["serial_number"]))
			if sn == "" || sn == "NA" || sn == "N/A" || sn == "0" || len(sn) > 128 {
				continue
			}
			if card.Serial != "" && card.Serial != sn {
				badSerial[id] = true
			}
			card.Serial = sn
		} else {
			a := computeagent.Allocation{Namespace: string(m["exported_namespace"]), Pod: string(m["pod_name"]), Container: string(m["container_name"]), DeviceID: id}
			if a.Namespace == "" {
				a.Namespace = string(m["namespace"])
			}
			pod := active[a.Namespace+"/"+a.Pod]
			valid := false
			if pod != nil && matchesAscend(pod, id) {
				for _, c := range pod.Status.ContainerStatuses {
					_, cid, ok := strings.Cut(c.ContainerID, "://")
					if c.Name == a.Container && c.State.Running != nil && !c.State.Running.StartedAt.Time.After(at) && ok && len(cid) == 64 && cid == string(m["containerID"]) {
						valid = true
					}
				}
			}
			if prev, ok := owners[id]; !valid || (ok && prev != a) || (r.Kubelet && agent[id] != a) || r.AscendConflict {
				card.Conflict = true
			}
			owners[id] = a
		}
		cards[id] = card
	}
	ids := make([]string, 0, len(cards))
	for id := range cards {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		card := cards[id]
		if badSerial[id] {
			card.Serial = ""
		}
		if a, ok := owners[id]; ok && !card.Conflict && !r.Kubelet {
			card.Verified = true
			r.Allocations = append(r.Allocations, a)
		}
		cards[id] = card
	}
	kept := r.Allocations[:0]
	for _, a := range r.Allocations {
		if !cards[a.DeviceID].Conflict {
			kept = append(kept, a)
		} else {
			r.AscendConflict = true
		}
	}
	r.Allocations = kept
	r.NPU = cards
}
