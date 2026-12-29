// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	networking "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"kubesphere.io/kubesphere/pkg/kapis/compute"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const studio = "DevelopmentInstance"
const workspace = group + "/workspace"

func studioImages() map[string]string {
	images := map[string]string{}
	for key, env := range map[string]string{"jupyterlab": "DOUHENG_JUPYTER_IMAGE", "code-server": "DOUHENG_CODE_IMAGE"} {
		if image := os.Getenv(env); image != "" {
			images[key] = image
		}
	}
	return images
}

func (c controller) diagnose(ctx context.Context, ns string, labels map[string]string, s map[string]interface{}) {
	pods := &v1.PodList{}
	if c.List(ctx, pods, client.InNamespace(ns), client.MatchingLabels(labels)) != nil {
		return
	}
	for _, p := range pods.Items {
		if p.DeletionTimestamp != nil || p.Status.Phase == v1.PodSucceeded {
			continue
		}
		for _, cond := range p.Status.Conditions {
			if cond.Type == v1.PodScheduled && cond.Status == v1.ConditionFalse {
				if labels[label] != "" {
					s["stage"] = "Scheduling"
				}
				s["message"] = p.Name + " · " + cond.Reason + " " + cond.Message
				return
			}
		}
		for _, cs := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
			if w := cs.State.Waiting; w != nil {
				if labels[label] != "" {
					s["stage"] = "Preparing"
					switch w.Reason {
					case "ErrImagePull", "ImagePullBackOff", "InvalidImageName":
						s["stage"] = "ImageError"
					case "CrashLoopBackOff", "CreateContainerConfigError", "RunContainerError":
						s["stage"] = "StartError"
					}
				}
				s["message"] = p.Name + " · " + w.Reason
				return
			}
		}
		if labels[label] != "" && p.Status.Phase == v1.PodRunning {
			for _, cs := range p.Status.ContainerStatuses {
				if !cs.Ready && cs.State.Running != nil {
					s["stage"] = "Loading"
				}
			}
		}
	}
}

func (c controller) studioSecret(ctx context.Context, o *object, name string) error {
	secret := &v1.Secret{}
	err := c.Get(ctx, client.ObjectKey{Namespace: o.GetNamespace(), Name: name}, secret)
	if errors.IsNotFound(err) {
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return err
		}
		return c.Create(ctx, &v1.Secret{ObjectMeta: metadata(o, name), StringData: map[string]string{"password": hex.EncodeToString(key)}})
	}
	if err != nil {
		return err
	}
	if !meta.IsControlledBy(secret, o) {
		return fmt.Errorf("实例凭据名称冲突")
	}
	return nil
}

// Serialize workspace selection even when two clients submit the same PVC.
// A deleted instance leaves a reclaimable reference, never an owner on the PVC.
func (c controller) reserve(ctx context.Context, o *object, claim *v1.PersistentVolumeClaim) error {
	const key = group + "/instance"
	ref := o.GetName() + "/" + string(o.GetUID())
	prior := claim.Annotations[key]
	if prior == ref {
		return nil
	}
	if prior != "" {
		name, uid, ok := strings.Cut(prior, "/")
		if !ok {
			return fmt.Errorf("工作空间绑定标记无效")
		}
		other := obj(studio, o.GetNamespace(), name)
		err := c.Get(ctx, client.ObjectKeyFromObject(other), other)
		if err != nil && !errors.IsNotFound(err) {
			return err
		}
		if err == nil && string(other.GetUID()) == uid && str(other, "claimUID") == string(claim.UID) {
			return fmt.Errorf("工作空间已绑定实例 %s", name)
		}
		// Garbage collection of the previous Pod can lag behind CR deletion.
		pods := &v1.PodList{}
		if err := c.List(ctx, pods, client.InNamespace(o.GetNamespace()), client.MatchingLabels{group + "/studio": uid}); err != nil {
			return err
		}
		if len(pods.Items) > 0 {
			return fmt.Errorf("工作空间正在释放，请稍候")
		}
	}
	before := claim.DeepCopy()
	if claim.Annotations == nil {
		claim.Annotations = map[string]string{}
	}
	claim.Annotations[key] = ref
	return c.Patch(ctx, claim, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

func (c controller) develop(ctx context.Context, o *object, s map[string]interface{}) error {
	ns, name := o.GetNamespace(), "dev-"+o.GetName()
	md := metadata(o, name)
	labels := map[string]string{group + "/studio": string(o.GetUID())}
	dep := &apps.Deployment{ObjectMeta: md}
	replicas := num(o, "replicas")
	if deadline := str(o, "stopAt"); deadline != "" && replicas != 0 {
		when, err := time.Parse(time.RFC3339, deadline)
		if err != nil {
			return err
		}
		if !time.Now().Before(when) {
			replicas = 0
			s["message"] = "已到自动关机时间"
		}
	}
	if replicas == 0 {
		s["phase"] = "Stopped"
		err := c.Get(ctx, client.ObjectKeyFromObject(dep), dep)
		if errors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !meta.IsControlledBy(dep, o) {
			return fmt.Errorf("同名部署冲突")
		}
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
			dep.Spec.Replicas = &replicas
			if err = c.Update(ctx, dep); err != nil {
				return err
			}
		}
		if dep.Status.Replicas > 0 {
			s["phase"] = "Stopping"
		}
		return nil
	}
	tool := str(o, "tool")
	cfg := c.config
	if cfg == nil {
		d := defaults()
		cfg = &d
	}
	image := cfg.StudioImages[tool]
	var template profile
	var runtime runtimeImage
	if id := str(o, "profile"); id != "" {
		var ok bool
		template, runtime, ok = cfg.resolve(id, ns)
		if !ok || runtime.Tool != tool {
			return fmt.Errorf("模板不存在、已禁用或未向项目开放")
		}
		image = runtime.Image
	}
	if image == "" {
		return fmt.Errorf("未配置该开发镜像")
	}
	claim := &v1.PersistentVolumeClaim{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: str(o, "claim")}, claim); err != nil {
		return err
	}
	if claim.DeletionTimestamp != nil || claim.Status.Phase == v1.ClaimLost || claim.Labels[workspace] != "true" || string(claim.UID) != str(o, "claimUID") {
		return fmt.Errorf("工作空间已变更，请重新选择")
	}
	cpu, mem, cards := num(o, "cpu"), num(o, "memory"), num(o, "cards")
	if replicas != 1 || cpu < 1 || mem < 1 || cards < 0 {
		return fmt.Errorf("实例规格无效")
	}
	limits := v1.ResourceList{v1.ResourceCPU: resource.MustParse(fmt.Sprint(cpu)), v1.ResourceMemory: resource.MustParse(fmt.Sprintf("%dGi", mem))}
	selector := map[string]string{"kubernetes.io/os": "linux"}
	podLabels := map[string]string{group + "/studio": string(o.GetUID())}
	cm := &v1.ConfigMap{}
	pool := str(o, "pool")
	device, err := accelerator(o)
	if err != nil {
		return err
	}
	if template.ID != "" {
		if runtime.Arch != "multi" {
			selector["kubernetes.io/arch"] = runtime.Arch
		}
		if (runtime.Device == "cpu") != (cards == 0) || cards > 0 && ((runtime.Device == "gpu") != (device == "nvidia.com/gpu") || template.Pool != "" && template.Pool != pool || template.Model != "" && template.Model != str(o, "gpu")) {
			return fmt.Errorf("设备、型号或资源池与模板不匹配")
		}
	}
	if cards > 0 {
		if pool == "" {
			return fmt.Errorf("请选择资源池")
		}
		if err := c.Get(ctx, client.ObjectKey{Namespace: "douheng-system", Name: "compute-pool-" + pool}, cm); err != nil {
			return err
		}
		project := &v1.Namespace{}
		if err := c.Get(ctx, client.ObjectKey{Name: ns}, project); err != nil {
			return err
		}
		if !compute.AllowsInference(cm, project, cards) {
			return fmt.Errorf("资源池暂停、项目未授权或卡数超限")
		}
		limits[device] = resource.MustParse(fmt.Sprint(cards))
		selector[group+"/pool"] = pool
		podLabels[group+"/pool"] = pool
		if gpu := str(o, "gpu"); gpu != "" {
			selector[group+"/model"] = gpu
		}
	}
	if err := c.reserve(ctx, o, claim); err != nil {
		return err
	}
	if err := c.studioSecret(ctx, o, name); err != nil {
		return err
	}
	off, on := false, true
	uid := int64(1000)
	port := intstr.FromInt(8888)
	auth := "JUPYTER_TOKEN"
	command := []string{"jupyter", "lab", "--ip=0.0.0.0", "--port=8888", "--no-browser", "--ServerApp.root_dir=/workspace"}
	if tool == "code-server" {
		auth = "PASSWORD"
		command = []string{"code-server", "--bind-addr", "0.0.0.0:8888", "--auth", "password", "--disable-telemetry", "--disable-update-check", "/workspace"}
	}
	ctr := v1.Container{Name: "studio", Image: image, ImagePullPolicy: v1.PullIfNotPresent, Command: command, WorkingDir: "/workspace",
		Env:             []v1.EnvVar{{Name: auth, ValueFrom: &v1.EnvVarSource{SecretKeyRef: &v1.SecretKeySelector{LocalObjectReference: v1.LocalObjectReference{Name: name}, Key: "password"}}}},
		SecurityContext: &v1.SecurityContext{AllowPrivilegeEscalation: &off, Capabilities: &v1.Capabilities{Drop: []v1.Capability{"ALL"}}},
		Resources:       v1.ResourceRequirements{Requests: limits, Limits: limits}, VolumeMounts: []v1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}},
		Ports:          []v1.ContainerPort{{Name: "http", ContainerPort: 8888}},
		ReadinessProbe: &v1.Probe{ProbeHandler: v1.ProbeHandler{TCPSocket: &v1.TCPSocketAction{Port: port}}, PeriodSeconds: 5}}
	var keys []string
	for k := range template.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ctr.Env = append(ctr.Env, v1.EnvVar{Name: k, Value: template.Env[k]})
	}
	ctr.Args = template.Args
	spec := v1.PodSpec{AutomountServiceAccountToken: &off, NodeSelector: selector, Affinity: placementAffinity(cm, pool),
		SecurityContext: &v1.PodSecurityContext{RunAsNonRoot: &on, RunAsUser: &uid, FSGroup: &uid, SeccompProfile: &v1.SeccompProfile{Type: v1.SeccompProfileTypeRuntimeDefault}},
		Containers:      []v1.Container{ctr}, Volumes: []v1.Volume{{Name: "workspace", VolumeSource: v1.VolumeSource{PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}}}
	if cards > 0 {
		spec.Tolerations = []v1.Toleration{{Key: string(device), Operator: v1.TolerationOpExists, Effect: v1.TaintEffectNoSchedule}}
	}
	if cfg.Proxy && str(o, "profile") != "" {
		img := os.Getenv("DOUHENG_PORTAL_IMAGE")
		if img == "" || cfg.Domain == "" {
			return fmt.Errorf("未配置开发代理镜像或域名")
		}
		host := "dev-" + string(o.GetUID()) + "." + cfg.Domain
		ide := &spec.Containers[0]
		ide.Env = ide.Env[1:]
		ide.ReadinessProbe = &v1.Probe{ProbeHandler: v1.ProbeHandler{Exec: &v1.ExecAction{Command: []string{"python3", "-c", "import socket; socket.create_connection(('127.0.0.1',8888),2)"}}}, PeriodSeconds: 10, TimeoutSeconds: 4}
		ide.Command = []string{"jupyter", "lab", "--ip=127.0.0.1", "--port=8888", "--no-browser", "--ServerApp.root_dir=/workspace", "--ServerApp.allow_remote_access=True", "--IdentityProvider.token=", "--ServerApp.password="}
		if tool == "code-server" {
			ide.Command = []string{"code-server", "--bind-addr", "127.0.0.1:8888", "--auth", "none", "--disable-telemetry", "--disable-update-check", "/workspace"}
			ide.ReadinessProbe.Exec.Command = []string{"bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/8888"}
		}
		port = intstr.FromInt(8889)
		spec.Containers = append(spec.Containers, v1.Container{Name: "portal", Image: img, Command: []string{"ks-apiserver", "studio-portal"}, SecurityContext: ctr.SecurityContext, Env: []v1.EnvVar{{Name: "STUDIO_HOST", Value: host}, {Name: "STUDIO_KEY", ValueFrom: ctr.Env[0].ValueFrom}}, ReadinessProbe: &v1.Probe{ProbeHandler: v1.ProbeHandler{TCPSocket: &v1.TCPSocketAction{Port: port}}}})
		s["access"] = "portal"
	}
	dep.Spec = apps.DeploymentSpec{Replicas: &replicas, Selector: &meta.LabelSelector{MatchLabels: labels}, Strategy: apps.DeploymentStrategy{Type: apps.RecreateDeploymentStrategyType},
		Template: v1.PodTemplateSpec{ObjectMeta: meta.ObjectMeta{Labels: podLabels, Annotations: map[string]string{group + "/restart": str(o, "restart")}}, Spec: spec}}
	if err := c.apply(ctx, o, dep, false); err != nil {
		return err
	}
	svc := &v1.Service{ObjectMeta: md, Spec: v1.ServiceSpec{Selector: labels, Ports: []v1.ServicePort{{Name: "http", Port: 8888, TargetPort: port}}}}
	if err := c.apply(ctx, o, svc, false); err != nil {
		return err
	}
	domain := cfg.Domain
	ing := &networking.Ingress{ObjectMeta: md}
	if domain != "" {
		host := "dev-" + string(o.GetUID()) + "." + domain
		if len(validation.IsDNS1123Subdomain(host)) > 0 {
			return fmt.Errorf("开发域名无效")
		}
		pt := networking.PathTypePrefix
		path := networking.HTTPIngressPath{Path: "/", PathType: &pt, Backend: networking.IngressBackend{Service: &networking.IngressServiceBackend{Name: name, Port: networking.ServiceBackendPort{Number: 8888}}}}
		ing.Spec.TLS = []networking.IngressTLS{{Hosts: []string{host}}}
		ing.Spec.Rules = []networking.IngressRule{{Host: host, IngressRuleValue: networking.IngressRuleValue{HTTP: &networking.HTTPIngressRuleValue{Paths: []networking.HTTPIngressPath{path}}}}}
		s["endpoint"] = "https://" + host
	}
	if err := c.apply(ctx, o, ing, domain == ""); err != nil {
		return err
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(dep), dep); err != nil {
		return err
	}
	s["phase"] = "Starting"
	if dep.Status.ObservedGeneration == dep.Generation && dep.Status.UpdatedReplicas == 1 && dep.Status.AvailableReplicas == 1 {
		s["phase"] = "Ready"
	} else {
		for _, cond := range dep.Status.Conditions {
			if cond.Type == apps.DeploymentReplicaFailure && cond.Status == v1.ConditionTrue {
				s["message"] = cond.Message
			}
		}
		c.diagnose(ctx, ns, labels, s)
	}
	return nil
}
