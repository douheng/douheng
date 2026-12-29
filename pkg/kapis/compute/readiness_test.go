package compute

import (
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"testing"
)

func TestOperationsReadinessOrigin(t *testing.T) {
	p := testWork("origin")
	p.Status.Conditions = nil
	p.CreationTimestamp = meta.Now()
	if row := podStatus(&p); row.SinceSource != "created" {
		t.Fatal(row)
	}
	p.Status.Conditions = []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionFalse, LastTransitionTime: meta.Now()}}
	if row := podStatus(&p); row.SinceSource != "readyTransition" {
		t.Fatal(row)
	}
	now := meta.Now()
	p.DeletionTimestamp = &now
	p.Status.Phase = v1.PodFailed
	row := podStatus(&p)
	var h clusterHealth
	h.observePod(row)
	if row.SinceSource != "deletion" || h.Failed != 0 || h.Terminating != 1 || h.Pods.Total != 0 {
		t.Fatal(row, h)
	}
}
