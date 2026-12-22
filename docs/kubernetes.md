# Ark 在 Kubernetes 上的部署

Ark 由 [tuxbuddy/ark](https://github.com/tuxbuddy/ark) 独立构建与发布。使用本仓的镜像和专用存储，单独登记 Zeus 客户端。接入 Manage 时使用只读服务账号。

[清单模板](../deploy/kubernetes.yaml) 适用于单副本 SQLite。固定使用 Recreate 更新，数据保留在独立的 ark-data PVC。删除命名空间或 PVC 可能删除本地卷。升级前备份 SQLite，回滚时保留卷并使用上一版镜像摘要。

1. 创建独立的 ark 命名空间。准备镜像拉取 Secret regcred、证书 Secret ark-tls、客户端 Secret ark-oidc（ARK_OIDC_CLIENT_SECRET）和 Manage 只读服务账号 Secret ark-manage（ARK_MANAGE_API_KEY）。密钥由运行环境提供。
2. 在 Zeus 登记客户端和两个精确回调，含 HTTPS 端口，参考 [README](../README.md)。只有 Zeus 可投递并信任目标 HTTPS 证书时才登记后端登出通知。未登记时，Ark 中退出会清本地会话并前往 Zeus，其他应用发起的登出不会主动吊销 Ark 会话。
3. 替换清单中的镜像、入口、issuer 和服务名。按目标集群架构构建镜像并固定摘要。确认 Ingress 入口与 ARK_ORIGIN 完全一致。
4. 先执行 kubectl apply --dry-run=server，再应用清单。检查 Pod 就绪、日志中的 host sync complete 数量、未登录请求返回 401 和登录回调。日志只记录统计，凭据不应出现在终端输出或清单中。

## 兼容旧版 Zeus 入口

默认仅接受 HTTPS issuer。若现网 Zeus 仍发布内网 HTTP issuer，且同一个提供方已有受信任的 HTTPS 入口，可以额外设置 ARK_OIDC_TRANSPORT_ORIGIN，例如 https://zeus-gateway.example.org。此时发现文档、换票与 JWKS 仅通过指定 HTTPS 入口获取，限制上游来源为配置的 issuer，禁止跟随重定向。保留原始 issuer 的签名声明检查和浏览器登录、退出地址。浏览器访问旧版身份页仍可能使用 HTTP，建议在提供方完成 HTTPS 迁移后移除该选项。

内部自签环境应在容器中挂载已核验的公开证书并设置 SSL_CERT_FILE，避免关闭 TLS 校验。若信任单张自签证书，需要在证书续期时同步更新信任并重启 Ark。使用稳定的内部 CA 可避免每次更换叶证书时更新信任。

## 准入与控制台入口

Ark 维护端可读写全库。上线前应在 Zeus 为 Ark 客户端限制准入。日常值班用户通过 Manage 的「主机与资产 → 业务归属」查看本部门摘要。

- 需要在 Ark 进一步限制人员时，设置 `ARK_OIDC_ALLOWED_SUBJECTS`。填写当前 issuer 下经核实的 `sub`，多个值用英文逗号分隔。用户名、邮箱、部门号和 Manage 用户 ID 不能代替 `sub`。修改后重启 Ark，新登录和已有会话都会检查名单。未设置时仅沿用 Zeus 的客户端准入。显式空值、空项或通配符会导致启动失败。
- 通过 `ARK_MANAGE_CONSOLE_ORIGIN=https://manage.example.org:30743` 配置浏览器可达的 Manage HTTPS 入口。只填协议、域名和可选端口。未设置时不显示链接。不要填用于同步的 `ARK_MANAGE_URL`。Ark 不会把集群地址、API Key、会话或主机编号传给控制台。
- 两端分别使用各自的客户端、登录与退出回调。已登录 Zeus 时，点击「控制台」进入 Manage 工作台。首次登录仍需由 Manage 管理员分配部门。未配置后端登出时，另一应用已建立的本地会话仍可继续使用。

## 启用 Manage 业务归属

1. 备份 Ark 库并在副本上核对旧主机编号、主机名、IP、部门、环境和唯一的 Agent UUID。设置稳定的 `ARK_MANAGE_SOURCE`（如 `primary`）。保留现有的 Manage 只读账号，要求可读项目、项目下的集群和主机清单。
2. 仅在首次接入旧台账时通过 Secret 注入 `ARK_MANAGE_BINDINGS`，内容为经审核的 JSON 对象，如 `{"42":"<agent_uuid>"}`。不要按名字自动认领。检查同步统计、主机主键、变更和环境关系后移除此变量，再次同步核对幂等性。身份冲突先人工排查，保留旧记录。
3. 通过两端的 Secret 分别注入相同的专用随机 `ARK_CONTEXT_TOKEN`（至少 32 字节），与采集和登录凭据隔离。配置 Ark 的 `ARK_CONTEXT_PROJECTS` 为逗号分隔的允许部门编号。manage-service 设置 `ARK_CONTEXT_SOURCE` 与上面的来源一致，`ARK_CONTEXT_URL` 指向 Ark 服务根地址。使用受保护的内部网络或 HTTPS。轮换时同时更新两个 Secret 并重启两端。
4. 在 Manage 按部门打开主机列表和详情，抽查归属、其他部门隔离和缺失状态。应用、负责人需在 Ark 标注部门并确认关系。停用展示时清空 manage-service 的 `ARK_CONTEXT_URL`，移除 Ark 的 `ARK_CONTEXT_TOKEN` 并重启对应服务。保留来源与台账，避免退回旧身份匹配模式。
5. 若环境派生有误，先停止同步（移除 `ARK_MANAGE_URL` 或缩容），在 Ark 控制台「同步主机」按时间倒序撤回最近的未撤回同步批次：移除该批新增的托管关系并恢复被它替换的关系，人工归属和变更历史保留。派生集群和主机绑定不随批次删除，修正配置后重新同步会生成新批次。
