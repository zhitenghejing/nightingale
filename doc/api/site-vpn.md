# 夜莺站点 OpenVPN 连接服务

夜莺发布包可附带一个独立的 OpenVPN 连接服务镜像。连接服务领取本站配置、维护
VPN 会话，并把公司网关访问的单个 TCP 端口转给夜莺现有 mTLS 入口。
院内页面和告警进程独立于连接状态运行。

## 准备

公司侧先登记 GVA 站点及 VPN 分配。在 GVA 和夜莺按
[站点接入](site-access.md) 配置现有授权同步证书、夜莺 mTLS 服务证书、OIDC 和网关。
网关的夜莺上游使用本站固定隧道地址和隧道服务端口，默认为 8443。公司
网关验证的主机名须在夜莺 mTLS 证书 SAN 中。公司 VPN 放行网关到该地址和端口。
医院侧批准到接入 GVA 的 HTTPS、公司 VPN 端点及统一身份认证服务的出站连接。

以同机 Docker Compose 为例，将夜莺的 `[Center.SiteAccess].Bind` 设为
`:9443`。该端口只通过私有 Compose 网络到达，连接服务默认在容器内将
隧道侧的 8443 透传到 `nightingale:9443`。院内 HTTP 入口沿用既有配置。
`N9E_SITE_VPN_NIGHTINGALE` 可在院方网络环境中指定另一个固定夜莺 mTLS 地址。
夜莺自身继续验证网关客户端证书，TCP 转发保留端到端 TLS。

## 同包安装

制品维护者可在仓库根目录构建站点连接服务镜像，构建环境需提供 Go 和 Docker。

```sh
sh docker/site-vpn/build.sh n9e-site-vpn:local
```

院方使用同一发布包提供的夜莺和站点连接服务镜像，按环境替换域名及镜像名。
这里示例采用 PostgreSQL Compose，并叠加站点连接服务。

```sh
export N9E_SITE_VPN_SITE_ID=01785846-a30a-4a3a-bfed-e81c004899de
export N9E_SITE_VPN_GVA_ORIGIN=https://gva.example.org
export N9E_SITE_VPN_NIGHTINGALE_IMAGE=nightingale:managed-site
export N9E_SITE_VPN_CONNECTOR_IMAGE=n9e-site-vpn:local
docker compose -f docker/compose-postgres/docker-compose.yaml \
  -f docker/site-vpn/compose.yaml up -d
```

`N9E_SITE_VPN_SITE_ID` 使用 GVA 分配的 UUID，与 Nightingale 的
`[Center.SiteAccess].SiteID` 一致。MySQL 环境可以使用 `docker/compose-bridge/docker-compose.yaml` 作为基础文件。
连接服务容器需要 `/dev/net/tun` 和 `NET_ADMIN`，夜莺容器通过一个只读挂载的
本地 Unix 套接字读取状态和提交接入码。默认两个容器使用同一 UID 访问权限为
0600 的套接字。凭证卷单独挂载给连接服务，保留该卷可让容器重建后继续使用原有身份。
控制接口没有 TCP 监听端口。

公司管理员生成本站接入码后，院方管理员登录夜莺院内入口，在「系统配置 →
站点设置 → 远程运维接入」粘贴接入码。连接服务在本地产生密钥，通过 HTTPS
向 GVA 提交 CSR，并校验和保存本站证书。VPN 连接可用时页面显示「VPN 已连接」。
公司侧网关继续通过请求夜莺 mTLS 健康路由确认真正可达，GVA 按既有授权同步与网关
健康状态决定工程师能否进入。证书进入续期窗口后由连接服务自动更新。

## 状态和故障

- 「连接服务不可用」时，检查 Compose 中 `site-vpn` 的运行状态、出站配置及本地套接字。
- 「VPN 连接中」持续出现时，检查医院到公司 VPN 端点的出站方向、防火墙、协议和端口。
- 夜莺显示 VPN 已连接但 GVA 显示站点离线时，检查网关到固定隧道端口的防火墙和夜莺 mTLS。
- 验收时应同时验证院内页面与远程页面，重启连接容器后保留站点身份，断开 VPN 时远程入口暂停，恢复后重新检查健康和授权状态。

## 本地管理接口

使用 Nightingale 原有站点管理员权限，从院内入口调用。远程 Web 网关及夜莺的受控入口
继续使用各自已审核的 API 清单。

| 请求 | 行为 |
|---|---|
| `GET /api/n9e/site-vpn/status` | 返回 `enabled`、`state`，可包含站点 ID、证书到期时间及受控故障码 |
| `POST /api/n9e/site-vpn/pair` | 接收 `{"code":"..."}`，转交专用本地套接字，返回接入状态 |

这两个接口都使用 Nightingale 的 `{"dat": ..., "err": ""}` 响应结构。只返回状态，
站点证书、OpenVPN 配置、续期凭证和私钥由独立连接服务保存。
