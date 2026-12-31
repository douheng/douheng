package ai

import (
	"github.com/emicklei/go-restful/v3"
	"github.com/prometheus/prometheus/promql/parser"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/authentication/user"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"net/http"
	"net/http/httptest"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"strings"
	"testing"
	"time"
)

func TestStudioActivity(t *testing.T) {
	if _, err := parser.ParseExpr(activityQuery("demo")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var p v1.Pod
	p.Labels = map[string]string{group + "/studio": "instance"}
	p.Name, p.Namespace, p.Spec.NodeName = "dev-demo", "demo", "worker"
	p.Status.Phase = v1.PodRunning
	running := &v1.ContainerStateRunning{StartedAt: meta.NewTime(now.Add(-time.Hour))}
	p.Status.ContainerStatuses = []v1.ContainerStatus{{Ready: true, State: v1.ContainerState{Running: running}}}
	p.Spec.Containers = []v1.Container{{Resources: v1.ResourceRequirements{Requests: v1.ResourceList{"nvidia.com/gpu": resource.MustParse("2")}}}}
	row := func(id, value string) sample {
		return sample{Metric: map[string]string{"namespace": "demo", "pod": "dev-demo", "node": "worker", "resource": "nvidia_com_gpu", "UUID": id}, Value: []interface{}{0, value}}
	}
	check := func(want string, rows ...sample) {
		t.Helper()
		if got := studioActivity([]v1.Pod{p}, rows, now)["instance"]; got != want {
			t.Fatalf("%s != %s", got, want)
		}
	}
	check("unknown")
	check("unknown", row("1", "0"))
	check("unknown", row("1", "0"), row("1", "0"))
	check("quiet", row("1", "0"), row("2", "0"))
	check("active", row("1", "0"), row("2", "1"))
	check("unknown", row("1", "0"), row("2", "NaN"))
	other := row("2", "0")
	other.Metric["namespace"] = "other"
	check("unknown", row("1", "0"), other)
	running.StartedAt = meta.NewTime(now.Add(-time.Minute))
	check("unknown", row("1", "0"), row("2", "0"))
}

func TestActivityEndpoint(t *testing.T) {
	t.Setenv("DOUHENG_AI_PROJECTS", "demo")
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("query"), `namespace="demo"`) {
			t.Error(r.URL)
		}
		w.Write([]byte(`{"status":"success","data":{"result":[{"metric":{"namespace":"demo","node":"worker","resource":"huawei_com_npu","pod":"dev-test","id":"0"},"value":[0,"0"]}]}}`))
	}))
	defer prom.Close()
	t.Setenv("DOUHENG_AI_PROMETHEUS", prom.URL)
	p := &v1.Pod{ObjectMeta: meta.ObjectMeta{Name: "dev-test", Namespace: "demo", Labels: map[string]string{group + "/studio": "uid1"}}}
	p.Spec.NodeName = "worker"
	p.Spec.Containers = []v1.Container{{Resources: v1.ResourceRequirements{Requests: v1.ResourceList{"huawei.com/npu": resource.MustParse("1")}}}}
	p.Status.Phase = v1.PodRunning
	p.Status.ContainerStatuses = []v1.ContainerStatus{{Ready: true, State: v1.ContainerState{Running: &v1.ContainerStateRunning{StartedAt: meta.NewTime(time.Now().Add(-time.Hour))}}}}
	routes := restful.NewContainer()
	Register(routes, fake.NewClientBuilder().WithObjects(p).Build(), auth.AuthorizerFunc(func(a auth.Attributes) (auth.Decision, string, error) {
		if a.GetNamespace() == "demo" && a.GetVerb() == "list" && (a.GetResource() == "pods" || a.GetResource() == "developmentinstances") {
			return auth.DecisionAllow, "", nil
		}
		return auth.DecisionDeny, "", nil
	}))
	r := httptest.NewRequest("GET", "/kapis/ai.douheng.cn/v1alpha1/settings?view=activity&project=demo", nil)
	r = r.WithContext(req.WithUser(r.Context(), &user.DefaultInfo{Name: "member"}))
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"uid1": "quiet"`) && !strings.Contains(w.Body.String(), `"uid1":"quiet"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
