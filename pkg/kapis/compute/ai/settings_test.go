package ai

import (
	"context"
	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/authentication/user"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"net/http/httptest"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"strings"
	"testing"
)

func TestRuntimeSettings(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DOUHENG_AI_PROJECTS", "demo")
	t.Setenv("DOUHENG_JUPYTER_IMAGE", "local/lab:v1")
	k := fake.NewClientBuilder().WithObjects(&v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: "demo"}}).Build()
	s, err := loadSettings(ctx, k)
	if err != nil || s.Projects[0] != "demo" || s.StudioImages["jupyterlab"] == "" {
		t.Fatal(s, err)
	}
	next := s
	next.Size = 48
	if err := writeSettings(ctx, k, s, next); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadSettings(ctx, k)
	if err != nil || loaded.Size != 48 || loaded.Version == "" {
		t.Fatal(loaded, err)
	}
	if writeSettings(ctx, k, s, next) == nil {
		t.Fatal("concurrent create accepted")
	}
	if allowed(ctx, nil, "", "update", "settings") {
		t.Fatal("anonymous access")
	}
	for _, bad := range []settings{{Size: -1}, {Size: 1, Projects: []string{"bad/ns"}}, {Size: 1, Image: "https://invalid"}, {Size: 1, Domain: "*.*"}, {Size: 1, StudioImages: map[string]string{"other": "repo/image"}}} {
		if bad.validate() == nil {
			t.Fatalf("invalid settings accepted: %+v", bad)
		}
	}
}
func TestRemovalGuard(t *testing.T) {
	o := obj(studio, "demo", "workspace")
	o.Object["spec"] = map[string]interface{}{"tool": "jupyterlab"}
	k := fake.NewClientBuilder().WithObjects(o).Build()
	s := settings{Projects: []string{"demo"}, StudioImages: map[string]string{"jupyterlab": "local/lab:v1"}}
	if s.guard(context.Background(), k, settings{Projects: s.Projects}) == nil {
		t.Fatal("removed active tool")
	}
	if s.guard(context.Background(), k, settings{}) == nil {
		t.Fatal("removed active project")
	}
}

func TestSettingsRBAC(t *testing.T) {
	t.Setenv("DOUHENG_AI_PROJECTS", "demo hidden")
	k := fake.NewClientBuilder().WithObjects(&v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: "demo"}}).Build()
	routes := restful.NewContainer()
	Register(routes, k, auth.AuthorizerFunc(func(a auth.Attributes) (auth.Decision, string, error) {
		if a.GetUser().GetName() == "reader" && a.GetResource() == "pods" && a.GetVerb() == "list" && a.GetNamespace() == "demo" && a.GetAPIGroup() == "" {
			return auth.DecisionAllow, "", nil
		}
		if a.GetUser().GetName() == "admin" || a.GetNamespace() == "demo" && a.GetResource() == "developmentinstances" {
			return auth.DecisionAllow, "", nil
		}
		return auth.DecisionDeny, "", nil
	}))
	call := func(userName, method, path, body string, code int) string {
		r := httptest.NewRequest(method, "/kapis/ai.douheng.cn/v1alpha1/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(req.WithUser(r.Context(), &user.DefaultInfo{Name: userName}))
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s %s %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("admin", "GET", "settings?view=activity&project=unopened", "", 403)
	call("member", "GET", "settings?view=activity&project=demo", "", 403)
	call("admin", "GET", "settings?view=usage&project=unopened", "", 403)
	call("member", "GET", "settings?view=usage&project=demo", "", 403)
	visible := call("reader", "GET", "settings?view=usage&project=demo", "", 200)
	if !strings.Contains(visible, "tasks") || strings.Contains(visible, "quotas") {
		t.Fatal(visible)
	}
	call("reader", "GET", "settings?view=usage&project=hidden", "", 403)
	body := call("member", "GET", "settings?view=studio", "", 200)
	if strings.Contains(body, "hidden") || !strings.Contains(body, "demo") {
		t.Fatal(body)
	}
	call("member", "GET", "environment", "", 403)
	call("member", "POST", "imagechecks", "{}", 403)
	call("member", "PUT", "settings", "{}", 403)
	call("admin", "POST", "imagechecks", `{"arch":"unsupported"}`, 400)
	t.Setenv("DOUHENG_AI_PROJECTS", "demo")
	data := `{"projects":["demo"],"studioImages":{"jupyterlab":"registry.local/dev/lab:v1"},"size":30}`
	call("admin", "PUT", "settings", data, 200)
	call("admin", "PUT", "settings", data, 409)
	if !strings.Contains(call("member", "GET", "settings?view=studio", "", 200), "registry.local/dev/lab:v1") {
		t.Fatal("missing configured image")
	}
}
