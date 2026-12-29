# DouHeng v1.8.0 推理扩展

> 脚本许可见[范围清单](../../../LICENSING.md)。传输脚本时请随包保留清单和[许可全文](../../../LICENSES/LicenseRef-PanShu-Community-1.0.txt)。离线导入无需联网激活。

基础部署不需要下载 vLLM。扩展包含 Linux AMD64 和 ARM64 的 vllm/vllm-openai:v0.11.0，模型权重、驱动、设备插件、Skopeo 和 DouHeng 核心镜像均另备。该扩展用于 NVIDIA 整卡，每个副本的张量并行度等于申请卡数。昇腾请使用下面的独立扩展。

## 950DT 独立扩展

先在目标驱动、CANN、算子和固件组合上验证 vLLM Ascend，确认支持 python3、vllm.entrypoints.openai.api_server、/health 及 OpenAI 对话接口。此脚本不安装驱动，也不验证芯片兼容性。示例中的 tested 是占位标签。使用 Linux、Skopeo 和 sha256sum。打包时可使用本地 containers-storage 或已认证仓库。

```sh
sh ascend.sh pack docker://source.local/ai/vllm-ascend:tested tested
# 将生成的 OCI tar、同名 .sha256、ascend.sh 和上级目录的 catalog.py 带入内网
sh ascend.sh import docker://registry.local/ai/vllm-ascend:tested tested
python3 ../catalog.py registry.local/ai --arch arm64 --tools vllm-ascend --ascend-tag tested
```

将输出合并到安装配置 spec 并配置 ai_projects。已有 dh-ai-settings 时通过系统配置登记，不覆盖配置。950DT 新服务使用 huawei.com/npu、arm64 和 ascend RuntimeClass，需已有插件与运行时。混合架构集群请设置 ai_model_scan_image 为内网双架构 Python 3 镜像。扫描使用只读挂载，不占加速卡。单独登记 AMD64 GPU 和 ARM64 NPU 引擎，确保 ID 和地址不同。更新 CRD、控制器与 API 后再更新 Console。旧模型需重新扫描才有精度、上下文和注意力头信息。

## 使用现有服务

在系统配置的推理镜像页登记同项目的 HTTP Service、端口和 API 模型 ID。仅适用于已允许项目成员免密使用的 OpenAI 兼容流式接口，需支持 stream_options。保存时只核对 Service 身份与端口，不探测模型。实际请求由用户在模型体验中发起，服务被重建后需取消登记再登记。原工作负载、存储和入口不受管理。禁止将敏感内部接口登记为模型。

## 制作与导入

打包参数 --arch 可选 amd64（默认）、arm64、all。跨架构导入请在执行 import.sh 前指定 ARCH=arm64 或 ARCH=amd64。混合架构见[扩展导入说明](../README.md)。ARM64 只表示 CPU 架构，仍需匹配的 GPU、驱动和运行时。

联网打包机需 Python 3.11+、requests 和至少 30 GB 可用空间。在本目录执行以下命令。脚本校验固定的 Docker Hub 源清单和所有镜像层，使用 OCI 媒体类型重写清单，因此 OCI 摘要与源清单不同。可重用输出目录中的 .vllm-cache 断点续传。

```sh
python3 package.py /data/extensions
```

将 .oci.tar、同名 .sha256 和 import.sh 带入内网，放在同一目录。准备好内网仓库项目、可信证书和临时空间后，在此目录执行以下命令。所有扫描节点和 GPU 节点均需能从仓库拉取，私有项目请配置对应命名空间的 default ServiceAccount 镜像拉取凭证。

```sh
skopeo login registry.example.com
sh import.sh registry.example.com/ai/vllm-openai
```

## 启用

先构建并发布 v1.8.0 的 API、控制器和 Console。创建专用项目 inference 并限制模型、服务、PVC、网络入口与对话权限。仅向可信操作员开放模型和服务写权限，他们可以选择本项目任意模型 PVC 和服务公开方式。跨项目用量查询只授予平台管理员。默认使用 ClusterIP。NodePort 和 Ingress 直连引擎，不经过 Console 鉴权，需要自行配置访问控制、TLS 和网关。

内置监控由 dh-installer 部署。外置 Prometheus 需配置对应的 ServiceMonitor 和记录规则，参考 dh-installer 的 roles/ks-monitor/templates 下的 inference-monitor.yaml.j2 和 compute-alerts.yaml.j2。

使用 dh-installer 时在 ClusterConfiguration 中设置以下字段。

```yaml
spec:
  ai_projects: [inference]
  ai_vllm_image: registry.example.com/ai/vllm-openai:v0.11.0
  ai_prometheus: http://prometheus-operated.kubesphere-monitoring-system.svc:9090
```

## 验收和停用

1. 用 PV/PVC 接入本地目录或 NFS，确保 PVC 对应的节点可满足 GPU 选择条件。跨节点副本请使用可共享的卷。每个版本对应独立的只读目录，准备 config.json、分词器、聊天模板与 safetensors 权重。先注册模型，等待扫描就绪。摘要按相对路径排序，逐个写入 UTF-8 路径、零字节和文件二进制 SHA-256，再计算整体 SHA-256。请勿在部署期间修改文件。
2. 将 GPU 节点加入资源池。选择已校验的模型版本并部署一个副本。在模型体验中发送问题，并在服务监控检查首 Token 延迟、输出速度、并发和缓存。滚动更新不增加额外副本，单副本会短暂中断。
3. 运行以下命令核对对象和事件。

```sh
kubectl -n inference get aimodels.compute.douheng.cn,inferenceservices.compute.douheng.cn
kubectl -n inference get pod,deploy,svc,ingress
kubectl -n kubesphere-monitoring-system get servicemonitor douheng-vllm
```

4. 用量规则从安装开始按分钟记录绑定节点的 Pending/Running Pod 常规容器整卡请求。统计窗口受 Prometheus 留存期限制。低利用率按采样值小于 10% 计算，缺失采样不计入利用率。用户来自可编辑的创建者注解，缺失归为未标注，仅作运营分析。
5. 停止后确认 GPU 已释放。卸载、清空项目列表或关闭功能前先删除推理服务和模型登记，确认受管对象回收。停用控制器不会主动清除工作负载。Helm 保留 CRD，PVC 与模型文件由项目自行管理。
