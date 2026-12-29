// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

// Package native connects the host to standalone Kubernetes APIs without federation.
package native

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

type cluster struct {
	Name         string            `json:"name"`
	UID          string            `json:"uid"`
	Mode         string            `json:"mode"`
	Endpoint     string            `json:"endpoint"`
	Version      string            `json:"kubernetesVersion"`
	Nodes        int               `json:"nodeCount"`
	Examples     []string          `json:"nodes"`
	Expires      string            `json:"expires,omitempty"`
	Checked      time.Time         `json:"checkedAt"`
	Ready        bool              `json:"ready"`
	Capabilities map[string]string `json:"capabilities"`
	Revision     string            `json:"revision,omitempty"`
	Issue        string            `json:"issue,omitempty"`
}

var invalid = errors.New("请使用 HTTPS、内嵌 CA 和令牌或客户端证书，不支持本地文件、代理、插件或跳过 TLS 校验")

// Reconstruct a minimal configuration so no file references, exec plugins,
// impersonation settings, proxy functions or ambient credentials are inherited.
func parse(raw []byte) (*rest.Config, string, error) {
	cfg, e := clientcmd.Load(raw)
	if e != nil || len(cfg.Contexts) != 1 || len(cfg.AuthInfos) != 1 || len(cfg.Clusters) != 1 || cfg.Contexts[cfg.CurrentContext] == nil {
		return nil, "", invalid
	}
	current := cfg.Contexts[cfg.CurrentContext]
	a, b := cfg.AuthInfos[current.AuthInfo], cfg.Clusters[current.Cluster]
	if a == nil || b == nil || b.CertificateAuthority != "" || b.ProxyURL != "" || b.InsecureSkipTLSVerify || b.TLSServerName != "" || a.ClientCertificate != "" || a.ClientKey != "" || a.TokenFile != "" || a.Exec != nil || a.AuthProvider != nil || a.Username != "" || a.Password != "" || a.Impersonate != "" || len(a.ImpersonateGroups) > 0 {
		return nil, "", invalid
	}
	u, e := url.Parse(b.Server)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, "", invalid
	}
	if !x509.NewCertPool().AppendCertsFromPEM(b.CertificateAuthorityData) {
		return nil, "", invalid
	}
	expires := ""
	if len(a.ClientCertificateData) > 0 || len(a.ClientKeyData) > 0 {
		cert, e := tls.X509KeyPair(a.ClientCertificateData, a.ClientKeyData)
		if e != nil || a.Token != "" {
			return nil, "", invalid
		}
		leaf, e := x509.ParseCertificate(cert.Certificate[0])
		if e != nil || time.Now().Before(leaf.NotBefore) || time.Now().After(leaf.NotAfter) {
			return nil, "", errors.New("客户端证书已过期或尚未生效")
		}
		expires = leaf.NotAfter.UTC().Format(time.RFC3339)
	} else if strings.TrimSpace(a.Token) == "" || strings.ContainsAny(a.Token, "\r\n") {
		return nil, "", invalid
	}
	return &rest.Config{Host: "https://" + u.Host, Timeout: 8 * time.Second, UserAgent: "douheng-native/1.6", BearerToken: a.Token,
		Proxy:           func(*http.Request) (*url.URL, error) { return nil, nil },
		TLSClientConfig: rest.TLSClientConfig{CAData: b.CertificateAuthorityData, CertData: a.ClientCertificateData, KeyData: a.ClientKeyData}}, expires, nil
}

func connect(raw []byte) (kubernetes.Interface, string, string, error) {
	cfg, expires, err := parse(raw)
	if err != nil {
		return nil, "", "", err
	}
	client, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, "", "", invalid
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	k, err := kubernetes.NewForConfigAndClient(cfg, client)
	if err != nil {
		return nil, "", "", invalid
	}
	return k, cfg.Host, expires, nil
}

func identity(ctx context.Context, k kubernetes.Interface) (string, error) {
	ns, e := k.CoreV1().Namespaces().Get(ctx, meta.NamespaceSystem, meta.GetOptions{})
	if e != nil || ns.UID == "" {
		return "", errors.New("无法读取 kube-system UID，请检查网络、证书和命名空间读取权限")
	}
	return string(ns.UID), nil
}

func probe(ctx context.Context, k kubernetes.Interface, c *cluster) error {
	uid, e := identity(ctx, k)
	if e != nil {
		return e
	}
	if c.UID != "" && uid != c.UID {
		return errors.New("目标集群 UID 已变化，请核对 API 地址和证书")
	}
	c.UID = uid
	v, e := k.Discovery().ServerVersion()
	if e != nil || v.GitVersion == "" {
		return errors.New("无法读取 Kubernetes 版本")
	}
	c.Version = v.GitVersion
	nodes, e := k.CoreV1().Nodes().List(ctx, meta.ListOptions{})
	if e != nil {
		return errors.New("无法列出节点，请授予 nodes 的 list 权限")
	}
	c.Nodes = len(nodes.Items)
	c.Examples = nil
	for i, n := range nodes.Items {
		if i >= 5 {
			break
		}
		c.Examples = append(c.Examples, n.Name)
	}
	c.Capabilities = map[string]string{"nodes": "available", "metrics": "unknown", "storage": "unknown", "workloads": "unknown", "snapshots": "unknown", "monitoring": "unknown", "logging": "unknown"}
	for key, gv := range map[string]string{"metrics": "metrics.k8s.io/v1beta1", "storage": "storage.k8s.io/v1", "workloads": "apps/v1", "snapshots": "snapshot.storage.k8s.io/v1", "monitoring": "monitoring.coreos.com/v1", "logging": "logging.kubesphere.io/v1alpha2"} {
		if ctx.Err() != nil {
			break
		}
		list, err := k.Discovery().ServerResourcesForGroupVersion(gv)
		if err == nil && len(list.APIResources) > 0 {
			c.Capabilities[key] = "discovered"
		}
	}
	c.Checked = time.Now().UTC()
	c.Ready = true
	c.Issue = ""
	return nil
}
