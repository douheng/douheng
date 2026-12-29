package cluster

import (
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"testing"
)

func TestFederationOwnership(t *testing.T) {
	const key = "kubesphere.io/workspace"
	for _, owner := range []string{"", "system-workspace", "tenant"} {
		c := fake.NewSimpleClientset(&core.Namespace{ObjectMeta: meta.ObjectMeta{Name: kubefedNamespace, Labels: map[string]string{key: owner, "other": "keep"}}})
		result, err := createKubeFedNamespace(c, kubefedNamespace, "member", false)
		if owner == "tenant" {
			if err == nil {
				t.Fatal("tenant owner overwritten")
			}
			continue
		}
		if err != nil || result.Labels[key] != "system-workspace" || result.Labels["other"] != "keep" {
			t.Fatal(err)
		}
	}
}
