# Worktree 预览运行手册

## 命令

在任务 worktree 根目录执行，Make/Paseo 提供同名封装：

| Python 入口：`python3 -B scripts/preview.py …` | 行为 |
| --- | --- |
| `up` | 分配槽位、构建、启动；存活实例只复验 |
| `refresh` | 停止、重建、启动；保留槽位、数据库与账号 |
| `status` | JSON 状态、源码/前端变化、本地/公网探测和私有路径 |
| `url` | 逐行返回所有已配置的准备入口（LAN 在前、公网在后）；不检查可用性 |
| `stop --if-exists` | 停止，保留绑定和数据 |
| `destroy --if-exists` | 停止、删除本实例数据和日志、释放绑定 |
| `list` | 查看本机登记目录中的所有绑定 |
| `services` | 准备/启动主机登记目录共用的一个 PG 实例和一个 Prometheus |

首次 `--slot 0` 选择 n9e-dev0.zhiteng.win；开发槽位共 0–9，全部具有各自公网入口。
绑定后不能切换槽位，也不能抢占其他 worktree 的停止/失败绑定；先保留需要的数据
再 destroy。自动分配选择空闲的 dev 槽位；十个都占用时失败，不会占用稳定地址。

稳定主版本 `n9e.zhiteng.win` 独立使用 30299，不属于开发槽位池。命令显式加
`--stable`（如 `up --stable`、`refresh --stable`、`status --stable`），或使用
`make stable`、`make stable-refresh`、`make stable-status`、`make stable-url`。
稳定实例应用源码来自主 checkout，只接受配置中的预期分支（默认 main）和干净源码；
应用版本使用 Git describe，开发实例版本使用 preview build ID。两者都有独立 build ID
以及独立的数据库和凭据。普通 stop/destroy 和 Paseo teardown 仅作用于当前 worktree。
稳定实例的删除需要显式 `destroy --stable`，它也会删除稳定实例的数据。

up/refresh 默认要求已配置的公网探测通过，初次配置 Tunnel 或排查本地时可加
`--local-only`；它不改变绑定，也不能作为公网验收结果。status 只报告状态，不以
退出码代表全部健康；交付检查 running、local.ok、public.ok（若存在）、
sourceChanged/frontendChanged。源码变化后必须 refresh。

## 局域网入口

可以为开发实例显式指定本机 RFC1918 私网 IPv4 地址。以下示例中的地址须替换为
主机实际地址，客户端需要能从局域网访问该主机：

```bash
python3 -B scripts/preview.py up --lan-host 192.168.0.152
# 已有实例需要刷新后启用或修改地址
python3 -B scripts/preview.py refresh --lan-host 192.168.0.152
make preview-url                                      # 同时返回 LAN 和公网准备入口
python3 -B scripts/preview.py url --lan                # 明确要求 LAN
python3 -B scripts/preview.py url --public             # 原公网准备入口
python3 -B scripts/preview.py refresh --no-lan          # 关闭 LAN，保留数据
```

也可在主机 config.json 增加 `"lan": {"host": "192.168.0.152"}`，为**新分配**的
开发实例默认启用；`up --no-lan` 可覆盖。已有绑定不会因主机配置变化自动启用或改址，
refresh 默认保留绑定中的 LAN 配置；用上述显式选项改变。运行中的 `up` 只检查，
不修改入口。stable 不接受 LAN 选项，也不继承主机 LAN 默认值。

网关同时监听 `127.0.0.1:<slotPort>` 与 `<lanHost>:<slotPort>`，两者共用同一
handler、构建身份和内部路径拒绝规则，后端和共享依赖仍只监听本机。
LAN 入口由网关进程直接拥有，stop 同时关闭两个监听并保留地址配置与实例数据，
refresh 重建，destroy 关闭监听并删除绑定，不生成需要额外清理的 systemd 转发单元。
新增入口不会接管其他实例的手工转发；端口被占用或地址不在本机时明确失败，
不会降级成只开放回环的半启动状态。主机 IP 变化后需显式 refresh 改址；建议使用 DHCP 地址保留。

需要通过多个主机网络接口访问的开发实例，可显式执行
`python3 -B scripts/preview.py refresh --listen-all`。网关在同一个开发槽位端口监听
`0.0.0.0`，status 显示 `listenAll: true`。后续刷新保留该绑定，使用 `--lan-host`
或 `--no-lan` 可切回单地址或仅回环监听。

[站点 VPN 自动接入](api/site-vpn.md)使用预览专属的 `--site-vpn-socket`，保留托管接入默认值且留空 `SiteID`。
连接器的 `N9E_SITE_VPN_PORT` 默认为 8443。将 `N9E_SITE_VPN_NIGHTINGALE` 指向连接器可达的夜莺专用双向 TLS 入口，禁止指向普通开发网关。
原生预览默认监听 `127.0.0.1:9443`，独立容器无法直接访问宿主机回环。网关不会透传任意环境变量。
需要跨网络命名空间验证时，使用带独立站点网络的隔离 Compose 部署，分别验证握手、授权同步和网页登录。

status 的 `url` 保留公网语义，额外返回 `lanUrl` 和 `lan.ok/buildId`。
up/refresh 要求所有启用入口的探测通过且构建身份一致；`--local-only` 仍只跳过公网，
不会跳过 LAN，也不会启用 LAN。LAN 探测和浏览器 E2E 不使用宿主机代理；
`make frontend-e2e` 在检查配置入口均健康后优先使用 LAN。

LAN HTTP 适用于可信开发网：传输没有 TLS 保护，与公网域名的登录状态独立，
进入 `/__preview/ready` 后重新登录。部分安全上下文功能（例如异步剪贴板）受限；
SSO/外部 OAuth 客户端需按实际地址单独验证。公网 HTTPS 入口继续保留。
主机探测成功不等同于其他电脑可达，交付时还需验证实际客户端的路由与防火墙。
只需开放指定私网地址的 dev 槽位端口，不要开放应用内部随机端口或共享数据库端口。

可运行 `python3 -B scripts/preview-smoke.py --lan-host <本机私网IPv4>`，在独立临时登记目录
验证双入口身份、真实登录、访问限制、刷新保留地址、停止、销毁、槽位复用和显式关闭 LAN。

## 隔离与身份

托管预览与 Keycloak 部署在同一台主机时，可在实例私有的 `site-access.json` 的
`site` 对象中设置 `OIDCBackchannelURL`，例如 `http://127.0.0.1:18080`。
预览仅接受带端口的 IPv4 回环 HTTP 地址。此项用于站点托管客户端，员工登录客户端
单独配置 OIDC 的 `BackchannelURL`。两处都保留原 HTTPS 发行方和浏览器回调地址。
刷新后核对站点名册时间持续更新，并检查 `/login` 能跳转至认证中心。

### SNMP 分支本地测试约定

`feat/snmp-device-management` 按用户要求固定部署到 `http://192.168.0.152:30304`。
后续每次修改后刷新该实例，UI、API、浏览器和端到端测试均通过此局域网入口执行。
单元测试和构建仍在本机执行；采集器继续使用已有的本地 Docker 网桥采集入口。

```bash
python3 -B scripts/preview.py refresh --lan-host 192.168.0.152 --local-only
python3 -B scripts/preview.py status --local-only
```

交付要求 running、local.ok、lan.ok 为 true，sourceChanged/frontendChanged 为 false，
并核对 LAN 响应的 build ID。该分支使用这些本地检查作为运行实例门禁，跳过公网探测。
Playwright 使用 `N9E_E2E_BASE_URL=http://192.168.0.152:30304`，从本次 status 取得
`N9E_E2E_BUILD_ID` 和私有 `N9E_E2E_CREDENTIALS_FILE`，清除 `N9E_E2E_PROXY_SERVER` 后
在 frontend 目录运行 `pnpm exec playwright test --config playwright.migration.config.ts`。
通用 `make frontend-e2e` 仍包含公网门禁，因此本分支按上述方式执行本地测试。
`scripts/collection-e2e.cjs` 从实例 manifest 的 lanHost/port 读取入口；其写入型测试
需要独立的测试设备和采集器，已有真实采集器的实例使用只读检查和对应业务场景。

Python 管理器用主机文件锁串行变更和重型构建。每个绑定具有随机实例 ID，位于
`STATE/instances/<id>/`，包含 manifest.json、credentials.json、build.log、
preview.log、postgres.json、database-bootstrap.log、bin/ 和独立 run/ 工作目录
（Skill、配置与日志）。每个实例的业务数据存入共享 PG 服务中独立的
`n9ep_<instanceID>` database，由同名受限账号访问；miniredis 仍在本实例进程内。
所有实例查询同一个只读测试 Prometheus，内嵌 TSDB 关闭。共享服务配置、管理凭据
位于 `STATE/shared/`，服务数据位于独立 Docker 数据卷；详见[环境准备](development-environment.md#共享测试服务)。
Go 模块和编译缓存使用 Go 本身的共享机制。

共享容器命名为 `n9e-shared-pg-<registryID>` 和 `n9e-shared-prom-<registryID>`，
main 与 preview 接入相同主机登记目录时共用这一组服务。后缀来自登记目录的哈希，用于区分日常服务
与自动化测试的临时服务，不是 preview 实例 ID。旧 `n9e-preview-*` 容器在下一次
执行 `services` 或启动/刷新实例时原地改名，端口、凭据和数据卷保持不变；旧数据卷
名称记录在 `STATE/shared/services.json` 中，不因容器改名而创建空卷。

网关启动 n9e 时只继承 PATH、LANG、LC_ALL、LC_CTYPE、TZ、SSL_CERT_FILE 和
SSL_CERT_DIR；HOME 指向实例 run/，TMPDIR 指向实例私有临时目录。不继承宿主的
CONFIGTYPE_*、N9E_CONFIGS、代理变量或模型/云服务凭据。构建脚本仍使用调用者的
构建环境；运行时所需的模型和数据源配置应在预览 UI 中显式设置。
生成配置固定关闭 HTTP.APIForService、HTTP.APIForAgent 和 HTTP.ProxyAuth，
两个 profile 都适用。网关同时拒绝 `/v1/n9e` 及其子路径，无论后端是否开启接口；
网页登录、鉴权 UI API、MCP/A2A 和流式响应继续使用应用自身认证。
这些措施用于阻断宿主配置泄漏与内部 API 公开，不提供容器或系统用户隔离。
basic 只禁用 Skill 脚本，脚本通知等其他命令执行能力不属于该沙箱保护范围；
预览管理员仍需可信，不能将实例目录独立等同于宿主机安全隔离。

需要接入现有采集器的开发实例，可在私有实例目录创建权限为 `0600` 的
`collector.json`，内容为 `username`、`password` 两个字符串（各至少 8 字符）。
主机管理员明确允许共享指标写入后，创建 `STATE/shared/prometheus-remote-write.enabled`，
并在保留原数据卷的前提下，为已有共享 Prometheus 重建容器、添加
`--web.enable-remote-write-receiver`。后续 services/refresh 会保留该启动选项；
默认无标记的独立测试登记目录仍保持只读，admin/lifecycle API 继续关闭。
刷新后，该开发实例启用带 BasicAuth 的 APIForAgent，并将 Pushgw 指标转发至共享
Prometheus 的 `/api/v1/write`；内置 TSDB 保持关闭，UI 直接使用已有 shared-prometheus。
公共预览网关继续阻断全部采集接口。采集入口通过限定路径、校验上述凭据的本地
Docker 网桥代理提供；代理读取 manifest 中的 backendPort，刷新后地址保持不变。
APIForService、ProxyAuth 和 Ibex 保持关闭。代理和现有采集器属于外部接入配置，
stop/destroy 前应停止代理并切换或停止采集器；销毁预览不删除共享指标。
删除 collector.json 并刷新可关闭本实例采集入口；stable 实例拒绝该设置。

同一开发实例需要多个独立采集器时，可另外创建权限为 `0600` 的
`collector-additional.json`，内容为最多 16 组 `{"username":"...","password":"..."}`
组成的数组；每个字符串至少 8 字符，账号名必须互不重复，也不能与主账号相同。
该文件要求已有 `collector.json`，仅为各采集器增加独立写入身份，不扩大公网接口。
每个采集器仍需独立注册 Provider 令牌、配置业务组、网段与端口策略；私有代理应
分别校验对应的写入账号与 Provider 凭据。刷新会保留这些账号；关闭采集入口时应
同时移除两个文件并停止各外部采集进程与代理。

### 一台 Categraf 同时采集 SNMP 和 SSH

同一采集节点只需一个进程、一个登记和一个写入账号。模板中心发布的 SNMP 和 Linux SSH
任务通过同一份 HTTP 配置下发。仅在需要不同执行节点或隔离边界时再登记其他采集器。

按上文启用私有写入，设置实例目录下的 `collection.json` 为 `{"enable":true}`，刷新预览。
在「采集管理 → 采集器」登记一次，将 Agent 标识填为 `COLLECTOR_NAME` 的值。
已登记的节点复用原 ID 和令牌，避免丢失已有设备绑定。使用独立的私有 `COLLECTOR_DIR`，
将实例的 `collector.json` 作为 `writer.json`，将登记返回的采集器 ID 和令牌分别填到
`provider.json` 的 `username` 和 `password`。两个文件权限均为 `0600`。

`--test` 先测试 SSH 插件，再用同一进程连接本机模拟的 SNMP 和 SSH 设备，验证两种指标
均已写入测试接收端。测试通过后才替换输出程序。

```bash
python3 scripts/build-collection-categraf.py --source "$CATEGRAF_SOURCE" --output "$COLLECTOR_DIR/categraf" --test
python3 scripts/preview-collection-collector.py --provider "$COLLECTOR_DIR/provider.json" --writer "$COLLECTOR_DIR/writer.json" \
  --endpoint "$COLLECTOR_BRIDGE_URL" config --name "$COLLECTOR_NAME" --output "$COLLECTOR_DIR/conf/config.toml"
python3 scripts/preview-collection-collector.py --provider "$COLLECTOR_DIR/provider.json" --writer "$COLLECTOR_DIR/writer.json" \
  --endpoint "$COLLECTOR_BRIDGE_URL" serve --instance "$PREVIEW_INSTANCE_DIR"
```

在另一个终端用拥有采集器目录的非 root 账号启动 Docker 采集器。
`COLLECTOR_IMAGE` 指向本机可信、含 `/usr/bin/setpriv` 且可运行所构建二进制的 Linux 镜像，
`COLLECTOR_CONTAINER` 为该实例独占的容器名。重建沿用原登记、账号和配置目录。

```bash
image_id=$(docker image inspect --format '{{.Id}}' "$COLLECTOR_IMAGE")
python3 scripts/preview-collection-collector.py --provider "$COLLECTOR_DIR/provider.json" --writer "$COLLECTOR_DIR/writer.json" \
  --endpoint "$COLLECTOR_BRIDGE_URL" start --instance "$PREVIEW_INSTANCE_DIR" --directory "$COLLECTOR_DIR" \
  --container "$COLLECTOR_CONTAINER" --image "$image_id"
pid=$(docker inspect --format '{{.State.Pid}}' "$COLLECTOR_CONTAINER")
grep -E '^(Name|Uid|Gid|CapEff|CapBnd|CapAmb|NoNewPrivs):' "/proc/$pid/status"
```

`start` 只用本地镜像，只读挂载程序和配置，拒绝覆盖同名容器。仅启动阶段的
`setpriv` 使用 SETUID 和 SETPCAP，随后切换到调用者的 UID/GID。
核对 Categraf 的 `CapEff`、`CapBnd`、`CapAmb` 均为 `0000000000002000`
（仅 CAP_NET_RAW），`NoNewPrivs` 为 1。该权限供 ICMP 探测使用。容器采用
`unless-stopped` 重启策略。直接在宿主机运行时仍可执行
`"$COLLECTOR_DIR/categraf" -configs "$COLLECTOR_DIR/conf"`，需由服务管理器授予同等 ICMP 权限。
同一采集器只启动一份。新增设备的下拉选项来自数据库中的已启用登记，
全新数据库需先登记，迁移时保留登记及对应私有凭据。

在不同进程或服务单元里运行私有桥和 Categraf。`COLLECTOR_BRIDGE_URL` 使用采集器可达到的
Docker 网桥私有 IP 和独占端口。配置下发核对 Provider 身份，写入指标和上报心跳核对写入身份。
默认每 10 秒上报一次主机心跳，每 15 秒采集本机 CPU、磁盘、内存、网络、网络连接、进程及系统指标。
生成器保留已有本机输入配置。使用专属配置目录，不要混入其他采集任务。
仅需远程采集时，在 `config`、`serve` 和 `start` 子命令前都加 `--remote-only`，关闭本机指标和心跳，
两种远程协议仍可共用一个采集器。

验收时在「新增采集设备」先选该采集器，分别搜索 SNMP 和 SSH 模板，核对参数及默认端口。
主机列表只出现一个 Agent，采集管理只需一条登记。已绑定设备还要核对样本时间和采集状态。
桥接进程读取当前预览 manifest，所以更换后端端口后仍使用同一采集入口。
停止或销毁预览前先停止该采集器及其桥接进程。


应用二进制放在 run/n9e，网关放在 bin/。toolkits 的 runner.Cwd 使用二进制所在
目录，文件前端从该目录的 pub/ 读取，因此应用位置必须与实例工作目录一致。

临时文件与 sandbox socket 使用 `/tmp/n9ep-<instance-id>` 私有目录，避免长 worktree
路径超出 Unix socket 长度限制。destroy 同时清理该目录。

网关独立会话后台运行，并管理同组 n9e 子进程。关闭终端不影响独立会话，但上级服务停止时可能清理整个控制组。
stop 校验 PID 与 Linux starttime，防止误杀复用 PID；先 SIGTERM 优雅关闭，再按需
强制退出。网关被杀时子进程也会结束。销毁只删除 manager 所属实例数据，不删源码。

### 开机和异常退出恢复

默认状态目录的主机可安装用户级定时器。确保用户已启用 linger、Docker 和预览隧道已设为开机启动。
在仓库根目录执行以下命令，管理脚本升级后也用同一组命令更新主机副本。

```bash
install -d -m 700 ~/.local/lib/n9e-preview ~/.config/systemd/user
install -m 600 scripts/{preview.py,preview_services.py,preview_recover.py} ~/.local/lib/n9e-preview/
install -m 600 scripts/n9e-preview-recover.{service,timer} ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now n9e-preview-recover.timer
```

启动后约 10 秒首次检查，随后每次检查结束约 15 秒再查。恢复程序与管理器共用
`manager.lock`，仅恢复 dev0 到 dev9 中保留 PID 和启动时间但原进程已退出的实例。
复用原有 manifest、二进制、配置和数据库，不触发构建。手动停用请用
`python3 -B scripts/preview.py stop` 或 `destroy`，直接结束进程会触发恢复。
已停止、已销毁、未完成构建及 stable 实例不自动启动。外部采集器、站点代理等由各自服务管理。
检查 `journalctl --user -u n9e-preview-recover.service` 及各实例的 preview.log 定位失败。
停用全机自动恢复用 `systemctl --user disable --now n9e-preview-recover.timer`。
可用 `python3 -B scripts/test_preview_recovery_systemd.py` 做独立临时进程的退出恢复测试。

### 构建和健康检查

源码指纹包含 Git 跟踪文件（包括已跟踪但被 ignore 的 statik）及未跟踪、未 ignore
文件；不包含运行数据和依赖缓存。构建中源码变化会失败，停止编辑后 refresh。
manifest 同时记录 commit、branch、dirty、前端摘要与 build ID。
`/__preview/info` 返回构建身份与健康，不公开凭据、PID 或主机路径。

首次 PG 初始化由当前管理器的 `cmd/preview-db` 完成，开放监听前写入随机 root 密码，
同时写入实例级 `login-check.pending`。网关首次验证登录和鉴权资料成功后删除该标记；失败或
中断时保留，后续启动继续验证。refresh 不重新生成标记、不重置密码。已有旧实例没有
该标记时直接使用健康检查，不强制用初始化密码重新登录。
status 提供 credentialsFile 路径，其中只保存初始化凭据，UI 改密后不会同步更新；
密码仅本机读取。每次启动及状态探测都验证版本、页面、PG 的 root 记录、共享
Prometheus 的 `up{job="prometheus"}` 实际采集值，以及匿名访问
`/api/n9e/self/profile` 返回 401，就绪不依赖用户的当前密码。
准备入口 `.../__preview/ready` 显示版本并清理该域名
旧存储/缓存，再点击登录；miniredis 是进程内的，刷新后旧 Token 可能失效。
Ready 不替代告警业务、真实模型和人工验收。

## 数据保留与旧实例切换

`refresh` 保留 PG database/账号、应用账号与数据；`stop` 也保留这些资源。
`destroy` 先停本实例，核对资源归属，然后删除该实例 database 和角色，再删私有
文件并释放槽位；PG/Prometheus 共享服务、其他环境数据库和共享指标不会被删除。
任一步失败都保留绑定供重试，不能直接删除 worktree 代替资源清理。

旧 SQLite 实例首次 refresh 自动备份并导入到本实例的 PG database。
`sqlite-backup.db`、原 `run/n9e.db` 和旧 `run/data/tsdb` 保留用于恢复，成功后不会
自动合并后续 SQLite 改动。SQLite 的非空表或列若无法对应 PG schema，导入事务
回滚并拒绝启动，不会静默跳过。失败原因记录在私有 `database-bootstrap.log`。
PG 标记 initialized 后，即使数据库丢失也只报错，不会悄悄新建空库。

切换前需保存旧 manifest、二进制及数据备份；恢复旧版本时停止当前实例，使用原
SQLite/TSDB 和对应旧版本管理器重建，不能把 PG 初始化失败当作允许覆盖备份的理由。
PG 初始化阶段发生中断可以直接重试 refresh；成功运行后的 PG 数据应单独备份，
不能用切换前的 SQLite 备份替代当前 PG 数据。

## 前端与完整能力

普通模式默认用固定 Node 24 + pnpm 构建同仓 `frontend/`，复制 `frontend/pub/` 到实例，
记录源码、锁文件、工具链及资源摘要。没有同仓前端的旧分支才使用 committed statik；
构建失败不能退回旧包。详见[前端开发](frontend-development.md)。
外部 UI 联调需先构建，再显式提供产物和 revision：

```bash
python3 -B scripts/preview.py refresh --frontend-dir /absolute/path/to/fe/pub --frontend-ref <commit-or-tag>
```

管理器将产物复制到实例，记录摘要；status 检查源产物是否变化。refresh 保留选择，
恢复 statik 模式需销毁后重新启动。源目录须包含 index.html。

完整能力模式构建 sandbox、QA 代码语料：

```bash
CATEGRAF_REF=<collector-tag> \
  python3 -B scripts/preview.py refresh --profile full
```

QA 前端语料固定来自同仓 `frontend/src/`，不再通过 FE_REF/FE_LOCAL 取外部源码。
显式外部 UI 的产物与同仓 QA 语料需分别记录，不能宣称天然同版。full 设置 RequireIsolation=true，主机
没有隔离能力时拒绝脚本运行，不能降级 unsafe；实际脚本执行仍需专项验证。
切回轻量模式用 `refresh --profile basic`。

## 排障

| 现象 | 处理 |
| --- | --- |
| 槽位耗尽 | list 找停止/失败绑定，在对应 worktree destroy |
| 页面没更新 | 看 build ID/sourceChanged，refresh 后从准备入口打开 |
| 构建失败 | 看 build.log，修复源码/网络/依赖后 refresh，绑定仍保留 |
| 本地通、公网不通 | 查 DNS、Tunnel ingress、用户服务和公网返回的实例身份 |
| 网关退出 | 看 preview.log，排查端口、启动、迁移与健康检查 |
| 登录失败 | 未改密时用该实例 credentialsFile；改密后用新密码重新登录，初始化凭据不会同步更新 |
| verify 失败 | 区分基线、缺失外部服务及新增回归，不能用预览通过替代门禁 |

日志可能包含用户内容或诊断信息，分享前处理敏感内容。归档 hook 应在源码删除前清理，
失败时查日志重试。测试可使用独立 N9E_PREVIEW_STATE，端口仍需避开日常实例。

完整生命周期验证可运行 `python3 -B scripts/preview-smoke.py`。它建立临时 worktree、
独立登记目录、一套临时 PG/Prometheus 和真实双应用实例，检查分库与账号隔离、
共享指标查询与写入拒绝、槽位所有权、源码/前端漂移、刷新、停止、销毁和槽位重用，
最后删除测试实例、共享测试容器和数据卷；不会修改日常预览绑定。此检查包含多次构建，不在每次
make verify 中机械重复。

预览默认开启采集管理。管理员能看到「新增采集设备」和「采集管理」，其他用户分别需要
`/collection/write` 和 `/collection/read` 权限。默认不运行后台采集任务，也不开启 Provider。
首次启动时 Center 检查数据库后生成该实例独有的 `collection-keys.json`，后续刷新复用。
若数据库已有加密数据但缺少密钥，需恢复该实例的原密钥。

开发预览需要运行后台任务时，在实例目录创建权限为 `0600` 的 `collection.json`，
内容为 `{"enable":true}`，然后刷新。已有的 `{"enable":true,"catalogOnly":true}`
继续关闭后台任务及 Provider。需要手动关闭两个入口时，使用 `{"enable":false}` 并刷新。
此设置在后续重启和升级时保留，模板中心仍可访问。删除该覆盖并刷新可恢复默认入口。
实际 Provider 路由还要求上面的 `collector.json`
和采集入口启用，公开网关继续阻断该路由。stable 拒绝此开发覆盖。

销毁前先撤销该实例的采集及探测任务；有配置 API 断连时先在采集器侧停止任务，
不能把删除令牌或销毁实例当作远端任务已停止。完整协议见 [SNMP 接口](api/collection.md)。
