# Template-driven collection management

The Center owns the `monitor_*` records. Edge and alert processes retain the
existing Target service API; they do not decrypt collection credentials or serve
Provider snapshots. The UI stays under Infrastructure → Targets.

## Deployment

Center enables collection management by default. At first startup after the
upgrade, a legacy `[Center.Collection]` section with `Enable = false` also gets
management access. This does not enable Provider. The existing login and
`/collection/write` and `/collection/read` permissions still apply.

To explicitly disable management, set `ManagementDisabled = true` under
`[Center.Collection]` and restart Center. This takes precedence even on the first
upgrade. To re-enable, set `Enable = true` and `ManagementDisabled = false`.
Center records the transition in `monitor_audit` without rewriting configuration
files. The legacy default remains effective until Center sees an enabled
configuration or an explicit opt-out. After that, `Enable = false` is respected
on subsequent restarts and upgrades. Preserve the migration records when
moving the database and keep replica configurations consistent.

The packaged configuration uses `etc.local/collection-keys.json`. If `KeyFile`
is omitted, Center uses `secrets/collection-keys.json` under the configuration
directory. On first startup with no encrypted collection data, Center creates
a private AES-256 keyring (0600). Persist this location across deployments and
back it up with the database. For multiple Centers, provision the same keyring
on every replica before startup. If encrypted credentials, publications or
probes already exist, restore the original file. Center refuses to regenerate
a missing keyring in that case. When rotating keys, retain the old entries.

Also set `Center.Collection.ProviderEnable=true` and `HTTP.APIForAgent.Enable=true`
to expose the exact `GET /v1/n9e/collection/configs` route. `APIForService` can remain
disabled. Expose that path through the deployment's authenticated HTTPS collection
entry only; the public worktree preview gateway continues blocking service/agent routes.
The development port 30311 is an external deployment adapter, not an application default.

Every collector selects one dedicated username already configured in
`HTTP.APIForAgent.BasicAuth`. That username can be registered to only one collector and cannot also be a service-API account.
Its writer password remains in deployment configuration. The separately generated
configuration token is displayed once, hashed in the DB, and used with the collector
UUID as the Provider BasicAuth username. Token rotation retains the previous token
for five minutes; it does not stop an unreachable collector's already running tasks.
Managed samples are sent to their managing Center at `/prometheus/v1/write` (the proxy endpoint delegates to the same
validated path). Other ingestion formats cannot submit managed collection labels.
Unmanaged Linux samples keep their existing ingestion behavior.

After validating collector, device, mode, address (for ping) and current revision,
the Center adds the reserved `device_name` label from `MonitorDevice.Name` to all
accepted managed SNMP, MySQL, Linux SSH, iLO and ICMP samples. It replaces any incoming value;
custom device labels and SNMP tag fields cannot set this name. This common ingest
step also applies to old template bindings without republishing collector tasks.
Editing only a device name or custom labels (including `owner`) preserves the
collection revision, protocol and ICMP tasks, and freshness of existing samples.
The Center reconciles tags from the running tasks with current device labels on
subsequent writes. The current labels live in `monitor_device.labels` and
`target.tags`. When the running tasks still carry older tags,
`monitor_device.profile_state.task_labels` keeps those tags across restarts.
An empty object means the running tasks had no custom labels. A new collection
revision clears this snapshot. Historical samples retain their original label set. Query history using stable
`ident` or `collection_device_id`. Authorized native Agent ICMP uses its list name
(`ident`); native Agent CPU/memory ingestion remains unchanged.

Use the fixed Categraf source commit `3af14ebe568108c22ea7ee78d1c64becd03f1076`
(v0.5.18) with the supplied
[Provider logging patch](../../third_party/categraf/v0.5.18-provider-redaction.patch)
and [Linux SSH input](../../third_party/categraf/v0.5.18-linux-ssh.patch).
The stock binary logs SNMP communities during reload even with `print_configs=false`.
Build without changing an existing collector checkout:

```bash
python3 scripts/build-collection-categraf.py --source /path/to/categraf-git --output /private/path/categraf --test
N9E_TEST_CATEGRAF_BINARY=/private/path/categraf N9E_TEST_CATEGRAF_REDACTED=1 \
  go test ./pkg/collection -run 'TestCategrafHTTPProvider|TestCategrafLinuxSSH' -v -count=1
```

Keep Categraf `print_configs=false` and debug mode off. Preserve local providers and
existing writers when adding the HTTP provider described in the
[design](../design/snmp-device-management/README.md#71-categraf-启动配置).
For a dedicated preview collector, follow the [private bridge and runtime configuration](../worktree-preview.md).

## 同一个采集器使用不同模板

在「新增采集设备」中先选采集器，再按名称、采集方式或分类选择模板中心的模板。
同一个装有 SNMP 和 Linux SSH 插件的 Categraf 只需登记一次。为不同设备选择已发布的
SNMP 或 SSH 模板后，系统按模板生成对应的连接参数，并将任务合并到该采集器的同一份配置中。
切换模板时会清空上一个模板的凭据输入。草稿和未完成接入的模板可以预览，不能下发。

## Linux SNMP 系统仪表盘

Linux SNMP 模板的网络、进程和监听端口面板通过
`GET /devices/:id/metrics?linux_snmp_panel=network|process|ports` 读取当前设备版本的数据。
网络使用 IF-MIB，按接口优先使用 64 位计数器，延迟与丢包使用托管 ICMP。
进程 CPU 来自 HOST-RESOURCES-MIB 的累计百分之一秒计数，内存从 KiB 换算为字节。
进程面板同时读取模板的物理内存总量，用 RSS 除以总量计算内存占用率。总量缺失时仍显示 RSS。
监听端口解析标准 TCP-MIB 与 UDP-MIB 的索引，现代端口表提供 PID 时与进程表关联；
旧版 IPv4 表用作补充，连向指定远端的 UDP 套接字不计入监听列表。
新增表为可选采集项，旧设备通过模板版本升级获得配置，无需重新录入团体字。

## Linux SSH 采集

模板中心的「主机系统 → Linux → x86/ARM → SSH采集」下发固定的
`linux_readonly_v1` 采集定义。需要运行包含 `linux_ssh` 输入的采集器。
设备表单使用 IP、端口、SSH 用户名、加密密码及经核对的 SHA256 主机公钥指纹。
设备表单的「获取指纹」通过所选采集器读取 SSH 握手公钥的 SHA256 指纹，
在认证前结束连接。点击「接受」才填入字段，保存设备后使用该指纹校验。
`POST /probes/ssh-host-key` 接收地址、端口、业务组、采集器和 SSH 模板版本。
结果由 `GET /probes/:id` 提供，指纹不会写入 Prometheus。需要含主机指纹发现功能的采集器版本。

设备绑定、试连及撤回使用同一托管发布机制。试连只执行 `true`；采集时使用固定只读命令，
配置不接收上传脚本或自定义命令。Prometheus 样本统一使用 `linux_ssh_` 前缀。

核心指标基于 Linux procfs。Docker、NVIDIA GPU 和 XFS 配额取决于目标机工具和账号权限。
发布模板后，使用测试设备的只读 SSH 账号执行「连接测试」，然后确认设备指标
`linux_ssh_up`、`linux_ssh_cpu_usage_ratio` 和 `linux_ssh_memory_total_bytes`。
已有同名草稿由模板管理员决定何时更新及发布。

设备详情的「Linux 系统仪表盘」通过 `GET /devices/:id/metrics?linux_ssh_panel=<面板>`
查询当前设备、采集器和修订版本下的 SSH 指标。面板编码为 `asset`、`cpu`、`memory`、
`network`、`disk`、`io`、`process`、`ports`。网络延迟和丢包使用该设备的托管 ICMP 指标。
进程面板按进程名展示采集器汇总的 CPU 使用率及 RSS，并使用主机物理内存总量计算内存占用率。
SSH 监听地址和进程名来自目标机上的 `ss`，权限不足时进程名为空。
目标缺少 `ss` 时保留 TCP 端口号；设备未启用 Swap 时，仪表盘会显示该状态。

## Web API

All paths below have prefix `/api/n9e/collection`. They use native authenticated
users, `/collection/read`, `/collection/write`, `/collection/delete` operations,
and business-group read/write checks. Collector registration, policy edits, token
rotation, deletion, and whole-collector rollback additionally require an administrator.
Single-object reads enforce the same group checks as list reads.
User-facing health and chart reads also apply the native datasource filter before
accessing shared metric caches. Denied sources expose unavailable health without
cached values or sample timestamps; raw chart reads return 403. Background arming
retains its service scope. BasicAuth Target service reads retain the native contract
and do not perform UI-user projections (Gin's BasicAuth `user` is a string).

| Path | Methods | Behavior |
| --- | --- | --- |
| `/features` | GET | Feature flag for the Targets UI, available when disabled |
| `/collectors` | GET, POST | Scoped list; register collector and return its token once |
| `/collectors/:id` | PUT, DELETE | Versioned policy edit or reference-checked deletion |
| `/collectors/:id/rotate` | POST | Versioned configuration-token rotation |
| `/templates` | GET, POST | Read published SNMP template versions; administrator publishes a new immutable version |
| `/credentials` | GET, POST | Scoped secret-free list; encrypted credential creation |
| `/credentials/:id` | PUT, DELETE | Versioned update or reference-checked deletion |
| `/credentials/:id/references` | GET | Affected-device count before shared credential changes |
| `/devices` | GET, POST | Page up to 50 devices; atomic registration and publication |
| `/devices/:id` | GET, PUT, DELETE | Details, versioned edits, or soft deletion and withdrawal |
| `/devices/:id/enable` | POST | Enable; also explicitly retry an enabled device with a new revision |
| `/devices/:id/disable` | POST | Withdraw while preserving Target, audit and historical metrics |
| `/devices/:id/metrics` | GET | Current-revision CPU, memory, volumes and interface-rate charts |
| `/probes` | POST | Publish a temporary collector-side SNMP/MySQL probe; creates no Target |
| `/probes/:id` | GET, DELETE | Inspect or cancel; cleanup remains visible until observed |
| `/publications` | GET | Secret-free, authorized publication history |
| `/audits` | GET | Scoped metadata differences; optional `object_id` filter |
| `/publications/:id/rollback` | POST | Administrator restores historical device settings with new revisions |

Device creation requires an `Idempotency-Key` of 8–128 characters. Repeating the
same normalized request returns the same object; changing the request under that
key returns 409. Full edits and state actions require `record_version`; conflicts
return 409. DELETE and enable/disable bodies are `{"record_version":1}`.

Device addresses require valid IPv4 or IPv6 syntax only; collector network/port allowlists
and endpoint deduplication are not enforced. Multiple records may share an address,
port and protocol within the same group and collector. An empty or IP-valued `ident`
first tries the address; if already reserved, a `snmp-<device UUID>` identity is
allocated atomically. Explicit custom idents remain unique. Existing idents are
immutable and independent Agent Targets are never taken over. Query a specific
record by `collection_device_id`; the SNMP input also supplies `snmp_target`. MySQL bindings use the same device ownership labels.
Allowed intervals are 15, 30, 60 and 120 seconds; SNMP timeouts are 1–10 seconds, MySQL timeouts 1–60 seconds; retries 0–3.
Credential ownership and group permissions are rechecked in the transaction.
Legacy collector `networks`/`ports` fields are accepted for compatibility but ignored
for endpoint eligibility. Custom labels cannot replace identity, index or storage-type tags.
Raw Windows storage descriptions are excluded from the template; volume labels use
SNMP indices, so malformed legacy encodings cannot corrupt a Remote Write request.

Writes lock group, credential and collector rows before publishing. Transactions use
READ COMMITTED on MySQL/PostgreSQL, with database unique constraints for idents
and idempotency keys; endpoint columns are no longer unique. Metadata-only name edits retain the configuration
revision. The device, Target ownership, encrypted publication and current pointer
commit together. On publication failure the transaction rolls back and the browser
keeps the form input; there is no separately persisted draft object.

Native Target edit/delete APIs reject managed objects, including force deletion.
Use the collection details for coordinated changes. Default Target lists, filtered
lists, statistics and CenterApi cache reads exclude soft-deleted managed Targets;
the retained physical Target row reserves its ident. Neither CMDB assets nor
historical time series are deleted. Group/collector/credential deletion rejects references.

Probe limits are two outstanding per user, ten per collector/group, and five new
probes per user per minute. Probes expire after 90 seconds. Cancellation, expiry or
an observed result publishes removal; cleanup requires a current client version
and 90 seconds without additional probe samples. A disconnected collector keeps
`cleanup_pending`. Wrong credentials and packet loss are not assigned invented causes.

## Provider and health

A successful Provider response is bare JSON, never a web `{dat,err}` envelope:

```json
{"version":"NONEMPTY_PUBLICATION_UUID","configs":{}}
```

That response is an authoritative withdrawal only after a successful authenticated
read/decrypt of a published empty set. Each nonempty `configs.snmp` entry is keyed by
SHA-256 of its exact UTF-8 TOML bytes. A request carrying the current version gets
200 with only `version`; unknown/history versions get the complete current snapshot.
401, 403 and 503 errors contain only an `error` key. All responses use `no-store`.

The device's `collection` field separates configuration progress from health. Serving
or seeing a client version cannot establish health. The existing Target API retains its pagination and copy-all compatibility. Status
queries batch up to 50 devices by datasource and cache results for ten seconds; only matching UUID,
collector, revision and `managed` samples qualify. Explicit timestamps determine
freshness (`max(3 × interval, StaleSeconds)`). Query failures remain `query_error`,
future samples remain clock errors, and missing values stay null. Zero-size storage
is excluded. CPU cores and storage indices are preserved. Interface charts prefer
64-bit counters per index and fall back to 32-bit counters.

Rejected samples from previous revisions/collectors still extend withdrawal
observation. The absence of accepted samples is not proof a remote task stopped.
The withdrawal window retains the retired task's interval even when a disabled
device's desired parameters are subsequently edited.
This version provides observation, not a lease or a forced stop. Reassignment requires
an already withdrawn device and a completed observation window. Automatic failover,
configuration disk caches, reliable plugin acknowledgments, background automatic
retry, and hard-stop guarantees are not provided. Use an explicit enable request to
retry a repaired configuration.

## Schema and verification

Initialization and explicit upgrades are in `doc/sql/collection.{mysql,postgres,sqlite}.sql`
and `docker/migratesql/collection.*.sql`. MySQL/SQLite full initialization files and
the MySQL aggregate migration include these tables. Gorm migration uses the same
constraints and unbounded text (LONGTEXT on MySQL). Startup migration removes legacy
endpoint unique constraints before AutoMigrate on MySQL, PostgreSQL and SQLite,
preserving device records, credentials, revisions and existing Target identities.
MySQL Target/monitor ident subqueries use an explicit binary UTF-8 collation so
legacy native tables and monitor tables may retain different collations without
failing visibility, collection filtering or Agent ICMP ownership queries.

```bash
go test ./pkg/collection ./center/router ./models ./pushgw/router -count=1
# Administrative DSNs create/drop only uniquely named disposable test databases:
N9E_TEST_MYSQL_DSN=... N9E_TEST_POSTGRES_DSN=... \
  go test ./pkg/collection -run TestCollectionSQLDialects -v -count=1
make verify
```

Worktree previews enable management without starting collection workers by default.
To run workers, create private `collection.json` containing `{"enable":true}` in
the instance directory. Refresh retains `collection-keys.json`. Destroy removes
that instance's private key with its data. A private `collector.json` and the existing
host-owned shared-Prometheus write opt-in are also required for real collection.
Stable previews reject this development override. Never replace stable credentials
or migrate Dev01 merely to run fixture tests.

## Recovery

Restore a selected publication through the administrator rollback endpoint, then check
current-revision samples again. A rollback is a new publication with new device content
keys; it does not reuse an envelope version to try to force a reload. Deleted objects
must be resolved explicitly, and a rollback never resurrects probes.

Before turning the feature off or destroying its preview, withdraw managed tasks and
observe cleanup while the configuration endpoint is still available. Turning the flag
off or revoking its token cannot stop an isolated collector. If the configuration API
cannot be recovered, stop the remote provider on the collector host before restoring
local SNMP files. Restore database and keyring together when recovering a backup.

## Native four-part SNMP components (legacy selection compatibility)

This section describes compatibility for historical component selection and
`refresh_template` callers. The current UI, full draft model, generic form,
notification presets and upgrade behavior are specified in the catalog section
below; new clients use immutable catalog release IDs.

**Integration center → Template center** contains **Windows_SNMP** and
**Linux_SNMP** components with the existing Instructions, Metrics, Dashboards
and Alert rules tabs. There is no separate SNMP template manager or tab.
The native component, metric and payload editors own these records and their
existing `/components/*` and `/builtin-metrics/*` permissions apply.

`integrations/<component>` uses the standard markdown/metrics/dashboards/alerts
file formats. A single fenced `snmp-collection` TOML block in the instructions
identifies a device-selectable component. On first initialization the complete
pack is seeded transactionally into native DB tables with author `template`.
Subsequent starts preserve native edits and resource deletions. A native custom
component with this block and all three other resources is selectable too.

The TOML block accepts numeric OIDs, `field`, `table`, nested `table.field` and
`required_metrics`. `snmp_uptime` is injected and required. Scalar names become
`snmp_<name>`; numeric table fields become `snmp_<table>_<field>`; `is_tag` adds a
label. Endpoints, credentials and managed ownership labels come from the device.
Windows SNMP Service and Linux Net-SNMP must expose HOST-RESOURCES-MIB/IF-MIB.
Unsupported OIDs require an agent view or template adjustment; numeric syntax
alone does not establish device support.

`GET /api/n9e/collection/profiles` returns available components with
`component_id`, `name`, `config`, `metrics`, `dashboard_count` and `alert_count`.
Device POST/PUT accepts `template_component_id`. The device response includes
`profile` with the saved component, collection TOML, metric documentation and
independent native `boards`/`rules` IDs. Historical devices may keep their legacy
`template_version_id`; the original immutable version remains supported.

Selection snapshots all four parts in an immutable `monitor_template_version`.
The same transaction creates native board/board_payload/board_busigroup and
alert_rule records and publishes collection configuration. Native rule caches,
CenterApi reads and the existing alert engine process these rules normally.
Every PromQL vector selector is restricted to device ID, collector, managed mode
and current revision. Native board/rule query scopes follow revision changes,
credential rotation and rollback. The device detail renders its native board and
links to native dashboard/rule editors. It displays its own metric documentation with valid PromQL expressions bound
to the device revision, so copied queries retain the device scope.

Default rules are enabled: CPU average, physical memory and each fixed disk
above 90% for 300 seconds; SNMP failure or absence of uptime samples for three
minutes, sustained for 60 seconds. Adoption clears notification recipients,
pipelines and callbacks. Users configure notification routing on device rules.
Rules create native alert events without automatically choosing a notification
channel.

Device-only overrides use optional `customization: { config, metrics, dashboards, alerts }` in POST/
PUT; the editor exposes these as advanced TOML and metric JSON. Native instances
remain independently editable. Ordinary saves preserve the saved pack and native
customizations even when the public component changes. `refresh_template: true`
with a component selection explicitly reapplies the latest public resources,
resets local collection/metric overrides, retires prior boards/rules and creates
new instances. Old rules are disabled, old boards hidden, alert history retained.
Stopping/deleting a device suspends its current rules. Re-enabling restores their
previous enabled/disabled states. `profile_state` uses dialect-aware document
storage and is included in gorm plus all initialization/migration schemas.

SNMP batch actions apply components explicitly and reset customizations, or
perform enable/disable/delete. Devices are updated independently; failed rows
remain selected with individual errors. Agent-only actions are disabled when
SNMP devices are selected. AI task selections still require Agent devices.

The historical `/collection/templates` version endpoints remain compatible for
existing callers and runtime history; the UI catalog is the native template
center. Existing devices are not silently rebound to new packs or given new
alerts until a pack is selected explicitly.


## 分类模板与完整监控包

`/components` 的白色卡片只显示图标、名称。悬停铅笔编辑名称、图标、三级分类和启停；卡片本体进入完整监控包编辑器。卡片/列表切换、分类全部展开/折叠保留筛选状态。图标沿用原生图库、URL/Base64、本地 PNG/JPG/SVG/WebP，原图上限 2 MiB。模板中心没有新增设备入口。

编辑器的五部分共用一份草稿：采集方式与兼容性、设备表单、采集与指标说明、仪表盘、告警规则与通知。采集说明、指标、仪表盘和规则都包含在 `definition.pack`；通知预设位于 `definition.notify`。发布只消费这份保存的完整值，原生资源库的并行编辑不会混入发布。原生组件 ID/ident 和源语言文件保持独立。未登记组件只导入一次；旧版不完整草稿在首次读取时补齐一次，之后不重新抓取原生资源。旧发布版本保持原始字节和绑定关系。

以下接口均需要用户认证。全局写入需要管理员及对应原生组件权限；目录读沿用模板中心原有登录可读范围。乐观锁冲突返回 409。

| 方法 | `/api/n9e/collection` 下的路径 | 内容 |
|---|---|---|
| GET | `/catalog` | 轻量分类、元数据、发布状态、表单 Schema；不返回大型资源正文 |
| GET | `/catalog/:component_id` | 单个完整草稿和发布包 |
| POST | `/catalog` | `{name,category_id,logo?,base_component_id?}`；空白新建或独立复制完整草稿，默认未发布 |
| PUT | `/catalog/:component_id/metadata` | `{name,logo,category_id,disabled,record_version}`，仅基本信息 |
| PUT | `/catalog/:component_id/draft` | `{definition,record_version}`，不修改发布版本或设备 |
| PUT | `/catalog/:component_id/publish` | 原子校验并发布整个监控包，递增发布版本 |
| DELETE | `/catalog/:component_id` | 目录墓碑；存在设备引用时拒绝删除 |
| PUT | `/categories` 或 `/categories/:id` | `{name,parent_id,sort,disabled,record_version}`；三级、无循环、同级名称唯一 |
| DELETE | `/categories/:id` | 先移出模板并删除子分类 |
| PUT | `/categories/:id/move` | `{parent_id,before_id,record_version}`；保持层级，事务内移动并重排目标同级目录 |
| PUT | `/catalog/:component_id/category` | `{category_id,record_version}`；仅移动模板位置，必须选择第三级型号 |
| GET | `/devices/:id/template-diff?version_id=...` | 旧包、当前实例、新包之间的更新字段和冲突 |

目录的三级含义固定为“类型 → 品牌 → 型号”，如“操作系统 → 微软 → Windows Server 2019”“服务器 → 戴尔 → R640”。通用软件/协议包使用明确的通用型号，不假定已有精确版本或硬件适配。初始化包含服务器、数据库、操作系统、安全设备、网络设备、存储等类型，其余软件和云服务类型继续保留。型号下可以有多个采集模板。

根目录加号添加类型；类型旁加号添加品牌；品牌旁加号添加型号；型号旁加号添加同级型号，不生成第四级。每一级旁均可编辑名称/属性或删除，已有子目录/模板时拒绝直接删除并提示先移出。保留展开、折叠、选择、搜索与列表/卡片切换。进入模板中心时，左侧目录默认全部折叠；手动展开状态只在本次页面访问期间保留。模板新增和基本信息编辑中的设备分类下拉每次打开均全部折叠，逐级展开后选择型号；下拉和左侧目录均支持点击三角或分类文字展开、折叠。

目录通过拖拽调整同级顺序，或拖入另一个上级目录（例如跨品牌移动型号、跨类型移动整个品牌）。后台锁定目录并验证深度、同级重名和版本；不允许改变类型/品牌/型号的层级。模板卡片、列表行均可拖到型号目录；只更新位置及版本锁，不把客户端旧名称、图标或草稿一并覆盖。只读用户不显示写操作或拖拽入口，服务端仍要求管理员及原生组件权限。失败时保留原位置并提示重试。

首次升级仅整理仍在原始位置、且整条目录路径未经用户编辑的默认模板；保留自建/改动目录和主动移动过的模板。一次性完成标记保存在现有采集审计记录中，后续读取或重启不会重建已删除目录，不重复覆盖分类。清理无引用的未改动旧目录。此过程不修改设备、凭据、采集发布、仪表盘、告警规则、模板正文或已有不可变发布版本。新发布的分类快照带 `taxonomy:"type_brand_model"`，型号取第三级；旧发布保留原有解析，已有设备不会因菜单整理改变型号或模板绑定。无需新增 SQL 字段。

分类禁用阻止新发布/新绑定，不中断已有设备。发布版本保存分类路径快照，后续改名/移动不改变历史路径。

### 声明式设备表单

`definition` 包括 `adapter, execution, compatibility, config, fields, pack, notification, notify`。字段包括 `key,label,type,required,default,options,help,secret,group,min,max,when`。控件支持 text/password/credential/number/switch/select/multiselect/ip/url/endpoints。条件为 `when:[{key,values:[...]}]`，全部满足才显示；依赖只能引用前面的非秘密字段，排除循环。隐藏字段不校验、不入库、不下发。密码/凭据禁止默认值。

设备的名称、IP、ident、业务组、采集器、周期和资产关联是通用配置；模板参数在 `parameters` 中。`address/port/protocol/credential_id` 绑定既有类型化输入，其他参数按 Schema 校验。SNMP 社区字段和数据库密码由服务端写入专属加密凭据；设备 `parameters` 只存非秘密参数，读取只提供 `profile.secret_fields` 的已设置状态。编辑时密码留空保留同一模板族/业务组内的原值；改变设备类型/业务组后不得沿用旧秘密。

已有的 `credential_id` SNMP 调用保留兼容。新客户端直接提交例如：

```json
{"protocol":"mysql","port":3306,"parameters":{"username":"monitor","password":"<entered privately>","tls":"off"}}
```

该片段还需常规设备字段、当前 `template_version_id`、版本锁和幂等键。秘密不会出现在读取响应、审计详情或请求日志中。

### 设备三步流程与资源覆盖

设备选择器展示完整目录，不按 `published_version_id` 过滤分类或模板。`template_selection` 是前端目录选择键（组件 ID 或设备当前快照），不提交给设备写入 API；仅已发布且可执行的版本才提交为 `template_version_id`。因此多个未发布模板不会因为版本 ID 都为空而相互混淆。停用模板/分类仍可查看，但不能新绑定；历史绑定保持原来的编辑规则。

目录摘要和详情均返回 `onboarding:{state,ready,execution,issues}`，在剥离大型资源之前计算缺项。未发布模板可以在三级选择器内选中，查看设备表单草稿、原采集说明和资源清单；不可执行的模板明确阻止测试、下一步和保存，不套用默认 SNMP。原生模板的精确空白旧草稿会按已有采集说明一次性初始化部分连接字段和执行位置；不替换作者配置，不发布版本、不修改设备或下发配置。不明确的接入类型仍提示补齐表单，不能用统一账号密码表单冒充适配。

新增/编辑设备在设备列表内打开：①类型、品牌、型号三级分类与采集参数；②本设备的仪表盘、告警和通知；③脱敏确认。单方案自动匹配，多方案追加模板选择。返回保留输入，改变上级清空旧模板参数与秘密，通用对象信息保留。不强制测试连接；保存成功也不代表采集正常。

保存事务写入绑定、非秘密参数、加密凭据、资源快照、独立原生仪表盘/规则和本地加密下发版本；真实网络采集在事务外由采集器执行。只更改设备显示名称不产生采集修订。同 IP 绑定保持独立。

`customization:{config,metrics,dashboards,alerts}` 为本设备覆盖，不修改全局包。已有独立仪表盘/规则仍可从设备详情进入夜莺原生编辑器。普通保存保持设备修改；显式选择同源新版本时，对旧包/设备现值/新包逐字段合并，只更新未覆盖字段。新增模板资源创建新实例。数组结构或同字段双向修改产生冲突；模板删除的设备资源保留并列为冲突。差异接口供第二步展示；确认保留冲突值时提交 `upgrade_resolution:"keep_device"`，未确认返回 409。`reset_resources:true` 是显式重建，旧规则停用、旧仪表盘隐藏、事件历史保留。旧 `refresh_template` 命令仍兼容。

首次接入和升级新增的规则先暂停，完整的当前修订必需指标从数据源查询成功后，后台 worker 才恢复期望的启停状态。Provider 已读取、仅收到 up、历史修订样本、查询失败都不足以解除等待。已正常采集并启用过的规则在配置修改、重试或重新启用时保留原有启停状态，并更新到当前修订，避免新配置失败时中断告警也被停用。尚在等待的新增规则跨暂停/恢复仍继续等待。

暂停/删除设备暂停规则，独立停用状态保留。系统暂停与其后发生的原生规则编辑通过最后写入者区分；等待期间显式原生编辑的启停状态不被后续设备保存或后台恢复覆盖。规则重新启用时使用递增更新时间，使原生规则缓存能观察变化。设备重新启用同时重绑定规则和仪表盘中的当前采集修订。

### 设备总表投影

`GET /api/n9e/targets` 及 hostfilter 在已授权、已分页的 Target 上附加非持久化 `inventory`：`name,device_type,device_model,template_path,method,collection_ok,last_sample_at,reachability,reachability_at,current_alerts`。设备类型取绑定版本的第一级分类，型号取具体产品与版本，以文字显示；通用模板未声明的系统版本不推测。历史 Windows 基础包仍识别为操作系统和 Windows。Agent 优先显示上报的系统名称与版本，无详细信息时显示 OS。

采集方式显示明确的 `snmp`、`ipmi`、`agent`、`mysql` 等单一协议，使用与可达性相同的标签框。`collection_ok` 为 true 时标签变绿，否则为黑字中性框。托管设备须对应协议的当前修订指标完整、实时且健康；原生 Agent 须在时序库有最近 3 分钟的实际指标，不以心跳或 ping 代替采集成功。查询在 `timestamp` 前将指标名保留到临时标签，避免多个同维度指标去掉名称后发生标签冲突。当前告警沿用未恢复事件及其权限。为兼容旧版，`inventory.current_alerts` 的 `critical`、`warning`、`info` 依次统计一级、二级、三级，新增 `level4` 统计四级。页面按级别编号显示站点名称及红、橙、黄、黑四色，零数量不显示，有对应级别告警才显示数量，查询失败仍显示暂不可用。

可达性使用授权 Prometheus 数据源近 3 分钟 `ping_result_code` 的实际样本：0 可达、1 不可达、2 探测异常，无新样本为未知。托管样本还须匹配当前设备、采集器、修订和数据源，避免重复 IP 或旧任务串数据。清单含设备名称、设备类型、设备型号、IP、采集方式、可达性、当前告警、业务组和设备标签；列宽可拖拽，右侧编辑与删除固定，沿用原编辑页与权限。设备标签以 `owner=` 开头时仅显示值，筛选和复制仍使用完整标签。

点击所有设备名称统一打开详情抽屉，不要求写权限。顶部采用相同的信息表，包含设备类型、设备型号、采集方式、可达性、采集器和真实最近样本时间；下方固定依次为“仪表盘、当前告警、指标说明、告警规则”。绑定模板的设备保留原有独立仪表盘；历史 SNMP 和原生 Agent 使用实际 CPU、内存、磁盘和网络时序曲线，无数据或查询失败分别显示，不生成模拟值。详情中的编辑按钮和列表右侧编辑按钮都进入原有配置编辑器；原生 Agent 编辑保留原主机元信息操作。只读列表隐藏详情内的写操作。

设备详情内嵌仪表盘和“打开 / 编辑设备仪表盘”链接默认每 10 秒重新查询数据，避免首次查询早于首批采样时持续显示无数据。详情页“刷新”按钮同时重新加载内嵌仪表盘；采集修订变化时也重新加载，以读取当前查询过滤条件。普通的 10 秒设备状态轮询不重载内嵌页面。图表显示仍取决于真实样本，速率指标至少需要两个有效采样点。

三个新增 Center UI 只读接口均经原生登录与用户中间件：`GET /api/n9e/targets/device-detail`、`device-alerts`、`device-metrics`。以 `device_id` 或精确 `ident` 定位，服务端校验 Target 业务组可见性；托管设备还要求采集管理读取权限及设备业务组权限。响应不含团体字、密码、完整告警配置或通知目的地，不创建或接管设备，不修改发布配置。它们不供 edge/alert 使用，不改变其原有接口。

`device-detail` 返回 `{target,device?,collector_name,metrics,rules}`。`inventory.last_sample_at` 是实际采集样本时间，不以 Agent 心跳代替。指标说明保留模板定义；历史 SNMP 和原生 Agent 展示其实际查询表达式。规则页仅展示显式模板绑定以及当前事件关联的授权规则，并标明来源，不推测全局 PromQL 规则的静态适用范围。

`device-alerts` 返回 `{list,total}`，参数 `p` 默认 1，`limit` 默认 20、最大 100。事件与列表计数共用精确 ident、设备拥有的无 ident 中断规则、业务组和数据源过滤，重复 IP 不混用；仅返回规则名、级别、触发时间和值等展示字段。`device-metrics` 只供原生 Agent，查询授权 Prometheus 的近一小时 CPU、内存、磁盘和网络数据，保留维度，部分失败通过 `metric_errors` 标明；托管设备继续使用原有设备指标接口及修订隔离。

### 模板默认 ICMP 基础采集

所有目录模板和发布包都继承 `reachability:"icmp"` 的基础采集；旧草稿和不可变发布字节保持原样。目录 API 返回有效默认值，模板编辑页说明探测方式和指标。尚不能执行的模板仍保持原接入状态，不因默认 ICMP 变为可自动接入。

每台启用的托管设备在其绑定采集器上独立下发 `configs.ping`：每个设备周期探测 3 个 ICMP 包，包间隔 0.2 秒，超时 3 秒，原生模式，支持 IPv4 和 IPv6。任务带 `ident,target,collection_device_id,collection_collector_id,collection_revision,collection_mode`；`ping_result_code`、`ping_percent_packet_loss`、`ping_average_response_ms` 等经原有 Remote Write 写入同一时序库，查询例子为 `ping_result_code{ident="设备标识",collection_mode="managed"}`。网络/权限失败也保留真实结果码，不阻止 SNMP 或数据库采集。

启动时按内容摘要为现有启用设备补齐任务；保持原协议配置、设备修订、凭据、资源和模板绑定。停用/删除撤回协议和 ping；回滚从恢复的设备参数重新生成 ping。写入校验采集器身份、设备归属、地址与当前修订；ping 不更新协议采集回执或触发协议探针成功。

原生 Agent 主机也自动下发 ICMP：优先选用 `agent_ident` 对应的已启用采集器，其他主机选用同业务组内授权采集器（按 ID 稳定选择一个），避免重复探测。无对应采集器且无业务组授权时保持未知。原生任务周期 30 秒，使用 `collection_mode="agent"`，带主机 ident、当前地址、采集器和由这些字段计算的修订，不创建托管设备或修改 Agent 的本地 CPU、内存等配置。查询示例：`ping_result_code{ident="categraf01",collection_mode="agent"}`。结果、丢包率和延迟均进入原时序库。

采集器认证轮询时自动同步新主机、地址、业务组或删除变化，内容不变不产生新版本；旧地址、旧归属和已删除主机的 ping 样本在写入时拒绝，不能重新注册主机。页面只使用当前归属、修订及数据源的样本。历史回滚重新生成当前原生主机的 ping，不恢复旧地址。删除仅有原生 ICMP 任务的采集器时先发布撤回版本，待采集器确认且观察 90 秒后重试删除，避免撤销认证后遗留旧任务。

### 告警通知

`notify:{mode,message,rule_ids}` 支持 `events_only`、`inherit`（所选发布包预设）和 `rules`（本设备指定原生通知规则）。校验规则启用状态、接收用户组授权、媒介和消息模板；无有效映射明确显示仅事件。模板重新发布不改已有设备通知映射。

消息支持 `{{设备名称}}`、`{{设备分类}}`、`{{规则名称}}`、`{{当前值}}`、`{{发生时间}}`、`{{告警级别}}`，最多 1024 字符。写入独立规则附加信息，并通过原生 RuleNote 引用供现有媒介消息模板呈现；自定义媒介模板需要保留 RuleNote 或引用 `AnnotationsJSON.collection_message`。不复制媒介密码/Token，不增加第二套投递引擎。通知配置不等于通知已投递，浏览器验收不会发送真实通知。

### 当前执行支持与迁移边界

- Windows_SNMP / Linux_SNMP：SNMP v2c、类型化 OID 配置、原生独立资源。
- Windows_SNMP_Extended（Windows SNMP 增强）：独立新增的 Windows 包，位于“操作系统 → 微软 → Windows 通用”，不替换原模板或设备绑定。包含 48 项指标说明、36 个仪表盘面板，以及 CPU/内存/磁盘 >90% 持续 5 分钟和 SNMP 中断共 4 条默认规则。配置使用数值 OID；进程、网卡说明、路由为可选扩展，TCP 明细三张表初始停用。实际兼容性取决于 Windows SNMP 代理。
- MySQL_84_Remote：数据库 → MySQL → 8.4 LTS。已用 MySQL 8.4.11 与固定 Categraf 验证完整 Provider/Remote Write/指标契约。`metrics_pass` 声明精确指标名称，`required_metrics` 必须是其子集；类型化采集开关控制 process list、schema/table size、replication 等项。地址、密码、归属标签由设备参数绑定。
- 机架式服务器 → 惠普 → ProLiant → iLO采集。内置 v1 使用 HPE 图标和固定的 `hpe_ilo_v1` 配置，由同一台 Categraf 的 Redfish 插件通过 HTTPS 读取管理口，默认端口 443。当前插件不校验证书，仅适用于可信隔离管理网，使用 iLO 只读账号。测试连接须读取 Systems/1 健康值，服务首页可达不足以确认接入成功。告警或严重状态仍能证明系统资源可读。
- iLO 包包含 19 项指标、1 份硬件总览和 2 条告警。按 `ilo.py`、`utils.py` 的硬件分组映射 Redfish Systems/1、Chassis/1、HPE 扩展和 SmartStorage。实际指标取决于固件和权限。该包不运行 Python，不支持仅开放旧版私有接口的设备。仅允许固定资源和表单，地址、凭据及设备归属由设备配置提供。
- 其他数据库、SNMP v3、通用 Redfish、Redis、HTTP 等可以定义完整草稿和条件表单，但执行编译器/能力验证未完成的类型不允许发布为自动接入包。硬件型号与固件的真实兼容性仍需逐项验收，不能用表单测试代替。

保留原生仪表盘/规则导入到业务组的入口供手动接入资料包使用。当前目录在原 91 项盘点基础上增加上述 MySQL 版本包；原盘点和原型不因这次修正而改写。后续适配按[迁移清单](../design/template-driven-device-management/catalog-migration.md)推进。

SNMP 类型化配置的 `disabled_tables` 是表名列表。编译时仅省略这些表；未知名、重复名和包含必需指标的表均拒绝。停用可选表不删除指标说明或可选面板，缺失的数据保持无数据。MAC 标签仅开放 `conversion="hwaddr"`；任意其他转换或数值字段上的转换均拒绝。新字段在空值时不参与序列化，保持旧发布版本的摘要及已下发配置字节不变。

SQL 的十张 Center-only 表在 gorm、`doc/sql/collection.*.sql`、对应迁移及适用总脚本中同步维护。本次增加设备参数/通知文档、分类排序/禁用，并扩展 IPv6 地址宽度；不改变 edge/alert 的原生读取接口。完整包写入上限 8 MiB，发布快照上限 2 MiB，采集器配置上限沿用部署设置。

## Reusable template icon library

The metadata dialog's **Select logo** picker retains the built-in artwork and adds
an **Add icon material (+)** button below it. Administrators can upload PNG, JPEG,
SVG or WebP (up to 2 MiB; raster dimensions up to 4096 pixels per side), then select
the uploaded icon and save the template metadata. Importing alone does not modify
a template or publish collection configuration. Icons are reusable across templates
and survive page refreshes and deployment refreshes in the Center database.

The picker also includes Dell, HPE, Inspur, Ruijie and Galaxy Kylin artwork as
64×64 circular assets, displayed at 42×42 in the picker. These ship under
`frontend/public/image/template-logos/` with source URLs and hashes in
`sources.json`; selecting one saves its stable local URL. Keep these files in the
paired frontend build and embedded ZIP when deploying or exporting the database.

* `GET /api/n9e/collection/icons`: authenticated list of `{id,name,url,created_at}`.
* `POST /api/n9e/collection/icons`: administrator plus `/components/put`; JSON
  `{name,data_url}`. Validates actual image content and deduplicates by content hash.
* `GET /api/n9e/collection/icons/:id/content`: anonymous immutable artwork, like
  existing built-in icon URLs; restrictive CSP sandbox and `nosniff` headers.

Custom images live in `monitor_icon` (dialect-aware large text for base64 content),
not the frontend build directory. Include this table in database backups. No edge
or alert read path is introduced. The additive initialization/migration SQL is in
`doc/sql/collection.{mysql,postgres,sqlite}.sql` and `docker/migratesql/collection.*.sql`.
Built-in source icons remain in `integrations/<Component>/icon/<file>` (or
`Center.BuiltinIntegrationsDir`) and are served at
`/api/n9e/integrations/icon/<Component>/<file>`.

### Linux 系统仪表盘

设备详情的「仪表盘类型」可切换模板仪表盘与 Linux 系统仪表盘。分类路径包含 Linux 或主机 OS 为 Linux，且为原生 Agent 或具有「CPU 使用率」指标契约的采集模板时，默认使用 Linux 视图；旧版指标命名的模板继续默认使用原仪表盘。保留原模板仪表盘及编辑入口。Linux 视图包含资产、CPU/内存、网络、硬盘、硬盘 I/O、进程、监听端口和拓扑分类，使用最近一小时样本并每 30 秒刷新。图表查询只在当前分类执行；没有配置的采集项与查询失败分别展示。拓扑需要实际资产邻居关系，不生成示例节点。

`GET /collection/devices/:id/metrics` 支持重复的 `profile_metric` 参数（最多 16 个），按当前设备已保存的指标名称选择表达式；服务端重新绑定设备、采集器和当前 revision，继续检查业务组及数据源权限。未传参数保持原始指标查询行为。分区容量按 `storage_description` 为绝对路径的 HOST-RESOURCES 行展示，按 index 和时间戳关联 size/used/allocation_units，排除无效容量，不以位置拼接内存行。

`GET /targets/device-alerts?history=1` 返回当前设备的历史告警，分页、设备标识、所属业务组及数据源权限与当前告警相同，仅返回列表字段，不暴露通知配置或凭据。历史告警不等同于资产操作审计。

Linux 系统仪表盘的所有趋势图复用模板仪表盘的 `TimeSeriesNG` 绘图组件，沿用原生配色、坐标轴、Tooltip 和底部图例，使用模板原有的曲线插值设置；单序列隐藏图例，多序列支持图例选择。仪表及横向条形图不受此样式统一影响。图形适配器仅将现有毫秒时间点转换为原生时序图的秒单位，不重新查询或改写指标。

### 跨业务组选择 Categraf

设备新增、编辑及测试连接允许选择任意已注册且启用的采集器，采集器的登记业务组不限制设备绑定。切换设备业务组会清空业务组内凭据和秘密参数，保留已选采集器；指标数据源始终跟随采集器。设备保存、迁移和探测仍校验当前及目标设备业务组写权限、凭据归属和采集器启用状态；采集器切换沿用旧配置撤回、新配置发布和修订隔离。

`GET /api/n9e/collection/collector-options` 使用原有 `/collection/read` 权限，返回所有已注册采集器的 `id/name/agent_ident/datasource_id/enabled`，供设备选择。停用项显示但不可选，不包含写入账号、网络策略、Provider Token 或其他管理字段。原 `/collectors` 管理列表继续按业务组过滤，管理员专属操作权限保持原有检查。采集器分组仍用于管理列表及原生 Agent 自动 ICMP 归属，不作为显式设备绑定的执行边界。

Linux 视图显式请求 `step_seconds=30`，与当前 Linux 模板仪表盘的查询步长一致。一小时返回最多 121 个求值点，保留采集值在相邻求值点间的保持段；所有点由 Prometheus 对真实数据求值，前端不复制、补造点，也不修改实际采集周期。设备指标接口可选 `step_seconds` 仅接受 15、30、60、120，未提供时保持原有按采集周期选择步长的行为；业务组、设备和数据源权限检查不变。查询窗口使用整秒时间，与原生 query-batch 对齐。

Linux 设备的操作按钮及合并后的双列带边框信息表，整体位于 Linux 系统仪表盘的「资产信息」分类内，放在负载趋势图之前；切换到其他分类时隐藏。模板仪表盘及其他设备保留通用详情布局。设备标识、IP、采集器、采样时间和模板信息去重，补充设备名称、CPU/内存配置、业务组、系统描述、运行时间和标签；下方资产页仅保留负载趋势。CPU 核数、内存总量及运行时间按当前设备和修订独立刷新，切换仪表盘分类不停止顶部信息更新；查询失败显示提示及缺失值。

Linux 仪表盘按「CPU信息」与「内存信息」分类：CPU信息仅展示 CPU 平均使用率、CPU 使用趋势和系统负载趋势；内存信息展示内存、Swap 及内存容量图形。系统负载趋势由资产信息移至 CPU信息下方，两页分别查询相关指标。隐藏历史信息分类，资产表使用「稳定标识」名称及大写采集方式；运行时间按秒除以 86400 换算为天数并四舍五入显示整数天；配置中的内存容量按 1024 进制向上取整估算为整 GB（不足时为 MB），如采集值 15.49 GiB 显示为 16 GB；悬停提示保留采集原值并注明不是直接采集的安装容量。此展示约定不参与内存使用率、容量趋势或告警计算。CPU、内存、Swap 仪表盘统一使用带指针、0–100 刻度（刻度线位于色带内侧）及完整分段色带的仪表，数值四舍五入为整数百分比；色带区间为：0–20% `#B8E986`、20–40% `#7ED321`、40–60% `#00CD00`、61–80% 淡黄色、81–90% 橙色、91–100% 红色。内存仪表盘标题简化为「内存使用率」，指标仍按原来的扣除 buffers/cache 口径计算；历史数据及告警 API 保留。

设备列表在 IP 地址后展示「责任人」列，读取设备自定义标签 `owner`（如 `owner=张三`），缺失时回退到上报标签中的 `owner`，未设置则显示「—」。托管采集设备可在新增和编辑表单的「责任人」字段维护，保存时写入 `owner` 标签，清空后删除该自定义标签。列表优先读取托管设备保存的完整姓名。责任人列支持独立调整宽度并保存布局。

### 主机系统内置目录

Center 启动时将以下模板和发布快照写入数据库。模板中心在未开启托管采集时也显示目录。
`GET /api/n9e/collection/features` 分别返回目录开关 `catalog_enabled` 和托管采集开关 `enabled`。
目录编辑沿用管理员和组件操作权限。托管采集关闭时，设备、凭据、采集器和 Provider 接口保持关闭。

| 主机系统下的路径 | 内置发布版本 | 指标 | 仪表盘 | 告警 |
|---|---|---:|---:|---:|
| Linux → x86/ARM → SSH采集 | v3 | 56 | 1 | 2 |
| Linux → x86/ARM → SNMP采集 | v4 | 34 | 1 | 5 |
| Windows → x86 → SNMP采集 | v2 | 11 | 1 | 7 |

Windows 模板从仓库的 Windows_SNMP 资源生成独立快照，保留「操作系统」下的原生模板。
Linux SNMP 适用于开放相应 MIB 的 x86 和 ARM 主机。设备绑定仍需配置当前环境的采集器和凭据。

首次启动在同一事务中补齐缺失模板并执行 `host_catalog_unified_v1` 迁移。
只有安装审计、原始目录和记录版本均匹配时，旧 X86 SNMP 才会迁入合并目录并新增发布版本。
旧 ARM SNMP 和两份 Agent 模板未被设备引用时才会标记删除，空的原始型号目录随之清理。
已发布的旧版本和已有设备绑定不变。用户修改、移动、禁用、删除的模板及同名冲突均保留。
升级前备份数据库，升级后核对 `monitor_audit` 的迁移记录、模板目录及设备绑定。失败时事务回滚，修复后重启重试。

### 标准指标与告警规则模板

模板详情的 `draft.pack.metrics`、`published.definition.pack.metrics`、`published_metrics` 和设备详情的指标列表增加可选字段 `standard_code`。编码由固定类型、品牌、系列、采集方式和指标项组成。各前缀及出厂数量如下。

| 模板 | 编码前缀 | 指标数 |
|---|---|---:|
| Linux x86/ARM SNMP | `os_linux_x86arm_snmp_` | 34 |
| Linux x86/ARM SSH | `os_linux_x86arm_ssh_` | 56 |
| Windows x86 SNMP | `os_windows_x86_snmp_` | 11 |
| 惠普 ProLiant iLO | `server_hpe_proliant_ilo_` | 19 |

编码用于在设备或模板内定位查询，目录改名和移动不改变它。采集器上报的时序名保持原样。设备指标接口的 `profile_metric` 可使用标准编码或原指标显示名，仍按当前设备、采集器、修订和托管模式限制查询。旧快照在读取时补充映射，数据库中的原发布记录不变。Linux SSH 整机 CPU 使用率使用 `100 * linux_ssh_cpu_usage_ratio{cpu="all"}`，标准编码为 `os_linux_x86arm_ssh_cpu_usage_percent`，阈值使用 0 到 100 的百分数。不会对已经是百分数的 SNMP 使用率再乘 100。

在模板中心打开「采集与指标说明 → 添加告警规则」或「告警规则与通知 → 添加告警规则」。左侧选择比较符号、阈值、持续时间和站点告警级别。右侧使用模拟样本预览连续满足时长，不读取设备实时值，也不发送通知。「应用到草稿」只更新当前表单，需再保存草稿或发布新版本。已有设备仍绑定旧版本，按原流程查看差异后升级。

「告警规则」新增和编辑页的 Prometheus 普通模式支持直接选择采集模板和标准指标。左侧设置判断条件、阈值、持续时长、执行频率和告警级别，右侧按近 30 分钟模拟样本展示首次满足和触发时间。自定义日历计划不推算触发时间。多个查询共用规则的执行频率和持续时长。高级设置保留指标编码、原生 PromQL、变量和数据预览。带设备筛选的已识别指标只改比较符号和阈值时保留原表达式左侧。复合查询保留原文，不模拟单指标阈值。

「选用模板规则」支持已发布的、不带变量的 Prometheus v1 单查询规则。确认后复制查询、单位、级别和持续时长，填充空白规则名。其他查询、执行频率、数据源和通知配置不变。更换指标或替换查询前需核对设备范围，模板不自动绑定某台设备。后续模板发布不覆盖独立规则，编辑独立规则也不修改模板。

简化版将所选模板和指标来源保存在 `alert_rule.rule_config.queries[].collection_source`。其中 `component_id` 和 `version` 对应选择时的模板及版本，`standard_code` 和 `rule_id` 分别记录可用的指标编码和模板规则编号。编辑时仅在表达式匹配的情况下使用来源提示，告警执行仍读取已保存的 PromQL。没有来源的旧规则继续按表达式识别。

首次启动时根据设备绑定的模板快照和规则编号补充来源，仅处理采集系统创建且未被人工编辑、查询与原设备范围完全一致的 Prometheus v1 单查询规则。迁移结果记录在 `monitor_audit` 的 `collection_alert_sources_v1` 中。迁移不修改阈值、调度、通知设置或采集修订。

`GET /api/n9e/collection/catalog?view=alert-rules` 沿用目录读取权限，返回启用且已发布的模板数组，每项包含 `component_id`、`name`、`category_path`、`version`、带标准编码和表达式的 `metrics` 及 `alerts`。不返回草稿、采集配置和仪表盘。未传此参数时目录摘要保持不变。

单指标规则可在 `pack.alerts[]` 中附带 `metric_condition`，例如 `{"code":"os_linux_x86arm_ssh_cpu_usage_percent","operator":">","threshold":90}`。保存时服务端按同一包中的指标重新生成原生 Prometheus v1 单查询，持续时间写入 `prom_for_duration`（秒），级别位于 `rule_config.queries[0].severity`。重复编码、缺失引用或无效比较符会拒绝保存。高级 JSON 编辑会解除绑定。缺样或复合查询保留原始表达式，支持修改名称、时长和级别，调整表达式请使用原生 JSON。

告警级别使用 1 一级告警（灾难，红）、2 二级告警（严重，橙）、3 三级告警（警告，黄）、4 四级告警（信息，黑）。恢复状态单独显示绿色。站点可按语言自定义四个名称。设备详情的 rules 增加可选的 severities 数组，返回规则查询、触发器和启用的缺失或异常条件对应的级别，保留原 severity 字段。

新建通知、订阅和屏蔽规则默认选择四级。原有规则的数值和筛选范围保留，原先显式勾选 1、2、3 的配置要接收四级时需另行勾选。新导入 Prometheus 规则时 critical、severe、warning、info 分别对应 1、2、3、4。新建 1.0 平台推送映射时四级信息对应接收端的“一般”，已保存的外部映射保持原样。
