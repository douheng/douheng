// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sort"
	"strconv"
)

func revisionResource(resource string) string {
	switch resource {
	case "deployments":
		return "replicasets"
	case "statefulsets", "daemonsets":
		return "controllerrevisions"
	}
	return ""
}

type workloadRevision struct {
	Revision int64                  `json:"revision"`
	Template map[string]interface{} `json:"template"`
}

func ownedRevision(parent, item *unstructured.Unstructured, resource string) (workloadRevision, bool) {
	var rev workloadRevision
	owner := meta.GetControllerOf(item)
	if owner == nil || parent.GetUID() == "" || owner.UID != parent.GetUID() || owner.Kind != parent.GetKind() || owner.Name != parent.GetName() || item.GetNamespace() != parent.GetNamespace() {
		return rev, false
	}
	if resource == "replicasets" {
		rev.Revision, _ = strconv.ParseInt(item.GetAnnotations()["deployment.kubernetes.io/revision"], 10, 64)
		rev.Template, _, _ = unstructured.NestedMap(item.Object, "spec", "template")
		unstructured.RemoveNestedField(rev.Template, "metadata", "labels", "pod-template-hash")
	} else {
		rev.Revision, _, _ = unstructured.NestedInt64(item.Object, "revision")
		rev.Template, _, _ = unstructured.NestedMap(item.Object, "data", "spec", "template")
		delete(rev.Template, "$patch")
	}
	return rev, rev.Revision > 0 && rev.Template["spec"] != nil
}

// Only return the selected controller's templates, never unrelated histories.
func workloadHistory(ctx context.Context, dc dynamic.Interface, parent *unstructured.Unstructured, res string) (interface{}, *problem) {
	client := dc.Resource(schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: res}).Namespace(parent.GetNamespace())
	items := []workloadRevision{}
	opts := meta.ListOptions{Limit: 100}
	for {
		page, e := client.List(ctx, opts)
		if e != nil {
			return nil, remoteError(e)
		}
		for i := range page.Items {
			if r, ok := ownedRevision(parent, &page.Items[i], res); ok {
				items = append(items, r)
			}
		}
		opts.Continue = page.GetContinue()
		if opts.Continue == "" {
			break
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Revision > items[j].Revision })
	return map[string]interface{}{"uid": parent.GetUID(), "resourceVersion": parent.GetResourceVersion(), "items": items}, nil
}
