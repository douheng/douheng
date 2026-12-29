// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package compute

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const faultPrefix = "compute-fault-"

type fault struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Node    string `json:"node"`
	Device  string `json:"device"`
	Issue   string `json:"issue"`
	History string `json:"history"`
	Note    string `json:"note"`
	State   string `json:"state"`
	Created string `json:"created"`
	Updated string `json:"updated"`
}

func readFault(cm *v1.ConfigMap) fault {
	d := cm.Data
	return fault{Name: cm.Name, Version: cm.ResourceVersion, Node: d["node"], Device: d["device"], Issue: d["issue"], History: d["history"], Note: d["note"], State: d["state"], Created: d["created"], Updated: d["updated"]}
}

// Each incident is independent of the agent's lifetime. Closing it never changes the node.
func (h *handler) faults(r *restful.Request, w *restful.Response) {
	ctx := r.Request.Context()
	store := h.client.CoreV1().ConfigMaps(namespace)
	if r.Request.Method == http.MethodGet {
		list, err := store.List(ctx, meta.ListOptions{LabelSelector: ownerKey + "=fault"})
		if err != nil {
			fail(w, err)
			return
		}
		items := []fault{}
		for i := range list.Items {
			if strings.HasPrefix(list.Items[i].Name, faultPrefix) {
				items = append(items, readFault(&list.Items[i]))
			}
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Updated > items[j].Updated })
		_ = w.WriteEntity(map[string]interface{}{"items": items})
		return
	}
	var f fault
	if r.ReadEntity(&f) != nil || len(f.Note) > 2048 {
		fail(w, errors.NewBadRequest("请检查记录内容，处理说明最多 2048 字节"))
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var cm *v1.ConfigMap
	var err error
	if r.Request.Method == http.MethodPost {
		if len(validation.IsDNS1123Subdomain(f.Node)) != 0 || strings.TrimSpace(f.Device) == "" || len(f.Device) > 256 || strings.TrimSpace(f.Issue) == "" || len(f.Issue) > 1024 {
			fail(w, errors.NewBadRequest("节点、设备或故障信息无效"))
			return
		}
		cm, err = store.Create(ctx, &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{GenerateName: faultPrefix, Namespace: namespace, Labels: map[string]string{ownerKey: "fault"}}, Data: map[string]string{"node": f.Node, "device": f.Device, "issue": f.Issue, "state": "open", "created": now, "updated": now}}, meta.CreateOptions{})
	} else {
		name := r.PathParameter("name")
		if !strings.HasPrefix(name, faultPrefix) || len(validation.IsDNS1123Label(name)) != 0 || f.Version == "" || strings.TrimSpace(f.Note) == "" || (f.State != "handling" && f.State != "resolved") {
			fail(w, errors.NewBadRequest("请选择处理状态并填写说明"))
			return
		}
		cm, err = store.Get(ctx, name, meta.GetOptions{})
		if err == nil {
			if cm.Labels[ownerKey] != "fault" || cm.ResourceVersion != f.Version || cm.Data["state"] == "resolved" || cm.Data == nil {
				fail(w, errors.NewBadRequest("记录已变更或关闭，请刷新"))
				return
			}
			cm.Data["history"] += now + " " + map[string]string{"handling": "处理中", "resolved": "已处理"}[f.State] + " · " + strings.TrimSpace(f.Note) + "\n"
			if len(cm.Data["history"]) > 128*1024 {
				fail(w, errors.NewBadRequest("处理历史过长"))
				return
			}
			cm.Data["note"], cm.Data["state"], cm.Data["updated"] = f.Note, f.State, now
			cm, err = store.Update(ctx, cm, meta.UpdateOptions{})
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	_ = w.WriteEntity(readFault(cm))
}
