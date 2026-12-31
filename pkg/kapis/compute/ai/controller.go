// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

// Package ai reconciles opt-in namespaced model catalogs and inference services.
package ai

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	network "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	u "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/klog/v2"
	"kubesphere.io/kubesphere/pkg/kapis/compute"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

const group = "compute.douheng.cn"
const model = "AIModel"
const engine = "InferenceService"
const label = group + "/inference"

//go:embed scan.py
var scanner string

type object = u.Unstructured
type controller struct {
	client.Client
	image    string
	projects []string
	config   *settings
}

func obj(kind, ns, name string) *object {
	o := &object{}
	o.SetGroupVersionKind(schema.GroupVersionKind{Group: group, Version: "v1alpha1", Kind: kind})
	o.SetName(name)
	o.SetNamespace(ns)
	return o
}
func str(o *object, field string) string {
	s, _, _ := u.NestedString(o.Object, "spec", field)
	return s
}

func accelerator(o *object) (v1.ResourceName, error) {
	switch str(o, "resource") {
	case "", "nvidia.com/gpu":
		return "nvidia.com/gpu", nil
	case "huawei.com/npu":
		return "huawei.com/npu", nil
	default:
		return "", fmt.Errorf("不支持的加速卡资源类型")
	}
}

func num(o *object, key string) int32 {
	v, _, _ := u.NestedInt64(o.Object, "spec", key)
	return int32(v)
}
func status(o *object, key string) string {
	v, _, _ := u.NestedString(o.Object, "status", key)
	return v
}
func current(o *object) bool {
	v, ok, _ := u.NestedInt64(o.Object, "status", "observedGeneration")
	return ok && v == o.GetGeneration()
}
func projects() []string { return strings.Fields(os.Getenv("DOUHENG_AI_PROJECTS")) }
func Start(m manager.Manager) error {
	api, err := client.New(m.GetConfig(), client.Options{Scheme: m.GetScheme()})
	if err != nil {
		return err
	}

	if os.Getenv("DOUHENG_AGENT_DISCOVERY") == "true" && os.Getenv("DOUHENG_SYSTEM_NAMESPACE") != "" {
		if err := m.Add(manager.RunnableFunc(func(ctx context.Context) error {
			discoverAgents(ctx, api, os.Getenv("DOUHENG_SYSTEM_NAMESPACE"))
			return nil
		})); err != nil {
			return err
		}
	}
	return m.Add(manager.RunnableFunc(func(ctx context.Context) error {
		for ctx.Err() == nil {
			cfg, err := loadSettings(ctx, api)
			if err != nil {
				klog.Errorf("AI configuration: %v", err)
			} else {
				c := controller{api, cfg.Image, cfg.Projects, &cfg}
				var kinds []string
				if c.image != "" || os.Getenv("DOUHENG_MODEL_SCAN_IMAGE") != "" {
					kinds = append(kinds, model, engine)
				}
				if len(cfg.StudioImages) > 0 || len(cfg.Profiles) > 0 {
					kinds = append(kinds, studio)
				}
				for _, ns := range c.projects {
					for _, kind := range kinds {
						list := &u.UnstructuredList{}
						list.SetGroupVersionKind(obj(kind+"List", "", "").GroupVersionKind())
						if err := api.List(ctx, list, client.InNamespace(ns)); err != nil {
							klog.Errorf("AI list %s/%s: %v", ns, kind, err)
							continue
						}
						for i := range list.Items {
							o := &list.Items[i]
							if o.GetDeletionTimestamp() != nil {
								continue
							}
							if err := c.sync(ctx, o); err != nil {
								klog.Errorf("AI sync %s/%s: %v", ns, o.GetName(), err)
							}
						}
					}
				}
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(12 * time.Second):
			}
		}
		return nil
	}))
}

func (c controller) sync(ctx context.Context, o *object) error {
	before := o.DeepCopy()
	state := map[string]interface{}{"observedGeneration": o.GetGeneration()}
	var err error
	if len(o.GetName()) > 40 || len(validation.IsDNS1123Label(o.GetName())) > 0 {
		err = fmt.Errorf("名称必须为不超过 40 个字符的 DNS 标签")
	} else if o.GetKind() == studio {
		err = c.develop(ctx, o, state)
	} else if o.GetKind() == model {
		err = c.scan(ctx, o, state)
	} else {
		err = c.serve(ctx, o, state)
	}
	if err != nil {
		state["phase"] = "Error"
		state["message"] = err.Error()
	}
	if reflect.DeepEqual(state, o.Object["status"]) {
		return nil
	}
	o.Object["status"] = state
	return c.Status().Patch(ctx, o, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

func metadata(o *object, name string) meta.ObjectMeta {
	return meta.ObjectMeta{Name: name, Namespace: o.GetNamespace(), OwnerReferences: []meta.OwnerReference{*meta.NewControllerRef(o, o.GroupVersionKind())}}
}
func storage(o *object) (v1.Volume, v1.VolumeMount) {
	return v1.Volume{Name: "weights", VolumeSource: v1.VolumeSource{PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{ClaimName: str(o, "claim"), ReadOnly: true}}}, v1.VolumeMount{Name: "weights", MountPath: "/weights", SubPath: str(o, "directory"), ReadOnly: true}
}
func (c controller) scan(ctx context.Context, o *object, s map[string]interface{}) error {
	if current(o) && status(o, "phase") == "Ready" {
		for k, v := range o.Object["status"].(map[string]interface{}) {
			s[k] = v
		}
		return nil
	}
	ns := o.GetNamespace()
	name := fmt.Sprintf("scan-%s-%d", o.GetName(), o.GetGeneration())
	vol, mount := storage(o)
	off := false
	deadline := int64(7200)
	pod := &v1.Pod{}
	err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, pod)
	s["phase"] = "Scanning"
	if o.GetGeneration() > 1 {
		previous := &v1.Pod{}
		key := client.ObjectKey{Namespace: ns, Name: fmt.Sprintf("scan-%s-%d", o.GetName(), o.GetGeneration()-1)}
		if c.Get(ctx, key, previous) == nil && meta.IsControlledBy(previous, o) && previous.DeletionTimestamp == nil {
			uid := previous.GetUID()
			if e := client.IgnoreNotFound(c.Delete(ctx, previous, client.Preconditions{UID: &uid})); e != nil {
				return e
			}
		}
	}
	if errors.IsNotFound(err) {
		scanImage := os.Getenv("DOUHENG_MODEL_SCAN_IMAGE")
		if scanImage == "" {
			scanImage = c.image
		}
		limits := v1.ResourceList{v1.ResourceCPU: resource.MustParse("500m"), v1.ResourceMemory: resource.MustParse("512Mi")}
		return c.Create(ctx, &v1.Pod{ObjectMeta: metadata(o, name), Spec: v1.PodSpec{AutomountServiceAccountToken: &off, RestartPolicy: v1.RestartPolicyNever, ActiveDeadlineSeconds: &deadline, Volumes: []v1.Volume{vol}, Containers: []v1.Container{{Name: "scan", Image: scanImage, Env: []v1.EnvVar{{Name: "NVIDIA_VISIBLE_DEVICES", Value: "void"}}, Resources: v1.ResourceRequirements{Limits: limits}, ImagePullPolicy: v1.PullIfNotPresent, Command: []string{"python3", "-I", "-c", scanner}, VolumeMounts: []v1.VolumeMount{mount}}}}})
	}
	if err != nil {
		return err
	}
	if !meta.IsControlledBy(pod, o) {
		return fmt.Errorf("扫描 Pod 名称冲突")
	}
	if pod.Status.Phase == v1.PodPending && len(pod.Status.ContainerStatuses) > 0 {
		if w := pod.Status.ContainerStatuses[0].State.Waiting; w != nil {
			s["message"] = w.Reason
		}
	}
	if pod.Status.Phase == v1.PodFailed {
		if len(pod.Status.ContainerStatuses) > 0 {
			if term := pod.Status.ContainerStatuses[0].State.Terminated; term != nil {
				if msg := scanErrors[term.Message]; msg != "" {
					return fmt.Errorf("模型校验失败：%s", msg)
				}
			}
		}
		return fmt.Errorf("扫描失败，请检查 PVC、目录及模型文件后重新扫描")
	}
	if pod.Status.Phase != v1.PodSucceeded || len(pod.Status.ContainerStatuses) == 0 {
		return nil
	}
	term := pod.Status.ContainerStatuses[0].State.Terminated
	var report struct {
		Digest, Architecture, Dtype, Quantization string
		MaxContext, Heads                         int64
		Bytes, Files, WeightBytes                 int64
		KVHeads, HeadDim, Layers                  int64
		ChatTemplate                              bool
	}
	if term == nil || json.Unmarshal([]byte(term.Message), &report) != nil || len(report.Digest) != 64 {
		return fmt.Errorf("扫描报告无效")
	}
	// Local volumes cannot follow the model to another GPU node. Only
	// expose the scan node after verifying the claim and volume binding.
	if pod.Spec.NodeName != "" {
		claim := &v1.PersistentVolumeClaim{}
		if e := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: str(o, "claim")}, claim); e != nil {
			return fmt.Errorf("无法确认模型卷绑定: %w", e)
		}
		pv := &v1.PersistentVolume{}
		if e := c.Get(ctx, client.ObjectKey{Name: claim.Spec.VolumeName}, pv); e != nil {
			return fmt.Errorf("无法确认模型卷位置: %w", e)
		}
		if pv.Spec.ClaimRef == nil || pv.Spec.ClaimRef.UID != claim.UID {
			return fmt.Errorf("模型卷绑定发生变化，请重新扫描")
		}
		if pv.Spec.Local != nil || pv.Spec.HostPath != nil {
			s["localNode"] = pod.Spec.NodeName
		}
	}
	s["digest"] = report.Digest
	s["bytes"] = report.Bytes
	s["files"] = report.Files
	s["architecture"] = report.Architecture
	if report.WeightBytes > 0 {
		s["dtype"], s["quantization"] = report.Dtype, report.Quantization
		s["maxContext"], s["heads"] = report.MaxContext, report.Heads
		s["weightBytes"] = report.WeightBytes
		if report.KVHeads > 0 && report.HeadDim > 0 && report.Layers > 0 && report.Heads > 0 && report.Heads%report.KVHeads == 0 {
			s["kvHeads"], s["headDim"], s["layers"] = report.KVHeads, report.HeadDim, report.Layers
		}
		s["chatTemplate"] = report.ChatTemplate
	}
	if want := str(o, "sha256"); want != "" && want != report.Digest {
		return fmt.Errorf("模型目录 SHA-256 不匹配")
	}
	s["phase"] = "Ready"
	return nil
}

// Only reconcile resources controlled by this exact CR UID.
func (c controller) apply(ctx context.Context, o *object, want client.Object, remove bool) error {
	got := reflect.New(reflect.TypeOf(want).Elem()).Interface().(client.Object)
	data, _ := json.Marshal(want)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	key := group + "/desired"
	err := c.Get(ctx, client.ObjectKeyFromObject(want), got)
	if errors.IsNotFound(err) {
		if remove {
			return nil
		}
		want.SetAnnotations(map[string]string{key: hash})
		return c.Create(ctx, want)
	}
	if err != nil {
		return err
	}
	if !meta.IsControlledBy(got, o) {
		return fmt.Errorf("%s 同名资源不属于此服务", got.GetName())
	}
	if remove {
		uid := got.GetUID()
		return client.IgnoreNotFound(c.Delete(ctx, got, client.Preconditions{UID: &uid}))
	}
	if got.GetAnnotations()[key] == hash {
		if d, ok := got.(*apps.Deployment); ok && !reflect.DeepEqual(d.Spec.Replicas, want.(*apps.Deployment).Spec.Replicas) {
			d.Spec.Replicas = want.(*apps.Deployment).Spec.Replicas
			return c.Update(ctx, d)
		}
		if svc, ok := got.(*v1.Service); ok && len(svc.Spec.Ports) > 0 {
			want.(*v1.Service).Spec.Ports[0].NodePort = svc.Spec.Ports[0].NodePort
		}
		return nil
	}
	annotations := got.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[key] = hash
	want.SetAnnotations(annotations)
	want.SetResourceVersion(got.GetResourceVersion())
	if svc, ok := want.(*v1.Service); ok {
		prev := got.(*v1.Service)
		svc.Spec.ClusterIP = prev.Spec.ClusterIP
		if svc.Spec.Type == v1.ServiceTypeNodePort && len(prev.Spec.Ports) > 0 {
			svc.Spec.Ports[0].NodePort = prev.Spec.Ports[0].NodePort
		}
	}
	return c.Update(ctx, want)
}

func (c controller) serve(ctx context.Context, o *object, s map[string]interface{}) error {
	ns, name := o.GetNamespace(), "ai-"+o.GetName()
	md := metadata(o, name)
	replicas := num(o, "replicas")
	if replicas == 0 {
		dep := &apps.Deployment{}
		err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, dep)
		if err != nil && !errors.IsNotFound(err) {
			return err
		}
		if err == nil {
			if !meta.IsControlledBy(dep, o) {
				return fmt.Errorf("同名部署冲突")
			}
			if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
				dep.Spec.Replicas = &replicas
				if err = c.Update(ctx, dep); err != nil {
					return err
				}
			}
		}
		s["phase"] = "Stopped"
		if dep.Status.Replicas > 0 {
			s["phase"] = "Stopping"
		}
		return nil
	}
	m := obj(model, ns, str(o, "model"))
	if err := c.Get(ctx, client.ObjectKeyFromObject(m), m); err != nil {
		return err
	}
	if !current(m) || status(m, "phase") != "Ready" {
		return fmt.Errorf("等待模型校验完成")
	}
	if local := status(m, "localNode"); local != "" {
		node := &v1.Node{}
		if err := c.Get(ctx, client.ObjectKey{Name: local}, node); err != nil {
			return err
		}
		if node.Labels[group+"/pool"] != str(o, "pool") || (str(o, "gpu") != "" && node.Labels[group+"/model"] != str(o, "gpu")) {
			return fmt.Errorf("模型为节点 %s 的本地卷，请选择对应资源池与设备型号或改用共享存储", local)
		}
	}
	pool := str(o, "pool")
	cm := &v1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "douheng-system", Name: "compute-pool-" + pool}, cm); err != nil {
		return err
	}
	project := &v1.Namespace{}
	if err := c.Get(ctx, client.ObjectKey{Name: ns}, project); err != nil {
		return err
	}
	cards := num(o, "cards")
	if !compute.AllowsInference(cm, project, cards) {
		return fmt.Errorf("资源池已暂停、项目未授权或超过单 Pod 卡数限制")
	}
	if cards != num(o, "parallel") {
		return fmt.Errorf("张量并行度应与单副本卡数一致")
	}
	labels := map[string]string{label: o.GetName()}
	podLabels := map[string]string{label: o.GetName(), group + "/pool": pool}
	off := false
	vol, mount := storage(m)
	device, err := accelerator(o)
	if err != nil {
		return err
	}
	if device == "huawei.com/npu" && str(o, "runtime") == "" && c.config != nil {
		prior := &apps.Deployment{}
		if c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, prior) != nil || !meta.IsControlledBy(prior, o) || len(prior.Spec.Template.Spec.Containers) == 0 || prior.Spec.Template.Spec.Containers[0].Resources.Limits.Name("huawei.com/npu", resource.DecimalSI).IsZero() {
			return fmt.Errorf("请为新建的 NPU 服务选择已验证的昇腾推理镜像")
		}
	}
	runtime, err := c.resolveEngine(o)
	if err != nil {
		return err
	}
	if err = checkShape(o, m); err != nil {
		return err
	}
	s["runtime"], s["image"] = runtime.ID, runtime.Image
	count := resource.MustParse(fmt.Sprint(cards))
	probe := &v1.Probe{ProbeHandler: v1.ProbeHandler{HTTPGet: &v1.HTTPGetAction{Path: "/health", Port: intstr.FromInt(8000)}}, PeriodSeconds: 10, TimeoutSeconds: 5, FailureThreshold: 3}
	startup := probe.DeepCopy()
	startup.FailureThreshold = 180
	shm := resource.MustParse("4Gi")
	container := v1.Container{Name: "vllm", Image: runtime.Image, ImagePullPolicy: v1.PullIfNotPresent, Command: []string{"python3", "-m", "vllm.entrypoints.openai.api_server"},
		Args:  []string{"--model", "/weights", "--served-model-name", o.GetName(), "--tensor-parallel-size", fmt.Sprint(cards), "--max-model-len", fmt.Sprint(num(o, "context")), "--gpu-memory-utilization", fmt.Sprintf("%.2f", float64(num(o, "memory"))/100), "--dtype", str(o, "dtype"), "--host", "0.0.0.0", "--port", "8000"},
		Env:   []v1.EnvVar{{Name: "HF_HUB_OFFLINE", Value: "1"}, {Name: "VLLM_NO_USAGE_STATS", Value: "1"}},
		Ports: []v1.ContainerPort{{Name: "http", ContainerPort: 8000}}, StartupProbe: startup, ReadinessProbe: probe,
		VolumeMounts: []v1.VolumeMount{mount, {Name: "shm", MountPath: "/dev/shm"}}, Resources: v1.ResourceRequirements{Limits: v1.ResourceList{device: count}, Requests: v1.ResourceList{device: count}}}
	selector := map[string]string{group + "/pool": pool}
	if runtime.Arch != "" && runtime.Arch != "multi" {
		selector["kubernetes.io/arch"] = runtime.Arch
	}
	if v := str(o, "gpu"); v != "" {
		selector[group+"/model"] = v
	}
	affinity := placementAffinity(cm, pool)
	if local := status(m, "localNode"); local != "" {
		terms := affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
		for i := range terms {
			terms[i].MatchFields = append(terms[i].MatchFields, v1.NodeSelectorRequirement{Key: "metadata.name", Operator: v1.NodeSelectorOpIn, Values: []string{local}})
		}
	}
	pod := v1.PodTemplateSpec{
		ObjectMeta: meta.ObjectMeta{
			Labels: podLabels,
			Annotations: map[string]string{
				"kubesphere.io/creator": o.GetAnnotations()["kubesphere.io/creator"],
				group + "/restart":      str(o, "restart"),
				group + "/digest":       status(m, "digest"),
			},
		},
		Spec: v1.PodSpec{
			AutomountServiceAccountToken: &off,
			Affinity:                     affinity, NodeSelector: selector,
			Tolerations: []v1.Toleration{{Key: string(device), Operator: v1.TolerationOpExists, Effect: v1.TaintEffectNoSchedule}},
			Volumes: []v1.Volume{vol, {Name: "shm", VolumeSource: v1.VolumeSource{
				EmptyDir: &v1.EmptyDirVolumeSource{Medium: v1.StorageMediumMemory, SizeLimit: &shm},
			}}},
			Containers: []v1.Container{container},
		},
	}
	if runtime.Device == "npu" && str(o, "runtime") != "" {
		class := "ascend"
		pod.Spec.RuntimeClassName = &class
	}
	dep := &apps.Deployment{ObjectMeta: md, Spec: apps.DeploymentSpec{
		Replicas: &replicas, Selector: &meta.LabelSelector{MatchLabels: labels}, Template: pod,
	}}
	zero, one := intstr.FromInt(0), intstr.FromInt(1)
	dep.Spec.Strategy = apps.DeploymentStrategy{Type: apps.RollingUpdateDeploymentStrategyType, RollingUpdate: &apps.RollingUpdateDeployment{MaxSurge: &zero, MaxUnavailable: &one}}
	exposure := str(o, "access")
	host := str(o, "host")
	if exposure == "Ingress" && len(validation.IsDNS1123Subdomain(host)) > 0 {
		return fmt.Errorf("请设置 Ingress 域名")
	}
	if err := c.apply(ctx, o, dep, false); err != nil {
		return err
	}
	svc := &v1.Service{ObjectMeta: md, Spec: v1.ServiceSpec{Selector: labels, Type: v1.ServiceTypeClusterIP, Ports: []v1.ServicePort{{Name: "http", Port: 8000, TargetPort: intstr.FromInt(8000)}}}}
	svc.Labels = labels
	if exposure == "NodePort" {
		svc.Spec.Type = v1.ServiceTypeNodePort
	}
	if err := c.apply(ctx, o, svc, false); err != nil {
		return err
	}
	pt := network.PathTypePrefix
	ing := &network.Ingress{ObjectMeta: md}
	ing.Spec.Rules = []network.IngressRule{{Host: host, IngressRuleValue: network.IngressRuleValue{HTTP: &network.HTTPIngressRuleValue{Paths: []network.HTTPIngressPath{{Path: "/", PathType: &pt, Backend: network.IngressBackend{Service: &network.IngressServiceBackend{Name: name, Port: network.ServiceBackendPort{Number: 8000}}}}}}}}}
	if err := c.apply(ctx, o, ing, exposure != "Ingress"); err != nil {
		return err
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(dep), dep); err != nil {
		return err
	}
	s["ready"] = int64(dep.Status.ReadyReplicas)
	s["updated"] = int64(dep.Status.UpdatedReplicas)
	s["available"] = int64(dep.Status.AvailableReplicas)
	s["phase"] = "Starting"
	s["stage"] = "Scheduling"
	for _, cond := range dep.Status.Conditions {
		if cond.Type == apps.DeploymentReplicaFailure && cond.Status == v1.ConditionTrue || cond.Reason == "ProgressDeadlineExceeded" {
			s["message"] = cond.Message
		}
	}
	if dep.Status.ObservedGeneration == dep.Generation && dep.Status.UpdatedReplicas == replicas && dep.Status.AvailableReplicas == replicas {
		s["phase"] = "Ready"
		s["stage"] = "Ready"
	}
	if s["phase"] != "Ready" {
		c.diagnose(ctx, ns, labels, s)
		if s["message"] == nil {
			s["message"] = "正在创建副本或加载权重，等待健康检查通过"
		}
	}
	s["endpoint"] = "http://" + name + "." + ns + ".svc:8000/v1"
	if exposure == "Ingress" {
		s["endpoint"] = "http://" + host + "/v1"
	}
	if exposure == "NodePort" {
		s["nodePort"] = int64(svc.Spec.Ports[0].NodePort)
	}
	return nil
}

func placementAffinity(cm *v1.ConfigMap, pool string) *v1.Affinity {
	affinity := &v1.Affinity{NodeAffinity: &v1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{NodeSelectorTerms: []v1.NodeSelectorTerm{{MatchExpressions: []v1.NodeSelectorRequirement{{Key: group + "/isolated", Operator: v1.NodeSelectorOpNotIn, Values: []string{"true"}}}}}}}}
	// Apply the same soft placement preferences as whole-card jobs.
	term := v1.WeightedPodAffinityTerm{Weight: 100, PodAffinityTerm: v1.PodAffinityTerm{
		TopologyKey: "kubernetes.io/hostname", NamespaceSelector: &meta.LabelSelector{},
		LabelSelector: &meta.LabelSelector{MatchLabels: map[string]string{group + "/pool": pool}},
	}}
	switch cm.Data["placement"] {
	case "pack":
		affinity.PodAffinity = &v1.PodAffinity{PreferredDuringSchedulingIgnoredDuringExecution: []v1.WeightedPodAffinityTerm{term}}
	case "spread":
		affinity.PodAntiAffinity = &v1.PodAntiAffinity{PreferredDuringSchedulingIgnoredDuringExecution: []v1.WeightedPodAffinityTerm{term}}
	}
	return affinity
}
