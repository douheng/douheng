# DouHeng 离线安装与升级

## 初始登录

KT 和安装器仍读取 `/kubesphere/playbooks/kubesphere_running`。完成提示只展示入口、账号及取密方式。新建 admin 未显式提供密码时随机生成。已有账号继续使用原密码。使用自定义密码或密码哈希时，请使用对应的原始口令，哈希无法用于直接登录。

仅在受信任的管理员终端执行，勿将输出放进日志、截图或工单。

```sh
kubectl -n douheng-system get secret kubesphere-secret -o jsonpath='{.data.initAdminPassword}' | base64 -d
```

若绕过安装器直接使用核心 Helm Chart，且新装时未指定密码，改读同命名空间的 `<release>-bootstrap-admin` Secret 的同名字段。登录后立即修改密码并按内部策略清理初始凭据。Helm 历史和安装器工作目录同样需要访问控制。升级已有账号时不存在初始字段属于正常情况。

## 控制台

控制台兼容参数 encryptKey 会发送给浏览器，只用于协议兼容，不能代替 HTTPS。Chart 跨副本使用同一值，优先保留已配置值。升级后若旧页面登录失败，请刷新后重试。独立部署多个副本时配置共同的 DOUHENG_CONSOLE_SALT 或 client.encryptKey。

## DevOps 可选组件

S2I 由 Helm 本地生成证书，无需联网或安装 cert-manager。升级时通过 lookup 读取本命名空间内已有证书，旧共享私钥应替换。若提供自定义证书，请同时指定 s2i.s2ioperator.secret 下的 caBundle、certificate 和 key，勿把值提交到 Git。离线 helm template 看不到现有 Secret，每次渲染会新签发，重复应用静态清单时应保留原渲染结果或配置独立证书。使用 helm upgrade 时不要复用含旧共享凭据的参数。升级前检查 webhook 可用性，升级后核验证书和服务健康。旧镜像、release 历史及离线包可能保留旧值，不能用于恢复旧共享私钥。

## 发布

上游工作流归档在 .github/upstream-workflows，不自动运行。重新启用前需审查触发条件、写权限、Secrets 和镜像目标。使用已复核的源码快照创建新公开仓库，避免直接公开包含历史凭据的开发仓库。保留原有署名及许可文本。重新构建受影响的镜像并更新离线清单和校验值后，先验证新装、升级和回滚。

## 控制台会话

服务端 Cookie 签名通过环境变量 `DOUHENG_COOKIE_KEY` 配置，不得写入浏览器可读的 client 配置。Helm 为本发行实例生成并复用 `<release>-console-cookie` Secret。初次切换旧签名或主动轮换后需重新登录。轮换时更新 Secret 并滚动重启全部控制台副本。仅用 helm template 离线渲染时无法读取现有 Secret，请保护渲染结果并在升级时保留原密钥。

未使用 Chart 时，应通过受保护的运行时配置为同一部署的所有副本提供相同的随机值（至少 32 个字符）。省略时使用进程级临时密钥，重启后会话失效。不得使用公开的 encryptKey 兼作签名密钥。
