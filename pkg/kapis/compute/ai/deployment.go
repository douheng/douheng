// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var scanErrors = map[string]string{
	"invalid config":         "请选择包含 config.json 的模型目录，配置文件不能超过 4 MiB",
	"invalid index":          "权重索引缺少有效的 weight_map 或超过 16 MiB",
	"missing shard":          "权重分片缺失或为空，请按索引补齐同目录下的 safetensors 文件",
	"no safetensors weights": "所选目录没有有效的 safetensors 权重，请检查子目录",
	"symlink not supported":  "请将符号链接替换为实际模型文件",
	"unreadable":             "请检查 JSON 格式、分片索引和文件读取权限",
}

// New services pin an administrator-approved runtime. Older services retain the default.
func (c controller) resolveEngine(o *object) (runtimeImage, error) {
	id := str(o, "runtime")
	im := runtimeImage{Image: c.image, Tool: "vllm"}
	if id != "" {
		if c.config == nil {
			return runtimeImage{}, fmt.Errorf("未找到推理镜像目录")
		}
		im = c.config.runtime(id)
	} else if c.config != nil {
		for _, r := range c.config.Runtimes {
			if r.Tool == "vllm" && r.Image == c.image {
				im = r
				break
			}
		}
	}
	if im.Tool != "vllm" || im.Image == "" {
		return runtimeImage{}, fmt.Errorf("所选推理引擎未登记或已删除")
	}
	npu := str(o, "resource") == "huawei.com/npu"
	if im.Device != "" && ((npu && im.Device != "npu") || (!npu && im.Device != "gpu")) {
		return runtimeImage{}, fmt.Errorf("推理镜像与申请的加速卡类型不匹配")
	}
	if npu && id != "" && im.Arch != "arm64" {
		return runtimeImage{}, fmt.Errorf("950DT 需要已验证的 ARM64 昇腾推理镜像")
	}
	return im, nil
}

func checkShape(o, m *object) error {
	st, _ := m.Object["status"].(map[string]interface{})
	heads, _ := st["heads"].(int64)
	limit, _ := st["maxContext"].(int64)
	cards := int64(num(o, "cards"))
	if cards < 1 || heads > 0 && heads%cards != 0 {
		return fmt.Errorf("注意力头数 %d 无法按 %d 卡均分，请调整每副本卡数", heads, cards)
	}
	if limit > 0 && int64(num(o, "context")) > limit {
		return fmt.Errorf("上下文长度超过模型上限 %d", limit)
	}
	return nil
}

// Linked services are registered by platform administrators only. Never accept
// a URL from the chat request, or follow a replacement Service after deletion.
type linkedService struct {
	Project string `json:"project"`
	Service string `json:"service"`
	Model   string `json:"model"`
	Port    int32  `json:"port"`
	UID     string `json:"uid,omitempty"`
}

var modelID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,159}$")

func (s settings) validateLinks() error {
	seen := map[string]bool{}
	for _, l := range s.Links {
		key := l.Project + "/" + l.Service
		if seen[key] || !slices.Contains(s.Projects, l.Project) || len(validation.IsDNS1035Label(l.Service)) != 0 || l.Port < 1 || l.Port > 65535 || !modelID.MatchString(l.Model) {
			return fmt.Errorf("请检查接入服务的项目、名称、端口及模型 ID，每个项目的 Service 只能登记一次")
		}
		seen[key] = true
	}
	return nil
}
func (l *linkedService) verify(ctx context.Context, api client.Client) error {
	svc := &v1.Service{}
	if api.Get(ctx, client.ObjectKey{Namespace: l.Project, Name: l.Service}, svc) != nil || svc.DeletionTimestamp != nil || svc.UID == "" || (l.UID != "" && l.UID != string(svc.UID)) {
		return fmt.Errorf("服务 %s 不存在或已重建，请重新登记", l.Service)
	}
	if svc.Spec.Type != v1.ServiceTypeExternalName && svc.Spec.ClusterIP != "" && svc.Spec.ClusterIP != v1.ClusterIPNone && len(svc.Spec.Selector) > 0 {
		for _, p := range svc.Spec.Ports {
			if p.Port == l.Port && p.Protocol == v1.ProtocolTCP {
				l.UID = string(svc.UID)
				return nil
			}
		}
	}
	return fmt.Errorf("请选择有 Pod 选择器和 ClusterIP 的内部服务，并填写 TCP 服务端口")
}
func (s settings) linkedTarget(ctx context.Context, api client.Client, ns, name string) (string, string, error) {
	for _, l := range s.Links {
		if l.Project == ns && l.Service == strings.TrimPrefix(name, "linked.") && l.UID != "" {
			if err := l.verify(ctx, api); err != nil {
				return "", "", err
			}
			return fmt.Sprintf("http://%s.%s.svc:%d/v1/chat/completions", l.Service, ns, l.Port), l.Model, nil
		}
	}
	return "", "", fmt.Errorf("该项目未登记此服务")
}
