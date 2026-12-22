# Ark v0.3.0 实施记录

[tuxbuddy/ark](https://github.com/tuxbuddy/ark) 是 TuxBuddy 组织内独立维护和发布的轻量 CMDB。TuxBuddy 组织文档 `docs/specs/2026-12-19-cmdb-ark-design.md` 记录了服务边界和现有能力。首次使用从「导入主机 → 找出未归属项 → 分配集群 → 追溯负责人和变更」开始。

## 取舍

- 参考 [BK-Lite 的资产管理与关联](https://bklite.ai/docs/cmdb/feature/) 做列表、双向关系、关系拓扑和字段历史。四种固定模型只需要 belongs_to 有向无环图，先用关系表，无需部署图数据库或可视化建模器。
- 参考 [蓝鲸主机资源池](https://bk.tencent.com/docs/markdown/ZH/CMDB/3.10/UserGuide/Feature/ResourcePool.md) 提供未归属筛选。Ark 的口径为在用、无任何出向归属的主机，不要求对接蓝鲸业务树。主机和应用均可归属集群，集群再归属负责人。通用关系允许多个父项，写入时检查环。
- 草案里“DAG 容环”和环检测冲突，采用后者。名称供展示，来源身份另建可空唯一索引。主机改名不丢关系。同名手工项跳过，同名的不同采集主机用来源标识区分。禁止 API 创建主机，兼容库中已存在的手工主机。
- manage-service 源码 gen/http/handler/agent/agent_service.go 的 ListAgents 和 toAgentPB 确认清单为 GET /api/v1/agents，凭据使用 read 范围的 X-API-Key。id、last_seen_at、memory_kb 分别映射为 manage_host_id、last_heartbeat_at（Unix 秒）、memory（KiB）。只取字段白名单。上游 cluster_id 保留为来源属性，不能推断它等于 Ark 的 CI 编号。
- 整轮分页检查通过后才写入，失败不删不退役。心跳与采集时间单独更新，避免稀释实际配置变更记录。属性、状态、关系更改与日志同事务。

## Manage 业务归属

跨仓设计见 `TuxBuddy/docs/RFCs/RFC-0002-manage-ark.md`。启用方法见[部署说明](kubernetes.md#启用-manage-业务归属)。内部接口独立于[控制台 OpenAPI](openapi.json)。

1. 采集器读取部门、部门下的环境和主机。单库固定一个来源，用 Manage 的 `linux.host` 资源引用（`agent_uuid`）校验主机身份。旧编号须核对后绑定。保留旧键、备注、状态、人工关系和历史。缺少 UUID、身份冲突或分页不完整时整轮中止。
2. 按来源、部门和环境编号维护采集的 `cluster`。同步只调整 Manage 派生的关系。应用和负责人填写对应的 Manage 部门 ID 后添加归属。已有未标注范围的关系须人工复核并重新建立才会公开。跨部门移动会使旧范围的关系失效。
3. manage-service 用独立服务凭据查询 `POST /internal/v1/asset-context/batch`。按来源、白名单部门、主机编号、UUID 和环境编号比对最近一次完整快照。查询只读本库，超过两个同步周期返回过期。单主机最多返回当前部门内三条变更的类型和时间，排除备注、联系人字段、操作者和变更前后值。控制台授权另走 Manage 的 `POST /internal/v1/ark/access`，独立部署需单独限制 Zeus 客户端准入。
4. 一次同步对托管归属关系的增删记为一个同步批次（无关系变化的同步不记批次）。控制台「同步主机」按时间倒序展示批次，只允许撤回最近的未撤回批次：移除该批新增的托管关系并恢复被它替换的关系，人工关系和变更历史保留。派生集群与绑定不随批次删除。

## 实施顺序与验收

1. 定义 OpenAPI 和数据表，完成 SQLite / MySQL 迁移、模型种子和归属事务，验证重复、环和双向审计。
2. 对接分页接口，验证重试、残缺清单、身份变化、手工保护和幂等。
3. 接入 Zeus 的授权码与 PKCE、可吊销会话、退出回调，使用本地签名的模拟身份提供方做集成测试。
4. 嵌入控制台，使用隔离演示库做浏览器验收。部署时单独核对真实只读账号可见范围、Zeus 回调和主机数量。

## 控制台授权与退出

启用 `ARK_AUTHORIZATION=manage` 后，Ark 从自己的会话中解封已验证的 Zeus subject，按 `iss + sub` 查 Manage。部门提示由客户端选择，成员角色和资源键取自 Manage。请求一次使用一次，权限服务失败返回 503。列表、总数、未归属、详情、关系两端和变更均在查询时过滤。主机编号、UUID、环境或来源不再匹配的资产立即隐藏，直到同步完成并且新部门归属明确。旧的无部门标记变更和迁移记录只向全库管理员展示。

两端各持有自己的 Cookie。Zeus 的会话编号按客户端区分。统一退出由浏览器依次访问发起方、Zeus 和另一方。另一方核对一次性票据与本浏览器的身份和时间，只吊销同一身份、同一客户端会话且不晚于退出时间的登录。两端均保留后端登出接口，部署条件见[接入说明](kubernetes.md#准入与控制台入口)。
