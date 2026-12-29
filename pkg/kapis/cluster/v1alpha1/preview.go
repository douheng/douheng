package v1alpha1

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/url"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"kubesphere.io/api/cluster/v1alpha1"
	"kubesphere.io/kubesphere/pkg/simple/client/multicluster"
	"kubesphere.io/kubesphere/pkg/utils/k8sutil"
)

// Only return display fields. Never forward transport errors, credentials or remote response bodies.
func (h *handler) previewCluster(ctx context.Context, c *v1alpha1.Cluster) map[string]interface{} {
	result := map[string]interface{}{"name": c.Name}
	issues := []string{}
	fail := func(s string) map[string]interface{} { result["issues"] = append(issues, s); return result }
	raw := c.Spec.Connection.KubeConfig
	cfg, err := clientcmd.Load(raw)
	if err != nil || cfg.Contexts[cfg.CurrentContext] == nil {
		return fail("请提供包含当前上下文的有效 kubeconfig")
	}
	current := cfg.Contexts[cfg.CurrentContext]
	a, b := cfg.AuthInfos[current.AuthInfo], cfg.Clusters[current.Cluster]
	if a == nil || b == nil || a.Exec != nil || a.AuthProvider != nil || a.TokenFile != "" || a.ClientCertificate != "" || a.ClientKey != "" || b.CertificateAuthority != "" || b.InsecureSkipTLSVerify || b.ProxyURL != "" {
		return fail("请使用启用 TLS 校验、内嵌证书或令牌的直连配置，不支持本地文件、代理或外部插件")
	}
	u, err := url.Parse(b.Server)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fail("请核对 HTTPS API 地址")
	}
	result["endpoint"] = u.Scheme + "://" + u.Host
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupHost(ctx, u.Hostname())
	if err != nil {
		return fail("管理端无法解析 API 域名，请检查 DNS 或使用证书覆盖的地址")
	}
	result["resolved"] = strings.Join(ips, ", ")
	if block, _ := pem.Decode(a.ClientCertificateData); block != nil {
		if cert, e := x509.ParseCertificate(block.Bytes); e == nil {
			result["expires"] = cert.NotAfter.UTC().Format(time.RFC3339)
			if time.Now().After(cert.NotAfter) {
				return fail("客户端证书已过期，请更新配置")
			}
		}
	}
	config, err := k8sutil.LoadKubeConfigFromBytes(raw)
	if err != nil {
		return fail("连接配置无效，请核对证书和上下文")
	}
	config.Timeout = defaultTimeout
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return fail("无法创建客户端，请核对证书和密钥")
	}
	ns, err := client.CoreV1().Namespaces().Get(ctx, metav1.NamespaceSystem, metav1.GetOptions{})
	if err != nil {
		return fail("无法读取 kube-system，请检查管理端解析、网络、证书与读取权限")
	}
	result["uid"] = string(ns.UID)
	if h.nativeConflict != nil {
		if e := h.nativeConflict(ctx, c.Name, string(ns.UID)); e != nil {
			return fail(e.Error())
		}
	}
	all, err := h.clusterLister.List(labels.Everything())
	if err != nil {
		return fail("无法核对已纳管集群，请重试")
	}
	for _, other := range all {
		if other.Status.UID == ns.UID {
			issues = append(issues, "该 UID 已属于 "+other.Name+"，请勿重复纳管。若目标不符，请检查两端同名域名的解析")
		}
		if other.Name == c.Name {
			issues = append(issues, "集群名称已被占用，请更换名称")
		}
	}
	if v, e := client.Discovery().ServerVersion(); e == nil {
		result["kubernetes"] = v.GitVersion
	} else {
		issues = append(issues, "无法读取 Kubernetes 版本")
	}
	nodes, e := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{Limit: 6})
	if e != nil || len(nodes.Items) == 0 {
		issues = append(issues, "无法核对目标节点，请检查 nodes 列表权限")
	} else {
		names := []string{}
		for _, n := range nodes.Items {
			names = append(names, n.Name)
		}
		if nodes.Continue != "" {
			names = append(names, "…")
		}
		result["nodes"] = strings.Join(names, ", ")
	}
	if v, e := validateKubeSphereAPIServer(config); e == nil {
		result["platform"] = v.ProductVersion
		if v.ProductVersion == "" {
			result["platform"] = v.GitVersion
		}
	} else {
		issues = append(issues, "无法读取平台版本，请检查成员 dh-apiserver 服务")
	}
	host, e1 := h.getHostClusterConfig()
	member, e2 := h.getMemberClusterConfig(client)
	if e1 != nil || e2 != nil || host.AuthenticationOptions == nil || member.AuthenticationOptions == nil || member.MultiClusterOptions == nil {
		return fail("无法读取平台认证或角色配置")
	}
	role := member.MultiClusterOptions.ClusterRole
	result["role"] = role
	if role != multicluster.ClusterRoleMember {
		issues = append(issues, "目标角色必须为 member，请先核对成员安装配置")
	}
	match := host.AuthenticationOptions.JwtSecret != "" && host.AuthenticationOptions.JwtSecret == member.AuthenticationOptions.JwtSecret
	result["auth"] = match
	if !match {
		issues = append(issues, "认证签名配置不一致或为空，请由管理员在两端安全核对")
	}
	result["issues"] = issues
	return result
}
