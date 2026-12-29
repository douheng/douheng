// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"encoding/json"

	"github.com/emicklei/go-restful/v3"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	cfg "k8s.io/client-go/tools/clientcmd/api"
	metrics "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	platform "kubesphere.io/api/cluster/v1alpha1"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	"kubesphere.io/kubesphere/pkg/apiserver/config"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"kubesphere.io/kubesphere/pkg/constants"
)

func (s *server) canUpgrade(ctx context.Context, uid string) bool {
	if !s.allowed(ctx, "delete", Resource, uid) || !s.allowed(ctx, "update", Resource, uid) {
		return false
	}
	u, _ := req.UserFrom(ctx)
	decision, _, e := s.access.Authorize(auth.AttributesRecord{User: u, ResourceRequest: true, ResourceScope: req.GlobalScope, APIGroup: "cluster.kubesphere.io", APIVersion: "v1alpha1", Resource: "clusters", Verb: "create"})
	return e == nil && decision == auth.DecisionAllow
}

func readSettings(ctx context.Context, k kubernetes.Interface) *config.Config {
	cm, err := k.CoreV1().ConfigMaps(space).Get(ctx, constants.KubeSphereConfigName, meta.GetOptions{})
	if err != nil {
		return nil
	}
	c, err := config.GetFromConfigMap(cm)
	if err != nil || c.AuthenticationOptions == nil || c.AuthenticationOptions.JwtSecret == "" {
		return nil
	}
	return c
}

// Rebuild the direct connection using only the TLS and auth fields actually
// checked by the native gateway. Do not persist any unvalidated extensions.
func directConfig(raw []byte) ([]byte, error) {
	c, _, err := parse(raw)
	if err != nil {
		return nil, err
	}
	return clientcmd.Write(cfg.Config{CurrentContext: "member", Contexts: map[string]*cfg.Context{"member": {Cluster: "member", AuthInfo: "member"}}, Clusters: map[string]*cfg.Cluster{"member": {Server: c.Host, CertificateAuthorityData: c.CAData}}, AuthInfos: map[string]*cfg.AuthInfo{"member": {Token: c.BearerToken, ClientCertificateData: c.CertData, ClientKeyData: c.KeyData}}})
}

func (s *server) upgrade(ctx context.Context, r *restful.Request, c cluster, sec *core.Secret) (interface{}, *problem) {
	if !s.canUpgrade(ctx, c.UID) {
		return nil, fail(403, "需要原生连接更新、解除和增强集群创建权限")
	}
	var in struct {
		Revision string `json:"revision"`
		Config   string `json:"kubeconfig"`
		Finish   bool   `json:"finish"`
		Confirm  string `json:"confirm"`
		UID      string `json:"uid"`
	}
	if !decode(r, &in) || (!in.Finish && in.Config == "") {
		return nil, fail(400, "请提供增强成员直连凭据")
	}
	if in.Revision == "" || in.Revision != sec.ResourceVersion || in.UID != c.UID || (in.Confirm != "" && in.Confirm != c.Name) {
		return nil, fail(409, "集群或版本已变化，请重新预检")
	}
	if in.Finish {
		if in.Confirm != c.Name {
			return nil, fail(409, "请确认成员名称")
		}
		member, err := s.platform.ClusterV1alpha1().Clusters().Get(ctx, c.Name, meta.GetOptions{})
		if err != nil || member.DeletionTimestamp != nil || member.Annotations[Group+"/source-uid"] != c.UID || string(member.Status.UID) != c.UID {
			return nil, fail(409, "无法核对增强成员身份，已保留原生连接")
		}
		ready := false
		for _, cond := range member.Status.Conditions {
			if cond.Type == platform.ClusterReady {
				ready = cond.Status == core.ConditionTrue
			}
		}
		if !ready {
			return nil, fail(409, "增强成员尚未就绪，已保留原生连接")
		}
		if err = s.host.CoreV1().Secrets(space).Delete(ctx, sec.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &sec.UID, ResourceVersion: &sec.ResourceVersion}}); err != nil {
			return nil, storeError(err)
		}
		return map[string]bool{"finished": true}, nil
	}
	raw, e := directConfig([]byte(in.Config))
	if e != nil {
		return nil, fail(422, "直连配置无效")
	}
	k, endpoint, _, e := s.dial(raw)
	if e != nil || probe(ctx, k, &c) != nil || endpoint != c.Endpoint {
		return nil, fail(422, "请核对原集群地址、UID 和节点权限")
	}
	if err := s.duplicate(ctx, c, c.UID); err != nil {
		return nil, fail(409, err.Error())
	}
	b, e := k.CoreV1().RESTClient().Get().AbsPath("/api/v1/namespaces/" + space + "/services/:dh-apiserver:/proxy/kapis/version").DoRaw(ctx)
	var v struct {
		Version string `json:"gitVersion"`
	}
	if e != nil || json.Unmarshal(b, &v) != nil || v.Version == "" {
		return nil, fail(422, "无法验证 dh-apiserver，请在目标集群准备斗衡 member 服务并核对代理访问权限")
	}
	host, remote := readSettings(ctx, s.host), readSettings(ctx, k)
	if host == nil || remote == nil || remote.MultiClusterOptions == nil || remote.MultiClusterOptions.ClusterRole != "member" || remote.AuthenticationOptions.JwtSecret != host.AuthenticationOptions.JwtSecret {
		return nil, fail(422, "请检查成员角色、平台认证配置和读取权限")
	}
	if in.Confirm == "" {
		return map[string]string{"name": c.Name, "uid": c.UID, "endpoint": endpoint, "version": v.Version, "revision": in.Revision}, nil
	}
	// Create first. A failed or ambiguous create must leave the original credential available.
	target := &platform.Cluster{ObjectMeta: meta.ObjectMeta{Name: c.Name, Annotations: map[string]string{Group + "/source-uid": c.UID}}, Spec: platform.ClusterSpec{JoinFederation: true, Connection: platform.Connection{Type: platform.ConnectionTypeDirect, KubeConfig: raw}}}
	if _, e = s.platform.ClusterV1alpha1().Clusters().Create(ctx, target, meta.CreateOptions{}); e != nil {
		return nil, fail(409, "增强接入未确认，已保留原生连接，请刷新后核对")
	}
	return map[string]bool{"created": true}, nil
}

func (s *server) metrics(ctx context.Context, c cluster, raw []byte) (interface{}, *problem) {
	if !s.allowed(ctx, "list", "nodes", c.UID) || !s.allowed(ctx, "list", "nodemetrics", c.UID) {
		return nil, fail(403, "需要节点和节点指标读取权限")
	}
	k, _, _, err := s.dial(raw)
	if err != nil {
		return nil, fail(422, "连接凭据无效")
	}
	if uid, e := identity(ctx, k); e != nil || uid != c.UID {
		return nil, fail(409, "无法核对目标集群身份")
	}
	data, e := k.CoreV1().RESTClient().Get().AbsPath("/apis/metrics.k8s.io/v1beta1/nodes").DoRaw(ctx)
	if e != nil {
		return nil, remoteError(e)
	}
	var list metrics.NodeMetricsList
	if json.Unmarshal(data, &list) != nil {
		return nil, fail(502, "指标格式无效")
	}
	rows := []map[string]interface{}{}
	for _, n := range list.Items {
		if _, ok := n.Usage[core.ResourceCPU]; !ok {
			continue
		}
		if _, ok := n.Usage[core.ResourceMemory]; !ok {
			continue
		}
		rows = append(rows, map[string]interface{}{"name": n.Name, "cpuMilli": n.Usage.Cpu().MilliValue(), "memoryMi": n.Usage.Memory().Value() / (1024 * 1024), "timestamp": n.Timestamp})
	}
	return map[string]interface{}{"items": rows}, nil
}
