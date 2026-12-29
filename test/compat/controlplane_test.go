package compat

import (
	"context"
	"os"
	"testing"
	"time"

	apps "k8s.io/api/apps/v1"
	autoscaling "k8s.io/api/autoscaling/v2"
	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	policy "k8s.io/api/policy/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// Set KUBEBUILDER_ASSETS to the directory containing a matching kube-apiserver and etcd.
func TestControlPlane(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("requires envtest assets")
	}
	existing := false
	e := envtest.Environment{UseExistingCluster: &existing}
	cfg, err := e.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	}()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	k, err := kubernetes.NewForConfig(cfg)
	check(err)
	v, err := k.Discovery().ServerVersion()
	check(err)
	t.Log(v.GitVersion)
	for _, gv := range []string{"apps/v1", "policy/v1", "batch/v1", "networking.k8s.io/v1", "autoscaling/v2", "discovery.k8s.io/v1"} {
		_, err := k.Discovery().ServerResourcesForGroupVersion(gv)
		check(err)
	}
	c, err := client.New(cfg, client.Options{})
	check(err)
	ns := &core.Namespace{ObjectMeta: meta.ObjectMeta{GenerateName: "douheng-"}}
	check(c.Create(ctx, ns))
	reader, err := cache.New(cfg, cache.Options{})
	check(err)
	_, err = reader.GetInformer(ctx, &core.ConfigMap{})
	check(err)
	done := make(chan error, 1)
	go func() { done <- reader.Start(ctx) }()
	if !reader.WaitForCacheSync(ctx) {
		t.Fatal("cache sync timed out")
	}
	cm := &core.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: "probe", Namespace: ns.Name}}
	check(c.Create(ctx, cm))
	cm.Data = map[string]string{"key": "updated"}
	_, err = k.CoreV1().ConfigMaps(ns.Name).Update(ctx, cm, meta.UpdateOptions{})
	check(err)
	for {
		got := &core.ConfigMap{}
		if reader.Get(ctx, client.ObjectKeyFromObject(cm), got) == nil && got.Data["key"] == "updated" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	check(c.Delete(ctx, cm))
	labels := map[string]string{"app": "probe"}
	probe := meta.ObjectMeta{Name: "probe", Namespace: ns.Name}
	selector := &meta.LabelSelector{MatchLabels: labels}
	template := core.PodTemplateSpec{
		ObjectMeta: meta.ObjectMeta{Labels: labels},
		Spec:       core.PodSpec{Containers: []core.Container{{Name: "probe", Image: "example.invalid/probe:v1"}}},
	}
	d := &apps.Deployment{ObjectMeta: probe, Spec: apps.DeploymentSpec{Selector: selector, Template: template}}
	check(c.Create(ctx, d))
	deployments := k.AppsV1().Deployments(ns.Name)
	scale, err := deployments.GetScale(ctx, d.Name, meta.GetOptions{})
	check(err)
	scale.Spec.Replicas = 2
	_, err = deployments.UpdateScale(ctx, d.Name, scale, meta.UpdateOptions{})
	check(err)
	check(c.Get(ctx, client.ObjectKeyFromObject(d), d))
	if d.Spec.Replicas == nil || *d.Spec.Replicas != 2 {
		t.Fatal("scale update not observed")
	}
	minimum := intstr.FromInt32(1)
	template.Spec.RestartPolicy = core.RestartPolicyNever
	objects := []client.Object{
		&policy.PodDisruptionBudget{ObjectMeta: probe, Spec: policy.PodDisruptionBudgetSpec{MinAvailable: &minimum, Selector: selector}},
		&batch.CronJob{ObjectMeta: probe, Spec: batch.CronJobSpec{
			Schedule: "0 0 * * *", JobTemplate: batch.JobTemplateSpec{Spec: batch.JobSpec{Template: template}},
		}},
		&netv1.Ingress{ObjectMeta: probe, Spec: netv1.IngressSpec{
			DefaultBackend: &netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: "probe", Port: netv1.ServiceBackendPort{Number: 80}}},
		}},
		&autoscaling.HorizontalPodAutoscaler{ObjectMeta: probe, Spec: autoscaling.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscaling.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: d.Name}, MaxReplicas: 3,
		}},
	}
	for _, obj := range objects {
		t.Logf("create, read, delete %T", obj)
		check(c.Create(ctx, obj))
		check(c.Get(ctx, client.ObjectKeyFromObject(obj), obj))
		check(c.Delete(ctx, obj))
	}
	check(c.Delete(ctx, d))
	cancel()
	check(<-done)
}
