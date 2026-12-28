# 跨部门归属与同步撤回回归

本次验收对应 [Ark #5 的 A08](https://github.com/tuxbuddy/ark/issues/5) 和 [公共接口评审](https://github.com/tuxbuddy/TuxBuddy/issues/38)。范围限于隔离环境中的身份、归属和失效处理。质量指标统计见 [B07 的真值与复跑](b07-ownership-quality.md)。

## 版本与样本

2026-12-28，Linux arm64，SQLite，Go 1.27.5。实装使用 [Ark 796ff16](https://github.com/tuxbuddy/ark/commit/796ff160fd0fbff79abbba47836515356236eff5)、[Manage 59c2816](https://github.com/tuxbuddy/manage-service/commit/59c28163dfc64295c74b9efa56780a615668dee0) 和 Manage SDK v0.2.0。另见 [Manage 侧自动化回归](https://github.com/tuxbuddy/manage-service/pull/164)。

来源为合成清单 `lab-p1`。项目 1 有主机 1、2，项目 2 有主机 3。主机 4 在首次同步之后加入，用完即删除。四个 UUID 的前八位依次为 `ce789a1c`、`79618fa5`、`aac3a6a1`、`4cd616bd`。复跑时可重新生成 UUID，迁移和撤回期间保持它们不变。主机 1 先关联项目 1 的应用和负责人，另有一条同步产生的环境关系。

按项目各配置一枚仅有 `agents:read` 的同步密钥。项目 1 管理员和项目 2 普通成员分别使用个人会话。两个人均无系统管理权限。测试管理员只负责准备样本、变更归属。Ark 维护操作由隔离 OIDC 测试账号执行。内部归属请求使用独立凭据，入口检查没有转发浏览器 Cookie 或项目密钥。

## 六种结果

每例分别调用 Manage 的单主机详情和项目批查。批查混入其他项目、缺失和重复的主机编号。服务端在本地筛选，输出只保留可见项，按首次出现的顺序去重。所有读取均检查 `Cache-Control` 包含 `no-store`。

| 前置条件 | 预期 | 实测详情 / 批查 | 每次请求到达 Ark 入口的次数 |
| --- | --- | --- | --- |
| 首次完整同步，项目与 UUID、环境一致 | 显示当前归属 | linked / linked | 1 / 1 |
| 新主机尚未进入快照 | 缺少绑定 | unlinked / unlinked | 1 / 1 |
| 已转移，仍持有旧快照，或入口明确返回 403 | 不返回业务摘要 | restricted / restricted | 1 / 1 |
| 间隔改为 2 秒，暂停一个项目密钥，距成功同步超过 4 秒 | 隐藏过期摘要 | stale / stale | 1 / 1 |
| 入口返回 503，另测阻塞 3 秒 | 降级且不重试 | unavailable / unavailable | 1 / 1 |
| 关闭归属查询并重启 Manage | 保留基本主机信息 | disabled / disabled | 0 / 0 |

只查询无权项目时两个接口都返回 404。查询有权项目内已经移出的主机，详情返回 404，批查返回空列表。两者均为零次上游请求。混合批查中同期出现的 linked 与 unlinked 各自保持原义。非 linked 结果均未携带应用、负责人、环境、状态或变更摘要。

Manage 的内部调用预算为 1 秒。注入 3 秒阻塞时，含本机 TLS 转发和权限查询的两次端到端耗时为 1.377 秒及 1.167 秒。撤去故障后分别为 0.155 秒及 0.192 秒。高负载下另观察到重启后个别调用未抵达入口或降级为 unavailable，未带出旧摘要。复核原始绑定后，连续四对详情和批查均命中一次上游并返回 linked。恢复暂停的同步密钥后也重新获得 linked。以上为技术抽查，不能据此推算延迟分位数。

## 同步历史与权限

| 步骤 | 实际观察 |
| --- | --- |
| 首批同步 1 | 新增 3 条环境关系。主机 1 的人工应用和负责人在项目 1 可见，联系方式不进入摘要。 |
| 项目 1 → 2 | 同步前新项目得到 restricted，旧项目丧失该主机的可见性。批次 2 增 1、减 1，随后只显示项目 2 的环境。重复同步不产生新批次。 |
| 撤回批次 2 | 恢复上一条托管关系，主机 1 的两条人工关系原样留存，历史由 4 条增至 12 条。项目 2 仍看不到项目 1 的摘要。再次撤回同一批次返回 409、`batch_latest`。 |
| 重新同步 | 批次 4 重新对齐当前环境，重复同步没有新增关系批次。批号允许不连续。 |
| 关闭期间迁回项目 1 | 两侧的详情、批查均未触发 Ark。重新启用后沿用原个人会话，项目 2 无权，项目 1 先得到 restricted，批次 6 同步后得到 linked。之前的人工确认没有自动恢复。 |

**修复的边界**　在 SQLite 中，带不同时区的时间文本按字典序比较，会让转移前的建档摘要出现在新部门。修复前，同一回归在 UTC 通过、在上海时区失败。现在只读取带当前项目标记且晚于最近一次归属变更编号的记录，再按实际时刻核对本次绑定起点。原始审计记录保持完整。UTC、上海、洛杉矶三组 CMDB 测试均通过，迁回后新产生的版本变更仍然可见。

## 复跑

```sh
# Ark 仓库，使用内存 SQLite。切勿设置指向业务库的测试 DSN。
for zone in UTC Asia/Shanghai America/Los_Angeles
do
  TZ="$zone" ARK_TEST_MYSQL_DSN= go test ./internal/cmdb -count=1
done

# Manage 仓库，取包含 #164 的提交
go test ./internal/app/agent -run AssetContext -count=1
```

实装时使用新建的临时数据库，依照[项目同步配置](kubernetes.md#启用-manage-业务归属)设置上述项目范围，先查 `GET /api/v1/sync` 和 `GET /api/v1/sync/batches`。在 Manage 分别读取 `GET /api/v1/projects/{project}/instances/{agent}/asset-context` 和 `POST /api/v1/projects/{project}/asset-context/batch`，请求体可用 `{"agent_ids":[1,2,3,999999,1]}`。以实际返回的编号替换样例。项目移动后在 Ark 调用 `POST /api/v1/sync`，记录新增批号，再对最新未撤回批次执行 `POST /api/v1/sync/batches/{id}/revert`。只对临时上游注入响应和延迟，记录状态、目标数量和耗时，禁止留存凭据或原始请求头。
