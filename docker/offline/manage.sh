#!/bin/bash
set -euo pipefail
umask 077
cd "$(dirname "$0")"
export PATH=/opt/n9e-engine/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
unset DOCKER_HOST DOCKER_CONTEXT OFFLINE_OIDC_ISSUER
source .env
# Keep monitoring available on machines without TUN. Re-run start after
# enabling the device. The app accesses only the shared control directory.
vpn_profile=()
if [[ -c /dev/net/tun ]]; then
 vpn_profile=(--profile vpn)
 if [[ -n ${N9E_SITE_VPN_LAN_IP:-} ]]; then
   vpn_profile+=(-f lan.yaml)
 fi
fi
compose_files=(-f compose.yaml)
case "${OFFLINE_OIDC_ISSUER:-off}" in
  off) ;;
  https://auth.zhiteng.net/realms/gva|https://auth.ztservice.cn:2443/realms/gva)
    compose_files+=(-f oidc.yaml) ;;
  *) echo '请核对 .env 的 OFFLINE_OIDC_ISSUER' >&2; exit 1 ;;
esac
dc(){ ./runtime/docker-compose -p n9eoffline "${compose_files[@]}" "${vpn_profile[@]}" "$@"; }
oidc_check(){
  if [[ ${OFFLINE_OIDC_ISSUER:-off} == off ]]; then
    echo 'OIDC 出口未启用，跳过连通性检查'
    return 0
  fi
  dc exec -T app python3 - "$OFFLINE_OIDC_ISSUER" <<'CHECK'
import sys
from urllib.parse import urlsplit
import requests

issuer = sys.argv[1]
def fetch(url, stage):
    try:
        response = requests.get(url, timeout=(5, 8), allow_redirects=False)
        if response.status_code != 200:
            sys.exit(f"OIDC {stage} HTTP {response.status_code}")
        payload = response.json()
        if not isinstance(payload, dict):
            raise ValueError
        return payload
    except requests.RequestException as err:
        sys.exit(f"OIDC {stage} {type(err).__name__}，请检查 app 的 DNS、出站路由和 TLS 证书")
    except ValueError:
        sys.exit(f"OIDC {stage} 响应格式错误")

doc = fetch(issuer + "/.well-known/openid-configuration", "discovery")
if doc.get("issuer") != issuer:
    sys.exit("OIDC issuer 与指定地址不匹配")
jwks = doc.get("jwks_uri")
if not isinstance(jwks, str) or urlsplit(jwks)[:2] != urlsplit(issuer)[:2]:
    sys.exit("OIDC jwks_uri 缺失或不同源")
keys = fetch(jwks, "JWKS").get("keys")
if not isinstance(keys, list) or not keys:
    sys.exit("OIDC JWKS 无签名公钥")
print("OIDC discovery / issuer / JWKS OK", issuer)
CHECK
}
vpn_check(){
 [[ -c /dev/net/tun ]] || { echo '缺少 /dev/net/tun，启用 TUN 后执行 bash manage.sh start'; return 1; }
 dc ps -a site-vpn
 dc exec -T app python3 - "${1:-existing}" <<'CHECK'
import json, os, subprocess, sys
socket = os.environ.get('N9E_SITE_VPN_SOCKET')
if not socket:
    sys.exit('请检查 app 的 N9E_SITE_VPN_SOCKET 配置')
if not os.path.exists(socket):
    sys.exit('未找到控制套接字，请检查 site-vpn 日志及两个容器的 vpn-run 挂载和访问权限')
try:
    output = subprocess.check_output(['curl', '--noproxy', '*', '--max-time', '5', '-fsS',
                                      '--unix-socket', socket, 'http://connector/status'])
    status = json.loads(output)['status']
    if not status.get('configured') or not status.get('state') or status['state'] == 'unavailable':
        sys.exit('连接服务状态异常')
    if sys.argv[1] == 'fresh' and (status.get('enabled') is not True or status['state'] != 'unpaired'):
        sys.exit('首次安装的 OpenVPN 客户端应已启用并处于未配对状态，请检查 vpn-state')
    print('site-vpn OK, enabled=%s, state=%s' % (status['enabled'], status['state']))
    access = status.get('siteAccess')
    if not access and status['state'] == 'connected':
        print('仅 VPN 已连接，业务尚未配对。请在夜莺站点设置中粘贴新的自动接入码。')
    if access:
        print('Managed site credentials installed, LAN TLS relay=%s. Check sync in Nightingale.' % access['proxy'])
except (subprocess.CalledProcessError, ValueError, KeyError):
    sys.exit('连接服务异常，请检查 site-vpn 容器、共享目录权限和 SELinux 标签')
CHECK
}
start(){
 test -f "$DATA/.initialized" || { echo '未完成初始化'; exit 1; }
 mkdir -p "$DATA/vpn-state" "$DATA/vpn-run"
 docker run --pull never --rm --network none -v "$DATA/vpn-state:/state:Z" -v "$DATA/vpn-run:/control:z" \
   --entrypoint sh "local/n9e-pg:$BUILD" -ec '
     chown 0:0 /state; chmod 700 /state
     chown 0:1000 /control; chmod 750 /control'
 dc up -d --wait --wait-timeout 240 --pull never
 if [[ -c /dev/net/tun ]]; then
   vpn_check "${1:-existing}" || { echo 'VPN 检查失败，请执行 bash manage.sh logs site-vpn'; return 1; }
 else
   echo '缺少 /dev/net/tun，已跳过 VPN。启用 TUN 后执行 bash manage.sh start'
 fi
}
check(){
 dc ps
 dc exec -T web wget -qO- http://127.0.0.1:8080/api/n9e/version | grep "$BUILD"
 dc exec -T db psql -U postgres -d n9e -Atc "select count(*) from users where username='root' and length(password)>31" | grep -qx 1
 dc exec -T app python3 - <<'PY'
import requests,time
for attempt in range(24):
    v=requests.get('http://prometheus:9090/api/v1/query',params={'query':'up{job="nightingale"}'},timeout=4).json()
    cpu=requests.get('http://prometheus:9090/api/v1/query',params={'query':'cpu_usage_idle'},timeout=4).json()
    if any(x['value'][1]=='1' for x in v['data']['result']) and cpu['data']['result']:
        print('Prometheus scrape and Categraf samples OK')
        break
    time.sleep(5)
else: raise SystemExit('check prometheus and collector logs')
PY
}
case ${1:-status} in
 init)
  mode=existing
  if [[ ! -f $DATA/.initialized ]]; then
    mode=fresh
    docker run --pull never --rm --network none -v "$DATA:/target:Z" --entrypoint sh "local/n9e-pg:$BUILD" -ec '
      cd /target; mkdir -p prom data logs skill code
      chown 65534:65534 prom; chown 1000:1000 data logs skill code'
    dc up -d --wait --wait-timeout 180 --pull never db redis prometheus
    printf '%s %s\n' "$PG_APP" "$(cat "$DATA/initial-root")" | dc run --rm -T --no-deps app /app/initialize
    touch "$DATA/.initialized"
  fi
  start "$mode"
  check ;;
 start) start ;;
 stop) dc stop -t 90 ;;
 restart) dc stop -t 90; start ;;
 status) dc ps -a ;;
 check) check ;;
 vpn-check) vpn_check ;;
 oidc-check) oidc_check ;;
 logs) shift; dc logs --tail 100 "$@" ;;
 backup)
  dest=${2:?需要备份文件绝对路径}
  [[ $dest == /* && $dest != "$DATA"/* && ! -e $dest ]] || exit 1
  dc stop -t 120
  trap 'start' EXIT
  tar --numeric-owner -czf "$dest.part" .env VERSION compose.yaml nginx.conf prometheus.yml db-init.sh -C / "${DATA#/}"
  gzip -t "$dest.part"
  mv "$dest.part" "$dest"
  sha256sum "$dest" > "$dest.sha256" ;;
 down) dc down -t 90 ;;
 *) echo 'start stop restart status logs check vpn-check oidc-check backup down'; exit 2 ;;
esac
