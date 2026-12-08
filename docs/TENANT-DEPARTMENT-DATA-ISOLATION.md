# 租户与部门级数据隔离实施规格

- **决策状态**：已接受
- **决策日期**：2026-08-17
- **关联 ADR**：[0001 Tenant-rooted department data isolation](adr/0001-tenant-department-data-isolation.md)
- **当前状态**：组织归属预检和显式初始化命令已实现；业务表归属回填、双写和强制过滤尚未启用。应用启动不执行组织归属初始化。

## 1. 目标

本方案建立统一的业务数据边界，避免把菜单权限、API 权限、角色关系或对象 key 当作行级授权依据。

必须满足：

1. 不同租户的用户不能读取、修改、导出、统计或通过 AI 间接获取对方数据。
2. 同一租户内按本人、当前部门、部门子树或全租户范围授权。
3. 列表、详情、写操作、文件代理、后台任务和智能工具使用同一范围解析结果。
4. 超级管理员跨租户行为显式、可审计，租户管理员不能跨租户。
5. 历史数据可以无损迁入默认租户和根部门，并支持分阶段上线与回滚。

本方案不把审批流、岗位体系、成本中心或法人核算关系合并进 Department；这些概念需要时独立建模。

## 2. 当前差距

| 模块 | 当前边界 | 缺口 |
| --- | --- | --- |
| 用户与角色 | 用户只有主角色；角色可配置 `DataAuthorityId` | 没有租户、部门和标准数据范围 |
| 资产、位置、流转、风险 | 主要 Service 直接查询全表 | 已获 API 权限的用户可能看到全部组织数据 |
| 智能建档 | 普通用户仅看自己，超级管理员看全部 | 没有部门和租户范围 |
| 发票 | 本人、关联角色或超级管理员全量 | 角色范围不是组织边界，无法阻止跨租户角色关系 |
| 文档、公告、站点 | 主要数据为全局列表 | 没有组织归属和跨范围校验 |
| 日程 | 按用户隔离 | 个人边界有效，但缺少租户归属用于关联和审计 |
| Copilot、日报、草稿 | 用户范围与发票角色范围混合 | Tool 查询和聚合没有统一 Data Scope |
| 对象存储 | 私有 bucket，业务 API 代理 | 数据库记录授权仍需租户和部门过滤 |

## 3. 领域模型

### 3.1 Tenant

Tenant 是最高业务数据边界。当前内部部署也必须存在一个默认 Tenant，不能用 `tenant_id = 0` 表示“单租户模式”。

建议表 `sys_tenants`：

| 字段 | 约束 | 说明 |
| --- | --- | --- |
| `id` | 主键 | 租户标识 |
| `code` | 全局唯一、不可变 | 稳定业务编码 |
| `name` | 非空 | 租户名称 |
| `status` | `active/disabled` | 禁用后拒绝新会话和业务写入 |
| `is_default` | 最多一条为 true | 历史数据回填目标 |

### 3.2 Department

Department 只存在于一个 Tenant 内，使用邻接表保存父子关系，并维护可查询的祖先路径或闭包表支持子树范围。

建议表 `sys_departments`：

| 字段 | 约束 | 说明 |
| --- | --- | --- |
| `id` | 主键 | 部门标识 |
| `tenant_id` | 非空、索引 | 所属租户 |
| `parent_id` | 同租户外键，可空 | 根部门没有父部门 |
| `code` | 租户内唯一 | 部门编码 |
| `name` | 非空 | 部门名称 |
| `path` | 租户内唯一 | 稳定祖先路径，用于子树查询 |
| `status` | `active/disabled` | 停用不删除历史归属 |

任何移动部门操作必须验证新父节点属于同一 Tenant，并在事务中更新整棵子树路径。

### 3.3 Department Membership

建议表 `sys_user_departments`：

| 字段 | 约束 | 说明 |
| --- | --- | --- |
| `tenant_id` | 非空 | 用户和部门必须属于该租户 |
| `user_id` | 非空 | 用户 |
| `department_id` | 非空 | 部门 |
| `is_primary` | 每用户最多一条为 true | 创建业务数据时的默认部门 |

`sys_users` 增加非空 `tenant_id` 和 `primary_department_id`。用户可以有多个部门成员关系，但一次请求必须有明确的当前部门；切换当前部门只能在自己的成员关系中进行。

### 3.4 Role Data Scope

`sys_authorities` 增加 `data_scope`：

| 值 | 可见范围 |
| --- | --- |
| `self` | 本人创建或本人负责的数据 |
| `department` | 当前部门数据 |
| `department_tree` | 当前部门及全部下级部门数据 |
| `tenant` | 当前租户全部数据 |
| `all` | 全平台，仅平台超级管理员 |

用户拥有多个角色时，在同一 Tenant 内取范围并集。任何角色关系、菜单授权或 `DataAuthorityId` 都不能扩大到其他 Tenant。角色 `888` 在当前系统中映射为 Platform Administrator；新增租户管理员角色应使用 `tenant`，不能复用 `all`。

## 4. 统一访问上下文

认证后解析不可变的 `DataScope`：

```text
DataScope
  ActorUserID
  TenantID
  CurrentDepartmentID
  VisibleDepartmentIDs
  Level: self | department | department_tree | tenant | all
  PlatformAdministrator
```

解析规则：

1. JWT 只提供身份线索；中间件继续实时校验用户启用状态和 `security_version`。
2. Tenant、部门成员关系和角色范围从数据库或可失效缓存解析，不信任请求体中的归属字段。
3. `tenant_id = 0`、用户无主部门、租户禁用或部门不属于租户时拒绝业务请求。
4. 平台超级管理员跨租户操作必须显式选择目标 Tenant，并写安全审计；不能默认为全租户聚合。

建议新增独立深模块 `server/datascope`，对外只暴露 Actor 解析、GORM Scope 和归属校验。业务 Service 的租户型方法必须接收 `datascope.Scope`，零值 Scope 直接失败。

当前已实现 `datascope.PersonalScope`，接入日程双写的新建与重试，以及独立开关下的日历读取、更新/删除、收件箱、智能草稿列表读取和严格写入试点下的日程草稿确认；尚未接管统一 HTTP 范围解析或实现上述部门、租户管理范围：

- `ResolvePersonalWrite` 接收认证用户 ID 和调用方现有 PostgreSQL 事务，从数据库核验启用账号、活动租户、活动主部门与唯一匹配的主成员关系；拒绝零值或超出有符号 64 位范围的用户 ID。主部门仅作为已验证的归属信息，角色（包括 `888/all`）不会扩大本人范围。它不创建/提交事务、不迁移或补归属、不缓存结果，JWT 会话版本仍由认证中间件验证。
- `PersonalScope` 字段私有。`Restrict` 只在同一底层 `sql.Tx` 上增加带表限定的 `tenant_id` 与 `user_id` 合取条件，保留原查询的模型、软删、上下文和其他合取条件；普通与 prepared 包装可互用。零范围、全局连接或另一事务返回错误且不返回查询；事务结束后执行查询由驱动拒绝。不得缓存范围或在回滚到核验前的保存点后复用，应重新解析。
- 此接口只用于上述合取 ORM 查询，不授权任意 `Or`、原生 SQL、关联预加载或修改归属字段。组织结构必须保留主键和主成员唯一索引，四类归属行的共享锁不能代替防止新增第二个主关系的唯一约束；业务模块仍须先核对自己的结构。解析设置事务内锁等待上限与 `row_security=off`，数据库/RLS 错误直接返回；写入解析锁住账号、租户、主部门和主成员行直到调用方结束事务。
- 日程继续先执行原有结构门禁，再解析个人范围；新建从该范围写入归属，重试也应用该范围。开关关闭时保留旧行为，后台提醒仍继承精确父日程；本步不表示其他模块已启用租户过滤。
- `ResolvePersonalRead` 复用同一范围类型，但要求调用方已有真实的 PostgreSQL `REPEATABLE READ READ ONLY` 事务，检查实际事务模式而非连接默认值。拒绝普通连接、其他隔离级别或读写事务，不尝试升级已有事务；prepared 包装仍绑定同一底层事务。读取不加归属行锁，核验与数据来自同一快照；并发撤权不追溯中断当前快照，后续请求重新核验并拒绝已撤权账号。认证和 JWT 会话版本检查仍属于原认证中间件。

**智能草稿列表只读试点（默认关闭）**：仅实际 Server 进程收到 `MAA_SMART_DRAFT_TENANT_READ=true` 才接管 `Drafts` 和 `DraftPage`。当前生产 Compose 不传入，启用须单独批准；该开关与四个日程开关独立，也不接管草稿创建、复用、刷新、确认、公告提取、资产业务或其他智能查询。

- 开启时创建全新的 PostgreSQL `REPEATABLE READ READ ONLY` 事务，拒绝继承外层事务，即使外层也是只读可重复读。事务内固定单一 schema，并将 `pg_temp` 显式后置；以 `ACCESS SHARE` 锁和目录检查验证完整草稿 `expanded` 契约，再通过 `ResolvePersonalRead` 核验本人及当前有效租户、主部门和主成员关系；设置事务内锁等待上限及 `row_security=off`。结构不完整、身份无效、权限或 RLS 问题均失败，不回退旧查询，空草稿表也不能跳过门禁。
- 查询必须同时匹配已验证的当前租户与本人，排除 NULL、错租户、他人及软删草稿；角色 `888/all` 不扩大个人范围。保留原类型筛选及所有模型响应字段，不按状态、类型含义或到期时间推断归属。固定字段投影仍适用于 prepared 查询及在线添加归属列后的连接，不把新增列加入普通模型或 AutoMigrate。
- `Drafts` 保留原创建时间倒序和最多 100 条；`DraftPage` 保留创建时间及 ID 倒序、分页参数和总数，计数与取数必须来自同一个已验证快照。查询或提交出错时不返回局部行或局部总数。当前快照中的授权不因并发撤权被追溯中断，后续请求必须重新核验。
- 关闭时保留原本人列表、旧结构和 SQLite 行为；该试点既不扩展结构，也不补历史归属或自动写入新草稿的租户。现有创建与确认链路仍须分别治理；列表隐藏未验证历史草稿不代表其他访问入口已经隔离。草稿回填入口对生成列和写表达式的额外检查不适用于本只读试点，读取仍按完整扩展契约判断。

**智能草稿写入试点（默认关闭）**：仅实际 Server 进程收到 `MAA_SMART_DRAFT_TENANT_WRITE=true` 才接管 `AnnouncementDraft`、`OperationDraft` 和 `AcceptDraft` 的严格分支。该开关与草稿读取及四个日程开关独立，当前生产 Compose 不传入；启用须单独批准。

**公告来源读取（随草稿写入启用）**：公告日程草稿的创建、复用与刷新通过 `datascope.AnnouncementSource` 这一唯一入口读取公告。它在调用方现有事务内先绑定单一 schema、将 `pg_temp` 后置、以 `ACCESS SHARE` 锁定公告表并核验完整 `expanded` 契约，再以已解析的 `PersonalScope`（当前租户与主部门）读取已发布公告。部门可见范围只来自已验证的主部门，角色 `888/all` 不扩大范围；归属为 NULL、错租户、其他部门、未发布或已软删的公告一律失败，不回退旧查询。`PersonalScope` 必须来自同一事务，跨事务范围被拒绝。

- 严格分支创建全新的 PostgreSQL `READ COMMITTED` 读写事务，先核验草稿与日程结构，再核验公告来源结构，然后解析本人范围并锁定本人针对该公告的最新草稿。
- 有效草稿直接复用，不重新读取来源；已过期草稿在同一行上刷新并重新读取来源，保留已验证归属；已确认的草稿是完成事实，不再刷新。新建草稿把 `tenant_id` 写为已验证的当前租户，不接受请求指定归属。
- 公告扩展本身只提供 `data-scope expand-announcement` 命令能力，代码发布不在生产执行该 DDL；结构扩展与历史回填仍须另行批准。资产操作草稿与 `OperationAssetCandidates` 仍因资产来源契约未建立而拒绝，属后续治理范围。

- 公告、资产及流转单据尚无完整的来源归属契约。因此严格分支在任何源记录读取、旧草稿复用、刷新或创建之前，拒绝 `AnnouncementDraft` 和 `OperationDraft`；`AcceptDraft` 也拒绝资产操作类型，不回退旧查询或旧写入。不能按发布者、当前成员关系、某列存在或 API 权限推断历史来源归属。`OperationAssetCandidates`、其他智能查询及旧读取开关的行为不由本试点接管，仍须后续治理。
- 日程草稿确认创建全新的 PostgreSQL `READ COMMITTED` 读写事务，拒绝继承外层事务。先绑定单一 schema、将 `pg_temp` 后置，并在取得组织行锁前锁定相关关系、核验草稿与日程完整 `expanded` 结构；额外要求有效且立即生效的主成员唯一索引，以及日程 `(user_id, client_key)` 全表唯一重试索引。该写入前置不改变既有草稿只读契约。
- `ResolvePersonalWrite` 核验并锁住当前账号、有效租户、主部门与唯一主成员关系。草稿须同时满足当前租户、本人、未软删和 `draft` 状态，取得 `FOR UPDATE` 后使用锁后字段核对类型、有效期和载荷，核验 API 权限；角色 `888/all` 不扩大本人范围。NULL、错租户、他人、已确认或已删除的草稿均不可用，空列表或无可用草稿不能跳过结构检查。
- `processing` 更新、日程创建或复用、`accepted` 更新在同一外层事务内完成，草稿状态更新始终保留租户、用户、ID 和旧状态条件，并要求恰好影响一行。草稿与日程只会一同提交或回滚；任一查询、写入或最终提交出错均不返回暂定结果，并请求回滚。数据库明确拒绝的提交整体回滚，连接中断等导致提交结果不明时须核验实际状态。严格分支不再另起无范围的错误恢复更新，也不持久化本次失败的 `last_error`；事务回滚时原错误内容保留。数据库及内部错误的公开文本脱敏，原始原因保留在内部错误链。
- 显式的日程事务接口复用原载荷验证和响应转换，不创建或提交事务，不临时替换全局数据库，也不依赖日程双写开关决定是否写归属。复用只接受同租户本人的活动日程，锁住复用记录直至外层事务结束；新建强制使用验证后的用户和租户。NULL、错租户或软删记录占用同一重试键时返回冲突，不越范围回查、不补值或复活。接口返回值仅在外层成功提交后才能对外返回。
- 同一草稿并发确认在行锁后重验状态，只有一次可以成功。等待期间先完成的账号撤权或草稿变更必须按 RC 规则重新核验；已持有的组织共享锁维持到提交。该事务不声称 Casbin 配置撤销与数据库提交原子，也不自动重试结果未知的提交。已确认草稿的再次确认仍可返回不可用，当前没有持久目标关联，不能承诺自动恢复丢失的确认响应。
- 此正向路径仅消费已存的本人草稿载荷，不重新读取或刷新来源公告，也不将草稿归属传播给来源；历史草稿归属证据不替代公告来源授权。后续须建立公告及资产的真实归属、事务内来源读取、候选范围和流转事务接口，才能开放生成、复用、刷新与资产操作确认。开关关闭时完整保留旧行为，包括旧结构、SQLite 与原错误恢复方式；本步不初始化、扩展或回填生产数据。

**日程试点的 schema 边界**：日历读取、收件箱读取与标记、日历修改、新建与重试，以及双写模式的后台提醒扫描，在各自事务内先固定当前单一 schema，再锁表并检查原有完整 `expanded` 契约。拒绝空 schema、`pg_` 系统 schema 和 `information_schema`；schema 名称经标识符引用，`pg_temp` 显式后置，防止临时同名组织表或业务表遮蔽真实表。当前 schema 缺表时不能向后续 search_path 项或临时表借用结构。绑定仅作用于当前事务，不改变连接的会话配置；原有隔离级别、锁顺序、字段投影、开关关闭行为及后台扫描的全用户范围保持不变。这项加固不启用隔离开关，也不执行初始化、扩展或回填。

**旧日程入口的 schema 边界**：关闭日程试点时，PostgreSQL 在本次操作的事务连接上取当前 schema，显式限定日程与提醒查询的表名。覆盖日历、收件箱、标记已读、新建与重试、更新、删除和后台扫描。浏览器历史导入独立采用相同绑定，归属仍为空。当前 schema 缺少本次操作所需的表时返回错误。SQLite 沿用已有表名及归属行为。更新后在事务内回读，PostgreSQL 扫描写入随事务一并提交或回滚。

**日历只读试点（默认关闭）**：仅实际 Server 进程收到 `MAA_SCHEDULE_TENANT_CALENDAR_READ=true` 才对 `List`、`ListOccurrences` 启用本人租户范围。此开关与双写独立，当前生产 Compose 不传入；启用需要单独批准。它不是整个日程模块或系统的 enforce 开关。

- 两个入口共享取数逻辑：开启时创建全新的 RR/RO 事务，以 `PrepareScheduleTenantRead` 的 `ACCESS SHARE` 锁和目录检查核对完整 `expanded` 契约（保守地包含提醒表结构），再解析本人范围、读取固定字段投影并提交。继承外层事务会失败，不用 GORM 保存点假装应用新隔离选项。结构、身份、RLS、查询或提交失败均返回错误且不返回已加载行，不回退旧路径。
- 过滤同时要求当前租户及本人，排除 NULL/错租户、他人和软删日程；保留排序、日期上界、响应字段与重复日程展开。展开在事务成功后执行。关闭时沿用原结构和本人过滤。PostgreSQL 在事务内绑定 schema，SQLite 继续直接查询。
- 此开关不改变新建/重试的双写配置、更新、删除、浏览器历史导入、收件箱或全用户提醒扫描；特别不能将它描述为这些入口均已实施租户隔离。历史归属仍须单独证据与审批，既不借当前成员关系补值，也不自动迁移结构。

**收件箱试点（默认关闭）**：仅实际 Server 进程收到 `MAA_SCHEDULE_TENANT_INBOX=true` 才同时接管 `Notifications`、`MarkNotificationRead` 和 `MarkAllNotificationsRead`。与日历读取、双写开关各自独立，当前生产 Compose 不传入；启用需单独批准，也不代表整个日程模块已 enforce。

- 通知必须属于已验证的本人及当前租户，精确父日程也必须属于同一用户、同一租户，且两层均未软删。NULL/错租户、错所有者、缺失或已软删的父记录均被排除；`888/all` 不扩大个人收件箱。
- 列表创建全新的 RR/RO 事务，核对完整 `expanded` 结构，再额外核对提醒表有效单列 bigint 主键及可空时间型 `read_at`；即使没有候选记录也须通过结构检查。身份、未读总数和受 limit 限制的未读列表使用同一快照，保留原字段与排序。提交前发生错误时丢弃局部结果，不回退旧路径。
- 标记创建全新的 RR/RW 事务，核对结构并锁住有效组织归属；按 ID 升序锁完全部合格父日程（`FOR SHARE`），再按提醒 ID 升序锁完全部合格提醒（`FOR UPDATE`），最后标记并提交。父记录先于提醒的顺序与日程更新/删除清理提醒一致；不能以 `FOR KEY SHARE` 代替父共享锁，因为它不能阻止软删。
- 两轮锁定使用同一固定快照和同一资格谓词，流式消费所有锁定行，不积累无界 ID 数组。全部已读不分页、不跳过锁定行；快照后新增或转入资格的提醒留给后续请求。快照中的父记录或提醒被并发修改时，返回序列化错误并整体回滚。不得把此算法改为 READ COMMITTED、`SKIP LOCKED` 或分批部分成功。
- 单条重复标记也重新锁定并核验父记录和提醒，保留原已读时间；范围外或不存在统一返回未找到。拒绝继承外层事务。开关关闭时保持原查询和标记行为，不要求新组织结构，也不改变日历、双写、更新、删除、导入或全用户提醒扫描。

**日历修改试点（默认关闭）**：仅实际 Server 进程收到 `MAA_SCHEDULE_TENANT_CALENDAR_EDIT=true` 才接管 `Update` 和 `Delete`。该开关不影响新建、导入、日历读取、收件箱或全用户提醒扫描；当前生产 Compose 不传入，启用需单独批准。

- 创建全新的 PostgreSQL `READ COMMITTED` 读写事务，拒绝继承外层事务；先检查完整 `expanded` 契约及收件箱主键/已读结构，再锁定并核验账号与组织归属。目标日程必须属于本人及当前租户且未软删；在该范围内取得 `FOR UPDATE` 锁，范围外、NULL 归属或不存在均返回未找到，角色 `888/all` 不扩大范围。
- 修改与软删除都先锁父记录，再按提醒 ID 升序锁住该父日程下本人同租户的全部提醒，包含已读与软删提醒；父修改和这组提醒的物理删除在同一事务提交。任一步出错均整体回滚，更新失败不返回局部响应。不接受客户端修改用户、租户、ID 或重试键；更新后的响应在事务内按同一范围重新读取，提交成功后才返回。
- 使用 RC 是为了在等待先行 worker 的父共享锁后，能看到它刚提交的提醒；RR 的旧快照会漏掉这些子记录，因为 worker 只锁父行而未修改父行，不一定引发序列化错误。父 `FOR UPDATE` 与已验证且不可延迟的复合外键配合，阻止新的同租户关联在清理期间提交或转入；不能降为 `FOR NO KEY UPDATE`。提醒包括软删及已读状态，因此状态变化不会扩大候选范围；并发移出范围的提醒由 RC 重新核验后跳过。
- 清理权限仅覆盖上述同租户、同用户、同父提醒；NULL、错租户、其他用户的历史记录保持原样，不能按当前成员关系推定删除权限。这些记录中的本人历史提醒仍可能占用不含租户字段的唯一发生键，使该发生时间的提醒无法重新生成，须通过单独的历史治理处理；此试点不宣称异常历史已清理。
- 开关关闭时保留原更新、删除和清理逻辑，仍支持旧结构及 SQLite。后台提醒锁后重验受下述双写开关单独控制，不能把日历修改开关或父锁解释为“编辑后绝无旧提醒”的保证。

**后台提醒源记录重验（随双写启用，默认关闭）**：仅 `MAA_SCHEDULE_TENANT_DUAL_WRITE=true` 的全用户扫描采用此路径，不启用额外开关，不扩大个人读取权限，也不按用户当前成员关系补历史归属。

- 初始扫描继续使用固定字段投影和日程 ID 升序，筛选本地当天且截至传入 `now` 已到期的候选。在插入前，于同一事务中按候选的精确日程 ID、用户 ID 和未软删条件取得 `FOR SHARE`，重新读取完整日程及可空 `tenant_id` 的固定字段投影，锁持有到整个扫描提交。
- 等待编辑完成后，使用锁后记录的日期、时间和全部重复规则重新计算本地当天是否截至同一个 `now` 已到期；标题和备注/默认文案也由该记录生成。已删除、已更换用户或不再到期的候选跳过；NULL 租户仍为 NULL。其余读取、插入或提交错误使整批回滚，公开扫描不返回待投递的局部列表，唯一发生键去重与重试保持原样。
- 这保证已进入候选的提醒不会在等待父锁后继续使用旧扫描内容。扫描时未合格、随后才合格的记录留给下一次扫描；既有去重行不会被覆盖。扫描提交后的 NotificationHub 投递与随后编辑不属于同一事务，因此仍不提供“编辑后绝无旧推送”的保证。关闭双写时保留旧扫描行为及旧结构兼容，不自动初始化、扩展或回填生产数据。

## 5. 查询与写入规则

### 5.1 查询

- `all`：仅平台管理员显式指定目标 Tenant 时查询；跨租户报表使用单独受审计入口。
- `tenant`：强制 `tenant_id = scope.TenantID`。
- `department_tree`：同时限制 `tenant_id` 和 `department_id IN scope.VisibleDepartmentIDs`。
- `department`：同时限制 `tenant_id` 和当前 `department_id`。
- `self`：同时限制 `tenant_id`，再按领域使用 `created_by`、`owner_user_id` 或 `custodian_user_id`。

禁止只在 Controller 给列表追加条件。详情、更新和删除必须从已过滤的查询开始，并将越权与不存在统一返回 `404` 或稳定业务错误，避免泄露记录存在性。

### 5.2 创建与更新

- `tenant_id`、`department_id`、`created_by` 由服务端写入，客户端同名字段忽略或拒绝。
- 跨部门转移使用独立领域动作，验证操作者同时拥有源和目标范围。
- 关联记录必须校验 Tenant 一致，例如资产和流转单、发票和分类、公告和接收人。
- 批量操作先在范围内加载全部 ID；命中数量不一致时整体失败，不能部分越权成功。

### 5.3 聚合、导出和 AI

- Dashboard、日报、导出和统计从已过滤查询构建，不能先全表聚合再在内存过滤。
- AI Gateway 的 Tool 输入不接受任意 Tenant/Department；Tool 使用当前 Actor 的 DataScope。
- 引用、文件和对象下载再次执行数据授权，不能只依赖 Copilot 已返回的 ID。
- 后台任务按 Tenant 分片执行，并把 `tenant_id` 写入任务、运行记录和审计记录。

## 6. 表归属矩阵

| 类型 | 表或模块 | 归属规则 |
| --- | --- | --- |
| 平台全局 | API、菜单模板、平台 Provider 定义 | 不加部门字段；密钥仍仅平台管理员可见 |
| 租户配置 | 资产分类、位置、发票分类、分类规则、公告模板、AI 配额 | `tenant_id` 非空，`department_id` 可选 |
| 部门业务 | 资产、流转单、风险事件、发票、文档、公告 | `tenant_id`、`department_id` 非空 |
| 用户私有 | 日程、通知、Copilot 会话、个人订阅 | `tenant_id`、`user_id` 非空；部门用于审计或业务关联 |
| 派生记录 | 识别任务、发票明细、查验、清理任务、风险日志、智能草稿 | 复制根记录的 `tenant_id`，必要时复制 `department_id` |

新对象 key 使用 `tenant/{tenant_id}/{domain}/{yyyy}/{mm}/{uuid}.{ext}`。历史对象不要求立即搬迁；数据库授权仍是唯一访问入口，新写入先切换前缀，后台任务再按内容 hash 校验后迁移旧 key。

## 7. 数据库约束与索引

- 所有租户型查询索引以 `tenant_id` 为首列，部门型高频查询使用 `(tenant_id, department_id, status)`。
- 资产编号、部门编码、分类编码等唯一约束改为租户内唯一，例如 `(tenant_id, asset_code)`。
- 子表同时保存 `tenant_id`，并通过复合外键或事务校验阻止跨租户关联。
- 删除 Tenant 和 Department 使用停用或受控归档，不级联删除业务历史。
- 迁移完成后为业务表设置 `tenant_id NOT NULL`；需要部门归属的表设置 `department_id NOT NULL`。

PostgreSQL RLS 作为第二阶段防御：只有在应用过滤、迁移、连接池会话变量清理和后台任务测试全部通过后启用。RLS 不能替代 Service 契约，也不能让 SQLite 单元测试失去同等业务校验。

## 8. 迁移与发布顺序

### 阶段 A：结构准备

1. 备份 PostgreSQL，记录各业务表行数和孤儿关联。
2. 创建默认 Tenant、根 Department 和用户成员关系。
3. 以可空方式增加归属字段和新索引，不立即改变线上查询。
4. 只按可验证的所有者或父记录回填历史数据。部门归属必须核对租户和主部门关系；缺少依据的记录列入待治理，不默认放入根部门。

#### 组织归属预检与初始化

服务器二进制提供独立的 PostgreSQL 运维子命令。它不启动 HTTP 服务、定时任务或自动迁移。先在当前后端容器内执行预检：

```bash
/app/server data-scope plan --config /app/config.yaml
```

输出仅含当前 schema、未删除账号与角色的数量、现有组织结构的合计及阻断原因，不包含账号或业务记录。预检使用 PostgreSQL 只读事务；`unprepared` 表示尚未扩展，`partial` 表示发现不完整结构、需人工核对，`ready` 只表示组织表和归属列已具备，**不表示数据隔离已启用**。

完成 PostgreSQL 备份、核对数据库名、确认该库仍是单组织旧库并安排数据库写入窗口后，才显式初始化：

```bash
/app/server data-scope bootstrap --config /app/config.yaml \
  --expect-db "$expected_database" --confirm-bootstrap
```

- 初始化只新增组织表与可空归属列，将未删除且归属完全为空的旧账号加入默认租户和根部门；冻结状态、已有关联、会话及角色权限保持不变。尚未纳入双写的旧版登记仍可新增未分配账号，可用预检发现。
- 初始化前重新核对现状。写事务显式使用 `READ COMMITTED`，不继承会话默认的可重复读或可串行化快照；账号/角色锁等待期间已提交的账号会纳入锁后检查、分配及最终报告，已有组织也在取得组织表锁后重新检查。多个租户、来源不明的半迁移结构、矛盾的主部门关系会拒绝执行；已有多部门或角色范围时，不会自动填补存在歧义的空归属。可重复运行，DDL 和写入同事务回滚，锁等待有上限。
- 上述步骤不迁移业务记录，不删除旧字段和索引。日历事件及其提醒可先按现有用户与父日程做归属预检；资产、文档等缺少可验证所有者的存量记录需列为待治理，不按名称或角色关系猜测。

#### 公告与已读记录当前关系预检（只读）

```bash
/app/server data-scope plan --config /app/config.yaml --module announcement
```

在同一个 PostgreSQL `REPEATABLE READ READ ONLY` 事务中追加 `announcement` 聚合报告；绑定当前单个 schema，将 `pg_temp` 后置，设置 `row_security=off`，成功提交后才输出 JSON。它不启动 HTTP、定时任务或 AutoMigrate，不执行 DDL、业务写入、历史回填或权限变更，也不增加隔离开关。默认 `plan`、日程和智能草稿 module 不扫描公告；公告 module 不扫描日程或草稿。

- 命令保留公共组织预检的基础身份前置：当前 schema 必须具备 `sys_users.id/deleted_at` 和 `sys_authorities.authority_id/deleted_at`。缺少这些表或字段时，整个命令失败且不输出 JSON，不用零计数替代缺失的组织报告。
- 在基础身份前置满足时，`announcement.schema` 为 `available` 才包含 `announcements` 与 `reads`。两张业务表均不存在时为 `absent`；缺少任一业务表、业务必需列、账号 `enable` 列、公告/已读/账号的单列 `id` 主键，或使用视图、普通继承等不安全结构时为 `partial`。`absent/partial` 均省略两组计数，不能用另一 search_path 项或临时同名表补齐。`available` 只表示最小统计结构可用，不证明公告完整业务结构、历史归属或隔离已就绪。
- 公告计数为 `{total, softDeleted, currentPublisherValid, publisherIssues}`。`total` 包含软删行，软删行不进入账号问题分类；未软删行按无效用户 ID、缺失账号、账号软删、账号未启用、当前组织问题的顺序互斥分类。正常账号在组织未准备或残缺时计入 `organization_unverified`；结构完整后的组织问题沿用日程预检分类。没有当前账号/组织问题的记录计入 `currentPublisherValid`，满足 `total - softDeleted = currentPublisherValid + sum(publisherIssues)`。
- 已读计数为 `{total, softDeleted, currentReaderValid, readerIssues, parentValid, parentIssues}`。阅读者账号维度与公告账号分类相同；父公告维度独立区分 `invalid_announcement_id`、`missing_announcement`、`deleted_announcement`，其余计入 `parentValid`。软删已读记录不进入这两个维度；分别满足 `total - softDeleted = currentReaderValid + sum(readerIssues) = parentValid + sum(parentIssues)`。阅读者与发布者不同是正常情况，不产生 `owner_mismatch`；父公告发布者异常也不改变其是否存在的判断。
- 只读取 `gva_announcements_info.id/user_id/deleted_at`、`gva_announcement_reads.id/user_id/announcement_id/deleted_at` 和账号/当前组织所需字段；不读取标题、正文、附件、发布状态、已读时间或草稿载荷，不输出记录 ID 或账号内容。不按 `published` 推断受众或可见范围。最小列级 SELECT 权限可用于统计；RLS、权限、查询或提交失败时无局部 JSON，错误沿用脱敏 SQLSTATE。
- `currentPublisherValid/currentReaderValid` 仅表示当前账号与组织关系有效。公告更新会把 `user_id` 替换为当前编辑者，该字段不能证明原创建者或历史租户/部门；阅读者关系也不证明公告来源归属。报告不返回 `tenantSchema`、历史回填候选或 enforce-ready 结论，不因额外归属列存在而改变口径。公告所属部门与发布受众须分别建立契约，后续来源读取、生成、复用、刷新及全量公告访问路径仍待治理。
- `--module announcement` 仅适用于只读 `plan`。写入确认、目标库/schema、批次和其他 module 的证据/范围观察参数均不能混用，显式 `false` 或空值也按已提供参数处理，并在读取配置前拒绝。

#### 公告在线加列前的查询兼容

在扩展公告归属结构前，先部署固定模型投影的应用版本并完成所有后端实例升级。公告详情、列表、更新前读取和单条已读的查询均在各自 GORM session 使用 `QueryFields`，投影仅包含当前 Go model 字段；不修改全局查询配置，也不把尚未扩展的归属列加入普通模型或 AutoMigrate。`FirstOrCreate` 继续保留原有查询与插入语义，新增已读记录的用户、公告、阅读时间及创建/更新时间仍正常写入。

真实 PostgreSQL 回归在启用 pgx statement cache 的同一 backend 上预热公开 Service 查询，再给公告和已读表增加可空列，要求首次复用查询即成功；旧写入保持新增归属列为空。回归保留字段完整性、筛选、分页、现有排序、发布状态转换、软删除和各用户已读状态，并在智能草稿入口实际执行公告来源的创建与过期刷新。有效草稿直接复用不会读取来源，不能单独证明公告查询兼容。

此版本只准备旧应用与新增列共存的能力，不提供公告结构扩展命令，不执行生产 DDL、历史归属回填或启用隔离。公告所属部门、发布受众、来源访问授权及生成/复用/刷新全链路仍须分别落实；固定结果列不代表这些权限契约已完成。后续若改变 Go model 字段，也须重新核对应用与数据库的发布顺序。

#### 智能草稿当前所有者预检与历史归属治理

```bash
/app/server data-scope plan --config /app/config.yaml --module smart-draft
```

在同一个 PostgreSQL `REPEATABLE READ READ ONLY` 事务中追加 `smartDraft` 所有者报告和回填预演；绑定当前单个 schema，设置 `row_security=off`，成功提交后才输出 JSON。无 module 的 `plan` 和 `--module schedule` 不扫描草稿。此入口不启动 HTTP、定时任务或 AutoMigrate，不执行结构扩展、回填、业务写入或权限变更。

- `smartDraft.schema` 为 `available` 时返回 `drafts: {total, softDeleted, verified, ownerIssues}`。草稿表不存在为 `absent`；必需列、草稿或用户的单列 `id` 主键缺失，或 relation 为视图、使用普通继承时为 `partial`，均省略计数。宣称 `available` 的范围仅为当前所有者统计所需结构，不代表完整业务结构或租户隔离已就绪。
- `total` 包含软删行，`softDeleted` 单独统计；其余活跃行互斥归类，满足 `total - softDeleted = verified + sum(ownerIssues)`。不按草稿状态、类型、到期时间筛选。`ownerIssues` 与日程预检采用相同优先级：无效用户 ID、用户不存在、用户软删、账号未启用，其后核对当前组织；组织未准备或残缺时正常账号记为 `organization_unverified`，其余组织原因沿用日程预检的分类。
- 所有者统计只查询 `smart_drafts.id/user_id/deleted_at`、必要的账号和当前组织字段；结构就绪后的回填预演额外读取草稿的已存 `tenant_id`。不读取 payload、来源、公告、资产、日程、幂等键或错误正文，不输出记录 ID、账号信息和内容。缺少 SELECT 权限或受 RLS 隐藏数据时命令失败，不输出被筛选的零计数或局部报告。
- `verified` 只证明账号**当前**启用且当前租户、主部门、主成员关系有效且唯一；不证明草稿的历史租户。现有草稿没有租户快照，`source_id` 在公告日程草稿中指公告，业务草稿可为零，不能从它或 payload 推断历史归属。`smartDraft.tenantSchema` 仅由目录元数据区分 `unprepared/expanded/partial`，不读取行内租户值；额外出现但未满足完整扩展契约的 tenant 列记为 `partial`。该结构状态不表示历史归属、回填候选或 enforce readiness；下节候选还须单独提供证据。
- 草稿后续仍需独立批准结构扩展和历史回填，并补齐创建/复用/刷新/确认全路径与跨业务关联契约；现有日程双写不能代替草稿归属核验。个人草稿的目标范围始终为本人及当前租户，角色 `888/all` 不扩大个人权限。生产结构、归属和隔离开关的变更仍须另行批准。

##### 草稿历史归属回填预演（只读）

同一个 `plan --module smart-draft` 报告在 `smartDraft.backfill` 给出预演。组织不是 `ready` 或草稿租户结构不是 `expanded` 时，显示 `state: blocked` 和 `organization_not_ready` / `smart_draft_tenant_schema_not_expanded`，省略 `drafts` 数量；草稿表本身不可读时维持 `schema: absent/partial`，不生成回填节。

```bash
/app/server data-scope plan --config /app/config.yaml --module smart-draft \
  --smart-draft-evidence "$approved_smart_draft_evidence"
```

- 证据文件独立于日程证据，首行严格为 `database,schema,draft_id,user_id,tenant_id`，包含同一个数据库和 schema 的 1–500 个不重复草稿 ID；三个 ID 均为正的 64 位有符号整数。只接收不超过 64 KiB 的普通 CSV 文件，参数只适用于 `plan --module smart-draft` 和 `backfill-smart-draft`，不能用于初始化、结构扩展或日程回填。文件与连接的数据库或 schema 不符时，命令失败且不输出局部 JSON。
- 证据必须来自经独立复核的历史记录，逐条证明原草稿、原用户及租户的关系。当前成员关系、默认租户、`source_id`、payload、公告或日程关联都不能生成或替代证据；同名数据库和 schema 也不能证明实例或恢复批次相同。由操作员另行核对实际实例与恢复来源，将证据保存在可控目录中，预演期间不得替换文件，不上传或提交真实证据。程序只核验输入与当前记录是否吻合，不鉴定证据来源或自动批准历史归属。
- `state: available` 只表示可以统计。每条未软删草稿恰好计入一类：`candidates`（空租户、有效当前所有者且历史证据逐项吻合）、`alreadyAssigned`（已有租户与当前有效归属吻合）或按原因分组的 `blocked`。不按草稿状态、类型或到期时间过滤；`drafts.total - drafts.softDeleted = candidates + alreadyAssigned + sum(blocked)`。软删行仍在所有者报告中单独统计，不作为回填候选。
- 判定顺序为当前所有者问题、已有租户的 `tenant_mismatch`、已有相符归属，最后才核对空归属行的 `historical_evidence_missing` 或 `historical_evidence_mismatch`。证据只按草稿 ID 匹配，还须同时匹配该草稿用户与当前有效租户；证据中的不存在或软删草稿不增加候选，另一草稿或来源记录的证据不会传播。`alreadyAssigned` 不要求补充证据，也不追认已有值的历史正确性。
- 可省略证据；其余检查通过的空归属行仍记为 `historical_evidence_missing`。组织、草稿、已存租户和预演使用同一 `REPEATABLE READ READ ONLY` 快照，不输出证据路径、内容或记录 ID。已扩展结构需要 SELECT 草稿的 `tenant_id`；权限不足或受 RLS 隐藏数据时失败，即使草稿为空也不回退到旧统计。payload、来源、错误正文、状态和到期字段不需要读取权限。
- 预演本身不写入，也不改变业务读写权限或启用租户双写与过滤；受保护回填写命令见下节。数据库参数日志可能记录绑定的证据值，执行前须核对日志配置与访问权限；预演结果不能作为生产写入批准。

##### 草稿历史归属单批回填（待显式批准后执行）

```bash
/app/server data-scope backfill-smart-draft --config /app/config.yaml \
  --expect-db "$expected_database" --expect-schema "$expected_schema" \
  --batch-size 100 --smart-draft-evidence "$approved_smart_draft_evidence" \
  --confirm-smart-draft-backfill
```

生产发布仍仅执行只读预检；本命令能力随代码部署不会触发历史回填。执行须另外批准目标实例、schema、独立历史证据和写入窗口。结构扩展的确认不能替代回填确认；其他模块的确认、`--module`、日程证据和观察参数均不能混用，显式 `false` 也属于已提供的参数。

- 目标数据库、schema、1–500 的 `--batch-size`、独立草稿证据和 `--confirm-smart-draft-backfill` 必须同时给出。证据格式、大小、唯一 ID、数据库及 schema 绑定与前节一致；缺少确认、批次或证据时，在读取配置或连接数据库前拒绝执行。真实证据不提交、不上传，已有租户值及当前成员关系不替代历史证明。
- 写事务显式使用 `READ COMMITTED`，固定单 schema、要求 origin 会话、设置锁等待上限和 `row_security=off`，取得共享迁移互斥锁。先锁定五个组织依赖表，再锁定草稿及其分区；锁前后重新验证完整扩展契约、组织结构、稳定主键及 RI 约束。草稿或分区存在生成列时，回填入口额外拒绝执行，避免更新租户时重算其他字段；只读预演和结构扩展仍采用各自原有契约。未知启用触发器或规则、部分结构、权限或 RLS 问题都拒绝执行。操作员需要草稿表级 SELECT、UPDATE 及锁定依赖表所需权限；实际写表的 `tableoid` 栅栏需要表级 SELECT，只读预演的少量列级 SELECT 权限不足以执行本命令。等待锁后重新读取当前归属，不使用较早预演或会话默认隔离级别中的旧快照。
- 回填入口还会在锁前后检查草稿及分区上的 CHECK、索引表达式和索引谓词，仅接受可核验的简单、不可变内建标量表达式；函数调用、自定义运算符、类型或转换及其他未列入白名单的表达式保守拒绝，索引访问方法、运算符类和运算符族也须属于系统内建目录，防止约束或索引计算改写未入选草稿、其他表、序列或大对象。该检查不改变只读预演与结构扩展的判定；预演有候选不代表通过写入检查。普通内建比较约束仍在实际 UPDATE 时生效，失败则回滚整批。
- 仅回填仍未软删、`tenant_id IS NULL`、当前账号和组织关系有效且草稿 ID/用户/租户与独立证据逐项吻合的候选；判定与只读预演共用。按草稿 ID 排序取一批，实际写表及分区也必须仍处于锁定范围。状态、类型、到期时间和业务来源不增加或删除候选；不读取 payload，也不从公告、日程或角色权限推导租户。
- 只更新 `tenant_id`，不覆盖已有相符或漂移的归属，不改所有者、payload、来源、状态、软删、时间戳、dedup 键或其他字段。核对候选数、实际更新数、返回归属和批次上限；语句或约束失败则整批回滚，提交成功后才输出 JSON。重复运行只处理剩余合格空值，最终返回 `draftsUpdated: 0`。
- 成功输出仅为 `{schemaName, batchSize, draftsUpdated}`，不输出证据路径、内容、记录 ID 或被跳过记录；错误沿用脱敏 SQLSTATE。回填不启用任何业务隔离开关，也不证明创建、复用、刷新与确认链路已经完成租户隔离。

##### 草稿可空租户结构扩展（待显式批准后执行）

```bash
/app/server data-scope expand-smart-draft --config /app/config.yaml \
  --expect-db "$expected_database" --expect-schema "$expected_schema" \
  --confirm-smart-draft-expand
```

生产仍仅执行只读预检；部署命令能力不会执行上述 DDL，也不会启用草稿租户双写或过滤。此写命令必须同时匹配当前数据库和 schema，并使用独立确认参数；其他写命令的确认参数不能代替或混用，显式 `false` 也受参数组合检查。

- 只新增无默认值的可空 bigint `smart_drafts.tenant_id`、`fk_smart_drafts_tenant_user` 复合外键 `(tenant_id, user_id) → sys_users(tenant_id, id)` 及完整普通 btree 索引 `idx_smart_drafts_tenant_user_id (tenant_id, user_id, id)`。外键使用 `MATCH SIMPLE`、`ON DELETE RESTRICT`、`ON UPDATE NO ACTION`，已验证、不可延迟且 RI 触发器有效。已有记录、软删、用户、payload、全局 dedup 键与旧索引保持原值；NULL 租户的旧写入仍可用，不从当前组织补历史归属。
- 扩展要求组织结构完整、草稿与用户关联键可安全使用，`user_id` 为非空 bigint；普通继承、已启用的未知写触发器或规则等不适合自动扩展的结构会拒绝。部分租户列、占名或错误的索引、错误外键及约束不自动修补或接管。租户列默认值、identity/generated、非空或自定义 CHECK，以及延迟/未验证/禁用 RI 的外键均不满足 `expanded`；分区后代也须满足契约。草稿树上额外依赖租户的外键、唯一/排除约束和索引，以及依赖租户或无法证明与租户独立的表达式/谓词索引均记为 `partial`，避免破坏旧 NULL 写入；额外普通非唯一租户查询索引和与租户无关的旧 dedup 索引可保留。
- 命令要求 origin 会话，显式使用 `READ COMMITTED` 写事务，绑定单 schema、设置锁等待上限及 `row_security=off`，取得共享迁移互斥锁，再按组织元数据、用户、草稿的依赖顺序锁表；取得锁后以新快照重新检查，不继承会话默认的可重复读旧快照。可重复执行，完整结构为 `applied:false`，但仍锁定并重验；DDL 和最终检查在同一事务中提交。失败返回错误且无局部 JSON，后续索引创建失败也回滚此前的列与外键。
- `plan --module smart-draft` 的 `schema:available` 只保证当前所有者计数所需结构，`tenantSchema:expanded` 只保证本节扩展契约；两者都不证明历史租户、数据回填或业务隔离已完成。结构与 RLS/权限错误不回退成可启用状态。
- 草稿读取固定为当前模型字段，保持本人条件、软删、排序及响应格式；既有 PostgreSQL 缓存连接在增加租户列后仍使用同一结果结构。普通模型 AutoMigrate 不创建该租户列，旧创建、复用、刷新与确认路径也不会自动赋租户。这是后续双写与强制过滤的前置兼容准备。

#### 日程和提醒归属预检（只读）

```bash
/app/server data-scope plan --config /app/config.yaml --module schedule
```

在同一个 PostgreSQL 只读快照中追加 `schedule` 报告，不执行初始化、回填或权限变更。默认 `plan` 不扫描日程表。`schedule.schema` 为 `available` 才有计数；`absent` 表示两张表均不存在，`partial` 表示表、必需列或关联所依赖的主键不完整。组织表缺少必要列时，仍可统计日程父子关系，但账号的组织归属保持未验证。受 RLS 策略筛选时命令报错，而不是把被隐藏的记录当作不存在。

- `total` 含软删行，`softDeleted` 单独统计；`verified` 和问题计数只包含未软删记录。未通过的条数为 `total - softDeleted - verified`。
- `ownerIssues` 区分无效用户 ID（`invalid_user_id`）、用户不存在（`missing_user`）、用户软删（`deleted_user`）和账号未启用（`inactive_user`，含冻结账号）。组织结构未齐备时记为 `organization_unverified`；结构齐备后区分未分配组织（`unassigned_organization`）、缺少主部门成员关系（`missing_primary_membership`）、归属冲突（`conflicting_organization`）及租户或主部门停用（`inactive_organization`）。
- `notifications.parentIssues` 区分无效日程 ID（`invalid_schedule_id`）、无对应日程（`missing_schedule`）、日程软删（`deleted_schedule`）及父子用户不一致（`owner_mismatch`）。必须是同一个用户，仅属于同一租户或部门仍不算匹配；同一提醒可以同时计入 `ownerIssues` 和 `parentIssues`。
- `verified` 表示用户**当前**已启用、租户及主部门有效、主关系唯一且吻合；提醒还要求父日程有效并属于同一用户。它不证明历史所有权、业务表已回填或行级隔离已启用。报告不输出用户、日程或提醒的 ID 与内容。

##### 日程和提醒回填预演（只读）

同一个 `plan --module schedule` 报告在 `schedule.backfill` 给出预演。仅在组织 `schema: ready` 且 `schedule.tenantSchema: expanded` 时计算回填数量。结构不齐备时，该节显示 `state: blocked` 和 `blockers`（`organization_not_ready`、`schedule_tenant_schema_not_expanded`），省略无法可靠计算的数量；日程表本身不可读时维持原来的 `schedule.schema` 状态。

```bash
/app/server data-scope plan --config /app/config.yaml --module schedule \
  --schedule-evidence "$approved_schedule_evidence"
```

- `state: available` 只表示可以统计。每条未软删记录只计入一个位置：`candidates`（空归属、证据及当前关联均吻合）、`alreadyAssigned`（已有值且当前关联吻合，不追认历史归属）、`waitingForParent`（仅提醒）或按原因分组的 `blocked`。
- 没提供证据，或证据不含对应日程时，其他条件已通过的空归属记录记为 `historical_evidence_missing`。证据中的用户或租户不吻合则记为 `historical_evidence_mismatch`。提醒必须匹配有效父日程及同一个用户；即使父日程已填租户，空归属提醒也必须有该父日程的证据。只有证据吻合且父日程租户为空的提醒才记为 `waitingForParent`。
- 保留用户问题、父子关联问题及已有值的漂移判断。若同时有多项问题，先归入用户问题，再判断父子关联和已有值是否漂移（`tenant_mismatch`、`parent_tenant_mismatch`），最后检查空归属行的历史证据；原预检仍分别统计用户和父子两类问题。
- 预演可省略 `--schedule-evidence`，不会因此推断归属。预演不输出证据内容或路径，不执行写入，也不作为回填授权。

#### 日程和提醒结构扩展（仅 DDL）

`plan --module schedule` 的 `schedule.tenantSchema` 与 `schedule.schema` 独立：`unprepared` 表示这组字段与约束未安装，`partial` 表示存在不完整或不匹配的扩展，`expanded` 表示目标字段与约束齐备。它不统计已回填的行，也不表示数据隔离启用。

先核对只读预检的目标数据库和 `schemaName`，确认组织结构已准备、日程及提醒表具备原有非空关联键。完成备份后进入维护窗口，暂停使用这两张表的服务与任务，排空旧 PostgreSQL 连接，再单独执行：

```bash
/app/server data-scope expand-schedule --config /app/config.yaml \
  --expect-db "$expected_database" --confirm-schedule-expand
```

- 仅添加两个可空、无默认值的 `tenant_id`。日程的 `(tenant_id, user_id)` 关联账号；提醒的 `(tenant_id, schedule_id, user_id)` 必须同时匹配父日程的租户与同一个用户。保留旧索引和旧去重键，外键不级联删除历史数据。
- 两张表在一个显式 `READ COMMITTED` 写事务内扩展，不继承会话默认快照；取得依赖表锁后以新快照重新核对，等待期间提交的关联键或约束变动必须参与判断。锁等待和语句执行有上限；不接管普通继承子表、部分迁移或约束漂移，包括被停用的外键触发器、额外的租户字段检查约束。完整重复执行同样在锁内重新核对后报告 `applied: false`。
- 未填写 `tenant_id` 的旧写入继续兼容；旧行不会自动填租户。DDL 提交后先重建应用的 PostgreSQL 连接池，再恢复服务和任务，避免旧连接缓存的 `SELECT *` 结果结构失效。
- 应用查询、权限和定时任务不切换。仅发布二进制不会执行扩展，本命令也不初始化组织或回填数据。

#### 日程和提醒分批回填（显式写入）

回填是独立命令，不由应用启动、部署或只读预检触发。先完成备份、组织归属复核与日程结构扩展。历史归属要依据能独立证明原记录及原用户、租户关系的材料（例如可信旧系统的归属记录），逐条复核并批准；不要从当前组织、导入者、浏览器缓存、`clientKey` 或默认租户生成证据。无法确认的行保留空值。

证据文件是 CSV，首行为 `database,schema,schedule_id,user_id,tenant_id`。每个文件只能指向一个数据库和 schema，包含 1–500 个不重复的日程 ID，三个 ID 均为正的 64 位有符号整数；使用不超过 64 KiB 的普通文件。同名数据库和 schema 不能证明是同一实例或恢复批次；执行前另行核对实际实例、恢复来源及证据对应的记录。证据是操作员批准的输入，不是程序对历史所有权的鉴定；放在操作员可控的目录中，预演至执行期间不得替换或改写，不上传或提交真实证据。命令不回显证据，但数据库参数日志可能记录绑定的值，运行前也要核对日志配置及访问权限。

先用上节命令对同一目标预演，在单独批准的维护窗口，用**同一份已批准的证据文件**写入：

```bash
/app/server data-scope backfill-schedule --config /app/config.yaml \
  --expect-db "$expected_database" --expect-schema "$expected_schema" \
  --schedule-evidence "$approved_schedule_evidence" \
  --batch-size 100 --confirm-schedule-backfill
```

- 在事务中核对连接的数据库和 schema 与确认参数及证据文件一致，锁内复核组织、扩展结构和预演的判定条件。仅写证据吻合、当前关联有效且 `tenant_id` 为空的活动记录。先按主键处理日程，再用剩余名额处理提醒；不覆盖已有租户值，不改变读权限。批量必须显式指定（1–500），是**两张表合计**的写入上限；一条证据可覆盖同一父日程的多条提醒，文件行数不是写入上限。
- 事务短时锁住组织与日程表的并发写入，读取仍可进行。写入前核对实际关系仍持有预期锁；不要与恢复或替换 schema 的操作并发执行。锁等待有上限；约束出错或写入数量、租户值与候选不符时整批回滚。两张表都要有有效整数 `id` 主键，且不支持会干预写入的自定义 `UPDATE` 触发器或规则。
- 每次只执行一批并输出已提交的 `schedulesUpdated` 和 `notificationsUpdated`。每批后重新跑只读预演；两项皆为 0 不代表所有历史数据已归属，仍须核对软删记录、阻断原因和旧应用产生的空归属。

开发验证可运行 `bash server/datascope/verify-postgres.sh`：脚本使用一次性 PostgreSQL 容器和合成数据验证组织初始化、日程结构扩展与回滚、旧版 GORM 兼容、归属预演、限量回填和读取范围观察；不读取生产配置。

### 阶段 B：双写和观察

**日程试点（默认关闭）**：仅实际 Server 进程收到 `MAA_SCHEDULE_TENANT_DUAL_WRITE=true` 才启用；当前生产 Compose 不传入此开关，应用启动不扩展业务表。启用需要单独批准，先用只读预检确认组织和日程结构就绪，不与结构恢复、扩展或切换并行操作。

- 新建日程（含手动确认智能草稿）从已验证的当前操作者写入 `tenant_id`，不接受请求指定归属，不以默认租户或角色补缺。开启后若扩展不完整、归属无效或行级策略会隐藏数据，则拒绝该写入，不退回为无租户写入。
- 智能草稿确认通过日程模块 `CreateOnce` 重试：先校验有效载荷与稳定的字符串 `clientKey`，只复用本人未软删的记录，统一返回日程响应结构。开启双写时还须先通过结构、当前账号与主部门验证，且旧日程已存租户必须一致；不替空归属补值。查询或实际创建失败会保留草稿待重试，不再因同键记录存在而把失败标成成功。并发首次创建可能因唯一键竞争失败，可重试；普通 `Create` 仍严格新建。
- 发布前须只读核对 `idx_work_schedule_user_client` 为有效、完整的 `(user_id, client_key)` 全表唯一索引（包括软删行），不允许部分或表达式索引替代。软删同键记录始终不可复用；未知租户及错租户同键记录在开启双写时不可复用，严格插入由此约束拒绝；本轮不处理该索引缺失或被篡改的结构，`plan` 的租户扩展状态也不验证此索引。
- 浏览器旧数据的自动导入保持兼容，只记录导入者，**不为历史记录分配租户**。回填工具不会把导入者视为原所有者；只有逐条核实且证据与当前有效组织关系吻合的记录才可进入回填。
- 导入按请求顺序规范化迁移标识，同键保留首次出现的条目；完成预校验后按 `clientKey` 升序写入，使同一导入者的反序重叠批次按一致次序竞争唯一键。既有记录不覆盖，软删同键不复活。导入事务返回错误时，公开 Service 统一返回新增条数 `0`，包含后续插入失败和仅在提交时失败的情形；保留原错误并允许整批重试，不返回已回滚的部分计数。这些处理不改变空租户归属或试点开关。
- 后台提醒只继承同一用户且未删除的父日程已存租户；父日程没有租户时仍写空，不重新推断。继续用旧的发生时间唯一键去重；启用分支扫描事务失败时不提交或发送该批提醒。扫描读取固定为日程模型字段，追加租户列不会改变其缓存结果结构；仍遍历不同用户的有效日程，并按每个父日程的用户生成提醒。
- 日历列表、Copilot 日程展开和编辑回读只读取认证用户未软删的日程，查询列固定为当前模型字段。PostgreSQL 即使在已有连接上扩展 `tenant_id`，也不会改变这些查询的缓存结果结构；这些读取不依赖租户字段，日期、排序和重复日程计算保持不变。
- 提醒列表、未读总数、单条和批量标记已读共用本人条件：提醒必须属于认证用户，并指向该用户未软删的父日程。无法匹配的历史提醒不展示、不标记，也不自动删除；单条标记时与记录不存在同样处理。合法提醒重复标记保留原已读时间。列表仍只展示未读提醒，限额不影响未读总数。这些检查不依赖租户字段，也不改变后台推送。

#### 日程读取范围观察（只读，按需执行）

```bash
/app/server data-scope plan --config /app/config.yaml --module schedule --observe-schedule-scope
```

- 显式指定开关才在同一 PostgreSQL 只读快照中追加 `schedule.scopeObservation`。组织结构、日程扩展或提醒的 `read_at` 未就绪时返回 `state: blocked` 与原因，不填写比较数字。受 RLS 或权限限制而读不到完整数据时，命令报错。
- `legacyEligible` 按当前未启用租户过滤的查询条件统计启用、未删除账号的私有记录，不含软删行；提醒必须有同一用户未软删的父日程。父子用户错配仍在 `parentIssues.owner_mismatch` 中单独报告，不计入观察基数。`scopedEligible` 从同一批行再限制为正的日程 ID、有效当前组织及相符的已存租户，提醒还须与其父日程同一租户。部门、角色和平台管理员权限不会扩大个人范围。
- 每条差额只归入一个 `excluded` 原因：当前组织无效、日程 ID 无效（`invalid_schedule_id`）、已存租户不匹配或归属缺失。提醒另给 `legacyUnread` / `scopedUnread`，两者按各自范围内 `read_at IS NULL` 汇总；`eligible` 是分页和未读筛选前的候选池，**不等于**当前 HTTP 接口返回的行数。
- 这是离线快照，不模拟请求权限、会话、分页、日程日期筛选、重复发生次数或智能工具输出。只统计已存归属，不使用回填证据预测将来能看到的记录；不输出行 ID、用户信息或内容。`available` 不表示行级隔离已启用。实际请求的观察、统一授权与强制过滤仍待实现。

### 阶段 C：分模块强制

1. 资产、流转、风险和智能建档。
2. 发票、查验、质量看板和对象文件。
3. 文档、公告、站点和日程关联。
4. Copilot、日报、智能草稿、AI 配额和审计。

每个模块同时切换列表、详情、写操作、统计、导出、文件和后台任务；不能只上线列表过滤。

### 阶段 D：收紧约束

1. 将归属字段改为非空。
2. 替换全局唯一索引为租户内唯一索引。
3. 删除 observe 旁路，生产只保留 enforce。
4. 评估并启用 PostgreSQL RLS、跨租户告警和季度权限复审。

## 9. 验收矩阵

固定准备以下主体：

- A：租户 T1、部门 D1、`self`。
- B：租户 T1、部门 D1、`department`。
- C：租户 T1、父部门 D0、`department_tree`。
- D：租户 T1、`tenant` 管理员。
- E：租户 T2 管理员。
- P：Platform Administrator。

每个业务模块必须验证：

| 场景 | 预期 |
| --- | --- |
| A 访问自己记录 | 允许 |
| A 访问同部门其他人的记录 | 拒绝 |
| B 访问 D1 记录 | 允许 |
| B 访问同租户兄弟部门 | 拒绝 |
| C 访问子部门记录 | 允许 |
| C 访问父部门或兄弟部门 | 拒绝 |
| D 访问 T1 任意部门 | 允许 |
| D 或任意 T1 用户访问 T2 | `404/403`，审计记录跨租户尝试 |
| P 未选择目标 Tenant 直接查询 | 拒绝 |
| P 显式选择目标 Tenant | 允许并写高风险审计 |

同一矩阵必须覆盖列表、详情、创建、更新、删除、批量、Dashboard、导出、文件代理、AI Tool 和后台任务。仅通过 Casbin API 权限测试不能算数据隔离验收完成。

## 10. 完成定义

部门/租户级数据隔离只有同时满足以下条件才算落地：

1. 所有目标表完成归属字段回填，无 `tenant_id = 0` 和跨租户外键。
2. 所有业务 Service 强制接收并应用 DataScope；代码扫描不存在绕过的全表入口。
3. 资产、发票、文档、公告、日程、风险和智能模块通过完整跨范围测试矩阵。
4. 对象代理、导出、日报和 AI Tool 不泄露跨范围数据。
5. Platform Administrator 跨租户操作显式选择目标并进入安全审计。
6. 生产 observe 差异归零，切换 enforce 后负向合成测试通过。
7. 数据库约束、索引、备份、回滚和历史数据治理记录齐全。

## 11. 回滚原则

- 结构迁移采用向前兼容方式，回滚应用版本时不删除归属字段和已回填数据。
- 双写阶段可回滚到旧读取，但进入 enforce 后不得通过关闭过滤恢复跨租户全表访问。
- 模块切换失败时回滚该模块发布，并保留 Tenant 过滤；不能以恢复公开数据作为可用性措施。
- 对象 key 迁移保留旧 key 到校验和切换完成，失败通过清理任务重试，不执行无备份批量删除。
