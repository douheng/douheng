package ai

import (
	"context"
	"reflect"
	"sort"
	"time"

	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/klog/v2"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func discoverAgents(ctx context.Context, api client.Client, ns string) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		for name, vendor := range map[string]string{"dh-compute-agent": "nvidia", "dh-compute-agent-ascend": "ascend"} {
			if err := refreshTargets(ctx, api, client.ObjectKey{Namespace: ns, Name: name}, vendor); err != nil {
				klog.Errorf("refresh %s targets: %v", name, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Match the chart's device checks. An eight-card Ascend host takes precedence.
func collectorVendor(n *v1.Node) string {
	if n.Labels["kubernetes.io/os"] != "linux" || n.DeletionTimestamp != nil {
		return ""
	}
	npu := n.Status.Capacity["huawei.com/npu"]
	if n.Labels["node.kubernetes.io/npu.chip.name"] == "Ascend950DT" && npu.Value() == 8 {
		return "ascend"
	}
	gpu := n.Status.Capacity["nvidia.com/gpu"]
	if n.Labels["nvidia.com/gpu.present"] == "true" && gpu.Sign() > 0 {
		return "nvidia"
	}
	return ""
}

// This conflicts with the mandatory Linux nodeSelector and matches no node.
func emptyTargets() []v1.NodeSelectorTerm {
	return []v1.NodeSelectorTerm{{MatchExpressions: []v1.NodeSelectorRequirement{{Key: "kubernetes.io/os", Operator: v1.NodeSelectorOpDoesNotExist}}}}
}

func refreshTargets(ctx context.Context, api client.Client, key client.ObjectKey, vendor string) error {
	var ds apps.DaemonSet
	if err := api.Get(ctx, key, &ds); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}
		return err
	}
	spec := &ds.Spec.Template.Spec
	if ds.DeletionTimestamp != nil || ds.Annotations[group+"/discover"] != vendor ||
		spec.Affinity == nil || spec.Affinity.NodeAffinity == nil {
		return nil
	}
	required := spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	if spec.NodeSelector["kubernetes.io/os"] != "linux" || required == nil || len(required.NodeSelectorTerms) == 0 {
		return nil
	}
	// Refuse to replace administrator-added constraints.
	if !reflect.DeepEqual(required.NodeSelectorTerms, emptyTargets()) {
		for _, term := range required.NodeSelectorTerms {
			if len(term.MatchExpressions) != 0 || len(term.MatchFields) != 1 {
				return nil
			}
			f := term.MatchFields[0]
			if f.Key != "metadata.name" || f.Operator != v1.NodeSelectorOpIn || len(f.Values) != 1 {
				return nil
			}
		}
	}
	var nodes v1.NodeList
	if err := api.List(ctx, &nodes); err != nil {
		return err
	}
	var names []string
	for i := range nodes.Items {
		if collectorVendor(&nodes.Items[i]) == vendor {
			names = append(names, nodes.Items[i].Name)
		}
	}
	sort.Strings(names)
	terms := make([]v1.NodeSelectorTerm, 0, len(names))
	for _, name := range names {
		terms = append(terms, v1.NodeSelectorTerm{MatchFields: []v1.NodeSelectorRequirement{{Key: "metadata.name", Operator: v1.NodeSelectorOpIn, Values: []string{name}}}})
	}
	if len(terms) == 0 {
		terms = emptyTargets()
	}
	if reflect.DeepEqual(terms, required.NodeSelectorTerms) {
		return nil
	}
	original := ds.DeepCopy()
	required.NodeSelectorTerms = terms
	return api.Patch(ctx, &ds, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
}
