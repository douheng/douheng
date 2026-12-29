// Modified by PanShu contributors in 2026.
/*
Copyright 2020 The KubeSphere Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package filters

import (
	"context"
	iam "kubesphere.io/api/iam/v1alpha2"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"

	"fmt"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/proxy"
	"k8s.io/apiserver/pkg/endpoints/handlers/responsewriters"
	"k8s.io/klog/v2"
	clusterv1alpha1 "kubesphere.io/api/cluster/v1alpha1"

	"kubesphere.io/kubesphere/pkg/apiserver/request"
	"kubesphere.io/kubesphere/pkg/utils/clusterclient"
)

const proxyURLFormat = "/api/v1/namespaces/douheng-system/services/:dh-apiserver:/proxy%s"

type memberUsers interface {
	Get(string) (*iam.User, error)
}
type multiclusterDispatcher struct {
	access auth.Authorizer
	users  memberUsers
	next   http.Handler
	clusterclient.ClusterClients
}

// WithMulticluster forward request to desired cluster based on request cluster name
// which included in request path clusters/{cluster}
func WithMulticluster(next http.Handler, clusterClient clusterclient.ClusterClients, access auth.Authorizer, users memberUsers) http.Handler {
	if clusterClient == nil {
		klog.V(4).Infof("Multicluster dispatcher is disabled")
		return next
	}
	return &multiclusterDispatcher{access: access, users: users,
		next:           next,
		ClusterClients: clusterClient,
	}
}

func (m *multiclusterDispatcher) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	info, ok := request.RequestInfoFrom(req.Context())
	if !ok {
		responsewriters.InternalError(w, req, fmt.Errorf("no RequestInfo found in the context"))
		return
	}
	if protectedFederationNamespace(info) {
		responsewriters.WriteRawJSON(http.StatusForbidden, metav1.Status{Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: 403, Message: "联邦系统项目由平台管理，不能直接修改、分配或删除"}, w)
		return
	}
	if info.Cluster == "" {
		m.next.ServeHTTP(w, req)
		return
	}

	cluster, err := m.Get(info.Cluster)
	if err != nil {
		if errors.IsNotFound(err) {
			responsewriters.WriteRawJSON(http.StatusBadRequest, errors.NewBadRequest(fmt.Sprintf("cluster %s not exists", info.Cluster)), w)
		} else {
			responsewriters.InternalError(w, req, err)
		}
		return
	}

	// request cluster is host cluster, no need go through agent
	if m.IsHostCluster(cluster) {
		req.URL.Path = strings.Replace(req.URL.Path, fmt.Sprintf("/clusters/%s", info.Cluster), "", 1)
		m.next.ServeHTTP(w, req)
		return
	}

	if !m.inventoryAllowed(req.Context(), info) {
		responsewriters.WriteRawJSON(http.StatusForbidden, metav1.Status{Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: 403, Message: "没有该成员集群的清单访问权限"}, w)
		return
	}
	if !m.IsClusterReady(cluster) {
		responsewriters.InternalError(w, req, fmt.Errorf("cluster %s is not ready", cluster.Name))
		return
	}

	innCluster := m.GetInnerCluster(cluster.Name)
	if innCluster == nil {
		responsewriters.InternalError(w, req, fmt.Errorf("cluster %s is not ready", cluster.Name))
		return
	}

	transport := http.DefaultTransport

	// change request host to actually cluster hosts
	u := *req.URL
	u.Path = strings.Replace(u.Path, fmt.Sprintf("/clusters/%s", info.Cluster), "", 1)

	// if cluster connection is direct and kubesphere apiserver endpoint is empty
	// we use kube-apiserver proxy way
	if cluster.Spec.Connection.Type == clusterv1alpha1.ConnectionTypeDirect &&
		len(cluster.Spec.Connection.KubeSphereAPIEndpoint) == 0 {

		u.Scheme = innCluster.KubernetesURL.Scheme
		u.Host = innCluster.KubernetesURL.Host
		u.Path = fmt.Sprintf(proxyURLFormat, u.Path)
		transport = innCluster.Transport

		// The reason we need this is kube-apiserver doesn't behave like a standard proxy, it will strip
		// authorization header of proxy requests. Use custom header to avoid stripping by kube-apiserver.
		// https://github.com/kubernetes/kubernetes/issues/38775#issuecomment-277915961
		// We first copy req.Header['Authorization'] to req.Header['X-KubeSphere-Authorization'] before sending
		// designated cluster kube-apiserver, then copy req.Header['X-KubeSphere-Authorization'] to
		// req.Header['Authorization'] before authentication.
		req.Header.Set("X-KubeSphere-Authorization", req.Header.Get("Authorization"))

		// If cluster kubeconfig using token authentication, transport will not override authorization header,
		// this will cause requests reject by kube-apiserver since kubesphere authorization header is not
		// acceptable. Delete this header is safe since we are using X-KubeSphere-Authorization.
		// https://github.com/kubernetes/client-go/blob/master/transport/round_trippers.go#L285
		req.Header.Del("Authorization")

		// Dirty trick again. The kube-apiserver apiserver proxy rejects all proxy requests with dryRun parameter
		// https://github.com/kubernetes/kubernetes/pull/66083
		// Really don't understand why they do this. And here we are, bypass with replacing 'dryRun'
		// with dryrun and switch bach before send to kube-apiserver on the other side.
		if len(u.Query()["dryRun"]) != 0 {
			req.URL.RawQuery = strings.Replace(req.URL.RawQuery, "dryRun", "dryrun", 1)
		}

		// kube-apiserver lost query string when proxy websocket requests, there are several issues opened
		// tracking this, like https://github.com/kubernetes/kubernetes/issues/89360. Also there is a promising
		// PR aim to fix this, but it's unlikely it will get merged soon. So here we are again. Put raw query
		// string in Header and extract it on member cluster.
		if httpstream.IsUpgradeRequest(req) && len(req.URL.RawQuery) != 0 {
			req.Header.Set("X-KubeSphere-Rawquery", req.URL.RawQuery)
		}
	} else {
		// everything else goes to ks-apiserver, since our ks-apiserver has the ability to proxy kube-apiserver requests
		u.Host = innCluster.KubesphereURL.Host
		u.Scheme = innCluster.KubesphereURL.Scheme
	}

	httpProxy := proxy.NewUpgradeAwareHandler(&u, transport, false, false, &responder{})
	httpProxy.UpgradeTransport = proxy.NewUpgradeRequestRoundTripper(transport, transport)
	httpProxy.ServeHTTP(w, req)
}

func protectedFederationNamespace(info *request.RequestInfo) bool {
	if info.Resource != "namespaces" || info.Name != "kube-federation-system" || info.Subresource != "" {
		return false
	}
	switch info.Verb {
	case "update", "patch", "delete":
		return info.APIGroup == "" || info.APIGroup == "tenant.kubesphere.io"
	}
	return false
}

// The old member's authenticated role grants these reads even to non-members.
// Mirror tenant cluster visibility before forwarding. The member still applies
// its own RBAC. Leave workspace and project requests on their existing path.
func (m *multiclusterDispatcher) inventoryAllowed(ctx context.Context, info *request.RequestInfo) bool {
	switch info.Resource {
	case "nodes", "storageclasses", "storageclasscapabilities":
	default:
		return true
	}
	u, ok := request.UserFrom(ctx)
	if !ok || u.GetName() == "" || m.access == nil || m.users == nil {
		return false
	}
	a := auth.AttributesRecord{User: u, ResourceRequest: true, ResourceScope: request.GlobalScope, APIGroup: "cluster.kubesphere.io", Resource: "clusters", Verb: "list"}
	if d, _, e := m.access.Authorize(a); e == nil && d == auth.DecisionAllow {
		return true
	}
	account, e := m.users.Get(u.GetName())
	if e != nil || account == nil {
		return false
	}
	for _, name := range strings.Split(account.Annotations[iam.GrantedClustersAnnotation], ",") {
		if name != "" && name == info.Cluster {
			return true
		}
	}
	return false
}
