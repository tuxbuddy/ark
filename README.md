# Ark CMDB

Ark 是 TuxBuddy 组织独立维护的轻量 CMDB，正式仓库为 [tuxbuddy/ark](https://github.com/tuxbuddy/ark)。Go 单个程序包含 API、同步任务和中文控制台。Manage 维护主机和环境，Ark 通过 HTTP 只读导入主机，在台账中维护集群、应用、负责人和变更历史。Zeus 提供登录。

**与 Manage 的关系**　v0.2.0 起可[开启部门和环境同步](docs/kubernetes.md#启用-manage-业务归属)，将同部门的业务归属提供给 Manage 主机列表、详情和告警；v0.3.0 起控制台「同步主机」可按时间倒序撤回最近的未撤回同步批次（移除该批新增的托管关系并恢复被替换的关系，人工关系和变更历史保留）。应用与负责人在 Ark 确认。告警规则、通知和处置由 Manage 负责。数据口径与接入计划见[实施记录](docs/design.md)。跨部门转移和撤回的六种返回状态见[回归记录](docs/a08-asset-context.md)。

![资产台账演示](docs/inventory.png)

## 本机试用

需要 Go 1.27。运行 `make demo`，打开 [本机资产台账](http://127.0.0.1:18086/)。端口冲突时可运行 `ARK_ADDR=127.0.0.1:18087 make demo`。演示仅接受指定的回环地址，数据库在内存中，不使用正式的数据库、Manage 或 Zeus 配置。重启恢复 24 台示例主机、2 项 Kubernetes 节点记录、4 个集群、8 个应用和 3 位负责人。

1. 在「未归属主机」里选择 `worker-01`，进入「关联关系」，添加归属「生产集群」。
2. 点「查看拓扑」，沿生产集群进入负责人。点当前节点可查看属性，也能从「管理关系」中解除归属。
3. 回到主机编辑备注，在「变更记录」中检查修改前后的值和操作人。

![以集群为中心的关系拓扑](docs/topology.png)

## 配置

主配置模板为 [etc/config.yaml.example](etc/config.yaml.example)。复制为不入库的 `etc/config.yaml`（或按环境命名 `etc/config-${ARK_ENV}.yaml`，`ARK_ENV` 默认 `local`）并填写。现有纯环境变量部署无需此文件：`etc/config.yaml` 与 `etc/config-${ARK_ENV:-local}.yaml` 都不存在时，程序保持直接读取 `ARK_*` 环境变量运行；[configs/example.env](configs/example.env) 保留为环境变量兼容参考。

- 加载入口：`ark -config <path>` 显式指定 YAML 文件；未指定时依次查找 `etc/config.yaml`、`etc/config-${ARK_ENV:-local}.yaml`。YAML 未知键会启动失败。
- 优先级：环境变量 `ARK_*` > YAML > 内置默认值。环境变量与 YAML 同时存在时，非空的 `ARK_*` 覆盖 YAML 对应字段。
- 字段命名：YAML 字段名即现有环境变量去掉 `ARK_` 前缀后的小写形式（例如 `ARK_OIDC_CLIENT_ID` ↔ `oidc_client_id`、`ARK_MANAGE_URL` ↔ `manage_url`、`ARK_DB_DSN` ↔ `db_dsn`）。`authorization` 取 `standalone` 或 `manage`，`sync_interval` 使用 Go duration 字符串（如 `5m`）。
- 名单字段：`oidc_allowed_subjects` 在 YAML 中是字符串列表，在环境变量 `ARK_OIDC_ALLOWED_SUBJECTS` 中用英文逗号分隔。未设置表示仅依赖 Zeus 准入；显式空值、空项或通配符会导致启动失败。
- 演示模式：`-demo` 或 YAML `demo: true` 只接受 `127.0.0.1:<port>`，强制使用内存 SQLite，并忽略数据库、OIDC 与 Manage 配置（`ARK_ADDR` 仍可覆盖监听地址）。

```sh
cp etc/config.yaml.example etc/config.yaml
# 编辑 etc/config.yaml 后运行；环境变量仍可覆盖 YAML
./bin/ark -config etc/config.yaml
```

## 正式部署

K3s 环境参考 [Kubernetes 部署说明](docs/kubernetes.md)。以下为单机部署流程。

SQLite 只支持单实例部署。需要多副本或滚动升级时改用 MySQL，步骤见 [MySQL 与多副本滚动更新](docs/kubernetes.md#mysql-与多副本滚动更新)。与 Manage 组合使用时启用 `ARK_AUTHORIZATION=manage`。同一个 Zeus 账号先登录 Manage，由管理员分配部门。部门成员可查阅，部门管理员可维护本部门资产和关系，超级管理员可切换全库执行同步和批次撤回。Ark 每次请求均向 Manage 核对身份、部门和当前资源归属。

独立部署时默认仍允许通过准入的用户读写全库。请限制 Zeus 客户端准入，必要时设置 `ARK_OIDC_ALLOWED_SUBJECTS`。采集账号只决定同步范围。配置与迁移步骤见[准入与控制台入口](docs/kubernetes.md#准入与控制台入口)。

两个应用使用同一个 Zeus issuer 时，访问 `/#/sso/redirect` 可复用已有的 Zeus 会话。设置 `ARK_MANAGE_CONSOLE_ORIGIN` 后，Ark 顶栏提供「控制台」入口。两个应用分别换票和保存会话。

1. 为 Ark 设置固定 HTTPS 入口，由同机反向代理转发到 `127.0.0.1:18086`。勿暴露演示进程或为写接口开启跨域访问。
2. 在 Zeus 新建机密客户端，授权码模式、PKCE S256、RS256，范围为 `openid profile email`。若入口是 `https://ark.example.org`，按下表登记地址。确保 Ark 可访问 issuer、discovery、JWKS 和 token 端点。仅在 Zeus 能投递且信任目标证书时登记后端登出地址。
3. Manage v0.8+ 建议使用独立的 `agents:read` 项目密钥。多项目同步填写 `ARK_MANAGE_SOURCE`、`ARK_MANAGE_PROJECTS=7,8` 和 `ARK_MANAGE_PROJECT_KEY_DIR=/run/secrets/manage`，分别挂载文件 `7`、`8`，同时留空 `ARK_MANAGE_API_KEY`。SDK v0.2.0 每次请求重读密钥，任一项目的目录、集群或主机清单不完整时，整批保留原台账。原单密钥方式仍可用，旧 `read` 凭据具有全局权限。将 [配置模板](etc/config.yaml.example) 复制为不入库的 `etc/config.yaml` 并填写真实入口、issuer、客户端和密钥；也可继续使用环境变量（[configs/example.env](configs/example.env) 为兼容参考，环境变量优先于 YAML）。建议使用 HTTPS 访问 Manage。`manage_url` 与 `manage_api_key` 都留空时保持手工台账可用，禁用主机同步。
4. 通过下方命令构建镜像、检查配置并启动。若未使用 Docker，运行 `make build` 后运行 `./bin/ark`（可用 `-config` 指定 YAML，或注入 `ARK_*` 环境变量）。`deploy/compose.yaml` 仍通过 `.env`/`ARK_*` 注入配置，无需修改即可工作；使用 YAML 时可将 `etc/config.yaml` 挂载到容器 `/app/etc/config.yaml` 或通过 `-config` 指定路径，容器内的 `ARK_*` 环境变量会覆盖 YAML。Compose 负责解析 env 文件。

| Zeus 登记项 | 完整地址示例 |
| --- | --- |
| redirect_uris · 登录回调 | `https://ark.example.org/api/v1/auth/oidc/callback` |
| redirect_uris · 退出回调 | `https://ark.example.org/api/v1/auth/oidc/logout/callback` |
| backchannel_logout_uris | `https://ark.example.org/api/v1/auth/oidc/backchannel-logout` |

```sh
make image
docker compose -f deploy/compose.yaml --env-file .env config -q
docker compose -f deploy/compose.yaml --env-file .env up -d
```

镜像默认使用本机 CPU 架构，可用 `make image ARCH=amd64` 交叉构建 Linux amd64 镜像，或在目标架构机器上 `docker build -t ark:0.5.0 .`。若本机仍在运行演示，先停止演示释放端口。默认 SQLite 使用 `ark-data` 卷中的 `/app/data/ark.db`。MySQL 请指定独立数据库（`utf8mb4` 字符集，二进制排序如 `utf8mb4_0900_bin`）和带 `parseTime=true&loc=UTC` 的 DSN。`-schema=auto`（默认）在启动时自动迁移表结构并注册四种模型；`-schema=migrate` 只在 `ARK_DB_DRIVER=mysql` 时创建或升级表结构后退出，可交给单独的迁移步骤；`-schema=prepared` 不执行任何表结构变更，只核对所需列存在后提供服务，供多副本日常运行。升级前备份数据库。

## 数据口径

- 主机来自 `GET /api/v1/agents?page=1&page_size=100`，使用 `X-API-Key`。首次启动立即拉取，默认每 5 分钟执行。单轮限时 2 分钟、清单上限 10 万条。失败可从控制台重试。同步执行权、最近摘要和下次计划时间保存在数据库的 `sync_control` 行，多个副本共享，重启后保留；同一时刻只有一个副本执行定时同步，执行中的手动触发返回 `sync_running`。
- 仅启用基础同步时，主机用 Manage 的 `id` 识别，缺失时使用主机名和 IP 组合。来源 ID 按字符串保存，内存单位为 KiB，心跳为 Unix 秒。基础同步只保存上游集群 ID，开启部门和环境同步后按来源、部门、环境编号维护归属，业务归属在 Ark 维护。来源清单缺失不会自动删除或退役资产。更换为另一个独立的 Manage 实例前请先隔离数据库，避免 ID 重用。
- 手工创建集群、应用、负责人。采集主机可改状态、备注、已定义的扩展字段和人工关系。资产可以退役。未归属指没有任何出向归属的在用主机。
- 归属方向为子项 → 父项，允许多个父项，拒绝自环和间接环。关系增删在两端记录。详情展示最近 100 条，全局记录可分页。只更新心跳和最近采集时间不会产生配置变更。
- 拓扑展示当前节点的直接上下游，可以逐层点选。[模型与订阅](docs/models.md)支持自定义模型、六类字段、关系约束、质量统计、拓扑导出、变更回调和可选的 Kubernetes 元数据同步。部门角色由 Manage 提供。设计取舍见 [实施记录](docs/design.md)。

## API 和检查

[OpenAPI 契约](docs/openapi.json) 与 [路由表](docs/routes.json) 从 [IDL](idl/openapi.yaml) 生成。修改 IDL 后执行 `make gen`。业务接口需要会话 Cookie。启用 Manage 授权后，`GET /api/v1/auth/me` 的 `data.access` 提供当前范围和允许的部门列表。用 `X-Ark-Project` 指定其中一个部门编号。省略时普通用户选择首个已授权部门，超级管理员进入全库。写请求同时携带 `X-Ark-Request: 1`。成功返回 `code: 0` 和 `data`，错误使用 HTTP 状态及字符串 `code`、`message`。

| 路径 | 用途 |
| --- | --- |
| GET /healthz、GET /readyz、GET /api/v1/openapi.json | 公开的存活探针、数据库就绪探针和业务契约 |
| GET /api/v1/auth/me、POST /api/v1/auth/logout | 当前身份、注销会话并返回统一退出地址 |
| GET /api/v1/ci-types | 当前范围的类型和数量 |
| GET /api/v1/cis?type=host&unassigned=true | 未归属主机，另支持 status、q 前缀、page、page_size |
| POST /api/v1/cis | 新建，例如 `{"type":"cluster","name":"生产集群"}` |
| GET、PUT /api/v1/cis/{id} | 查询详情或更新。手工资产传入 attributes 时整体替换，主机只合并 note |
| POST /api/v1/cis/{id}/relations | 新建归属，例如 `{"dst_ci_id":28}` |
| DELETE /api/v1/cis/{id}/relations/{rel_id} | 按源资产和关系 ID 解除归属 |
| GET /api/v1/changes | 分页查询变更 |
| GET、POST /api/v1/sync | 最近一次同步摘要或手动触发 |
| GET /api/v1/sync/batches | 同步批次记录（新增/移除的托管归属关系数，按时间倒序） |
| POST /api/v1/sync/batches/{id}/revert | 按批撤回最近的未撤回批次：移除该批新增关系并恢复被替换关系，人工记录和历史保留 |

`make test` 运行竞态检查和 Go 静态检查。MySQL 用例默认跳过，设置 `ARK_TEST_MYSQL_DSN` 指向专用空测试库再运行 `go test -count=1 ./internal/cmdb -run TestMySQL`，用例会创建表并保留测试数据。

正式验收时登录后核对主机总数和抽样 IP，连续同步两次确认没有重复建档，验证改备注和归属后再次同步仍保留。创建一条环路应返回 HTTP 409 和 `relation_cycle`。从 Ark 退出后，原会话访问 `/api/v1/auth/me` 应返回 401。两端登记 `backchannel_logout_uris`（内网部署需 Zeus 开启 `sso.oidc.backchannel_allow_private`）后，从 Manage、Ark 或直接在 Zeus 发起统一退出，再核对对应设备的旧会话都返回 401，其他设备与本地口令会话保留。
