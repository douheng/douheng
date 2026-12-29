package compute

import (
	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	scheduling "k8s.io/api/scheduling/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDispatchAPI(t *testing.T) {
	never := v1.PreemptNever
	pc := &scheduling.PriorityClass{ObjectMeta: meta.ObjectMeta{Name: "douheng-compute-high"}, Value: 1000, PreemptionPolicy: &never}
	cm := &v1.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: faultPrefix + "node", Namespace: namespace, ResourceVersion: "1", Labels: map[string]string{ownerKey: "fault"}}, Data: map[string]string{"state": "open", "node": "worker"}}
	c := restful.NewContainer()
	Register(c, fake.NewSimpleClientset(cm, pc), listers.NewPodLister(cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})))
	check := func(method, path, body string, status int, contains string) {
		t.Helper()
		req := httptest.NewRequest(method, "/kapis/compute.douheng.cn/v1alpha1/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c.ServeHTTP(rec, req)
		if rec.Code != status || !strings.Contains(rec.Body.String(), contains) {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
	}
	check("GET", "priorities", "", 200, pc.Name)
	check("POST", "pools", `{"name":"train","placement":"random"}`, 400, "")
	check("POST", "pools", `{"name":"train","placement":"pack","enabled":true}`, 200, "pack")
	check("GET", "pools", "", 200, "pack")
	check("GET", "faults", "", 200, "worker")
	check("POST", "faults", `{"node":"worker","device":"GPU-1","issue":"XID"}`, 200, "open")
	check("PUT", "faults/"+cm.Name, `{"version":"9","state":"resolved","note":"ok"}`, 400, "")
	check("PUT", "faults/"+cm.Name, `{"version":"1","state":"handling","note":"checking"}`, 200, "handling")
	check("PUT", "faults/"+cm.Name, `{"version":"1","state":"resolved","note":"ok"}`, 200, "resolved")
	check("GET", "faults", "", 200, "checking")
	check("PUT", "faults/"+cm.Name, `{"version":"1","state":"handling","note":"late"}`, 400, "")
}
