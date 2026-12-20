# Ark v0.1.0 实施记录

[tuxbuddy/ark](https://github.com/tuxbuddy/ark) 是 TuxBuddy 组织内独立维护和发布的轻量 CMDB。TuxBuddy 组织文档 `docs/specs/2026-12-19-cmdb-ark-design.md` 记录了服务边界和现有能力。首次使用从「导入主机 → 找出未归属项 → 分配集群 → 追溯负责人和变更」开始。

## 取舍

- 参考 [BK-Lite 的资产管理与关联](https://bklite.ai/docs/cmdb/feature/) 做列表、双向关系、关系拓扑和字段历史。四种固定模型只需要 belongs_to 有向无环图，先用关系表，无需部署图数据库或可视化建模器。
- 参考 [蓝鲸主机资源池](https://bk.tencent.com/docs/markdown/ZH/CMDB/3.10/UserGuide/Feature/ResourcePool.md) 提供未归属筛选。Ark 的口径为在用、无任何出向归属的主机，不要求对接蓝鲸业务树。主机和应用均可归属集群，集群再归属负责人。通用关系允许多个父项，写入时检查环。
- 草案里“DAG 容环”和环检测冲突，采用后者。名称供展示，来源身份另建可空唯一索引。主机改名不丢关系。同名手工项跳过，同名的不同采集主机用来源标识区分。禁止 API 创建主机，兼容库中已存在的手工主机。
- manage-service 源码 gen/http/handler/agent/agent_service.go 的 ListAgents 和 toAgentPB 确认清单为 GET /api/v1/agents，凭据使用 read 范围的 X-API-Key。id、last_seen_at、memory_kb 分别映射为 manage_host_id、last_heartbeat_at（Unix 秒）、memory（KiB）。只取字段白名单。上游 cluster_id 保留为来源属性，不能推断它等于 Ark 的 CI 编号。
- 整轮分页检查通过后才写入，失败不删不退役。心跳与采集时间单独更新，避免稀释实际配置变更记录。属性、状态、关系更改与日志同事务。

## 与 Manage 的下一步协作（提案）

跨仓提案见 `TuxBuddy/docs/RFCs/RFC-0002-manage-ark.md`。以下能力未包含在 v0.1.0 的 [OpenAPI](openapi.json) 中。

1. 先做只读预览。为已有资产补充稳定资源引用时由管理员核对旧编号到 UUID 的候选映射，按来源实例和 Manage 的 `linux.host` 资源引用（`agent_uuid`）给已有 CI 补绑定。保留旧键、备注、状态、人工关系和历史。没有 UUID、键冲突或编号复用时由人核对。
2. 从项目与集群接口读取部门和环境。部门限定可见范围，环境按来源、项目和环境编号绑定到 `cluster`。记录归属来源，重复同步或移动环境只调整 Manage 派生的部分。按应用、负责人分别统计待确认项。
3. 当前登录用户可读写全部资产。只有实现独立的服务鉴权、项目过滤和跨项目迁移保护后，才向 Manage 提供只读摘要。身份、关系、变更缺少范围时隐藏对应内容。服务端只读已同步的本地数据，避免查询时递归调用 Manage。

## 实施顺序与验收

1. 定义 OpenAPI 和数据表，完成 SQLite / MySQL 迁移、模型种子和归属事务，验证重复、环和双向审计。
2. 对接分页接口，验证重试、残缺清单、身份变化、手工保护和幂等。
3. 接入 Zeus 的授权码与 PKCE、可吊销会话、退出回调，使用本地签名的模拟身份提供方做集成测试。
4. 嵌入控制台，使用隔离演示库做浏览器验收。部署时单独核对真实只读账号可见范围、Zeus 回调和主机数量。
