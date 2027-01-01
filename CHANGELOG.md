# Changelog

## 0.4.0

- OIDC：标准 RP-Initiated Logout（POST + id_token_hint）、UserInfo sub 核对；统一退出表单可回到 Ark 本站；复用 Manage 部门权限并联动 Zeus 同浏览器退出；可选 Zeus subject 准入；Manage 控制台入口。
- Manage 集成：按 SDK v0.2.0 校验快照并轮换项目密钥导入主机；同步环境改名与归属状态；按当前项目与最近迁移边界过滤主机摘要。
- 部署：支持 MySQL 多副本滚动部署。
- 配置与依赖：配置迁移到 etc/ YAML（oekit config，保留 ARK_* env 覆盖）；oekit 升级到 BOM v0.18.15 + 各模块 latest（pkg v0.94.4 / core v0.25.6 等），gorm.io/driver/mysql 升 v1.6.1。
- CI：引入 oekit/oagentkit 版本漂移门禁与 build/vet/test/race 契约门禁。

## 0.3.0

- 一次同步对托管归属关系的增删记为一个同步批次（无关系变化不记批次）。控制台「同步主机」按时间倒序展示批次，可按时间倒序撤回最近的未撤回批次：移除该批新增的托管关系并恢复被它替换的关系，人工记录和变更历史保留；派生集群与主机绑定不随批次删除。
- 补充环境改名、人工与同步关系共存的回归测试。

## 0.2.0

- 可选的 Manage 部门和环境同步，以来源和主机 UUID 校验身份，保留既有资产、历史及人工关系。
- 增加专用服务身份和部门白名单保护的批量只读摘要。只展示同部门已确认的归属和允许公开的变更类型。
- 既有台账启用前先核对身份映射，见 [升级步骤](docs/kubernetes.md#启用-manage-业务归属)。

## 0.1.0

- 独立资产台账、未归属主机、双向归属拓扑和字段变更历史。
- Manage 只读分页同步，支持定时、手动触发和错误回滚。
- Zeus OIDC、单设备登出、SQLite / MySQL、OpenAPI、容器部署和隔离演示。
