package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emicklei/go-restful/v3"
	"github.com/prometheus/prometheus/promql/parser"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	network "k8s.io/api/networking/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestLifecycle(t *testing.T) {
	ctx := context.Background()
	ns := "demo"
	m := obj(model, ns, "chat")
	m.SetUID("model-id")
	m.SetGeneration(1)
	m.Object["spec"] = map[string]interface{}{"claim": "models", "directory": "qwen"}
	o := obj(engine, ns, "test")
	o.SetUID("svc-id")
	o.SetGeneration(1)
	spec := map[string]interface{}{"model": "chat", "cards": int64(2), "parallel": int64(2), "pool": "training", "replicas": int64(1), "context": int64(8192), "memory": int64(90), "dtype": "auto", "gpu": "4090", "access": "ClusterIP"}
	o.Object["spec"] = spec
	pool := &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: "compute-pool-training", Namespace: "douheng-system", Labels: map[string]string{group + "/managed": "pool"}}, Data: map[string]string{"enabled": "true", "projects": "demo", "maxCards": "2", "placement": "spread"}}
	c := controller{Client: fake.NewClientBuilder().WithStatusSubresource(m, o).WithObjects(pool, &v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: ns}}, m, o).Build(), image: "local/vllm:v0.11.0"}
	get := func(n string, target client.Object) {
		t.Helper()
		if e := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: n}, target); e != nil {
			t.Fatal(e)
		}
	}
	if err := c.sync(ctx, m); err != nil {
		t.Fatal(err)
	}
	pod := &v1.Pod{}
	get("scan-chat-1", pod)
	if !pod.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly || *pod.Spec.AutomountServiceAccountToken {
		t.Fatal("unsafe scan")
	}
	pod.Spec.NodeName = "worker"
	if err := c.Update(ctx, pod); err != nil {
		t.Fatal(err)
	}
	for _, item := range []client.Object{
		&v1.PersistentVolumeClaim{ObjectMeta: meta.ObjectMeta{Name: "models", Namespace: ns, UID: "claim"}, Spec: v1.PersistentVolumeClaimSpec{VolumeName: "local"}},
		&v1.PersistentVolume{ObjectMeta: meta.ObjectMeta{Name: "local"}, Spec: v1.PersistentVolumeSpec{ClaimRef: &v1.ObjectReference{UID: "claim"}, PersistentVolumeSource: v1.PersistentVolumeSource{Local: &v1.LocalVolumeSource{Path: "/data/test"}}}},
		&v1.Node{ObjectMeta: meta.ObjectMeta{Name: "worker", Labels: map[string]string{group + "/pool": "training", group + "/model": "4090"}}},
	} {
		if err := c.Create(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	pod.Status.Phase = v1.PodSucceeded
	pod.Status.ContainerStatuses = []v1.ContainerStatus{{State: v1.ContainerState{Terminated: &v1.ContainerStateTerminated{Message: `{"digest":"` + strings.Repeat("a", 64) + `","files":2,"bytes":123,"weightBytes":120,"kvHeads":8,"heads":32,"headDim":128,"layers":32}`}}}}
	if err := c.Status().Update(ctx, pod); err != nil {
		t.Fatal(err)
	}
	get("chat", m)
	if err := c.sync(ctx, m); err != nil {
		t.Fatal(err)
	}
	get("chat", m)
	if status(m, "phase") != "Ready" {
		t.Fatal(m.Object)
	}
	shape := m.Object["status"].(map[string]interface{})
	if shape["kvHeads"] != int64(8) || shape["layers"] != int64(32) || shape["headDim"] != int64(128) {
		t.Fatal(shape)
	}
	if status(m, "localNode") != "worker" {
		t.Fatal(m.Object)
	}
	spec["pool"] = "other"
	if err := c.serve(ctx, o, map[string]interface{}{}); err == nil || !strings.Contains(err.Error(), "本地卷") {
		t.Fatalf("unexpected local placement result: %v", err)
	}
	spec["pool"] = "training"
	run := func() {
		t.Helper()
		if err := c.serve(ctx, o, map[string]interface{}{}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	run()
	d := &apps.Deployment{}
	get("ai-test", d)
	ps := d.Spec.Template.Spec
	if ps.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchFields[0].Values[0] != "worker" {
		t.Fatal("expected local volume node constraint")
	}
	if ps.NodeSelector[group+"/pool"] != "training" || ps.NodeSelector[group+"/model"] != "4090" || ps.Affinity == nil || ps.Affinity.PodAntiAffinity == nil || ps.Containers[0].Resources.Limits.Name("nvidia.com/gpu", "").Value() != 2 || !meta.IsControlledBy(d, o) {
		t.Fatal("invalid deployment")
	}
	// Remaining cases use the shared-storage path across different devices.
	delete(m.Object["status"].(map[string]interface{}), "localNode")
	if err := c.Status().Update(ctx, m); err != nil {
		t.Fatal(err)
	}
	spec["resource"] = "huawei.com/ub_rdma"
	if c.serve(ctx, o, map[string]interface{}{}) == nil {
		t.Fatal("accepted a non-accelerator resource")
	}
	spec["resource"], spec["gpu"] = "huawei.com/npu", "Ascend950DT"
	c.config = &settings{Runtimes: []runtimeImage{{ID: "ascend", Tool: "vllm", Device: "npu", Arch: "arm64", Image: "local/ascend:tested"}}}
	if c.serve(ctx, o, map[string]interface{}{}) == nil {
		t.Fatal("accepted default GPU image for Ascend")
	}
	spec["runtime"] = "ascend"
	run()
	get("ai-test", d)
	npu := d.Spec.Template.Spec
	if npu.RuntimeClassName == nil || *npu.RuntimeClassName != "ascend" || npu.NodeSelector["kubernetes.io/arch"] != "arm64" || npu.Containers[0].Image != "local/ascend:tested" {
		t.Fatal("wrong NPU runtime")
	}
	res := npu.Containers[0].Resources
	if npu.NodeSelector[group+"/model"] != "Ascend950DT" || npu.Tolerations[0].Key != "huawei.com/npu" ||
		len(res.Limits) != 1 || res.Limits.Name("huawei.com/npu", "").Value() != 2 || res.Requests.Name("huawei.com/npu", "").Value() != 2 {
		t.Fatal("invalid 950DT inference deployment")
	}
	delete(spec, "runtime")
	delete(spec, "resource")
	spec["gpu"] = "4090"
	run()
	get("ai-test", d)
	pending := &v1.Pod{ObjectMeta: meta.ObjectMeta{Name: "test-pending", Namespace: ns, Labels: d.Spec.Template.Labels}, Status: v1.PodStatus{Conditions: []v1.PodCondition{{Type: v1.PodScheduled, Status: v1.ConditionFalse, Reason: "Unschedulable", Message: "Insufficient nvidia.com/gpu"}}}}
	if err := c.Create(ctx, pending); err != nil {
		t.Fatal(err)
	}
	state := map[string]interface{}{}
	if err := c.serve(ctx, o, state); err != nil || state["phase"] != "Starting" || !strings.Contains(state["message"].(string), "Insufficient nvidia.com/gpu") {
		t.Fatal(state, err)
	}
	if err := c.Delete(ctx, pending); err != nil {
		t.Fatal(err)
	}
	spec["replicas"] = int64(0)
	run()
	get("ai-test", d)
	if *d.Spec.Replicas != 0 {
		t.Fatal("not stopped")
	}
	spec["replicas"] = int64(1)
	run()
	get("ai-test", d)
	if *d.Spec.Replicas != 1 {
		t.Fatal("not restarted")
	}
	spec["replicas"] = int64(3)
	spec["access"] = "Ingress"
	spec["host"] = "demo.local"
	run()
	get("ai-test", d)
	if *d.Spec.Replicas != 3 {
		t.Fatal("not scaled")
	}
	get("ai-test", &network.Ingress{})
	spec["access"] = "ClusterIP"
	run()
	if c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "ai-test"}, &network.Ingress{}) == nil {
		t.Fatal("stale ingress")
	}
	spec["cards"] = int64(4)
	spec["parallel"] = int64(4)
	if c.serve(ctx, o, map[string]interface{}{}) == nil {
		t.Fatal("limit ignored")
	}
	o.SetUID("new")
	if c.apply(ctx, o, d, true) == nil {
		t.Fatal("foreign resource")
	}
}

func TestChat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"model":"qwen"`) || strings.Contains(string(b), "untrusted") {
			t.Error(string(b))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	w := httptest.NewRecorder()
	chat(context.Background(), w, strings.NewReader(`{"messages":[{"role":"user","content":"hello"}],"model":"untrusted","max_tokens":100}`), server.URL, "qwen")
	if !w.Flushed || !strings.Contains(w.Body.String(), "DONE") {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	chat(context.Background(), w, strings.NewReader("{}"), server.URL, "qwen")
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}
func TestAPI(t *testing.T) {
	t.Setenv("DOUHENG_AI_PROJECTS", "demo")
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := parser.ParseExpr(r.URL.Query().Get("query")); err != nil {
			t.Error(err)
		}
		if strings.HasSuffix(r.URL.Path, "query_range") {
			io.WriteString(w, `{"status":"success","data":{"result":[{"metric":{"indicator":"output"},"values":[[123,"2.5"],[124,"NaN"]]}]}}`)
			return
		}
		io.WriteString(w, `{"status":"success","data":{"result":[{"metric":{"indicator":"cards","namespace":"demo"},"value":[0,"2.5"]}]}}`)
	}))
	defer prom.Close()
	t.Setenv("DOUHENG_AI_PROMETHEUS", prom.URL)
	container := restful.NewContainer()
	Register(container, fake.NewClientBuilder().Build(), nil)
	for path, code := range map[string]int{"usage?period=24h": 200, "usage?period=untrusted": 400, "namespaces/demo/metrics/test": 200, "namespaces/demo/metrics/test?period=1h": 200, "namespaces/other/metrics/test": 400, "settings": 200} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/kapis/ai.douheng.cn/v1alpha1/"+path, nil)
		container.ServeHTTP(w, r)
		if w.Code != code {
			t.Errorf("%s %d %s", path, w.Code, w.Body)
		}
		if code == 200 && path != "settings" && !strings.Contains(w.Body.String(), "2.5") {
			t.Fatal(w.Body.String())
		}
	}

}

func TestJSONChat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"stream":false`) || strings.Contains(string(b), "stream_options") {
			t.Error(string(b))
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer server.Close()
	w := httptest.NewRecorder()
	chat(context.Background(), w, strings.NewReader(`{"messages":[{"role":"user","content":"hi"}],"max_tokens":32,"stream":false}`), server.URL, "demo")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "choices") {
		t.Fatal(w.Body.String())
	}
}
