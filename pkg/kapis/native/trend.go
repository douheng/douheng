// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"encoding/json"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/klog/v2"
	metrics "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"time"
)

// One point per minute per member. CPU and RAM are basis points of allocatable resources.
type point struct {
	Time  int64 `json:"t"`
	CPU   int64 `json:"cpu"`
	RAM   int64 `json:"ram"`
	Nodes int   `json:"nodes"`
	Total int   `json:"total"`
}
type timeline struct {
	Relay     relayStatus `json:"relay"`
	CanNotify bool        `json:"canNotify,omitempty"`
	Policy    policy      `json:"policy"`
	Changed   int64       `json:"changed"`
	Revision  int64       `json:"revision"`
	Events    []alarm     `json:"events"`
	Manage    bool        `json:"manage,omitempty"`
	Points    []point     `json:"points"`
}

func aggregate(now time.Time, nodes []core.Node, samples []metrics.NodeMetrics) point {
	p := point{Time: now.Unix(), Total: len(nodes)}
	byName := map[string]core.ResourceList{}
	for _, n := range nodes {
		byName[n.Name] = n.Status.Allocatable
	}
	var cpu, ram, cores, mem int64
	for _, m := range samples {
		n, ok := byName[m.Name]
		if !ok || now.Sub(m.Timestamp.Time) > 2*time.Minute || m.Timestamp.After(now.Add(time.Minute)) || n.Cpu().MilliValue() <= 0 || n.Memory().Value() <= 0 {
			continue
		}
		if _, ok := m.Usage[core.ResourceCPU]; !ok {
			continue
		}
		if _, ok := m.Usage[core.ResourceMemory]; !ok {
			continue
		}
		delete(byName, m.Name)
		cpu += m.Usage.Cpu().MilliValue()
		ram += m.Usage.Memory().Value()
		cores += n.Cpu().MilliValue()
		mem += n.Memory().Value()
		p.Nodes++
	}
	if p.Nodes > 0 {
		p.CPU = int64(float64(cpu) * 10000 / float64(cores))
		p.RAM = int64(float64(ram) * 10000 / float64(mem))
	}
	return p
}
func sample(ctx context.Context, c cluster, raw []byte) point {
	missing := point{Time: time.Now().Unix()}
	k, _, _, err := connect(raw)
	if err != nil {
		return missing
	}
	if id, e := identity(ctx, k); e != nil || id != c.UID {
		return missing
	}
	nodes, e := k.CoreV1().Nodes().List(ctx, meta.ListOptions{})
	if e != nil {
		return missing
	}
	missing.Total = len(nodes.Items)
	data, e := k.CoreV1().RESTClient().Get().AbsPath("/apis/metrics.k8s.io/v1beta1/nodes").DoRaw(ctx)
	var list metrics.NodeMetricsList
	if e != nil || json.Unmarshal(data, &list) != nil {
		return missing
	}
	return aggregate(time.Now(), nodes.Items, list.Items)
}
func loadTrend(ctx context.Context, host kubernetes.Interface, sec *core.Secret) (*core.ConfigMap, timeline, error) {
	var t timeline
	name := prefix + "trend-" + string(sec.UID)
	cm, err := host.CoreV1().ConfigMaps(space).Get(ctx, name, meta.GetOptions{})
	if apierrors.IsNotFound(err) {
		cm = &core.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: name, Namespace: space, OwnerReferences: []meta.OwnerReference{{APIVersion: "v1", Kind: "Secret", Name: sec.Name, UID: sec.UID}}}, Data: map[string]string{}}
		return cm, t, nil
	}
	if err != nil {
		return nil, t, err
	}
	err = json.Unmarshal([]byte(cm.Data["timeline"]), &t)
	return cm, t, err
}
func saveTrend(ctx context.Context, host kubernetes.Interface, cm *core.ConfigMap, t timeline) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	cm.Data["timeline"] = string(b)
	maps := host.CoreV1().ConfigMaps(space)
	if cm.ResourceVersion == "" {
		_, err = maps.Create(ctx, cm, meta.CreateOptions{})
	} else {
		_, err = maps.Update(ctx, cm, meta.UpdateOptions{})
	}
	return err
}
func (t *timeline) appendPoint(p point) {
	t.Points = append(t.Points, p)
	for len(t.Points) > 1440 || t.Points[0].Time <= p.Time-86400 {
		t.Points = t.Points[1:]
	}
}
func collect(ctx context.Context, host kubernetes.Interface, sec *core.Secret) error {
	c, ok := unpack(sec)
	if !ok {
		return nil
	}
	cm, t, err := loadTrend(ctx, host, sec)
	if err != nil {
		return err
	}
	if n := len(t.Points); n > 0 && t.Points[n-1].Time/60 >= time.Now().Unix()/60 {
		return nil
	}
	t.appendPoint(sample(ctx, c, sec.Data["config"]))
	t.evaluate()
	if err := saveTrend(ctx, host, cm, t); err != nil {
		return err
	}
	if payload, _ := pending(c, t, time.Now().Unix()); len(payload) == 0 {
		return nil
	}
	cm, t, err = loadTrend(ctx, host, sec)
	if err != nil {
		return err
	}
	t.relay(ctx, c)
	return saveTrend(ctx, host, cm, t)
}
func StartTrends(host kubernetes.Interface, stop <-chan struct{}) {
	go wait.Until(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		all, e := host.CoreV1().Secrets(space).List(ctx, meta.ListOptions{LabelSelector: label + "=true"})
		cancel()
		if e != nil {
			klog.Warning("native trend: cannot list connections")
			return
		}
		workqueue.ParallelizeUntil(context.Background(), 4, len(all.Items), func(i int) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := collect(ctx, host, &all.Items[i]); err != nil && !apierrors.IsConflict(err) && !apierrors.IsAlreadyExists(err) {
				klog.Warningf("native trend save failed: %v", err)
			}
		})
	}, 30*time.Second, stop)
}
