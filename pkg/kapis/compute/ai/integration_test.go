//go:build integration

package ai

import (
	"context"
	"strings"
	"testing"

	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	network "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	u "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"os"
	"path/filepath"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// Uses a disposable local API server, never the user's current kubeconfig.
func TestCRDFlow(t *testing.T) {
	installer := os.Getenv("DOUHENG_INSTALLER_DIR")
	if installer == "" {
		installer = "../../../../../ps-installer"
	}
	crds := filepath.Join(installer, "roles/ks-core/ks-core/files/ks-core/templates/ai-resources.yaml")
	local := false
	env := envtest.Environment{UseExistingCluster: &local, CRDDirectoryPaths: []string{crds, filepath.Join(filepath.Dir(crds), "development-instances.yaml")}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer env.Stop()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	k, err := client.New(cfg, client.Options{})
	check(err)
	ctx := context.Background()
	c := controller{k, "example.invalid/vllm:v0.11.0", []string{"demo"}, nil}
	for _, ns := range []string{"demo", "douheng-system"} {
		check(k.Create(ctx, &v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: ns}}))
	}
	check(k.Create(ctx, &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: "compute-pool-workers", Namespace: "douheng-system", Labels: map[string]string{group + "/managed": "pool"}}, Data: map[string]string{"enabled": "true"}}))
	t.Setenv("DOUHENG_JUPYTER_IMAGE", "example.invalid/lab:v1")
	t.Setenv("DOUHENG_CODE_IMAGE", "example.invalid/code:v1")
	t.Setenv("DOUHENG_STUDIO_DOMAIN", "studio.example.org")
	pvc := &v1.PersistentVolumeClaim{ObjectMeta: meta.ObjectMeta{Name: "home", Namespace: "demo", Labels: map[string]string{workspace: "true"}}}
	pvc.Spec.AccessModes = []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}
	pvc.Spec.Resources.Requests = v1.ResourceList{v1.ResourceStorage: resource.MustParse("2Gi")}
	check(k.Create(ctx, pvc))
	instance := obj(studio, "demo", "lab")
	instance.Object["spec"] = map[string]interface{}{"tool": "jupyterlab", "claim": "home", "claimUID": string(pvc.UID)}
	check(k.Create(ctx, instance))
	studioKey := client.ObjectKey{Namespace: "demo", Name: "dev-lab"}
	for _, n := range []int64{1, 0, 1} {
		check(k.Get(ctx, client.ObjectKeyFromObject(instance), instance))
		d := instance.Object["spec"].(map[string]interface{})
		d["replicas"] = n
		if n == 0 {
			d["tool"] = "code-server"
		}
		check(k.Update(ctx, instance))
		check(c.sync(ctx, instance))
		if status(instance, "phase") == "Error" {
			t.Fatal(instance.Object)
		}
		deployment := &apps.Deployment{}
		check(k.Get(ctx, studioKey, deployment))
		if int64(*deployment.Spec.Replicas) != n || !meta.IsControlledBy(deployment, instance) {
			t.Fatal("instance lifecycle")
		}
	}
	secret := &v1.Secret{}
	check(k.Get(ctx, studioKey, secret))
	if len(secret.Data["password"]) != 64 {
		t.Fatal("missing credential")
	}
	check(k.Get(ctx, studioKey, &network.Ingress{}))
	check(k.Get(ctx, studioKey, &v1.Service{}))
	second := obj(studio, "demo", "second")
	second.Object["spec"] = instance.Object["spec"]
	check(k.Create(ctx, second))
	check(c.sync(ctx, second))
	if status(second, "phase") != "Error" {
		t.Fatal("duplicate workspace accepted")
	}
	check(k.Delete(ctx, instance))
	check(k.Get(ctx, client.ObjectKeyFromObject(second), second))
	check(c.sync(ctx, second))
	if status(second, "phase") != "Starting" {
		t.Fatal(second.Object)
	}
	check(k.Get(ctx, client.ObjectKeyFromObject(pvc), pvc))
	if len(pvc.OwnerReferences) > 0 {
		t.Fatal("workspace must survive deletion")
	}
	m := obj(model, "demo", "qwen")
	m.Object["spec"] = map[string]interface{}{"claim": "weights", "version": "v1", "directory": "../escape"}
	if k.Create(ctx, m) == nil {
		t.Fatal("unsafe directory accepted")
	}
	m.Object["spec"].(map[string]interface{})["directory"] = "qwen"
	check(k.Create(ctx, m))
	check(c.sync(ctx, m))
	scan := &v1.Pod{}
	check(k.Get(ctx, client.ObjectKey{Namespace: "demo", Name: "scan-qwen-1"}, scan))
	if scan.Spec.Volumes[0].PersistentVolumeClaim.ClaimName != "weights" {
		t.Fatal("PVC mismatch")
	}
	check(k.Get(ctx, client.ObjectKeyFromObject(m), m))
	m.Object["status"] = map[string]interface{}{"observedGeneration": m.GetGeneration(), "phase": "Ready", "digest": strings.Repeat("f", 64)}
	check(k.Status().Update(ctx, m))
	service := obj(engine, "demo", "chat")
	service.Object["spec"] = map[string]interface{}{"pool": "workers", "model": "qwen", "gpu": "A100", "access": "NodePort"}
	check(k.Create(ctx, service))
	list := &u.UnstructuredList{}
	list.SetGroupVersionKind(obj(engine+"List", "", "").GroupVersionKind())
	check(k.List(ctx, list, client.InNamespace("demo")))
	if len(list.Items) != 1 || num(&list.Items[0], "cards") != 1 {
		t.Fatal(list.Items)
	}
	check(c.sync(ctx, &list.Items[0]))
	check(k.Get(ctx, client.ObjectKeyFromObject(service), service))
	if status(service, "phase") != "Starting" || !current(service) {
		t.Fatal(service.Object)
	}
	key := client.ObjectKey{Namespace: "demo", Name: "ai-chat"}
	svc := &v1.Service{}
	check(k.Get(ctx, key, svc))
	if svc.Spec.Ports[0].NodePort == 0 {
		t.Fatal("no node port")
	}
	dep := &apps.Deployment{}
	check(k.Get(ctx, key, dep))
	if !meta.IsControlledBy(dep, service) {
		t.Fatal("owner")
	}
	for _, count := range []int64{0, 1, 3} {
		check(k.Get(ctx, client.ObjectKeyFromObject(service), service))
		service.Object["spec"].(map[string]interface{})["replicas"] = count
		check(k.Update(ctx, service))
		check(c.sync(ctx, service))
		check(k.Get(ctx, key, dep))
		if int64(*dep.Spec.Replicas) != count {
			t.Fatal(count)
		}
	}

	for _, access := range []string{"Ingress", "ClusterIP", "NodePort"} {
		check(k.Get(ctx, client.ObjectKeyFromObject(service), service))
		spec := service.Object["spec"].(map[string]interface{})
		spec["access"], spec["host"] = access, "demo.example.org"
		check(k.Update(ctx, service))
		check(c.sync(ctx, service))
		check(k.Get(ctx, client.ObjectKeyFromObject(service), service))
		if status(service, "phase") == "Error" {
			t.Fatal(service.Object)
		}
		svc = &v1.Service{}
		check(k.Get(ctx, key, svc))
		if (svc.Spec.Ports[0].NodePort != 0) != (access == "NodePort") {
			t.Fatal(svc.Spec)
		}
		ing := &network.Ingress{}
		err := k.Get(ctx, key, ing)
		if access == "Ingress" {
			check(err)
			if ing.Spec.Rules[0].Host != "demo.example.org" {
				t.Fatal(ing.Spec)
			}
		} else if !errors.IsNotFound(err) {
			t.Fatalf("stale ingress %v", err)
		}
	}
}
