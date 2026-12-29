# 夜莺监控 · 单机离线安装手册

**TencentOS Server 4.6　/　x86_64　/　4 核 16 GB**

面向首次安装的独立服务器。目标机无需访问互联网，无需编译源码。准备好离线安装包、同目录校验文件和可信内网访问地址。以下命令均由 root 在 Bash 中执行。

## 01　安装前确认

| 检查项 | 现场要求 |
|---|---|
| 系统 | 标准 TencentOS Server 4.6，systemd、Bash、tar、gzip、coreutils、dnf、rpm 可用。内核支持容器、网桥、cgroup、overlayfs。 |
| 资源 | 4 核 16 GB。建议系统盘可用 20 GB 以上，数据盘可用 60 GB 以上，另留完整备份空间。实际容量按指标量、档案量和保留期调整。 |
| 存储 | 先挂载本地数据盘。程序目录和数据目录均须全新，数据盘应在 Docker 启动前挂载。备份放另一块盘。 |
| 网络 | 默认监听所有 IPv4 网卡的 TCP 17000。仅向可信管理网和采集主机开放。先查端口冲突及 Docker 子网与现场网络冲突。 |
| 时间 | 校准服务器、客户端与监控对象时间，离线环境建议使用内网时间源。 |

```bash
cat /etc/tencentos-release
uname -m
nproc
free -h
df -h / /data
ss -lnt | grep ':17000 ' || true
```

若已经安装 Docker，先确认本机守护进程可用并已设置开机自启。安装程序复用现有 Docker，不替换其配置。已有容器、Kubernetes、Podman 兼容命令或旧版 Docker 时，先在同配置测试机验证。不要在已有同名项目 n9eoffline 上执行新装。

## 02　包内组件

| 服务 | 功能 | 内存上限 |
|---|---|---|
| web | Nginx 1.30.4，默认内网管理入口 | 256 MiB |
| app | 夜莺 Center，含前端、告警、推送及档案处理 | 4608 MiB |
| db | PostgreSQL 17，专用业务用户 | 2304 MiB |
| redis | Redis 7.4，缓存和会话 | 768 MiB |
| prometheus | Prometheus 3.15.1，接收写入并定时抓取 | 4096 MiB |
| collector | Categraf 0.5.15，CPU、内存和系统采集 | 512 MiB |
| site-vpn | OpenVPN 客户端和站点配对，需 Linux TUN | 随主机资源 |

前六项内存上限合计 12.25 GiB，另为 VPN 连接器预留资源。Prometheus 按 30 天和 30 GB 两个条件先到者淘汰旧数据。WAL、压缩和数据库另占空间。应用镜像含 Node 24、LibreOffice、中文字体及 Python 依赖。镜像标签、架构和摘要见 images.txt，源码版本见 VERSION。

## 03　离线安装

将 n9e-offline.tar.gz、n9e-offline.tar.gz.sha256 复制到目标机 /root。先对照交付记录核验摘要，再解压到新目录。安装无需联网下载组件。需要 OIDC 登录时，须允许应用访问签发服务。

```bash
cd /root
sha256sum -c n9e-offline.tar.gz.sha256
mkdir -m 700 /opt/nightingale
tar --no-same-owner --same-permissions -xzf n9e-offline.tar.gz -C /opt/nightingale --strip-components=1
cd /opt/nightingale
bash install.sh
```

需要指定数据路径和内网地址时，将最后一条命令换成下例。地址必须已配置在本机网卡上，目录由安装程序创建。

```bash
bash install.sh /data/nightingale 192.168.10.20
```

### OIDC 出站网络

新装优先使用第三个参数，其次读取随包的 `oidc-default`。通用包没有此文件时保持隔离。WH 1.3-r2 默认使用 `https://auth.zhiteng.net/realms/gva`。仅为 app 创建独立网桥 `n9e-oidc-egress`，不增加对外监听端口。网桥能访问宿主机转发策略允许的目标，若只允许访问签发服务，须在现场限制出口。启动前检查同名网络和子网冲突。

| 新装需求 | 第三个参数 |
|---|---|
| 保持 app 隔离，跳过检查 | `off` |
| WH 主站 | `https://auth.zhiteng.net/realms/gva` |
| 另一生产签发地址 | `https://auth.ztservice.cn:2443/realms/gva` |

例如，完全离线的新站可执行 `bash install.sh /data/nightingale 192.168.10.20 off`。打包时可用 `N9E_OFFLINE_OIDC_ISSUER` 指定上述默认值。新装将选择写入 `.env` 的 `OFFLINE_OIDC_ISSUER`，旧实例未设置时保留原有网络。后续请用 `manage.sh` 管理服务，它会按配置加载 `oidc.yaml`。单独使用基础 compose.yaml 重建 app 会丢失出口。

安装后会从 app 内校验 HTTPS 发现文档、issuer 和同源 JWKS 公钥。失败会显示警告，保留基础监控。先核对 DNS、网关、端口及证书，再执行 `bash manage.sh oidc-check`。断网安装后可在网络恢复时复查。此检查不写入登录配置，仍需在单点登录管理中填写匹配的签发地址和本站客户端凭据，完成浏览器登录验收。

安装程序先验证内部 SHA-256 清单。未安装 Docker 时，使用包内静态 Docker 29.10.2 和 n9e-engine.service。缺少 ip 或 iptables 时，使用系统自带腾讯公钥核验随包 RPM，仅从本地安装。Compose 2.40.3 直接从 runtime 调用，无需单独安装插件。

随后载入七个镜像，生成随机凭据，初始化数据库，建立 Prometheus 数据源，启动服务并检查采集。首次启动请耐心等待。看到“基础监控安装验证完成”后核对 OIDC 检查结果。已经初始化的实例再次执行 install.sh 会复用配置和密码，日常启动请使用 manage.sh。

## 04　登录与现场验收

```bash
cd /opt/nightingale
bash manage.sh status
bash manage.sh check
cat /data/nightingale/initial-root
```

1. 在内网浏览器打开 http://服务器IP:17000 ，使用 root 和上述初始密码登录。立即修改密码，保存至现场密码库，移除初始密码文件。安装目录 .env 和数据目录 config 包含敏感信息，不要公开。
2. 确认 Prometheus 数据源可用。查询 up{job="nightingale"}，应为 1。查询 cpu_usage_idle，应出现 offline-center 的新样本。
3. 在测试业务组创建一条仅用于验收的告警规则，绑定测试接收端，验证触发、恢复和历史记录。不要连接真实通知渠道。
4. 上传一份无敏感信息的中文档案，导出 PDF，检查中文字体与分页。重启服务后确认对象和历史记录仍存在。
5. 在维护窗口重启整机，复查数据盘挂载、各项服务、登录及最新样本。记录用户验收人员和时间。

### OpenVPN 客户端首次接入

- 安装包自带 OpenVPN 客户端。主机提供 `/dev/net/tun` 时，安装程序默认启动连接服务并检查控制套接字。全新安装须通过「已启用、未配对」检查，随后可在页面直接填写接入码。升级和重启保留已有配对及开关状态。缺少设备时跳过 VPN，启用 TUN 后运行 `bash manage.sh start`。无需另装宿主机 OpenVPN。
- 在安装目录运行 `bash manage.sh vpn-check`。首次正常输出为 `enabled=True, state=unpaired`。若失败，运行 `bash manage.sh logs site-vpn`，检查共享目录 `vpn-run` 的属主和权限（0:1000、0750），两端使用共享 SELinux 标签。连接器独占的 `vpn-state` 含私钥，随数据目录加密保管。
- 通过受信任的内网或 HTTPS 管理入口，以本地管理员身份进入「系统配置 → 站点设置 → OpenVPN 客户端」。粘贴可信中控签发的自动接入码，点击「保存并连接」，核对站点后点击「测试连接」，确认握手及隧道 IP。请勿把接入码写入日志、截图或工单。
- 已连接的纯 VPN 站点可直接粘贴新码升级。请在中控「客户与站点 → 客户站点」获取自动接入码，连接器从码中读取中控地址。普通包自动连接内部受控入口 `app:9443`，中控提供 VPN 网桥时自动使用本站隧道路由，无需修改 `.env` 或手工转发。终端 DNS 和 CA 信任仍由院方管理。
- 连接器需能访问 GVA 和指定 VPN 服务端。配对后自动续期，停用保留配对。删除连接会清除本地配对。需要锁定中控地址时可在安装目录的 .env 指定 `N9E_SITE_VPN_GVA_ORIGIN` 后执行 `bash manage.sh start`。旧版手工配置的站点升级时须保留相同地址和状态目录。自动接入站点会领取业务证书和远程网关配置。接入码不会配置单点登录。需要网页登录时，在「单点登录管理」的 OIDC 配置中填写与本站匹配的 HTTPS 签发者 `SsoAddr`。院内客户端使用 `ClientId`、`ClientSecret` 和以 `/callback` 结尾的 `RedirectURL`。建议使用 HTTPS。可信内网也可使用 `http://私有IPv4地址:17000/callback`，须与 Keycloak 登记的地址一致，并从相同的内网入口登录。远程客户端使用独立的 `RemoteClientId`、`RemoteClientSecret`，在同一签发方登记 `{remoteOrigin}/site/v17/callback`。两组参数都写在 TOML 的 `[Attributes]` 之前。只提供院内凭据时远程登录保持关闭。未启用匹配的 OIDC 时远程网页登录被拒绝，本地登录和授权同步不受影响。夜莺完成授权同步后，在本页「致慧云端接入」中显示状态。远程权限仍由中控授权及本站权限共同决定。
- 客户端证书、夜莺 HTTPS 证书和 VPN 证书由连接器在本地生成独立密钥并自动续签。连接器只将业务凭证经私有控制套接字提供给夜莺。不要把 `vpn-run` 或 `vpn-state` 共享给其他容器。请把备份保存在加密的受限目录中，安装脚本不会自动加密备份。

全新安装默认启用托管接入。自动配对需保留空的 `SiteID`。旧版升级保留原配置，如原来设置了 `[Center.SiteAccess]` 的 `Enable = false`，需改为 `true` 才能启用托管接入。已指定站点 ID 的静态配置优先，配置异常时不会切换到其他站点。请将数据目录中的 `data/collection-keys.json` 与数据库一起备份，已有加密采集数据时必须沿用原密钥。

### 可选的院内统一登录代理

若院内终端不能访问互联网，但站点连接器可以访问中控和 VPN，可启用专用 TLS 代理。安装后将下列示例值替换为获准使用的中控地址、Keycloak 发行者、两个固定上游和本机专用内网 IPv4 地址，逐项加入安装目录中的 `.env`，保留已有配置。无需填写 OIDC 密钥、用户密码、接入码或证书私钥。

```bash
N9E_SITE_VPN_GVA_ORIGIN=https://gva.example.test
N9E_SITE_VPN_CONTROL_TARGET=10.10.12.1:30445
N9E_SITE_VPN_SSO_ISSUER=https://auth.example.test/realms/gva-local
N9E_SITE_VPN_SSO_TARGET=10.10.12.1:30446
N9E_SITE_VPN_LAN_IP=192.168.0.30
```

1. 运行 `bash manage.sh start`。仅在设置 `N9E_SITE_VPN_LAN_IP` 且主机支持 TUN 时加载 `lan.yaml`。确保现场防火墙仅允许授权院内终端访问该内网 IP 的 TCP 443。默认部署不发布这个端口，院方无需开放公网入站。
2. 在院内 DNS 将站点 HTTPS 域名和统一登录域名解析到该 IP。固定的 Keycloak TLS 目标只可服务于已核准的统一登录域名。连接器透传 TLS，保留原域名和浏览器证书验证。不要把上游指回院内代理，也不要直接发布容器内部的 9443 和 17443。
3. 站点完成配对后，院方 IT 可在页面展开「院内 HTTPS 信任配置」，下载本站公开根证书。通过其他可信渠道与中控管理员核对 SHA-256，仅在有需要的组织受管终端信任本站公开 CA。浏览器还需信任 Keycloak 的 HTTPS 证书。常规自动续期保留本站根证书。五年根证书到期前最后 90 天内，用新接入码配对以更新根证书。根到期后仍可从本地管理员入口配对恢复。换机或重新配对后重新核对指纹。
4. 使用无法上网的终端验证院内统一登录和未授权账号拒绝，再验证授权人员可从中控进入夜莺。若外部认证不可达，使用原院内地址 `/login?admin` 和本地管理员账号处理。VPN 握手通过和 TLS 代理监听不能替代现场 DNS、路由与证书验证。

## 05　日常运维与采集接入

下列命令均在 /opt/nightingale 执行。修改配置前先做备份。进入服务日志时避免将敏感内容发到外部。

```bash
bash manage.sh status
bash manage.sh logs app
bash manage.sh logs collector
bash manage.sh restart
bash manage.sh check
```

临时停机执行 bash manage.sh stop，恢复执行 bash manage.sh start。长期下线可用 bash manage.sh down 移除本项目容器和网络，保留数据与镜像。不要清理共享 Docker 数据。静态引擎需定期从可信环境准备新版本，在停机窗口离线升级。

**数据布局**　默认 /data/nightingale 下，pg 保存业务数据库，redis 保存缓存，prom 保存时序数据，data 保存档案和知识资料，skill 与 code 保存运行文件，logs 保存应用文件日志。容器标准输出每个服务最多轮转 3 份，每份 20 MB。

**接入其他主机**　应用镜像内置 Linux amd64 和 arm64 采集包。可通过平台采集端安装页面获取，也可将随交付的 amd64 压缩包复制到另一台 x86_64 Linux 机器，解压后进入目录。先在 conf/config.toml 设置唯一 hostname 和以下参数。

| 配置项 | 设置值 |
|---|---|
| writers 的 url | http://服务器IP:17000/prometheus/v1/write |
| heartbeat | enable 设为 true，url 设为 http://服务器IP:17000/v1/n9e/heartbeat |
| 两处 basic_auth_user、basic_auth_pass | 用户 collector，密码从服务端 config/collector.toml 安全提取 |
| ibex | 远程任务端口未发布，外部采集机设置 enable 为 false |

运行 ./categraf --configs ./conf，核对主机心跳与新指标后再按现场规范托管为服务。不要把服务器的数据库配置复制到采集机。容器自带采集器只读取 /proc、/sys 部分主机数据，文件系统、网卡等指标需按实际采集范围单独核实。

**网络边界**　默认入口为 HTTP。跨不可信链路前先在内网网关终止 HTTPS，并限制访问源。后端网络默认隔离，不能直接访问其他网段。需要访问内网数据源、邮件、Webhook 或模型时，须为 app 规划受限出口并核验网络策略。外部模型、客户证书、GVA 中控、OIDC、VPN 服务端、远程桌面网关、第三方通知及独立移动客户端不随本单机包交付。本包关闭 Skill 脚本执行和 Ibex 远程任务，后者启动时要求默认路由。应用仍会检查 GitHub 版本，断网时日志中的 get github version fail 不影响核心监控。

## 06　备份、恢复与升级

**冷备份会暂停服务。** 确认备份盘已挂载，预留至少一个完整数据目录的空间，备份路径不能在数据目录内。脚本停止全部服务，归档配置及数据，生成校验文件并重新启动。备份包含凭据，须加密保管。

```bash
cd /opt/nightingale
bash manage.sh backup /backup/n9e-01.tar.gz
sha256sum -c /backup/n9e-01.tar.gz.sha256
bash manage.sh check
```

**同版本恢复**　只恢复来源可信的本机备份。目标须有同版本 Docker 环境和已导入的七个镜像。将备份和校验文件放回原绝对路径。停止旧实例并执行 down，保留原安装目录和数据目录的独立副本。恢复时原数据路径必须不存在。另解压同版本安装包到全新目录，不执行新装初始化。

```bash
cd /opt/nightingale-restore
sha256sum -c SHA256SUMS
bash restore.sh /backup/n9e-01.tar.gz
bash manage.sh check
```

**升级与回滚**　仅适用于数据目录结构兼容、数据库主版本相同、已有升级说明的新包。先在隔离机试恢复。新包解压到另一目录后，在新目录执行 bash upgrade.sh /opt/nightingale /backup/before-upgrade.tar.gz。升级会冷备份、下线旧容器、沿用旧配置并加载新镜像。不要跨数据库大版本直接替换镜像。若失败，停止新实例，保留故障现场，使用旧安装包和升级前备份按上述恢复流程回滚。备份之后的新写入需另行处理。

## 07　故障定位

| 现象 | 优先处理 |
|---|---|
| 摘要不一致 | 停止安装，从交付介质重新复制并校验。 |
| Docker 无法启动 | 查看 journalctl -u n9e-engine -n 100，核对内核、磁盘、网桥、iptables、已有服务和防火墙策略。 |
| RPM 校验失败 | 确认系统为腾讯 4.6 且存在官方密钥，禁止跳过签名校验。 |
| 端口占用或无法访问 | 查 ss -lnt、绑定地址、路由和访问控制，确认 17000 未占用。不要关闭整机防火墙或 SELinux。 |
| 初始化中断 | 保留 .env 和数据，核查 db、app 日志。非空库会拒绝重复初始化，不要手工创建初始化标记。全新空业务可另选新目录重新安装。 |
| 无指标 | 核查 collector、app 和 prometheus 日志，核对时间、认证和磁盘。首次启动等待两分钟后复查。 |
| 频繁重启 | 查看内存、磁盘与容器退出状态。降低采集频率或缩短保留时间，避免并行批量导出。 |

安装包提供单机能力，不提供高可用。离线更新时保留原始介质、版本清单和至少一份已演练的异机备份。
