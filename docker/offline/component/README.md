# RC1 标准组件发行候选 · H109

**仅限隔离验证，无签批禁止执行。** 本发行工具仅面向独占的 TencentOS 4.6 x86_64 主机，Python 3.11+、OpenSSL、Bash、RPM、dnf、systemd、GNU tar、TUN、独立挂载的 /data、原标准 Docker 29.10.2 与 Compose 2.40.3。首次安装沿用原引擎和 RPM 依赖检查。未提供生产授权、公钥、证书、站点身份或业务数据。

## 三个版本

VERSION 为发行工具提交。release.json 分列应用 80972cfe 与连接器 978f2763 的完整提交，images.json 列出旧连接器及七个目标镜像的标签、OCI 顶层摘要和 linux/amd64 配置摘要。images.txt 只列目标七项。原六镜像及原标签不动，Compose 只将 site-vpn 指向独立新标签，BUILD 仍表示应用版本。管理校验要求接口精确返回应用完整提交，连接器按实物及运行镜像校验。旧的统一别名整包不可用。禁止覆盖已有标签、重打标签、跳过校验或从包内清单自行批准。

## 无副作用的复核

先独立核对发布摘要和来源，再在未装机的解包目录运行 /usr/bin/python3 -IB release.py audit。此命令只检查内容完整性和组件契约，不访问引擎，不代表批准。主机准入另有 preflight 和 execute，两种命令均须外部授权。未签批请止于 audit 和合成复跑。禁止在工作机上调用真实执行入口。

## 签批与前提

签批管理员从独立可信渠道核定原件、目标机器和恢复证据。先在可信工具侧用独立签名核对完整压缩包，再解包到全新 root 独占目录。不得先运行待验证包内脚本。服务器上固定 /etc/n9e-rc1/approver.pem 为独立预置信任锚，使用 OpenSSL dgst SHA-256 分离签名。release.json 和对应动作名的 JSON 原始字节由签批方分别签署，同目录同名 .sig，禁止重复键。该目录、程序、归档及上级路径均须 root 控制，无软链接、组写或其他人写权限。归档放在 /var/lib/n9e-rc1/rc1.tar.gz，签批目录在包外。

- 发行签批精确包含独立审核后的发行元数据全部字段，另加 scope=N9E-RC1-40 和 manifest 为展开清单 SHA256SUMS 的 SHA-256。不得由部署程序补值。
- 动作签批精确字段为 action、scope、manifest、archive、machine、root、until、baseline、backup。scope 与 manifest 同上，archive 为完整压缩包 SHA-256。machine 为 DMI product_uuid 标准小写去首尾空白后 ASCII 的 SHA-256。root 固定 /opt/nightingale。until 为 UTC Unix 到期秒整数。action 为 install、restore、apply 或 rollback。相同票据只消费一次。签批方应设置短窗口，独占维护期间禁止其他写入或配对。不可删除消费记录重试。
- 新装和空卷恢复 baseline 为 empty。组件更新或回退可先由管理员签仅观察票，baseline 为 observe。preflight 校验并返回本机绑定摘要后以 REQUIRES_BOUND_TICKET 拒绝，不能用于 execute。独立复核后重新签精确绑定的动作票。摘要绑定旧标准清单、六容器及挂载与重启次数、配置指纹和连接器容器 ID。任何差异重审。
- install 的 backup 为 none。其他动作绑定独立保全并经验证的未配对冷备 SHA-256。指定 /var/lib/n9e-rc1/before.tar.gz 及同路径 .sha256，校验行中须为该绝对路径，文件仅 root 可读。明文仅在专属加密或禁交换内存介质受控提供。不可把组件工具的程序副本充当业务冷备。组件切换不还原数据，不承诺全库增量回退。
- 本版只允许标准 DATA=/data/nightingale、LISTEN=127.0.0.1、原六行 .env、七服务、标准挂载、无已配对或残余身份。要求原运行环境无其他容器，无共享操作，无并行管理任务，TUN 可用。已配对、接口异常、停用、状态文件残留、额外配置或运行漂移均 HOLD。没有符合要求的备份或独立签批时不进入写阶段。

## 受控执行契约

仅供另行签批后在目标隔离环境使用。固定入口为 /usr/bin/python3 -IB release.py preflight 加单个动作名。预检不导入、不落盘、不停服。只有获准且预检结果为 PREFLIGHT_ONLY，才可在同一路径将 preflight 改为 execute，程序重新核对。执行失败停止，不自动重试。不要直接执行 steps.json 里的片段。

1. install 在全新 /opt/nightingale 运行，数据目标和引擎冲突均拒绝，保留 SHA、RPM、图纸、数据库初始化、采集与 VPN 检查。install.sh 无参数指向相同门禁。默认仅本机回环。
2. apply 在独立 /opt/n9e-h109-candidate 运行。原目录仍为 /opt/nightingale。签批前须证明备份可恢复及配对入口已隔离。执行阶段在 /opt/n9e-h109-before 单独保全原程序和清单，不复制运行配置或业务数据。只导入固定单镜像归档，若标签已精确匹配则不导入。只正常停原连接器，不强制结束。停后再验空身份、配置和原六服务。逐文件持久替换发行元数据、管理工具和离线归档，保持 .env、原六服务挂载文件、数据库和业务目录不动。仅 Compose up --no-deps --no-build --pull never 重建 site-vpn。验证原六服务未变和新连接器仍未配对。除新容器自身的 unless-stopped 策略外，后续管理启动也读取更新后的 compose.yaml。
3. rollback 须从独立候选目录单独签批。允许识别新旧已知文件组合和停在中间的专属服务，未知文件、身份变化、原六服务或配置变化即停。使用原保全文件和原镜像，仅恢复连接器及程序元数据，不覆盖新写入、不自动回退、不删镜像。若已有配对，严禁退回拒绝新 issuer 的旧版，保全最新状态，由负责人评估前向修复。请求结果不明、缺少保全或残留套接字时先人工核实。
4. 管理使用 bash manage.sh 加 status、start、stop、restart、check、vpn-check 或 backup /var/lib/n9e-rc1/before.tar.gz。备份目标须独立空闲。备份仍沿用旧版冷停和退出复服，仅限未配对；不用于维持全量升级停写。check-draw.sh 只检查已加载镜像及渲染，禁止 --load。旧 upgrade.sh 和直接 prepare.sh 均拒绝。管理动作与组件切换分开，组件切换不会调用全栈停启。
5. restore 仅在新解包 /opt/nightingale 及独立空数据目标执行。签批备份的 VERSION、Compose 和静态文件须与本发行一致，拒绝跨版、链接、路径越界和配对残留。restore.sh 无参数指向同一门禁。恢复后保留实际服务与应用检查。原 80972cfe 备份只可用原版独立恢复，不能喂给新版 restore。配对后的备份恢复不在此次未配对专用工具范围内。

## 实机待验

真实安装、停启、图纸、七服务健康、业务数据、重启后双版本核对、模拟故障恢复和同版空卷恢复均待独立隔离验收。验收前不配对。任何一步超时须先查明实际状态。拒绝自动回滚、容器清理、重置身份和跨机复用票据。无正式签名与实机验证前禁止投入使用。
