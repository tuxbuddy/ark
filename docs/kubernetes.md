# Ark 在 Kubernetes 上的部署

Ark 由 [tuxbuddy/ark](https://github.com/tuxbuddy/ark) 独立构建与发布。使用本仓的镜像和专用存储，单独登记 Zeus 客户端。接入 Manage 时使用只读服务账号。

[清单模板](../deploy/kubernetes.yaml) 适用于单副本 SQLite：固定使用 Recreate 更新，数据保留在独立的 ark-data PVC。删除命名空间或 PVC 可能删除本地卷。升级前备份 SQLite，回滚时保留卷并使用上一版镜像摘要。需要多副本滚动更新时使用 MySQL，见 [MySQL 与多副本滚动更新](#mysql-与多副本滚动更新)。

1. 创建独立的 ark 命名空间。准备镜像拉取 Secret regcred、证书 Secret ark-tls、客户端 Secret ark-oidc（ARK_OIDC_CLIENT_SECRET）和 Manage 只读服务账号 Secret ark-manage（ARK_MANAGE_API_KEY）。密钥由运行环境提供。
2. 在 Zeus 登记客户端和两个精确回调，含 HTTPS 端口，参考 [README](../README.md)。只有 Zeus 可投递并信任目标 HTTPS 证书时才登记后端登出通知。未登记时，Ark 中退出会清本地会话并前往 Zeus，其他应用发起的登出不会主动吊销 Ark 会话。
3. 替换清单中的镜像、入口、issuer 和服务名。按目标集群架构构建镜像并固定摘要。确认 Ingress 入口与 ARK_ORIGIN 完全一致。
4. 先执行 kubectl apply --dry-run=server，再应用清单。检查 Pod 就绪、日志中的 host sync complete 数量、未登录请求返回 401 和登录回调。日志只记录统计，凭据不应出现在终端输出或清单中。

## MySQL 与多副本滚动更新

单副本 SQLite 在升级时使用 Recreate，旧 Pod 停止到新 Pod 就绪之间没有可用副本。要避免升级中断，改用 MySQL 保存台账、会话和同步状态，并运行多个副本。

1. 准备只供 Ark 使用的 MySQL 8.0+ 和独立库 `ark`，数据库字符集 `utf8mb4`、排序规则 `utf8mb4_0900_bin`，与 SQLite 一样按字节比较。应用账号只授予该库的 SELECT、INSERT、UPDATE、DELETE，另建迁移账号用于建表、改表和建索引。两个账号的 DSN 需带 `parseTime=true&loc=UTC`，分别存入 Secret `ark-mysql` 的 `dsn` 与 `migrate-dsn`。MySQL 实例自身升级时仍需短暂停写。
2. 上线或升级表结构前运行一次 `ark -schema=migrate`，设置 `ARK_DB_DRIVER=mysql` 和迁移账号的 `ARK_DB_DSN`，可用一次性 Pod 或 Job。该模式只迁移表结构后退出，不加载 OIDC 等应用配置，也不启动同步。表结构变更完成后再滚动应用副本。
3. 应用副本设置 `ARK_DB_DRIVER=mysql`、来自 Secret 的 `ARK_DB_DSN`，并用参数 `-schema=prepared` 启动。它只核对映射所需的列存在，不执行 DDL；缺表或列不一致时启动失败。清单改为 `replicas: 2`、`strategy.type: RollingUpdate`（`maxSurge: 1`、`maxUnavailable: 0`），就绪探针用 `/readyz`（校验数据库可用），增加跨节点 `topologySpreadConstraints`（`whenUnsatisfiable: DoNotSchedule`）和 `PodDisruptionBudget`（`minAvailable: 1`），并移除 `ark-data` 卷挂载。新副本通过就绪检查后才停止旧副本，滚动期间至少有一个就绪端点；会话保存在数据库，两个副本通用。
4. 定时同步由数据库中的 `sync_control` 行协调，同一时刻只有一个副本执行，其他副本不会重复写入；执行中的手动触发返回 `sync_running`。同步统计、失败状态和下次计划时间由副本共享，重启后保留。
5. 从 SQLite 切换时先停写（缩容到 0），备份并保留 `ark-data`，把 `ark.db` 导入已迁移的 MySQL，逐表核对资产、关系、审计、会话、退出记录和同步批次后再用新清单启动。Ark 不内置 SQLite 到 MySQL 的搬运工具，导入脚本与核对结果由操作方保留。

应用副本的关键字段：

```yaml
spec:
  replicas: 2
  strategy:
    type: RollingUpdate
    rollingUpdate: {maxSurge: 1, maxUnavailable: 0}
  template:
    spec:
      topologySpreadConstraints:
        - {maxSkew: 1, topologyKey: kubernetes.io/hostname, whenUnsatisfiable: DoNotSchedule,
           labelSelector: {matchLabels: {app: ark}}}
      containers:
        - name: ark
          args: ["-schema=prepared"]
          env:
            - {name: ARK_DB_DRIVER, value: mysql}
            - name: ARK_DB_DSN
              valueFrom:
                secretKeyRef: {name: ark-mysql, key: dsn}
          readinessProbe:
            httpGet: {path: /readyz, port: http}
```

## 兼容旧版 Zeus 入口

默认仅接受 HTTPS issuer。若现网 Zeus 仍发布内网 HTTP issuer，且同一个提供方已有受信任的 HTTPS 入口，可以额外设置 ARK_OIDC_TRANSPORT_ORIGIN，例如 https://zeus-gateway.example.org。此时发现文档、换票与 JWKS 仅通过指定 HTTPS 入口获取，限制上游来源为配置的 issuer，禁止跟随重定向。保留原始 issuer 的签名声明检查和浏览器登录、退出地址。浏览器访问旧版身份页仍可能使用 HTTP，建议在提供方完成 HTTPS 迁移后移除该选项。

内部自签环境应在容器中挂载已核验的公开证书并设置 SSL_CERT_FILE，避免关闭 TLS 校验。若信任单张自签证书，需要在证书续期时同步更新信任并重启 Ark。使用稳定的内部 CA 可避免每次更换叶证书时更新信任。

## 准入与控制台入口

独立模式下通过准入的用户可读写全库，应在 Zeus 限制客户端。组合部署建议按下列步骤启用 Manage 部门授权。

- 需要在 Ark 进一步限制人员时，设置 `ARK_OIDC_ALLOWED_SUBJECTS`。填写当前 issuer 下经核实的 `sub`，多个值用英文逗号分隔。用户名、邮箱、部门号和 Manage 用户 ID 不能代替 `sub`。修改后重启 Ark，新登录和已有会话都会检查名单。未设置时仅沿用 Zeus 的客户端准入。显式空值、空项或通配符会导致启动失败。
- 通过 `ARK_MANAGE_CONSOLE_ORIGIN=https://manage.example.org:30743` 配置浏览器可达的 Manage HTTPS 入口。只填协议、域名和可选端口。未设置时不显示链接。不要填用于同步的 `ARK_MANAGE_URL`。Ark 不会把集群地址、API Key、会话或主机编号传给控制台。
- 两端分别使用自己的客户端和登录、退出回调，配置同一个 Zeus issuer。`ARK_OIDC_ALLOWED_SUBJECTS` 在部门授权前校验。通过名单仍需有相应的 Manage 权限。

### 复用 Manage 部门与角色

1. 先更新 manage-service，确认 `ARK_CONTEXT_SOURCE` 与 Ark 的 `ARK_MANAGE_SOURCE` 一致。两侧用 Secret 注入同一个高强度随机 `ARK_ACCESS_TOKEN`（至少 32 字节），与 `ARK_CONTEXT_TOKEN`、采集 API Key、OIDC 密钥及退出密钥分别生成。保持 `ARK_MANAGE_URL` 指向可信的 Manage 服务根地址，通过受保护的集群内网络或 HTTPS 调用。内部授权接口不向浏览器转发。
2. 备份 Ark 数据库，在 Ark 设置 `ARK_AUTHORIZATION=manage` 和现有采集配置。切换时旧会话需重新登录一次。先用 Zeus 登录 Manage，管理员分配部门后打开 Ark。仅按完整的 `iss + sub` 匹配，未绑定、禁用、无部门都不能读取资产。权限服务断开时隐藏数据，恢复后可刷新。不要通过删除授权变量来处理服务故障，这会恢复独立模式。
3. 从 Manage 的「Ark CMDB」进入本部门，或在 Ark 顶栏切换。`member` 只读。`admin` 可维护本部门资产和关系，不能转移部门或操作全库同步。超级管理员在全库视图可运行同步与撤回。部门视图不显示未标记范围的旧变更。移除成员后应立即无法再读取原部门。可用[部署样例](https://github.com/tuxbuddy/deploy/tree/main/k8s/examples/zeus-20)核对配置。

### 统一退出

两个应用各自登记 `backchannel_logout_uris`（`https://<origin>/api/v1/auth/oidc/backchannel-logout`），由 Zeus 在登出时投递标准 Back-Channel Logout token 通知对端吊销会话；Zeus 与接入方只能内网互通时需在 Zeus 开启 `sso.oidc.backchannel_allow_private`。发起方按 RP-Initiated Logout 1.0 先吊销本站会话，再以自动提交的 POST 表单（`id_token_hint`、`post_logout_redirect_uri`、`state`）跳 Zeus endsession，回调校验 state 后回到首页。两个后端的注销彼此独立：其他设备与本地口令会话保留；直接关闭跳转页不影响后端通知。

## 启用 Manage 业务归属

1. 备份 Ark 库并在副本上核对旧主机编号、主机名、IP、部门、环境和唯一的 Agent UUID。设置稳定的 `ARK_MANAGE_SOURCE`（如 `primary`）。保留现有的 Manage 只读账号，要求可读项目、项目下的集群和主机清单。
2. 仅在首次接入旧台账时通过 Secret 注入 `ARK_MANAGE_BINDINGS`，内容为经审核的 JSON 对象，如 `{"42":"<agent_uuid>"}`。不要按名字自动认领。检查同步统计、主机主键、变更和环境关系后移除此变量，再次同步核对幂等性。身份冲突先人工排查，保留旧记录。
3. 通过两端的 Secret 分别注入相同的专用随机 `ARK_CONTEXT_TOKEN`（至少 32 字节），与采集和登录凭据隔离。配置 Ark 的 `ARK_CONTEXT_PROJECTS` 为逗号分隔的允许部门编号。manage-service 设置 `ARK_CONTEXT_SOURCE` 与上面的来源一致，`ARK_CONTEXT_URL` 指向 Ark 服务根地址。使用受保护的内部网络或 HTTPS。轮换时同时更新两个 Secret 并重启两端。
4. 在 Manage 按部门打开主机列表和详情，抽查归属、其他部门隔离和缺失状态。应用、负责人需在 Ark 标注部门并确认关系。停用展示时清空 manage-service 的 `ARK_CONTEXT_URL`，移除 Ark 的 `ARK_CONTEXT_TOKEN` 并重启对应服务。保留来源与台账，避免退回旧身份匹配模式。
5. 若环境派生有误，先停止同步（移除 `ARK_MANAGE_URL` 或缩容），在 Ark 控制台「同步主机」按时间倒序撤回最近的未撤回同步批次：移除该批新增的托管关系并恢复被它替换的关系，人工归属和变更历史保留。派生集群和主机绑定不随批次删除，修正配置后重新同步会生成新批次。

## 可选的 Nacos 同步配置

Ark 可在启动时从 Nacos 读取 `sync_interval` 和可选的 `manage_projects`。这两项按环境变量、Nacos、挂载的 YAML 顺序取值。更改配置后滚动重启，并核对同步范围和下次调度时间。使用项目密钥时，仍须为允许同步的每个项目挂载专用的只读密钥。

在工作负载中设置 `NACOS_CONFIG_ENABLED=true`、`NACOS_CONFIG_ADDR`（主机和端口，例如 `nacos.example.org:8848`）、`NACOS_CONFIG_NAMESPACE`、`NACOS_CONFIG_DATA_ID`。可选 `NACOS_CONFIG_GROUP` 和 `NACOS_CONFIG_GRPC_PORT`（默认使用基准端口加 1000）。`ARK_ENV=prod` 时数据标识必须以 `-prod.yaml` 结尾。启用认证时通过 Secret 提供 `NACOS_CONFIG_USERNAME` 和 `NACOS_CONFIG_PASSWORD`。最小文档如下。

```yaml
sync_interval: 5m
manage_projects: "1,2"
```

启用后首读失败会重试，文档缺失、格式错误或包含未允许的字段时拒绝启动。数据库、登录、授权、密钥路径、访问令牌和服务地址由本地配置与 Secret 控制。演示和独立迁移均不连接配置中心。
