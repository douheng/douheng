# 斗衡 v1.6.2 成员集群管理

## 适用范围

在开启多集群管理的斗衡管理端使用。原生目标只需提供可达的 HTTPS Kubernetes API 和有对应授权的 kubeconfig。不会安装斗衡、创建联邦命名空间、分发平台用户或改写成员签名配置。原生连接独立存储，不进入旧 Cluster 控制器和 KubeFed 的调谐队列。已有斗衡集群仍使用原有直连或代理流程。

## v1.6.1 的接入方式

主集群负责管理平台。成员集群使用原生直连、增强直连或增强代理。管理列表合并两种注册表中当前用户可见的记录，在浏览器中合并分页。切换集群会进入目标概览。旧的原生 UID 地址和增强集群名称地址继续有效。切换器不向增强集群的默认选择缓存写入原生 UID。

- 原生资源沿用受限网关。点击资源名查看摘要及关联对象，跳转时按目标命名空间重新鉴权。Pod 日志、终端和写入按钮取平台权限与远端凭据权限的交集。原生列表使用 permissions=true，按命名空间调用 SelfSubjectRulesReview，并按资源名称匹配。集群级资源使用 SelfSubjectAccessReview。审查不可用时保留列表并隐藏无法确认的操作。每次操作仍重新鉴权。跨项目读取失败的项目会单独列出。
- 需要指标时在概览点击「查看节点实时指标」。仅查询一次 Metrics API，不留存历史。需允许 GET nativeclusters/metrics、平台 list nodes 和 nodemetrics（指定成员 UID）及远端 list metrics.k8s.io/nodes。卷快照、监控和日志扩展仅检测 API 是否存在，不会自动安装或开启。
- 内置 authenticated 角色的通配读取权限不适用于原生网关，需在 native.douheng.cn 组明确授权。管理端转发增强成员的 nodes、storageclasses 和 storageclasscapabilities 请求前，会校验平台集群列表权限或用户的已授权集群清单。成员侧原有授权检查继续生效。主集群本地访问不变。
- 升级顺序为先更新管理端 API，再更新控制台。原生连接无需迁移。旧版管理端缺少逐项授权提示，操作仍受服务端检查。

## 转为增强成员

此流程需要目标已经准备好斗衡 member 服务。仅使用 Kubernetes 资源时可以长期保持原生模式。切换只支持直连。代理接入继续走已有添加向导。

1. 保留原生凭据备份，使用有目标原生连接读取、更新、解除权限以及增强集群创建权限的管理员账号。还需允许 POST nativeclusters/upgrade。请通过 HTTPS 操作。
2. 在原生卡片选择「转为增强成员」。输入同一地址的增强 kubeconfig。只读预检会核对 kube-system UID、节点权限、dh-apiserver 版本、member 角色及认证配置。后端不回显凭据。
3. 录入名称确认。服务端重新校验并创建同名增强 Cluster，开启联邦同步。控制器开始调谐，此时列表会暂时出现两张同名卡片。创建失败或响应超时先刷新核对状态，原生记录仍保留。
4. 待增强成员就绪并核对业务访问后，从原生卡片选择「完成增强切换」。后端验证来源标记、实际 UID、Ready 条件和原生连接版本后才删除原生连接。未就绪时可继续使用原生入口。排错期间避免从两个入口同时修改同一资源。
5. 如果决定中止，先评估已发生的平台资源同步影响，按原增强成员解绑流程清理新增成员并等待完成。解绑不会自动还原已经同步的资源。完成切换后如需退回原生模式，须先解除增强纳管再用备份凭据重新导入。

## 使用

1. 在管理端升级 API 和控制台，先部署 API。进入「平台管理 → 集群管理 → 添加集群」。默认选中原生 Kubernetes。已有斗衡的集群选择「已有斗衡平台」。
2. 输入名称和仅含一个集群、用户、上下文的 kubeconfig。需要 HTTPS 根地址、内嵌 CA 以及令牌或内嵌客户端证书和私钥。暂不支持代理、外部凭据插件、文件引用、跳过 TLS、地址前缀和自定义 TLS 主机名。请求上限 512 KiB。
3. 点击只读预检，核对地址、kube-system UID、版本、节点和证书。勾选确认后提交。服务端重新核对 UID、现有注册及管理端身份。名称仅用于展示，后续请求使用 UID。记录按 UID 创建，重复提交相同 UID 只能成功一次。
4. 在「成员集群」中按接入方式区分原生 Kubernetes 和斗衡增强。状态为上一次检测结果，点击重新检测更新。详情可验证节点、命名空间、Pod、服务、Deployment 的摘要读取。API 发现不等于资源授权或指标采集正常。
5. 更新凭据必须仍指向原 UID。解除纳管需输入名称，只移除管理端记录，不清理成员数据。远端凭据需由凭据所有者自行吊销。故障或离线时仍可解除。

点击原生集群名称进入独立工作区。运维中心的原生入口打开事件页。算力中心仍沿用原来的集群来源。暂不支持原生集群与完整斗衡集群自动互转。请避免同时从两个入口并发导入同一个目标。

## 凭据和授权

使用 HTTPS 访问控制台。不要将生产凭据输入明文 HTTP 测试站点。管理端将连接写入 douheng-system 下名为 dh-native-<UID>、类型 native.douheng.cn/connection 的 Kubernetes Secret。Secret 并不自动提供静态加密，部署方应启用存储加密，限制该命名空间的 Secret 读取、工作负载创建和备份访问。避免使用 cluster-admin 长期凭据。接入只要求 get kube-system 命名空间、list nodes 和读取 /version。仓库 dh-installer/deploy/native-reader.example.yaml 是可选只读示例，默认允许查看 default 中的三类工作负载和服务，不允许扩缩容或列举所有命名空间，不创建长期令牌。

平台请求先通过管理端认证与全局授权，再由原生网关检查实际动作。权限使用 native.douheng.cn API 组。平台管理员负责接入、轮换和解除。给普通用户分配时还要保留进入集群管理页的基础权限。以下是最小读取示例的 GlobalRole rules 片段，替换目标 UID 和命名空间后按需使用。

```yaml
rules:
- apiGroups: ["native.douheng.cn"]
  resources: ["nativeclusters"]
  verbs: ["list"]
- apiGroups: ["native.douheng.cn"]
  resources: ["nativeclusters", "nativeclusters/resources"]
  resourceNames: ["<UID>"]
  verbs: ["get"]
- apiGroups: ["native.douheng.cn"]
  resources: ["nodes"]
  resourceNames: ["<UID>"]
  verbs: ["list"]
- apiGroups: ["native.douheng.cn"]
  resources: ["pods", "services", "deployments"]
  resourceNames: ["<UID>.default"]
  verbs: ["list"]
```

列表逐条复核 get 授权。命名空间内的授权键为 UID.namespace。扩缩容另需平台 update nativeclusters/scale（UID）以及 update deployments/scale 或 statefulsets/scale（UID.namespace），远端凭据需要对应命名空间下 相应 scale 子资源 的 get 和 update。禁止对 kube- 前缀和 douheng-system 扩缩。禁止透传调用者的 Authorization、Impersonate 和任意路径。列表只返回摘要，另有受控资源清单接口。

## API 合同

前缀为 /kapis/native.douheng.cn/v1alpha1，下面的 {id} 指 kube-system UID。连接接口返回摘要或通用错误。清单、日志与终端需要单独授权。

| 方法和相对路径 | 请求与结果 |
| --- | --- |
| POST /nativepreviews | name、kubeconfig。只读预检 |
| POST /nativeclusters | name、kubeconfig、uid。服务端二次探测 |
| GET /nativeclusters | 授权内的原生记录，包含 revision |
| POST /nativeclusters/{id}/refresh | 按原身份重新检测 |
| PUT /nativeclusters/{id}/credential | revision、kubeconfig。成功后替换凭据 |
| DELETE /nativeclusters/{id}?revision=... | 按资源版本和 Secret UID 删除连接 |
| GET /nativeclusters/{id}/resources | 资源范围见下文。命名空间资源必须指定 namespace。每页最多 200 条，使用 continue 翻页 |
| PUT /nativeclusters/{id}/scale | 查询参数 resource=deployments 或 statefulsets、namespace、name。JSON 正文包含工作负载对象 uid、resourceVersion 和 replicas |

服务日志可按 Native cluster audit 查询用户、目标、操作与状态码。平台审计开启时原生组只记录元数据，不采集请求体和响应体。网关每次访问前重新核对 kube-system UID，扩缩容额外校验工作负载 UID 和版本。撤回版本时先卸载控制台入口再切回旧 API，原生 Secret 将保留，旧版不会管理这些记录。

## 原生工作区 N5～N8

通过「平台管理 → 集群管理 → 原生 Kubernetes → 集群名称」进入。平台成员继续使用原有控制器和页面。原生路由使用 /clusters/native/{uid}/{section}?namespace=default，工作区按 UID 隔离，命名空间也可手工输入。数据按需加载，刷新会重新获取列表。单页最多 200 条，概览遇到更多结果会指明仅统计当前页。无法读取时单独提示，避免把未授权显示为零。

| 范围 | 支持的对象与操作 |
| --- | --- |
| N5 | 概览、nodes 就绪与调度开关、namespaces 管理。禁止调度不会驱逐已有 Pod |
| N6 | deployments、statefulsets、daemonsets、jobs、cronjobs、pods、services、configmaps。Deployment 和 StatefulSet 有单独扩缩入口。配置摘要只显示键，不代理 Secret |
| N7 | persistentvolumeclaims、persistentvolumes、storageclasses、ingresses、networkpolicies、customresourcedefinitions。只管理 CRD 定义，不代理任意自定义实例 |
| N8 | events 按最近发生时间在当前页排序，可查对象、原因和警告。Pod 支持普通容器当前及上次运行日志、交互式 sh 或 bash 终端。无宿主机终端、长期日志归档或持续监控 |

除节点和事件外，表中类型均可用 YAML 管理。编辑和删除需核对原 UID 与 resourceVersion。创建模板只包含起始字段，需要补齐 Kubernetes 必填字段。清单使用完整对象更新，服务端去除 status 和 managedFields，保留用户注解。请核对不可变字段和联动影响。删除命名空间或 CRD 可能级联删除数据。系统命名空间有额外保护。平台支持不代表导入凭据有权限。

### 权限与连接要求

按需在目标集群使用 dh-installer/deploy/native-inventory.example.yaml 扩展原只读示例。该文件仅扩展列表读取。ConfigMap 列表权限本身可在远端读到内容，请评估后授权。不要向不可信用户授予原生集群写权限，创建 Pod 或修改工作负载、存储及 CRD 等权力可能影响整个集群。使用独立身份，限制目标命名空间和可操作对象。请在目标集群配置准入策略。仅通过 HTTPS/WSS 对外提供控制台。

1. 平台用户须具备 nativeclusters 的 list、具体 UID 的 get 和对应 nativeclusters 子资源权限。检查结果还会叠加 native.douheng.cn 下该资源的实际 verb 和授权键（集群级为 UID，命名空间级为 UID.namespace）。目标 kubeconfig 也需具备相应 Kubernetes RBAC。写操作使用目标凭据执行，平台用户身份见管理端审计。
2. GET resources 需要 list。GET manifest 单独要求 get，有权限的用户能看见包括注解、环境变量和配置值在内的清单。POST changes 按 create、update 或 delete 校验。节点切换另需远端 get 和 update nodes。GET scale 检查远端对具体工作负载 scale 子资源的 get、update，需要允许创建 SelfSubjectAccessReview。PUT scale 仍独立检查权限。
3. GET logs 和 WebSocket GET terminal 要求平台 list pods，另分别需要 get pods/log 和 create pods/exec。目标凭据要能 get pods 并具有相应子资源权限。终端只允许运行中的普通容器，禁止 kube- 前缀及 douheng-system，最长 15 分钟。反向代理需支持 WebSocket 并保留 Host 与 Origin，目标 API 需支持 SPDY exec。终端输入和日志正文不写入平台审计。集群解管或撤权前请先断开存量终端。
4. 所有权限都应按最小范围分配。原生工作区没有自动创建角色或导入组件。查看、编辑及授权示例中的 default 可按需调整。

### 管理员工作台

集群总数来自当前用户可访问的平台集群与原生成员列表。集群概览显示类型、Kubernetes 版本、节点数和状态。点击卡片进入对应集群。原生成员的最近访问按当前授权列表核对 UID、名称及访问路径。列表加载失败时提示重试。

### 原生成员工作负载管理

1. 在添加原生成员或「集群设置 → 接入权限」中，为已有 ServiceAccount 下载只读、运维管理员或集群管理员 YAML。前两者生成集群范围的角色及绑定，后者直接绑定 cluster-admin。运维模板包括跨命名空间写入、日志和终端权限。先检查目标上下文和授权范围，再由管理员在目标集群应用。模板不创建账号或令牌。切换模板不会自动撤销已有绑定。
2. 在「应用负载 → 工作负载」选择部署、有状态副本集或守护进程集。从全部项目创建时，选择可创建的目标项目。在容器组设置中切换、添加或移除普通容器。每个容器可独立设置镜像与拉取策略、端口、环境变量、启动命令、参数以及存活、就绪和启动检查。命令及参数按行分隔。使用探针表单后先点击对勾保存。环境变量支持直接输入、ConfigMap 和 Secret 键引用及 fieldRef。引用资源仅输入当前项目中的名称和键，不查询 Secret 内容。
   在存储设置中添加临时卷、已有 PVC、ConfigMap 或 Secret，按容器选择读写、只读或不挂载。可设置子路径。服务端预检不会验证所有外部依赖是否存在，创建后需检查容器组事件和就绪状态。有多个挂载时，点击对应容器下的「添加挂载路径」。同一容器内的挂载路径必须为互不重复的绝对路径。选择「不挂载」仅移除该行，移除卷则清除对应的全部挂载。
   在「容器组设置」中添加初始化容器，使用「前移」「后移」调整顺序。普通初始化容器逐个执行，成功结束后才会继续，不提供探针。容器名称在整个 Pod 内必须唯一。保留已有的常驻初始化容器配置。
   普通容器的存活、就绪和启动检查可选 gRPC，填写 1 至 65535 的数字端口以及可选的服务名称。目标需在 Pod IP 上提供 gRPC 健康检查服务。有状态副本集的关联服务需单独准备。
3. 在行尾菜单编辑表单或 YAML、重新部署、回滚或删除。核对预检结果，输入对象名确认。部署和有状态副本集支持单独扩缩容。重新部署通过修改 Pod 模板时间戳触发，实际替换遵循控制器更新策略。回滚仅恢复 Pod 模板，保留当前副本数和其他设置。
4. 全部项目列表可展开查看未计入的项目。通过权限检测区分平台授权与接入凭据权限，调整后重新检测。系统命名空间保护仍然有效，检测结果仅供参考，以执行时鉴权和准入检查为准。

### 新增接口

以下路径位于 nativeclusters/{id} 下。命名空间资源必须带 namespace，集群级不带。名称和类型通过 name、resource 指定。

| 方法 | 用途 |
| --- | --- |
| GET manifest | 单个对象清单。仅固定资源映射，无通用路径代理 |
| GET manifest?history=true | 工作负载历史。需有目标对象 get、update 和对应 replicasets（部署）或 controllerrevisions（其他两类）的 list 授权。按控制器 UID 过滤 |
| POST changes | verb、manifest、uid、resourceVersion、unschedulable（节点）。省略 confirm 时仅 server dry-run，填入目标名称后再次预检并执行。请求体最多 512 KiB |
| GET scale | 检查指定 Deployment 或 StatefulSet 的扩缩授权 |
| GET logs | name、namespace、uid、container、lines（1～1000）、previous。最多 256 KiB |
| GET terminal | WebSocket 升级，name、namespace、uid、container、shell。建立前重新核对集群和 Pod 身份 |

## 回归

```sh
go test ./pkg/kapis/native ./pkg/apiserver/auditing ./pkg/apiserver/authorization/rbac ./pkg/apiserver/request
# KUBEBUILDER_ASSETS 指向可执行的 etcd、kube-apiserver 等 envtest 依赖
go test ./pkg/kapis/cluster/v1alpha1
go test -tags integration ./pkg/kapis/native -run TestNativeTwoControlPlanes
```

集成测试启动管理端存储和两个原生 Kubernetes API 控制平面。使用真实 Kubernetes API 和 etcd、测试用斗衡鉴权器和旧集群注册表。无 kubelet，不验证容器启动。验证双集群导入、真实 scale 子资源更新、跨集群隔离、解绑后工作负载保留和另一集群仍可访问。

## v1.6.2 管理员工作台

- 全局资源默认读取节点、部署、有状态副本集、守护进程集和容器组。选择全部资源后加载其他资源。搜索匹配当前范围内的资源名称、项目、集群、类型及原因。自动刷新间隔为上次加载结束后 30 秒。读取失败时请先展开检查统计范围，计数仅包含成功读取的资源。
- 从名称打开详情。事件按对象 UID 筛选，部署关联的容器组按同一项目内 ReplicaSet 名称推测。诊断规则仅提供排查建议。实际原因以事件、日志及运行状态为准。
- 集群能力按当前用户调用实际接口，工作台默认检查 default。运行与变更显示可用的节点指标和审计来源。增强集群依赖平台审计服务，原生成员无需在目标集群安装审计组件。
- 原生成员的 GET nativeclusters/{id}/audit 需有 get nativeclusters 和 list nativeclusters/audit 授权，授权键都是目标 UID。该权限可读取该集群所有项目的操作元数据，仅授予可信管理员。记录保存在管理端系统命名空间的 dh-native-audit-<UID> ConfigMap，请限制直接访问。保留最近 100 条变更提交及扩缩容请求，预检不计入变更。记录写入失败时服务端输出警告，不重试已执行的业务操作。此窗口不提供防篡改或合规归档，需另行保存管理端审计日志。解除纳管后记录保留，按组织留存策略清理。
- 在全局资源选择单个原生成员、部署及具体项目并关闭自动刷新，可选择 1 至 10 个部署逐个预检。输入集群名/项目名后顺序提交，首个失败时停止。每次提交独立鉴权并核对 UID 和资源版本。提交成功不代表滚动更新完成，请核对副本与事件。中断后先核对实际状态，已提交的部署不会自动回滚。

### v1.6.2 资源详情与节点监控

在工作台从全局资源进入诊断。资源详情核对 UID，按类型显示配置摘要。容器摘要省略环境变量和命令参数。读取完整清单仍需单独授权。拓扑通过控制器 UID 关联部署、ReplicaSet 和 Pod，原生成员需在项目范围允许 list replicasets，接入凭据也需拥有相应权限。Service 按同项目标签选择器匹配 Pod，图中关系不能证明实际流量可达。

在集群检测中展开「统一权限管理」，选择项目，预检角色并输入角色名确认。原生成员使用 GlobalRole，项目资源限定 UID.namespace，节点和实时指标限定 UID。增强成员使用项目 Role。日志模板另授予容器日志读取权限。创建后可在角色详情中单独绑定，直接绑定列表不计算继承权限。分配 GlobalRole 前请核对账号现有平台角色，避免覆盖。

「节点实时用量」从成员的 metrics.k8s.io/v1beta1/nodes 取样，按节点可分配资源计算占比。支持手动刷新或每 30 秒刷新。采样失败时检查 APIService 可用性、目标凭据及平台角色。集群管理员可用以下命令核查。

```sh
kubectl get apiservice v1beta1.metrics.k8s.io
kubectl top nodes
kubectl -n kube-system logs deployment/metrics-server --tail=20
```

节点实时卡片只展示单次结果。历史采集见下节。控制台不会自动安装采集器。bare-n14 测试集群使用单独部署的 Metrics Server v0.8.0，APIService 信任 kube-system/ps162-metrics-tls 的服务证书。证书有效期一年，到期前需同步轮换 Secret 与 APIService caBundle 并重启采集器。节点地址变化后更新 Deployment 的 hostAliases，kubelet CA 变化后同步更新 ps162-kubelet-ca 并重启采集器。其他集群应按自身证书和节点 DNS 配置接入。

### v1.6.2 授权、趋势与告警

在工作台的集群检测区域展开统一权限管理，填写项目并展开本入口创建的角色。输入现有平台账号，预检并确认绑定。原生绑定使用 GlobalRoleBinding，已有直接平台角色的账号会被拒绝，避免多个角色产生冲突。增强成员绑定在目标项目创建 RoleBinding。撤销预检只读，提交前重新校验角色版本和绑定，删除携带绑定 UID 与资源版本。仅可撤销本入口标记的单用户绑定，其他权限来源需另行检查。已有角色不会自动增加新权限。

管理端多集群 API 服务每 30 秒检查一次原生成员，每分钟每成员最多写一个聚合样本。按有样本节点的可分配 CPU 和内存加权，丢弃两分钟前的过期指标。最多保留 1440 个点和 100 条告警，保存在管理端系统命名空间的 dh-native-trend-<连接 Secret UID> ConfigMap 中，随连接删除回收。请限制该命名空间的直接读取和写入。多副本可能重复采集，更新冲突由 Kubernetes 资源版本保护。无需保持工作台打开。

- 查看趋势需目标 UID 的 get nativeclusters、get nativeclusters/trend、list nodes 和 list nodemetrics。接入凭据需读取节点和节点指标。时间窗口可选 1、6 或 24 小时。采集开始前没有历史回填。
- 规则保存与确认另需 update nativeclusters/alerts。规则默认关闭，可设置 CPU 和内存百分比阈值及连续采样次数。启用后同时检测缺失样本。指标不完整时暂停 CPU 和内存判定，避免误恢复。连续次数仅计算相邻分钟。确认不消除故障，正常采样后自动恢复，修改规则会关闭当前告警并重新计数。告警默认只在平台内展示，可另外启用通知转发。管理端完全停机时无法进行评估。
- 增强成员使用原有监控、告警规则和消息页面，依赖目标集群已启用对应组件。

### v1.6.2 多集群监控与通知

管理工作台的大屏按当前账号可见的成员读取节点和最近两分钟内的指标，按有效节点的可分配量加权。默认每 30 秒刷新，可暂停或全屏展示。节点不就绪、指标缺失、CPU 达到 80%、内存达到 85% 或存在活跃告警时，可从「只看需关注」中查看。上述界面阈值独立于成员告警策略。

集中告警中心按集群、状态、级别或关键词筛选。原生成员使用管理端保存的记录，可在取得管理权限后确认告警。主集群和增强成员从各自的 kubesphere-monitoring-system/prometheus-k8s:9090 读取当前触发和等待中的规则，使用登录用户的 Kubernetes 服务代理权限。该权限范围较广，不应为查看大屏向普通账号授予通配代理权限。接口不可读时会显示来源提示。增强成员保留原有通知链路。

在「集群能力」选择原生成员，进入「告警管理」。先通过平台通知渠道配置邮件、钉钉、企业微信、Slack 或 Webhook，再确认开启转发。建议配置接收过滤条件，例如 alerttype=native 及 cluster=bare-n14。也可用 member_uid 精确限制来源。开启后已存在的活跃告警也将进入通知链路，确认告警只记录处理人，仍需解决告警原因。

- 默认关闭。操作需要目标 UID 的 update nativeclusters/alerts 和 update nativeclusters/notifications 以及读取监控所需权限。平台通知渠道配置另受平台权限控制。
- 管理端每轮采集后将活跃事件提交给固定的管理集群 Alertmanager 服务，按事件开始时间区分实例。活跃事件每分钟续期，租期为 5 分钟。已提交的事件恢复、规则修改关闭或停止转发时，会在后续采集中提交结束状态。提交失败会在下一轮重新检查当前状态，短时事件可能因网关故障或分组等待而未送达。
- 后台只记录 Alertmanager 的受理情况。接收端是否收到消息还取决于 Alertmanager 路由、静默和分组策略、Notification Manager 配置及下游渠道。请使用独立测试接收端验证后再启用生产渠道。
