# DouHeng 离线安装与升级

## 初始登录

本版全新安装且未指定管理员密码时，使用 `admin` 和 `P@88w0rd`。KT Web 成功页显示默认登录信息，安装器的默认登录提示也会写入 `/kubesphere/playbooks/kubesphere_running`。该密码公开可知，请限制安装入口的访问范围，首次登录后立即修改并关闭向导。

若已指定自定义密码，请使用配置时的原始口令。升级或保留管理员账号重装时，原密码继续生效。旧版本的随机初始值仅适用于当时创建且未改密的账号。请妥善保管 Helm 历史、安装配置和 Secret，排查时参考[首次登录](https://docs.douheng.cn/docs/v1.0/login.html)。

## 控制台

控制台兼容参数 encryptKey 会发送给浏览器，只用于协议兼容，不能代替 HTTPS。Chart 跨副本使用同一值，优先保留已配置值。升级后若旧页面登录失败，请刷新后重试。独立部署多个副本时配置共同的 DOUHENG_CONSOLE_SALT 或 client.encryptKey。

## DevOps 可选组件

S2I 由 Helm 本地生成证书，无需联网或安装 cert-manager。升级时通过 lookup 读取本命名空间内已有证书，旧共享私钥应替换。若提供自定义证书，请同时指定 s2i.s2ioperator.secret 下的 caBundle、certificate 和 key，勿把值提交到 Git。离线 helm template 看不到现有 Secret，每次渲染会新签发，重复应用静态清单时应保留原渲染结果或配置独立证书。使用 helm upgrade 时不要复用含旧共享凭据的参数。升级前检查 webhook 可用性，升级后核验证书和服务健康。旧镜像、release 历史及离线包可能保留旧值，不能用于恢复旧共享私钥。

## 发布

上游工作流归档在 .github/upstream-workflows，不自动运行。重新启用前需审查触发条件、写权限、Secrets 和镜像目标。使用已复核的源码快照创建新公开仓库，避免直接公开包含历史凭据的开发仓库。保留原有署名及许可文本。重新构建受影响的镜像并更新离线清单和校验值后，先验证新装、升级和回滚。

## 控制台会话

服务端 Cookie 签名通过环境变量 `DOUHENG_COOKIE_KEY` 配置，不得写入浏览器可读的 client 配置。Helm 为本发行实例生成并复用 `<release>-console-cookie` Secret。初次切换旧签名或主动轮换后需重新登录。轮换时更新 Secret 并滚动重启全部控制台副本。仅用 helm template 离线渲染时无法读取现有 Secret，请保护渲染结果并在升级时保留原密钥。

未使用 Chart 时，应通过受保护的运行时配置为同一部署的所有副本提供相同的随机值（至少 32 个字符）。省略时使用进程级临时密钥，重启后会话失效。不得使用公开的 encryptKey 兼作签名密钥。
