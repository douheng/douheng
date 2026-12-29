package compute

import (
	"context"
	"testing"
	"time"

	ar "k8s.io/api/admissionregistration/v1"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestTaskTiming(t *testing.T) {
	now := time.Now()
	p := &v1.Pod{ObjectMeta: meta.ObjectMeta{CreationTimestamp: meta.NewTime(now.Add(-time.Hour))}, Status: v1.PodStatus{Phase: v1.PodPending}}
	if got := taskTiming(p, now); got["queue"] != int64(3600) || got["timeout"] != nil {
		t.Fatal(got)
	}
	p.Spec.NodeName = "worker"
	if got := taskTiming(p, now); got["startup"] != nil || got["timeout"] != nil {
		t.Fatal(got)
	}
	p.Spec.InitContainers = []v1.Container{{Name: "download"}}
	p.Status.Conditions = []v1.PodCondition{{Type: v1.PodScheduled, Status: v1.ConditionTrue, LastTransitionTime: meta.NewTime(now.Add(-15 * time.Minute))}}
	if got := taskTiming(p, now); got["queue"] != int64(2700) || got["startup"] != int64(900) || got["timeout"] != true || got["initContainer"] != "download" {
		t.Fatal(got)
	}
	if got := taskTiming(p, now.Add(-time.Second)); got["timeout"] != nil {
		t.Fatal(got)
	}
	p.Status.Phase = v1.PodRunning
	p.Status.ContainerStatuses = []v1.ContainerStatus{{State: v1.ContainerState{Running: &v1.ContainerStateRunning{StartedAt: meta.NewTime(now.Add(-time.Minute))}}}}
	if got := taskTiming(p, now); got["runtime"] != int64(60) || got["timeout"] != nil {
		t.Fatal(got)
	}
}

func TestWebhookReadiness(t *testing.T) {
	ctx := context.Background()
	ready := true
	path := "/validate-compute-pool"
	policy := ar.Fail
	h := handler{client: fake.NewSimpleClientset()}
	config := &ar.ValidatingWebhookConfiguration{}
	if got, _ := h.checkAdmission(ctx, config, nil); got != "invalid" {
		t.Fatal(got)
	}
	config.Webhooks = []ar.ValidatingWebhook{{Name: "pools.compute.douheng.cn", ClientConfig: ar.WebhookClientConfig{CABundle: []byte("test"), Service: &ar.ServiceReference{Name: "controller", Namespace: namespace, Path: &path}}, FailurePolicy: &policy, MatchConditions: []ar.MatchCondition{{Name: "accelerated-containers"}}, Rules: []ar.RuleWithOperations{{Operations: []ar.OperationType{ar.Create}, Rule: ar.Rule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"pods"}}}}}}
	if got, _ := h.checkAdmission(ctx, config, nil); got != "unavailable" {
		t.Fatal(got)
	}
	_, err := h.client.DiscoveryV1().EndpointSlices(namespace).Create(ctx, &discovery.EndpointSlice{ObjectMeta: meta.ObjectMeta{Name: "ep", Labels: map[string]string{discovery.LabelServiceName: "controller"}}, Endpoints: []discovery.Endpoint{{Addresses: []string{"10.0.0.1"}, Conditions: discovery.EndpointConditions{Ready: &ready}}}}, meta.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := h.checkAdmission(ctx, config, nil); got != "ready" {
		t.Fatal(got)
	}
}
