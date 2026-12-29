package filters

import (
	"context"
	"k8s.io/apiserver/pkg/authentication/user"
	k8srequest "k8s.io/apiserver/pkg/endpoints/request"
	iam "kubesphere.io/api/iam/v1alpha2"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	"kubesphere.io/kubesphere/pkg/apiserver/request"
	"testing"
)

type inventoryAccess struct {
	grant string
	admin bool
}

func (a inventoryAccess) Get(string) (*iam.User, error) {
	u := &iam.User{}
	u.Annotations = map[string]string{iam.GrantedClustersAnnotation: a.grant}
	return u, nil
}
func (a inventoryAccess) Authorize(r auth.Attributes) (auth.Decision, string, error) {
	if a.admin && r.GetVerb() == "list" && r.GetResource() == "clusters" {
		return auth.DecisionAllow, "", nil
	}
	return auth.DecisionNoOpinion, "", nil
}
func TestMemberInventoryScope(t *testing.T) {
	ctx := request.WithUser(context.Background(), &user.DefaultInfo{Name: "reader"})
	info := &request.RequestInfo{RequestInfo: &k8srequest.RequestInfo{}, Cluster: "member-176"}
	for _, a := range []inventoryAccess{{"member-1760", false}, {"member-177,member-176", false}, {"", true}} {
		m := multiclusterDispatcher{access: a, users: a}
		for _, resource := range []string{"nodes", "storageclasses", "storageclasscapabilities", "pods"} {
			info.Resource = resource
			if m.inventoryAllowed(ctx, info) != (resource == "pods" || a.admin || a.grant == "member-177,member-176") {
				t.Fatal(resource, a)
			}
		}
	}
}
