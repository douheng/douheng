package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	autoscaling "k8s.io/api/autoscaling/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emicklei/go-restful/v3"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	memberapi "kubesphere.io/api/cluster/v1alpha1"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	ksfake "kubesphere.io/kubesphere/pkg/client/clientset/versioned/fake"
)

type access struct{}

func (access) Authorize(a auth.Attributes) (auth.Decision, string, error) {
	if a.GetUser().GetName() == "admin" || a.GetUser().GetName() == "reader" && ((a.GetResource() == Resource && a.GetVerb() == "list" && a.GetName() == "") || (a.GetResource() == Resource && a.GetName() == "east-id" && a.GetVerb() == "get") || (a.GetResource() == "pods" && a.GetName() == "east-id.team" && a.GetVerb() == "list")) {
		return auth.DecisionAllow, "", nil
	}
	return auth.DecisionDeny, "", nil
}

func rawCluster(t *testing.T, uid string) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer remote-only" || r.Header.Get("Impersonate-User") != "" {
			t.Error("unexpected credential forwarding")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/kube-system":
			fmt.Fprintf(w, `{"metadata":{"uid":%q}}`, uid)
		case "/apis/metrics.k8s.io/v1beta1/nodes":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"worker-01","labels":{"test":"hidden-value"}},"usage":{"cpu":"120m","memory":"32Mi"}}]}`)
		case "/api/v1/namespaces/douheng-system/services/:dh-apiserver:/proxy/kapis/version":
			fmt.Fprint(w, `{"gitVersion":"v3.4.1"}`)
		case "/api/v1/namespaces/douheng-system/configmaps/douheng-config":
			fmt.Fprint(w, `{"data":{"kubesphere.yaml":"authentication: {jwtSecret: hidden-value}\nmulticluster: {clusterRole: member}"}}`)
		case "/version":
			fmt.Fprint(w, `{"gitVersion":"v1.34.0"}`)
		case "/api/v1/nodes":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"worker-01"}}]}`)
		case "/api/v1/namespaces/team/pods":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"pod-a","annotations":{"internal":"hidden-value"}},"status":{"phase":"Running"}}]}`)
		case "/api/v1/namespaces/team/pods/pod-a":
			fmt.Fprint(w, `{"metadata":{"name":"pod-a","uid":"v1"},"spec":{"containers":[{"name":"demo"}]}}`)
		case "/api/v1/namespaces/team/pods/pod-a/log":
			if r.URL.Query().Get("tailLines") != "100" || r.URL.Query().Get("limitBytes") != "262144" {
				t.Error("missing log limits")
			}
			fmt.Fprint(w, "sample output")
		case "/api/v1/namespaces/team/configmaps":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"test"},"data":{"sample":"hidden-value"}}]}`)
		case "/api/v1/namespaces/team/events":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"x"},"type":"Warning","reason":"BackOff","message":"hidden-value","involvedObject":{"kind":"Pod","name":"pod-a"}}]}`)
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			fmt.Fprint(w, `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`)
		case "/apis/apps/v1", "/apis/storage.k8s.io/v1":
			fmt.Fprint(w, `{"resources":[{"name":"example"}]}`)
		case "/apis/metrics.k8s.io/v1beta1", "/apis/snapshot.storage.k8s.io/v1", "/apis/monitoring.coreos.com/v1", "/apis/logging.kubesphere.io/v1alpha2":
			http.NotFound(w, r)
		case "/apis/apps/v1/namespaces/team/deployments/demo/scale":
			if r.Method == "PUT" {
				body, _ := io.ReadAll(r.Body)
				obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, nil)
				scale, ok := obj.(*autoscaling.Scale)
				if err != nil || !ok || scale.Spec.Replicas != 3 || scale.ResourceVersion != "7" {
					t.Error("wrong scale body")
				}
			}
			fmt.Fprint(w, `{"apiVersion":"autoscaling/v1","kind":"Scale","metadata":{"name":"demo","resourceVersion":"7","uid":"workload"},"spec":{"replicas":2}}`)
		default:
			t.Errorf("unexpected remote API %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	return fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: prod\ncontexts:\n- name: prod\n  context: {cluster: c, user: u}\nclusters:\n- name: c\n  cluster: {server: %s, certificate-authority-data: %s}\nusers:\n- name: u\n  user: {token: remote-only}\n", srv.URL, ca)
}

func TestNativeLifecycle(t *testing.T) {
	host := fake.NewSimpleClientset(&core.Namespace{ObjectMeta: meta.ObjectMeta{Name: "kube-system", UID: "host-uid"}})
	ws := restful.NewContainer()
	platform := ksfake.NewSimpleClientset()
	Register(ws, host, platform, access{})
	call := func(who, method, path string, body interface{}, status int) string {
		t.Helper()
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/kapis/native.douheng.cn/v1alpha1/native"+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer host-only")
		r.Header.Set("Impersonate-User", "fake")
		r = r.WithContext(req.WithUser(r.Context(), &user.DefaultInfo{Name: who}))
		w := httptest.NewRecorder()
		ws.ServeHTTP(w, r)
		text := w.Body.String()
		if strings.Contains(text, "remote-only") || strings.Contains(text, "hidden-value") {
			t.Fatal("response leaked private data")
		}
		if w.Code != status {
			t.Fatalf("%s %s expected %d got %d %s", method, path, status, w.Code, text)
		}
		return text
	}
	east := input{Name: "east", Config: rawCluster(t, "east-id")}
	call("anonymous", "POST", "previews", east, 403)
	out := call("admin", "POST", "previews", east, 200)
	if !strings.Contains(out, "worker-01") || !strings.Contains(out, "unknown") {
		t.Fatal(out)
	}
	secrets := host.CoreV1().Secrets(space)
	ctx := context.Background()
	list, _ := secrets.List(ctx, meta.ListOptions{})
	if len(list.Items) != 0 {
		t.Fatal("preview wrote a secret")
	}
	east.UID = "wrong"
	call("admin", "POST", "clusters", east, 422)
	east.UID = "east-id"
	call("admin", "POST", "clusters", east, 200)
	call("admin", "POST", "clusters", east, 409)
	if CheckConflict(ctx, host, "another", east.UID, "") == nil || CheckConflict(ctx, host, east.Name, "other-id", "") == nil {
		t.Fatal("legacy enrollment did not detect native identity")
	}
	self := input{Name: "self", Config: rawCluster(t, "host-uid")}
	call("admin", "POST", "previews", self, 409)
	west := input{Name: "west", UID: "west-id", Config: rawCluster(t, "west-id")}
	call("admin", "POST", "clusters", west, 200)
	if !strings.Contains(call("admin", "GET", "clusters", nil, 200), "west-id") {
		t.Fatal("missing second cluster")
	}
	path := "clusters/east-id/"
	visible := call("reader", "GET", "clusters", nil, 200)
	var page struct {
		Items []memberView `json:"items"`
	}
	if json.Unmarshal([]byte(visible), &page) != nil || len(page.Items) != 1 || page.Items[0].UID != "east-id" || strings.Contains(visible, "remote-only") || strings.Join(page.Items[0].Actions, ",") != "get" || page.Items[0].Role != "member" {
		t.Fatal("incorrect member grants or scope", visible)
	}
	call("reader", "GET", "clusters/west-id/resources?resource=nodes", nil, 403)
	pods := call("reader", "GET", path+"resources?resource=pods&namespace=team", nil, 200)
	var permissions struct {
		Grants map[string]bool `json:"grants"`
	}
	if json.Unmarshal([]byte(pods), &permissions) != nil || len(permissions.Grants) == 0 {
		t.Fatal("missing pod grants")
	}
	for verb, granted := range permissions.Grants {
		if granted {
			t.Fatalf("list-only user granted %s", verb)
		}
	}
	call("reader", "GET", path+"resources?resource=pods&namespace=other", nil, 403)
	call("admin", "GET", path+"resources?resource=secrets", nil, 403)
	call("admin", "GET", path+"resources?resource=configmaps&namespace=team", nil, 200)
	logs := path + "logs?namespace=team&name=pod-a&container=demo&lines=100&uid="
	call("reader", "GET", logs+"v1", nil, 403)
	call("admin", "GET", logs+"old", nil, 409)
	if !strings.Contains(call("admin", "GET", logs+"v1", nil, 200), "sample output") {
		t.Fatal("missing logs")
	}
	call("admin", "GET", strings.Replace(logs, "lines=100", "lines=2000", 1)+"v1", nil, 400)
	call("admin", "GET", path+"terminal?namespace=kube-system&name=pod-a&container=demo&uid=v1", nil, 403)
	change := path + "changes?namespace=team&name=test&resource="
	inputBody := map[string]interface{}{"verb": "create", "manifest": map[string]string{"kind": "Secret"}}
	call("admin", "POST", change+"secrets", inputBody, 400)
	call("admin", "POST", change+"configmaps", inputBody, 400)
	call("reader", "POST", change+"configmaps", inputBody, 403)
	call("admin", "POST", change+"configmaps", map[string]string{"verb": "delete"}, 400)
	call("admin", "POST", strings.Replace(change, "team", "kube-system", 1)+"configmaps", inputBody, 403)
	call("admin", "POST", path+"refresh", nil, 200)
	scale := path + "scale?resource=deployments&namespace=team&name=demo"
	payload := map[string]interface{}{"uid": "workload", "resourceVersion": "6", "replicas": 3}
	call("reader", "PUT", scale, payload, 403)
	call("reader", "GET", scale, nil, 403)
	call("admin", "GET", scale, nil, 200)
	call("admin", "GET", path+"scale?resource=deployments&namespace=kube-system&name=demo", nil, 403)
	for _, r := range []string{"events", "jobs", "ingresses", "persistentvolumeclaims", "statefulsets", "daemonsets"} {
		call("reader", "GET", path+"resources?resource="+r+"&namespace=team", nil, 403)
		call("admin", "GET", path+"resources?resource="+r, nil, 400)
	}
	if !strings.Contains(call("admin", "GET", path+"resources?resource=events&namespace=team", nil, 200), "BackOff") {
		t.Fatal("missing event reason")
	}
	call("admin", "PUT", scale, payload, 409)
	payload["resourceVersion"] = "7"
	call("admin", "PUT", scale, payload, 200)
	sec, _ := secrets.Get(ctx, prefix+"east-id", meta.GetOptions{})
	sec.ResourceVersion = "9"
	if _, e := secrets.Update(ctx, sec, meta.UpdateOptions{}); e != nil {
		t.Fatal(e)
	}
	call("reader", "GET", path+"metrics", nil, 403)
	if !strings.Contains(call("admin", "GET", path+"metrics", nil, 200), "120") {
		t.Fatal("missing cpu metrics")
	}
	call("reader", "POST", path+"upgrade", east, 403)
	call("admin", "POST", path+"upgrade", east, 409)
	west.Revision = "9"
	call("admin", "PUT", path+"credential", west, 422)
	east.Revision = "9"
	call("admin", "PUT", path+"credential", east, 200)
	call("admin", "DELETE", "clusters/east-id?revision=8", nil, 409)
	call("admin", "DELETE", "clusters/east-id?revision=9", nil, 200)
	call("admin", "GET", path+"resources?resource=nodes", nil, 404)
	call("admin", "GET", "clusters/west-id/resources?resource=nodes", nil, 200)
	sec, _ = secrets.Get(ctx, prefix+"west-id", meta.GetOptions{})
	sec.ResourceVersion = "9"
	if _, err := secrets.Update(ctx, sec, meta.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	upgrade := "clusters/west-id/upgrade"
	body := map[string]string{"uid": "west-id", "revision": "9", "kubeconfig": east.Config}
	call("admin", "POST", upgrade, body, 422)
	body["kubeconfig"] = west.Config
	call("admin", "POST", upgrade, body, 422)
	_, err := host.CoreV1().ConfigMaps(space).Create(ctx, &core.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: "douheng-config"}, Data: map[string]string{"kubesphere.yaml": "authentication: {jwtSecret: hidden-value}"}}, meta.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	call("admin", "POST", upgrade, body, 200)
	if list, _ := platform.ClusterV1alpha1().Clusters().List(ctx, meta.ListOptions{}); len(list.Items) != 0 {
		t.Fatal("preview enrolled cluster")
	}
	body["confirm"] = "east"
	call("admin", "POST", upgrade, body, 409)
	body["confirm"] = "west"
	failNext := true
	platform.PrependReactor("create", "clusters", func(clienttesting.Action) (bool, runtime.Object, error) {
		if failNext {
			failNext = false
			return true, nil, fmt.Errorf("hidden-value")
		}
		return false, nil, nil
	})
	call("admin", "POST", upgrade, body, 409)
	call("admin", "GET", "clusters/west-id/resources?resource=nodes", nil, 200)
	call("admin", "POST", upgrade, body, 200)
	if c, err := platform.ClusterV1alpha1().Clusters().Get(ctx, "west", meta.GetOptions{}); err != nil || !c.Spec.JoinFederation || c.Spec.Connection.Type != "direct" {
		t.Fatal("missing enhanced member", err)
	}
	finish := map[string]interface{}{"uid": "west-id", "revision": "9", "confirm": "west", "finish": true}
	call("admin", "POST", upgrade, finish, 409)
	members := platform.ClusterV1alpha1().Clusters()
	member, _ := members.Get(ctx, "west", meta.GetOptions{})
	member.Status.UID = "west-id"
	if _, err := members.Update(ctx, member, meta.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	call("admin", "POST", upgrade, finish, 409)
	member.Status.Conditions = []memberapi.ClusterCondition{{Type: memberapi.ClusterReady, Status: core.ConditionTrue}}
	if _, err := members.Update(ctx, member, meta.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	call("admin", "POST", upgrade, finish, 200)
	call("admin", "GET", "clusters/west-id/resources?resource=nodes", nil, 404)
}
func TestNativeInvalid(t *testing.T) {
	good := rawCluster(t, "east")
	for _, bad := range []string{strings.Replace(good, "https://", "http://", 1), strings.Replace(good, "token: remote-only", "tokenFile: local", 1), strings.Replace(good, "server:", "insecure-skip-tls-verify: true, server:", 1), strings.Replace(good, "token: remote-only", "exec: {command: cmd}", 1)} {
		if _, _, e := parse([]byte(bad)); e == nil {
			t.Fatal("accepted unsafe credential")
		}
	}
}
