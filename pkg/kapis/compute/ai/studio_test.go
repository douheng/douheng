package ai

import (
	"context"
	"testing"
	"time"

	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestStudio(t *testing.T) {
	t.Setenv("DOUHENG_JUPYTER_IMAGE", "local/lab:v1")
	t.Setenv("DOUHENG_CODE_IMAGE", "local/code:v1")
	t.Setenv("DOUHENG_STUDIO_DOMAIN", "studio.example.test")
	ctx := context.Background()
	o := obj(studio, "demo", "alice")
	o.SetUID("user-uid")
	spec := map[string]interface{}{"cpu": int64(2), "memory": int64(4), "tool": "jupyterlab", "claim": "files", "claimUID": "pvc-id", "replicas": int64(1)}
	o.Object["spec"] = spec
	pvc := &v1.PersistentVolumeClaim{ObjectMeta: meta.ObjectMeta{Name: "files", Namespace: "demo", UID: "pvc-id", Labels: map[string]string{workspace: "true"}}}
	pool := &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: "compute-pool-test", Namespace: "douheng-system", Labels: map[string]string{group + "/managed": "pool"}}, Data: map[string]string{"enabled": "true", "projects": "demo", "maxCards": "1"}}
	c := controller{Client: fake.NewClientBuilder().WithObjects(pvc, pool, &v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: "demo"}}).Build()}
	key := client.ObjectKey{Namespace: "demo", Name: "dev-alice"}
	run := func() *apps.Deployment {
		t.Helper()
		if err := c.develop(ctx, o, map[string]interface{}{}); err != nil {
			t.Fatal(err)
		}
		dep := &apps.Deployment{}
		if err := c.Get(ctx, key, dep); err != nil {
			t.Fatal(err)
		}
		return dep
	}
	pod := run().Spec.Template.Spec
	if *pod.AutomountServiceAccountToken || pod.Volumes[0].PersistentVolumeClaim.ClaimName != "files" || pod.Containers[0].Env[0].Name != "JUPYTER_TOKEN" {
		t.Fatal("unsafe lab configuration")
	}
	spec["tool"] = "code-server"
	spec["cards"] = int64(2)
	spec["pool"] = "test"
	if c.develop(ctx, o, map[string]interface{}{}) == nil {
		t.Fatal("pool cap ignored")
	}
	spec["cards"] = int64(1)
	pod = run().Spec.Template.Spec
	if pod.NodeSelector[group+"/pool"] != "test" || pod.Containers[0].Env[0].Name != "PASSWORD" {
		t.Fatal("wrong GPU environment")
	}
	spec["resource"], spec["gpu"] = "huawei.com/npu", "Ascend950DT"
	pod = run().Spec.Template.Spec
	if pod.Tolerations[0].Key != "huawei.com/npu" || pod.NodeSelector[group+"/model"] != "Ascend950DT" ||
		pod.Containers[0].Resources.Requests.Name("huawei.com/npu", "").Value() != 1 {
		t.Fatal("wrong NPU environment")
	}
	version := run().ResourceVersion
	for _, hours := range []time.Duration{1, 2} {
		spec["stopAt"] = time.Now().Add(hours * time.Hour).Format(time.RFC3339)
		if got := run(); got.ResourceVersion != version || *got.Spec.Replicas != 1 {
			t.Fatal("deadline change touched running deployment")
		}
	}
	spec["stopAt"] = time.Now().Add(-time.Hour).Format(time.RFC3339)
	if *run().Spec.Replicas != 0 {
		t.Fatal("not stopped")
	}
	delete(spec, "stopAt")
	if *run().Spec.Replicas != 1 {
		t.Fatal("not resumed")
	}
	spec["claimUID"] = "changed"
	if c.develop(ctx, o, map[string]interface{}{}) == nil {
		t.Fatal("unrelated volume allowed")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(pvc), pvc); err != nil || len(pvc.OwnerReferences) > 0 {
		t.Fatal("workspace should be independent")
	}
}

func TestStudioProfilePortal(t *testing.T) {
	t.Setenv("DOUHENG_PORTAL_IMAGE", "repo.local/dh-apiserver:v1.5.0")
	ctx := context.Background()
	o := obj(studio, "demo", "alice")
	o.SetUID("user-uid")
	o.Object["spec"] = map[string]interface{}{"cpu": int64(2), "memory": int64(4), "tool": "jupyterlab", "profile": "python", "claim": "files", "claimUID": "pvc-id", "replicas": int64(1)}
	pvc := &v1.PersistentVolumeClaim{ObjectMeta: meta.ObjectMeta{Name: "files", Namespace: "demo", UID: "pvc-id", Labels: map[string]string{workspace: "true"}}}
	cfg := settings{Proxy: true, Domain: "dev.example.org", Runtimes: []runtimeImage{{ID: "lab", Tool: "jupyterlab", Arch: "arm64", Device: "cpu", Image: "repo.local/lab:v1"}}, Profiles: []profile{{ID: "python", Runtime: "lab", Enabled: true}}}
	c := controller{Client: fake.NewClientBuilder().WithObjects(pvc).Build(), config: &cfg}
	status := map[string]interface{}{}
	if err := c.develop(ctx, o, status); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKey{Namespace: "demo", Name: "dev-alice"}
	dep := &apps.Deployment{}
	svc := &v1.Service{}
	if c.Get(ctx, key, dep) != nil || c.Get(ctx, key, svc) != nil {
		t.Fatal("missing portal resources")
	}
	spec := dep.Spec.Template.Spec
	if len(spec.Containers) != 2 || spec.NodeSelector["kubernetes.io/arch"] != "arm64" || len(spec.Containers[0].Env) != 0 || spec.Containers[1].Env[1].ValueFrom.SecretKeyRef.Name != "dev-alice" || svc.Spec.Ports[0].TargetPort.IntVal != 8889 || status["access"] != "portal" {
		t.Fatal("portal isolation or architecture incorrect")
	}
}
