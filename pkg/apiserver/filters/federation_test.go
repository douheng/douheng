package filters

import (
	k8s "k8s.io/apiserver/pkg/endpoints/request"
	"kubesphere.io/kubesphere/pkg/apiserver/request"
	"testing"
)

func TestProtectedFederation(t *testing.T) {
	for verb, expected := range map[string]bool{"get": false, "delete": true, "update": true, "patch": true} {
		r := &request.RequestInfo{RequestInfo: &k8s.RequestInfo{Verb: verb, Resource: "namespaces", Name: "kube-federation-system"}}
		if protectedFederationNamespace(r) != expected {
			t.Fatal(verb)
		}
		r.Name = "default"
		if protectedFederationNamespace(r) {
			t.Fatal("unrelated project")
		}
	}
}
