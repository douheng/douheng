# PanShu Core 许可范围

本声明适用于随附本清单及相应文件头的新发行物（计划首发 v1.8.1）。默认按 [Apache License 2.0](LICENSE) 提供，另有明确声明的文件和第三方组件依各自许可。只有下列带 `LicenseRef-PanShu-Community-1.0` 文件头的原创部分由作者按[磐枢社区许可协议 1.0](LICENSES/LicenseRef-PanShu-Community-1.0.txt)提供。该例外按文件列举，不覆盖整个目录。清单与文件头不一致时不能据此扩大限制。

本次发行采用混合许可。既有版本及已独立取得的开源许可继续有效。旧版已授出的同一代码权利不因新标记而消失。控制台按其自身 AGPL 条款发行。参见[商业使用说明](COMMERCIAL.md)及[第三方来源](THIRD_PARTY_NOTICES.md)。

## 发行物识别

- dh-apiserver 和 dh-controller-manager 仅在实际编入下列实现时包含受限部分。控制器内嵌的 scan.py 适用同一许可。
- dh-compute-agent 的采集实现列入清单。共享报告格式 pkg/computeagent/report.go、部署 YAML 和测试不在清单内。
- 离线扩展脚本按下列路径识别。镜像和模型按各自许可使用，未嵌入受限代码的生成物不因使用这些工具自动受限。

## 受限文件清单（44 个）

路径相对本仓库根目录。镜像内随附文档的路径指向构建所用源码树。

- `cmd/dh-compute-agent/ascend.go`
- `cmd/dh-compute-agent/main.go`
- `install/extensions/catalog.py`
- `install/extensions/import-multi.py`
- `install/extensions/studio/import-studio.sh`
- `install/extensions/studio/package.py`
- `install/extensions/vllm/ascend.sh`
- `install/extensions/vllm/import.sh`
- `install/extensions/vllm/package.py`
- `pkg/kapis/compute/ai/accounting.go`
- `pkg/kapis/compute/ai/api.go`
- `pkg/kapis/compute/ai/catalog.go`
- `pkg/kapis/compute/ai/controller.go`
- `pkg/kapis/compute/ai/deployment.go`
- `pkg/kapis/compute/ai/portal.go`
- `pkg/kapis/compute/ai/scan.py`
- `pkg/kapis/compute/ai/settings.go`
- `pkg/kapis/compute/ai/studio.go`
- `pkg/kapis/compute/ai/usage.go`
- `pkg/kapis/compute/assignments.go`
- `pkg/kapis/compute/capacity.go`
- `pkg/kapis/compute/cardusage/usage.go`
- `pkg/kapis/compute/compute.go`
- `pkg/kapis/compute/faults.go`
- `pkg/kapis/compute/governance.go`
- `pkg/kapis/compute/inspection.go`
- `pkg/kapis/compute/maintenance.go`
- `pkg/kapis/compute/maintenance_jobs.go`
- `pkg/kapis/compute/npu.go`
- `pkg/kapis/compute/observations.go`
- `pkg/kapis/compute/operations.go`
- `pkg/kapis/native/alarms.go`
- `pkg/kapis/native/audit.go`
- `pkg/kapis/native/changes.go`
- `pkg/kapis/native/connection.go`
- `pkg/kapis/native/drain.go`
- `pkg/kapis/native/enhance.go`
- `pkg/kapis/native/gateway.go`
- `pkg/kapis/native/history.go`
- `pkg/kapis/native/permissions.go`
- `pkg/kapis/native/registry.go`
- `pkg/kapis/native/relay.go`
- `pkg/kapis/native/session.go`
- `pkg/kapis/native/trend.go`
