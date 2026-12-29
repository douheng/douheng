//go:build integration

package native

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/emicklei/go-restful/v3"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	cfg "k8s.io/client-go/tools/clientcmd/api"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	ksfake "kubesphere.io/kubesphere/pkg/client/clientset/versioned/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func startPlane(t *testing.T) (kubernetes.Interface, string) {
	t.Helper()
	env := &envtest.Environment{}
	config, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := env.Stop(); e != nil {
			t.Error(e)
		}
	})
	k, err := kubernetes.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.NewConfig()
	c.CurrentContext = "test"
	c.Contexts["test"] = &cfg.Context{Cluster: "test", AuthInfo: "test"}
	c.Clusters["test"] = &cfg.Cluster{Server: config.Host, CertificateAuthorityData: config.CAData}
	c.AuthInfos["test"] = &cfg.AuthInfo{ClientCertificateData: config.CertData, ClientKeyData: config.KeyData}
	raw, err := clientcmd.Write(*c)
	if err != nil {
		t.Fatal(err)
	}
	return k, string(raw)
}

func TestNativeTwoControlPlanes(t *testing.T) {
	ctx := context.Background()
	host, _ := startPlane(t)
	east, a := startPlane(t)
	west, b := startPlane(t)
	_, err := host.CoreV1().Namespaces().Create(ctx, &core.Namespace{ObjectMeta: meta.ObjectMeta{Name: space}}, meta.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ws := restful.NewContainer()
	Register(ws, host, ksfake.NewSimpleClientset(), access{})
	call := func(method, path string, body interface{}, result interface{}) {
		t.Helper()
		payload, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/kapis/native.douheng.cn/v1alpha1/native"+path, bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		ws.ServeHTTP(w, r.WithContext(req.WithUser(ctx, &user.DefaultInfo{Name: "admin"})))
		if w.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	enroll := func(name, config string) cluster {
		var c cluster
		in := input{Name: name, Config: config}
		call("POST", "previews", in, &c)
		in.UID = c.UID
		call("POST", "clusters", in, &c)
		if !c.Ready || c.Revision == "" || c.Version == "" {
			t.Fatal("incomplete enrollment")
		}
		return c
	}
	first, second := enroll("east", a), enroll("west", b)
	if first.UID == second.UID {
		t.Fatal("identities collided")
	}
	var list struct{ Items []cluster }
	call("GET", "clusters", nil, &list)
	if len(list.Items) != 2 {
		t.Fatal("expected two native clusters")
	}
	labels := map[string]string{"app": "sample"}
	obj, err := east.AppsV1().Deployments("default").Create(ctx, &apps.Deployment{ObjectMeta: meta.ObjectMeta{Name: "sample"}, Spec: apps.DeploymentSpec{Selector: &meta.LabelSelector{MatchLabels: labels}, Template: core.PodTemplateSpec{ObjectMeta: meta.ObjectMeta{Labels: labels}, Spec: core.PodSpec{Containers: []core.Container{{Name: "demo", Image: "example.invalid/demo"}}}}}}, meta.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	base := "clusters/" + first.UID
	var deployments struct{ Items []map[string]interface{} }
	call("GET", base+"/resources?resource=deployments&namespace=default", nil, &deployments)
	if len(deployments.Items) != 1 {
		t.Fatal("missing deployment")
	}
	call("PUT", base+"/scale?resource=deployments&namespace=default&name=sample", map[string]interface{}{"uid": obj.UID, "resourceVersion": obj.ResourceVersion, "replicas": 2}, nil)
	sts, err := east.AppsV1().StatefulSets("default").Create(ctx, &apps.StatefulSet{ObjectMeta: meta.ObjectMeta{Name: "store"}, Spec: apps.StatefulSetSpec{ServiceName: "store", Selector: obj.Spec.Selector, Template: obj.Spec.Template}}, meta.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	scale := base + "/scale?resource=statefulsets&namespace=default&name=store"
	call("GET", scale, nil, nil)
	call("PUT", scale, map[string]interface{}{"uid": sts.UID, "resourceVersion": sts.ResourceVersion, "replicas": 2}, nil)
	current, err := east.AppsV1().StatefulSets("default").GetScale(ctx, "store", meta.GetOptions{})
	if err != nil || current.Spec.Replicas != 2 {
		t.Fatal("stateful scale failed", err)
	}
	call("DELETE", base+"?revision="+first.Revision, nil, nil)
	obj, err = east.AppsV1().Deployments("default").Get(ctx, "sample", meta.GetOptions{})
	if err != nil || *obj.Spec.Replicas != 2 {
		t.Fatal("workload not retained")
	}
	other, err := west.AppsV1().Deployments("default").List(ctx, meta.ListOptions{})
	if err != nil || len(other.Items) != 0 {
		t.Fatal("unrelated cluster affected")
	}
	call("GET", "clusters/"+second.UID+"/resources?resource=namespaces", nil, nil)
}
