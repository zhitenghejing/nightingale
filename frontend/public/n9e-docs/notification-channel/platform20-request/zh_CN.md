# 2.0平台推送

在 GVA「报警消息 → 夜莺接入」选择发送站点，复制 Webhook 地址和上报密钥。令牌框只填密钥，去掉开头的 `Bearer `。

- VPN 隧道使用 HTTP，例如 `http://10.10.12.1:9444/api/site-control/alerts/ingest`。请填写中控的隧道网关地址。VPN 断开时发送失败。已保存的同一 VPN 网关 HTTPS 地址也会通过隧道内的 HTTP 发送。
- 公网使用 HTTPS，例如 `https://gva.example.com/api/site-control/alerts/ingest`。

保存并启用媒介后，在通知规则中选择「2.0平台推送」。媒介只发送 1、2 级故障和恢复事件。告警规则开启恢复通知后，GVA 会把对应的恢复合并到原故障记录。GVA 根据站点令牌确认客户归属。
