package native

import (
	"context"
	"github.com/emicklei/go-restful/v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"net/http/httptest"
	"testing"
)

func TestOwnedHistory(t *testing.T) {
	p := &unstructured.Unstructured{}
	p.SetKind("Deployment")
	p.SetName("a")
	p.SetUID("uid")
	p.SetNamespace("team")
	i := &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{"labels": map[string]interface{}{"pod-template-hash": "remove"}}, "spec": map[string]interface{}{}}}}}
	i.SetNamespace("team")
	i.SetAnnotations(map[string]string{"deployment.kubernetes.io/revision": "2"})
	if _, ok := ownedRevision(p, i, "replicasets"); ok {
		t.Fatal("accepted unowned history")
	}
	i.Object["metadata"].(map[string]interface{})["ownerReferences"] = []interface{}{map[string]interface{}{"name": "a", "kind": "Deployment", "uid": "uid", "controller": true}}
	r, ok := ownedRevision(p, i, "replicasets")
	if !ok || r.Revision != 2 {
		t.Fatal("wrong revision")
	}
	if _, found, _ := unstructured.NestedString(r.Template, "metadata", "labels", "pod-template-hash"); found {
		t.Fatal("controller hash leaked")
	}
	p.SetUID("new")
	if _, ok := ownedRevision(p, i, "replicasets"); ok {
		t.Fatal("stale owner")
	}
}

func TestHistoryOnlyOnManifest(t *testing.T) {
	req := restful.NewRequest(httptest.NewRequest("POST", "/changes?resource=deployments&namespace=default&name=demo&history=true", nil))
	_, err := (&server{}).change(context.Background(), req, cluster{}, nil, "change")
	if err == nil || err.Code != 400 || err.Message != "历史版本仅支持在清单接口读取" {
		t.Fatalf("expected rejection of history on write, got %v", err)
	}
}
