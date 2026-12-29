// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"fmt"
	"github.com/distribution/reference"
	"k8s.io/apimachinery/pkg/util/validation"
	"slices"
	"strings"
)

type runtimeImage struct {
	ID        string   `json:"id"`
	Tool      string   `json:"tool"`
	Image     string   `json:"image"`
	Arch      string   `json:"arch"`
	Device    string   `json:"device"`
	Framework string   `json:"framework"`
	Projects  []string `json:"projects,omitempty"`
}
type profile struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Runtime     string            `json:"runtime"`
	Enabled     bool              `json:"enabled"`
	CPU         int               `json:"cpu"`
	Memory      int               `json:"memory"`
	Cards       int               `json:"cards"`
	Hours       int               `json:"hours"`
	Size        int               `json:"size"`
	Pool        string            `json:"pool,omitempty"`
	Model       string            `json:"model,omitempty"`
	Projects    []string          `json:"projects,omitempty"`
	Description string            `json:"description,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Args        []string          `json:"args,omitempty"`
}

func permits(projects []string, ns string) bool {
	return len(projects) == 0 || slices.Contains(projects, ns)
}
func (s settings) runtime(id string) runtimeImage {
	for _, im := range s.Runtimes {
		if im.ID == id {
			return im
		}
	}
	return runtimeImage{}
}
func (s settings) resolve(id, ns string) (profile, runtimeImage, bool) {
	for _, p := range s.Profiles {
		if p.ID == id && p.Enabled && permits(p.Projects, ns) {
			im := s.runtime(p.Runtime)
			return p, im, im.ID != "" && permits(im.Projects, ns)
		}
	}
	return profile{}, runtimeImage{}, false
}
func (s settings) validateCatalog() error {
	valid := func(id string) bool { return len(validation.IsDNS1123Label(id)) == 0 }
	seen := map[string]bool{}
	engines := map[string]bool{}
	for _, im := range s.Runtimes {
		_, err := reference.ParseNormalizedNamed(im.Image)
		if err != nil || !valid(im.ID) || seen[im.ID] || !slices.Contains([]string{"jupyterlab", "code-server", "vllm"}, im.Tool) || !slices.Contains([]string{"amd64", "arm64", "multi"}, im.Arch) || !slices.Contains([]string{"cpu", "gpu", "npu"}, im.Device) {
			return fmt.Errorf("镜像标识、地址、架构或设备类型无效或重复 %s", im.ID)
		}
		if im.Tool == "vllm" {
			if engines[im.Image] {
				return fmt.Errorf("同一推理镜像请只登记一次，多架构使用统一标签")
			}
			engines[im.Image] = true
		}
		if im.Tool == "vllm" && len(im.Projects) > 0 {
			return fmt.Errorf("推理引擎使用系统开放项目，不能单独设置镜像项目")
		}
		for _, ns := range im.Projects {
			if !slices.Contains(s.Projects, ns) {
				return fmt.Errorf("镜像关联的项目尚未开放 %s", ns)
			}
		}
		seen[im.ID] = true
	}
	seen = map[string]bool{}
	for _, p := range s.Profiles {
		im := s.runtime(p.Runtime)
		if !valid(p.ID) || seen[p.ID] || strings.TrimSpace(p.Title) == "" || im.ID == "" || im.Tool == "vllm" || p.CPU < 1 || p.CPU > 256 || p.Memory < 1 || p.Memory > 4096 || p.Hours < 0 || p.Hours > 720 || p.Size < 1 || p.Size > 65536 || p.Cards < 0 || p.Cards > 16 || (p.Cards == 0) != (im.Device == "cpu") || p.Pool != "" && !valid(p.Pool) || p.Model != "" && len(validation.IsValidLabelValue(p.Model)) != 0 {
			return fmt.Errorf("请检查模板名称、关联镜像和资源规格 %s", p.ID)
		}
		for _, ns := range p.Projects {
			if !slices.Contains(s.Projects, ns) || !permits(im.Projects, ns) {
				return fmt.Errorf("模板项目不在镜像可用范围 %s", ns)
			}
		}
		if s.Proxy && len(p.Args) > 0 {
			return fmt.Errorf("一键访问由平台管理启动参数，请清空模板 %s 的额外参数", p.ID)
		}
		for k := range p.Env {
			if len(validation.IsEnvVarName(k)) != 0 || k == "JUPYTER_TOKEN" || k == "PASSWORD" {
				return fmt.Errorf("无效或保留的环境变量 %s", k)
			}
		}
		seen[p.ID] = true
	}
	return nil
}
func (s *settings) restrictCatalog() {
	var profiles []profile
	var images []runtimeImage
	for _, p := range s.Profiles {
		for _, ns := range s.Projects {
			if _, _, ok := s.resolve(p.ID, ns); ok {
				p.Env = nil
				p.Args = nil
				p.Projects = visibleProjects(p.Projects, s.Projects)
				profiles = append(profiles, p)
				break
			}
		}
	}
	for _, im := range s.Runtimes {
		if im.Tool == "vllm" && len(s.Projects) > 0 {
			images = append(images, im)
			continue
		}
		for _, p := range profiles {
			if p.Runtime == im.ID {
				im.Projects = visibleProjects(im.Projects, s.Projects)
				images = append(images, im)
				break
			}
		}
	}
	s.Profiles = profiles
	s.Runtimes = images
}
func visibleProjects(scope, projects []string) []string {
	var out []string
	for _, ns := range projects {
		if permits(scope, ns) {
			out = append(out, ns)
		}
	}
	return out
}
