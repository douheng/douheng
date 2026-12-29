# DouHeng v1.5.0 开发环境扩展

> 脚本许可见[范围清单](../../../LICENSING.md)。传输脚本时请随包保留清单和[许可全文](../../../LICENSES/LicenseRef-PanShu-Community-1.0.txt)。离线导入无需联网激活。

## 联网制作和离线导入

在本目录使用 Python 3.11+ 和 requests。脚本按 SHA-256 固定 Linux AMD64 和 ARM64 镜像，逐层校验，输出两个独立 OCI 归档及各自的 .sha256 文件。使用相同输出目录可继续下载。只需要一种环境时在命令末尾指定 jupyterlab 或 code-server。

```sh
python3 package.py /data/studio --arch arm64
cp import-studio.sh /data/studio/
```

只转移所选归档、校验文件及导入脚本到内网，省略 .cache-*。提前创建仓库项目并在导入机配置 skopeo 和私有 CA。

```sh
skopeo login registry.example.com
ARCH=arm64 sh import-studio.sh registry.example.com/ai jupyterlab code-server
```

JupyterLab 使用 quay.io/jupyter/minimal-notebook 的 Python 3.12 镜像，VS Code Web 使用 ghcr.io/coder/code-server 4.99.4。二者为基础开发环境，未打入 CUDA、深度学习框架、模型权重或在线插件。GPU 开发请在内网准备含匹配框架和依赖的派生镜像，保留 UID 1000、jupyter 或 code-server 命令及认证支持，修改下方镜像地址。vLLM 仍使用独立扩展。

打包参数可选 amd64（默认）、arm64、all。导入默认跟随导入机架构，跨架构时显式指定 ARCH。两种架构混合部署时，按[混合集群导入说明](../README.md)合并索引。

## 安装

将需要的字段合入原 dh-installer 的 ClusterConfiguration.spec，未安装的镜像字段省略。各节点须能拉取相应镜像，有认证时为项目默认服务账号配置 imagePullSecrets。启用前先建好专用项目和可供 UID 1000 写入的存储类。

```yaml
ai_projects: [research]
ai_workspace_class: ""
ai_workspace_gi: 20
ai_jupyter_image: registry.example.com/ai/jupyterlab:v1.5.0
ai_code_image: registry.example.com/ai/code-server:v1.5.0
# ai_studio_domain: studio.example.com
```

项目是共享信任边界。仅向可信成员授予该项目内 developmentinstances.compute.douheng.cn、PVC 的管理权限，以及按需读取实例 Secret 和端口转发的权限。不要跨不可信团队共享项目。使用资源配额和网络策略限制访问。工作空间使用独立 PVC，只有 /workspace 持久化。关机或删除实例会释放算力，删除工作空间可能永久丢失文件。移除白名单或镜像配置前需先删除对应实例，否则控制器将停止管理它们，包括定时关机。

在算力中心的工作空间创建卷，再到开发实例选择工作空间和开发环境。默认通过连接方式中的 kubectl 命令转发本机端口，复制凭据登录。若配置域名，需将 *.studio.example.com 解析到支持 WebSocket 的默认 Ingress 控制器，并配置匹配的默认证书及 HTTPS 重定向。勿公开未受保护的开发服务。
