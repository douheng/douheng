# DouHeng 算力中心

接口前缀为 `/kapis/compute.douheng.cn/v1alpha1`。界面按当前集群使用用户的 Kubernetes 项目权限创建和管理单 Pod Job 或单副本 Deployment。切换集群会重置上下文。

## 上线与兼容

先发布同版本的 dh-apiserver 和 dh-controller-manager，再更新 dh-console。用 dh-installer 的 ks-core Chart 安装或升级。采集器与严格准入分别启用。默认安装不会接管已有整卡 Pod 的准入。

| ClusterConfiguration 的 spec 字段 | Helm 值 | 默认值 |
| --- | --- | --- |
| compute.enabled | computeEnabled | 旧配置未填写时保持开启。KT Web 新建配置默认关闭 |
| compute.vendor | computeVendor | auto。支持 nvidia、ascend、mixed |
| compute.agent.enabled | computeAgentImage | 未启用时跳过采集器。启用后按仓库和版本拼接镜像 |
| compute.agent.image | computeAgentImage | 可选的完整镜像地址 |
| compute.monitoring.mode | 由安装器配置平台和 AI 监控 | 省略时沿用平台设置，internal 使用内置监控，external 使用 compute.monitoring.endpoint |
| compute_pool_admission | computePoolAdmission | false |

KT Web 在新建集群和接入已有集群时均可选择算力中心、设备采集器和监控来源。厂商选项仅筛选采集器节点，不修改设备插件和已有工作负载。auto 与 mixed 都只部署匹配的厂商，mixed 会在预览发现缺少一种设备时提示。现有集群可预览设备注册数、运行时、设备插件、Exporter 就绪数和预计采集器数量。Prometheus 就绪检查通过 Kubernetes 服务代理进行，手填的其他地址需另行验证。

关闭算力中心会隐藏菜单和路由，停止算力 API、AI 控制器、采集器和算力池准入，保留运维接口、CRD 和已有业务资源。已有 AI 资源需要控制器继续调谐时请保持开启。外部监控地址由平台和算力中心共用。旧配置的 compute_agent_image 仍可用，显式设置 compute.agent.enabled 优先。

项目卡数限制使用 Kubernetes 原生 ResourceQuota，在资源池严格准入关闭时也有效。请确认集群已启用 ResourceQuota 准入和控制器。每个项目独立维护名为 `douheng-compute-cards` 的配额，资源键如 `requests.nvidia.com/gpu`。跨池累计，0 禁止新申请，移除键取消对应限制。既有同名非托管配额不可覆盖。状态同步前显示“同步中”。降低配额不会回收现有 Pod。

### 昇腾 950DT

设备插件以 `huawei.com/npu` 上报整卡，项目配额使用 `requests.huawei.com/npu`。节点型号取自 `node.kubernetes.io/npu.chip.name`，驱动版本取自 `huawei.com/driver.version`。整卡分配按已绑定且未结束的 Pod 申请量统计，不计入 `huawei.com/ub_rdma`。节点接口在返回副本上生成算力注解，无须修改 Kubernetes 节点。

开发实例和推理服务使用 `spec.resource: huawei.com/npu`，原有 `spec.gpu` 仍表示资源池型号。未填写资源类型时沿用 NVIDIA GPU。升级时先同步两个 CRD 和控制器，再更新 Console。开发镜像需要匹配的 CANN 环境，推理镜像还需支持 vLLM Ascend。

使用外部 Prometheus 时，需单独核对 `douheng.accounting` 规则。NPU 利用率按 `node`、`id` 去重，以 `exported_namespace`、`pod_name` 和节点匹配申请记录。缺少归属标签时只累计分配卡时。

### v1.1.0 算力概览与推理监控

管理员在算力概览选择 GPU 或 NPU，可按资源池和单 Pod 卡数查看热力图。可容纳节点数按每台节点的 eligible 与 singlePodMax 计算。比如两台各剩 3 卡的节点无法放置一个 4 卡 Pod，零散卡共 6 张。若节点剩 6 卡但单 Pod 上限为 2，按受限 6 卡统计，不重复计入零散卡。容量接口缺失时仍展示采样，缺样不补零。

当整卡采集数量与注册数一致、没有分区且只有一种资源时，用有进程、利用率大于零或显存使用至少 1 GiB 的设备数与分配数对照。出现差异请点击单卡核对 Kubelet 分配、进程和采样时间。该提示不能证明进程来自集群外，也不触发关机或驱逐。

推理监控新增首 Token 和输出间隔的 5 分钟 P95，要求 Prometheus 保留对应 histogram bucket。平均输出间隔优先使用 inter_token_latency_seconds，缺失时兼容 time_per_output_token_seconds。按请求平均耗时单独使用 request_time_per_output_token_seconds。旧运行时未提供的指标显示横线。

#### 开发实例活动与定时关机

在「AI 开发 → 开发实例」点击「检查近 30 分钟算力活动」。仅对已开放项目中有开发实例和 Pod 列表权限的用户提供结果。接口为 `GET /kapis/ai.douheng.cn/v1alpha1/settings?view=activity&project=<项目>`。未点击时不发起额外监控请求。使用现有每分钟求值的 `douheng:gpu_util` 规则，外部 Prometheus 也需要加载该规则。

- 当前运行的实例 Pod 按实例 UID 关联。容器运行不足 30 分钟、未就绪、多副本冲突、设备标识重复、数据缺失或设备数与整卡请求不符时均无法判断。
- 每张卡在窗口内至少有 30 个样本且最近样本距查询不到 90 秒，所有卡的峰值均为零才提示未观察到计算活动。仅适用于当前上报的 NVIDIA GPU 与 huawei.com/npu 整卡。请同时核对保存进度、CPU 工作和使用者意图。
- 「1 小时后关机」从操作时起计算。「延长 1 小时」从现有截止时间起算。确认后仅更新实例的 stopAt，并携带资源版本。不重建运行中的 Deployment。到期沿用原有关机机制，保留工作空间。检查活动不会自动设置截止时间。

#### 资源优化与导出

算力概览按当前集群、设备类型、资源池、单 Pod 规格和筛选结果导出 JSON，包含可用容量、零散卡、待核查占用和建议。利用率分析页优先标记采集覆盖率低于 90% 的分组，覆盖充分且低利用率卡时至少占一半时建议复核。统计、排行和利用率分析可导出当前筛选结果的 CSV 或原有 Excel XML。导出由浏览器完成，无需外网或对象存储。

#### 一键部署显存评估

新扫描的模型在可确定常规注意力结构时增加 layers、kvHeads 和 headDim。旧状态不需要迁移，缺少字段时保留权重估算。调整估算并发不会修改服务并发、卡数或部署参数。每卡 KV 缓存字节数按 `4 × 层数 × max(1, KV 头数 / 张量并行度) × 头维度 × 上下文长度 × 并发` 估算，假设 K 和 V 各 2 字节。预算按候选节点最小单卡显存的 90% 计算，扣除均分文件权重和 KV 缓存。量化解包、引擎、多模态输入及其他开销需要试运行确认。压缩或混合注意力模型若缺少适用参数将跳过 KV 估算。

#### HAMi 兼容边界

对于 [HAMi 的 JSON 注册注解](https://project-hami.io/docs/next/faq) `hami.io/node-nvidia-register`，仅当设备 ID 唯一、count 为正、合计超过物理设备条目数且符合 nvidia.com/gpu 的节点容量时标记为共享份额。此类节点不参与新增整卡入池和整卡容量推荐。旧格式、非默认资源键和自定义插件仍需人工核对。未部署插件、未更改现有 Pod、调度器或计量规则。项目配额与历史卡时仍按资源请求统计，不能将共享份额直接当作物理卡时计费。

### 设备采集

在 douheng 仓库根目录构建镜像，再将其发布到目标集群能访问的镜像仓库。离线环境须将镜像加入制品。示例中的地址需替换为环境内的实际地址。

```sh
docker build -f cmd/dh-compute-agent/Dockerfile -t registry.example.com/douheng/dh-compute-agent:v1.0.0 .
```

将 `spec.compute.agent.enabled` 设为 true，按需设置 `spec.compute.agent.image`。也可参考 `cmd/dh-compute-agent/daemonset.yaml` 独立安装，二者选一。默认使用 douheng-system、nvidia RuntimeClass、Linux 节点标签 `nvidia.com/gpu.present=true` 和 Kubelet 默认的 pod-resources 目录。需要 NVIDIA 驱动、Container Toolkit、设备插件和可用的 nvidia-smi。使用非默认目录的节点需调整 hostPath。

启用采集器后，Helm 安装或升级时查询 Node 和 RuntimeClass。仅选择标签和设备容量匹配的 Linux 节点，要求对应的 RuntimeClass 已注册。NVIDIA 需要 nvidia.com/gpu 容量大于 0，950DT 需要 huawei.com/npu 容量为 8。混合集群使用同一镜像地址，按厂商分别创建 DaemonSet。不同 CPU 架构需使用多架构镜像。默认情况下，增加节点、补齐标签或设备插件就绪后需重新执行升级以刷新节点名单。离线 helm template 无法查询集群，不生成采集器；可用 helm template --dry-run=server 联机预览。

从 v1.1.0 开始，可选设置 `spec.compute.agent.dynamicDiscovery: true`（Helm 值 `computeAgentDiscovery`）。默认关闭。先升级配套控制器和安装器并启用采集器。控制器每分钟核对一次当前系统命名空间内带 `compute.douheng.cn/discover` 标记的厂商 DaemonSet，只维护其按节点名称生成的亲和性。名单变化可能触发采集器滚动更新，期间监控可能短暂缺样。无需新增镜像、CRD 或节点标签。离线扩容前须在新节点预载对应架构的采集器镜像，或确保内网仓库可用。采集器使用 IfNotPresent，同标签更新须更换标签或摘要。

首次接入另一厂商、切换 RuntimeClass 或更改采集来源仍需重新运行安装器。若手工限制了采集节点名单，请保持动态发现关闭。关闭开关并升级会恢复安装时的静态名单。既有独立安装的采集器不自动接管。

950DT 也可单独安装 `cmd/dh-compute-agent/daemonset-ascend.yaml`。950DT 模板针对每节点 8 卡，选择标签 node.kubernetes.io/npu.chip.name=Ascend950DT，依赖 ascend RuntimeClass 根据 ASCEND_VISIBLE_DEVICES 注入 0 至 7 号设备，以及 base.list 中的 npu-smi 和驱动库。另从宿主机 /usr/lib64 只读挂载 950DT 所需的 liburma.so.0 和 liburma_common.so.0。采集器可见整机设备，不申请业务卡配额。配置前核对宿主机设备编号与运行时注入规则。

采集器以 hostPID 读取 GPU / NPU 进程的 cgroup，挂载 Kubelet PodResources Unix socket，无 Kubernetes Token，不监听网络端口。仅在受信任的系统命名空间运行。限制对采集器日志的读取权限。每轮输出一条 JSON，API 仅使用一分钟内的数据。此采集器与 Prometheus 利用率采集互相独立。

* Kubelet 的整卡 GPU UUID 或同一节点的 huawei.com/npu 设备 ID（npu-0 等）关联项目、Pod、容器。AscendReal、kltDev 注解存在时交叉核对，冲突时不推断归属。GPU 索引模式和 MIG 暂不支持。
* 进程 PID 结合 cgroup 完整容器 ID 独立核对同一节点的运行容器。映射不明时标记待确认，不按卡数推断。仅采集进程名，不收集参数和环境变量。
* 多卡节点的设备清单保留节点级统计，点击设备进入指定卡查看分配、进程和历史指标。虚拟卡可能缺少进程、温度或功耗数据。

### 资源池准入

节点标签为 `compute.douheng.cn/pool` 和 `compute.douheng.cn/model`。加入前核实设备是单一型号且按整卡上报。先释放节点上的算力任务再移出。配置保存在 douheng-system 下的 `compute-pool-<标识>` ConfigMap。授权项目和企业空间取并集，均为空时允许所有项目。企业空间通过项目的 `kubesphere.io/workspace` 标签确认。单 Pod 卡数上限 0 为不限制。

默认仅算力中心按项目筛选资源池并在提交前复查。要约束通过 kubectl 或其他入口创建的 Pod，需在 Kubernetes 1.28 及以上（1.28、1.29 先确认 AdmissionWebhookMatchConditions 已开启）启用 `spec.compute_pool_admission: true`。先迁移所有整卡工作负载模板，设置有效的池 nodeSelector，使用默认调度器。核对控制器证书、Service 与权限后再开启。开启后，即使其他项目未使用算力中心，集群内申请整卡的 Pod 也必须满足准入要求。暂停池会阻止控制器重建这些 Pod。使用默认调度器，不允许直接填写 nodeName。Webhook 不可用时匹配的请求将被拒绝。停用时将开关改回 false 并更新 Helm 发布。

准入检查在 Pod 创建时执行，已存在的任务不被驱逐。Job 或 Deployment 可先创建成功，随后 Pod 因超额或授权失败而被拒绝，需查看运行记录中的控制器事件。请限制用户修改节点标签、项目归属、托管配置、配额及 Pod 绑定的权限。共享卡、MIG 和动态资源分配未纳入整卡准入范围。

## 权限与接口

| 算力中心资源 | 动作 | 用途 |
| --- | --- | --- |
| pools | list / create / update / delete | 池配置与授权，GET 可用 project 参数筛选 |
| pools/nodes | update / delete | 加入和移出节点 |
| tasks | list | 集群整卡 Pod、状态、容器和调度诊断 |
| assignments | get | 按节点读取跨项目分配与进程，仅授予受信任的运维人员 |
| inspections | list | 节点健康、系统组件和版本清单 |
| quotas | list / update / delete | 跨项目查看和管理专用整卡配额，写权限仅授予管理员 |

任务管理沿用项目级 Jobs、Deployments、ReplicaSets、Pods、pods/log、pods/exec、Events、Services、Ingresses 和监控权限。YAML 可修改镜像和容器参数，资源池与卡数由表单控制。允许等待时仅放宽当前空闲量检查，仍要求单节点容量足够，由 Kubernetes 调度。终端需要容器提供可用 Shell。停止训练任务会终止容器，恢复时不会自动恢复训练进度。

巡检依据节点 Conditions、暂停调度标记、设备注册、监控快照及 kube-system、douheng-system、kubesphere-monitoring-system 中现存 Pod 的就绪状态。可按节点筛选、导出 JSON。检查结果不包含宿主机服务探测、证书、etcd 仲裁或存储后端健康证明。

## v1.2.0 运维中心

dh-console 入口为 `/operations/{cluster}/overview`。以下三个只读接口复用本包的 API 前缀，适用于集群运维角色。响应包含跨项目的资源信息，请仅给有对应集群权限的角色授权。

| GET 路径 | 用途 |
|---|---|
| `/operations` | 节点可分配量、运行中与待调度 Pod 的申请、失败 Pod、异常及系统组件副本。传 `summary=true` 时省略就绪 Pod 明细，`total` 仍包含就绪 Pod。传 `full=true` 时增加 PVC 和 Deployment 检查。 |
| `/diagnoses/{project}/{pod}` | 当前和前一次退出状态、初始化容器、按 UID 过滤的最近十条警告事件。日志由前端以当前用户身份另行读取。 |
| `/maintenance/{node}` | 实时预览待驱逐、跳过及阻塞的 Pod，返回节点 UID、资源版本和维护标记。 |

实际用量曲线依赖监控 API。申请量使用 Kubernetes PodRequestsAndLimits，按节点统计时排除已完成、已失败和未调度的 Pod。项目申请排行包含未调度 Pod。重启数为累计值。巡检按需执行，JSON 由浏览器导出。巡检不读取宿主机文件，不能据此判断外置 etcd 的仲裁、证书到期时间或 systemd 服务状态。

### 维护操作

1. 选择单个工作节点预览，核对外置 etcd、应用副本、拓扑、存储及加速卡任务。候选节点按资源、污点、节点选择器和 Pod 数量估算，逐个扣除已规划的申请量。结果不保证实际调度成功。
2. 进入维护模式仅暂停调度。排空还会对每个待迁移 Pod 发起 `policy/v1` 驱逐。浏览器使用当前用户的原生权限，需要 get/patch nodes、get pods、create pods/eviction。检测到保护角色、中断预算不足、本地卷或无控制器 Pod 等风险时禁止排空。静态 Pod 和 DaemonSet 保留。
3. 维护过程中保持页面打开。请求失败或页面关闭后，已经受理的驱逐不会撤销。重新预览，核对 Pod 终止和新副本就绪情况，按需重试或显式恢复调度。恢复调度只修改目标节点，不会将迁出的 Pod 自动迁回。

## 整卡调度和健康管理

- 新版控制台使用原生 Job 和 Deployment。调度队列展示未绑定节点的整卡 Pending Pod，按优先级降序、创建时间升序排列。受调度器回退、亲和性和容量约束影响，显示次序不保证实际启动次序。没有独立的公平队列、预约和分布式训练联合准入。
- dh-installer 从 Kubernetes 1.24 起默认创建两个非抢占 PriorityClass，分别为 douheng-compute-high（1000）和 douheng-compute-low（-1000）。普通任务沿用集群默认。关闭可设置 spec.compute_priorities 为 false。升级前检查同名资源和全局优先级配置，优先级类是集群级资源。GET priorities 需要 list 权限。
- 资源池 placement 支持 balanced、pack 和 spread。后两者为按主机名对同池受管 Pod 的软亲和、反亲和。只对新版算力中心新建的工作负载写入偏好，不自动迁移旧任务。隔离操作使用用户自己的 nodes patch 权限，为节点设置 compute.douheng.cn/isolated=true。生成的任务通过必需节点亲和性排除该标签。已有旧模板、其他客户端、已绑定任务不受影响。
- 模板保存在用户项目下带 compute.douheng.cn/template=true 的 ConfigMap 中。需要项目 ConfigMap 的 list、create 和 delete 权限。镜像与命令明文保存，不要在命令中写入凭据。套用后须确认镜像和命令，再提交。
- faults 接口需要按集群授予 list、create、update。人工登记的事件保存在 douheng-system 下的 compute-fault-* ConfigMap。处理说明会更新，关闭后只读。需要管理员按保留策略清理历史记录。实时异常与人工处理状态独立。
- 离线升级需要同步包含新版 dh-console、dh-apiserver 和 dh-installer 镜像。启用监控时安装 PrometheusRule，通知接收人沿用已有告警路由。NVIDIA 节点需要驱动、设备插件以及制品中的 DCGM Exporter，启用 monitoring.gpu.nvidia_dcgm_exporter.enabled。NPU 温度依赖现有 npu_chip_info_temperature 指标。缺失指标不会被判作设备掉卡，需结合插件和节点容量核对。无需额外调度器镜像。

### 调度核验
- capacity 的 eligible 为已启用池内整卡余量。显存占用仅提示，不修改调度余量。配额、单 Pod 限制和具体工作负载约束另行校验。
- tasks 的 timing 按秒返回排队、启动或当前运行容器时长，缺失时间不推断。绑定后 Pending 满 15 分钟提示启动超时。监控规则按持续 Pending 且已绑定节点计时，依赖 kube-state-metrics 的 Pod 状态、节点和资源指标。
- quotas 的 admissionState 检查 Webhook 配置和 EndpointSlice。启用后用 kubectl create --dry-run=server -f 分别测试已授权池、无池、越权和超限的整卡 Pod，预期仅第一项放行；普通 CPU Pod 不受该规则限制。

## v1.3.0 推理服务

模型扫描、推理服务和计量由同版本 dh-installer 安装。见[离线推理扩展](../../../install/extensions/vllm/README.md)。运行 AI 集成测试时，默认使用同级 dh-installer 仓库的 CRD，也可以通过 DOUHENG_INSTALLER_DIR 指定该仓库的绝对路径。

## v1.4.0 AI 开发实例

管理员可在算力中心的系统配置中选择开放项目和镜像。首次保存后以平台命名空间下的 dh-ai-settings ConfigMap 为准，API 与控制器共享配置，控制器每轮同步重新读取。首次保存前，控制器按 DOUHENG_AI_PROJECTS 选择项目，通过 DOUHENG_JUPYTER_IMAGE、DOUHENG_CODE_IMAGE 单独启用开发工具，DOUHENG_STUDIO_DOMAIN 可选。详见[离线开发环境和访问配置](../../../install/extensions/studio/README.md)。

DevelopmentInstance 通过 claim 与 claimUID 关联带 compute.douheng.cn/workspace=true 标签的 PVC。实例间使用卷注解防止并发绑定。关机缩容到零，定时关机使用绝对时间 stopAt，重新开机时需清空过期时间。删除实例由 Kubernetes 回收其工作负载、服务、凭据和入口，保留独立工作空间。
