#!/bin/bash
set -euo pipefail
umask 077
cd "$(dirname "$0")"
data=${1:-/data/nightingale}
listen=${2:-0.0.0.0}
issuer=${3:-}
if [[ -z $issuer && -f oidc-default ]]; then
  issuer=$(cat oidc-default)
fi
issuer=${issuer:-off}
case "$issuer" in
  off|https://auth.zhiteng.net/realms/gva|https://auth.ztservice.cn:2443/realms/gva) ;;
  *) echo 'OIDC 参数无效，请填写 off 或安装手册中的完整签发地址' >&2; exit 1 ;;
esac
[[ $data =~ ^/[a-zA-Z0-9_/-]+$ && $listen =~ ^[0-9.]+$ && ! -e "$data" && ! -e .env ]] || { echo '需要全新数据目录及空配置'; exit 1; }
mkdir -m700 -p "$data/config"
chmod 700 "$data"
secret(){ od -An -N"$1" -tx1 /dev/urandom | tr -d ' \n'; }
app=$(secret 24)
agent=$(secret 24)
redis=$(secret 24)
cat >.env <<ENV
DATA=$data
BUILD=$(head -c8 VERSION)
LISTEN=$listen
OFFLINE_OIDC_ISSUER=$issuer
PG_ADMIN=$(secret 24)
PG_APP=$app
REDIS_PASS=$redis
ENV
secret 12 >"$data/initial-root"
echo >>"$data/initial-root"
sed -e 's/^IP = ""/IP = "127.0.0.1"/;/^\[Ibex\]/,/^\[Center.Collection\]/s/^Enable = true/Enable = false/' \
 -e '/^\[Center.Collection\]/,/^\[/s|^KeyFile = .*|KeyFile = "data/collection-keys.json"|' \
 -e 's/^PProf = true/PProf = false/' \
 -e 's/^# \[HTTP.APIForAgent.BasicAuth\]/[HTTP.APIForAgent.BasicAuth]/' \
 -e "s/^# user001 = .*/collector = \"$agent\"/" -e '/^user001 = /d' \
 -e 's/^DBType = .*/DBType = "postgres"/' \
 -e "s/^DSN = .*/DSN = \"host=db port=5432 user=n9e dbname=n9e password=$app sslmode=disable\"/" \
 -e 's/^MaxOpenConns = .*/MaxOpenConns = 50/;s/^MaxIdleConns = .*/MaxIdleConns = 10/' \
 -e 's/^Address = "127.0.0.1:6379"/Address = "redis:6379"/;s/^RedisType = .*/RedisType = "standalone"/' \
 -e "s/^# Password = \"\"/Password = \"$redis\"/" \
 -e '/^\[EmbeddedTSDB\]/,/^\[Pushgw\]/s/^Enable = true/Enable = false/' \
 -e 's/^PromQuerier = true/PromQuerier = false/;s/^AlertDetail = true/AlertDetail = false/' \
 -e 's/^# \[\[Pushgw.Writers\]\]/[[Pushgw.Writers]]/;s|^# Url = "http://127.0.0.1:9090/api/v1/write"|Url = "http://prometheus:9090/api/v1/write"|' \
 config.template >"$data/config/config.toml"
cat >>"$data/config/config.toml" <<'TOML'

[Center.Sandbox]
Disabled = true
RequireIsolation = true
DataDir = "data/sandbox"

[Center.Archives]
DataDir = "data/archives"
NodePath = "/usr/local/bin/node"
LibreOfficePath = "/usr/bin/soffice"
ExportTimeoutSeconds = 180
TOML
sed -e 's/nightingale:17000/app:17000/g;s/^hostname = .*/hostname = "offline-center"/' \
 -e 's/basic_auth_user = ""/basic_auth_user = "collector"/' \
 -e "s/basic_auth_pass = \"\"/basic_auth_pass = \"$agent\"/" \
 -e '/^\[ibex\]/,$d' collector.template >"$data/config/collector.toml"
printf 'requirepass %s\nappendonly yes\nmaxmemory 384mb\nmaxmemory-policy noeviction\n' "$redis" >"$data/config/redis.conf"
chmod 444 "$data"/config/*
