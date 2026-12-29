package ai

import (
	"context"
	"testing"

	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestLinkedTarget(t *testing.T) {
	ctx := context.Background()
	l := linkedService{Project: "demo", Service: "qwen-router", Model: "Qwen/Qwen3", Port: 8000}
	cfg := settings{Projects: []string{"demo"}, Links: []linkedService{l}}
	svc := &v1.Service{ObjectMeta: meta.ObjectMeta{Namespace: l.Project, Name: l.Service, UID: "abc"}, Spec: v1.ServiceSpec{ClusterIP: "10.0.0.1", Selector: map[string]string{"app": "qwen"}, Ports: []v1.ServicePort{{Port: 8000, Protocol: v1.ProtocolTCP}}}}
	k := fake.NewClientBuilder().WithObjects(svc).Build()
	if cfg.validateLinks() != nil || cfg.Links[0].verify(ctx, k) != nil {
		t.Fatal("valid service rejected")
	}
	target, id, err := cfg.linkedTarget(ctx, k, "demo", "linked.qwen-router")
	if err != nil || id != l.Model || target != "http://qwen-router.demo.svc:8000/v1/chat/completions" {
		t.Fatal(target, id, err)
	}
	if _, _, err = cfg.linkedTarget(ctx, k, "other", "linked.qwen-router"); err == nil {
		t.Fatal("cross-project")
	}
	cfg.Links[0].UID = "replaced"
	if _, _, err = cfg.linkedTarget(ctx, k, "demo", "linked.qwen-router"); err == nil {
		t.Fatal("replaced service")
	}
	svc.Spec.Type = v1.ServiceTypeExternalName
	if l.verify(ctx, fake.NewClientBuilder().WithObjects(svc).Build()) == nil {
		t.Fatal("external target")
	}
	cfg.Links[0].Model = "x'broken"
	if cfg.validateLinks() == nil {
		t.Fatal("unsafe identifier")
	}
}
func TestEngineAndShape(t *testing.T) {
	o, m := obj(engine, "demo", "api"), obj(model, "demo", "qwen")
	spec := map[string]interface{}{"runtime": "cuda", "cards": int64(4), "context": int64(4096)}
	o.Object["spec"] = spec
	m.Object["status"] = map[string]interface{}{"maxContext": int64(2048), "heads": int64(30)}
	c := controller{config: &settings{Runtimes: []runtimeImage{{ID: "cuda", Tool: "vllm", Image: "local/gpu:v1", Arch: "amd64", Device: "gpu"}}}}
	if _, e := c.resolveEngine(o); e != nil {
		t.Fatal(e)
	}
	spec["resource"] = "huawei.com/npu"
	if _, e := c.resolveEngine(o); e == nil {
		t.Fatal("GPU on NPU")
	}
	if checkShape(o, m) == nil {
		t.Fatal("heads")
	}
	spec["cards"] = int64(2)
	if checkShape(o, m) == nil {
		t.Fatal("context")
	}
	spec["context"] = int64(2048)
	if e := checkShape(o, m); e != nil {
		t.Fatal(e)
	}
}
