# DouHeng v1.5.0 扩展镜像离线部署

> 脚本许可见[范围清单](../../LICENSING.md)。传输脚本时请随包保留清单和[许可全文](../../LICENSES/LicenseRef-PanShu-Community-1.0.txt)。离线导入无需联网激活。

开发工具和推理镜像独立于基础制品。按需运行对应的打包命令。联网机使用 Python 3.11+ 和 requests，导入机使用 Skopeo、已配置的仓库凭证和受信任 CA。不要将仓库密码填入镜像地址。

## 联网制作

在本目录运行。单一架构可将 all 换成 amd64 或 arm64，省略参数时保持 amd64。附加 --metadata-only 可只校验清单和镜像配置，不下载镜像层。

```sh
python3 studio/package.py /data/ai --arch all
python3 vllm/package.py /data/ai --arch all
cp import-multi.py studio/import-studio.sh vllm/import.sh /data/ai/
```

仅传输需要的 .oci.tar、对应的 .sha256 以及导入脚本。缓存目录留在联网机上。vLLM 体积较大，请提前预留下载和导入临时空间。

## 单一架构

在离线导入机进入 /data/ai，先用 skopeo login 登录目标仓库。以下示例只导入 ARM64。AMD64 环境将 ARCH 改为 amd64。

```sh
ARCH=arm64 sh import-studio.sh registry.example.com/ai jupyterlab code-server
ARCH=arm64 sh import.sh registry.example.com/ai/vllm-openai
```

## 混合架构

将两种架构的归档置于同一目录。每个工具执行一次合并导入，仓库需支持 OCI 多架构索引。此时不要再用单架构脚本写入同一标签，以免覆盖另一种架构。临时目录位于归档目录下。

```sh
python3 import-multi.py . jupyterlab registry.example.com/ai/jupyterlab
python3 import-multi.py . code-server registry.example.com/ai/code-server
python3 import-multi.py . vllm registry.example.com/ai/vllm-openai
```

在「算力中心 → 系统配置」选择已有项目，填写上述内网地址。开发工具标签为 v1.5.0，推理镜像为 v0.11.0。按架构检测拉取情况后保存。CPU 架构匹配不保证加速卡驱动和框架匹配。更多要求见 [开发环境](studio/README.md) 和 [推理环境](vllm/README.md)。

## 初始化开发环境

导入镜像后，用以下命令生成 dh-installer ClusterConfiguration 的 spec 字段。只列出已导入的工具。混合架构须先按上文发布多架构索引，再指定 multi。开发和推理可分别打包，基础安装不拉取两类扩展。

```sh
python3 catalog.py registry.example.com/ai --arch arm64 --tools jupyterlab code-server
# 同时启用推理时，在同一次命令的 --tools 参数末尾增加 vllm
```

将输出合入 spec，同时指定 ai_projects 和可用存储类。首次保存控制台设置后以 dh-ai-settings 为准，升级不覆盖已有配置。内置开发模板仅使用 CPU。GPU 或 NPU 开发须在镜像管理登记匹配的框架、驱动和架构，并发布加速卡模板。不要用通用 vLLM 镜像替代昇腾运行环境。

新模板默认保留手动访问。要开启一键访问，在「存储与访问」填写独立开发域名并启用代理。准备泛域名 DNS、默认 IngressClass、支持 WebSocket 的 HTTPS 入口和默认证书。开发域名应与控制台隔离，不共享父域 Cookie。业务项目应能拉取 dh-apiserver 和开发镜像。IDE 以 UID 1000 运行，JupyterLab 需提供 python3，code-server 需包含 bash。启用代理后不接受自定义启动参数。浏览器票据 45 秒有效，兑换后会话有效期一小时，关机销毁会话。只对可信的同项目成员开放实例管理权限。

按项目授权 compute.douheng.cn 的 developmentinstances（含 list、get、create、update、patch）、核心 PVC 的 list、get、create 和 ai.douheng.cn 的 sessions create。打开实例同时要求该实例的 update 权限。平台需允许读取 ai.douheng.cn 的 settings 和 compute.douheng.cn 的 pools。配额、队列及用量按需授予项目内 resourcequotas、pods 的 list 权限。不要授予全群 Secret 读取权限。
