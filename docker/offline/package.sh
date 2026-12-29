#!/bin/bash
# Online build machine only. Start with a fresh output directory and cached images.
set -euo pipefail
cd "$(dirname "$0")/../.."
d=docker/offline
w=${1:?absolute output path}
[[ $w == /* && ! -e $w ]]
b=$w/bundle
mkdir -p "$b/runtime/rpms" "$w/base"
cp "$d/Dockerfile.runtime" "$w/base/Dockerfile"
cat /usr/share/ca-certificates/mozilla/*.crt >"$w/base/ca-certificates.crt"
docker build -t "n9e-offline-runtime:$(git rev-parse --short=8 HEAD)" "$w/base"
bash "$d/build-app.sh" "$w"
bash "$d/images.sh" "$w"
cp "$d"/{compose.yaml,lan.yaml,oidc.yaml,*.service,nginx.conf,prometheus.yml,db-init.sh,install.sh,prepare.sh,manage.sh,upgrade.sh,restore.sh,README.md} "$b/"
if [[ -n ${N9E_OFFLINE_OIDC_ISSUER:-} ]]; then
  printf '%s\n' "$N9E_OFFLINE_OIDC_ISSUER" >"$b/oidc-default"
fi
cd "$b/runtime"
curl -fsSL --retry 3 https://download.docker.com/linux/static/stable/x86_64/docker-29.10.2.tgz -o docker.tgz
curl -fsSL --retry 3 https://github.com/docker/compose/releases/download/v2.40.3/docker-compose-linux-x86_64 -o docker-compose
chmod +x docker-compose
while read -r hash file; do
 if [[ $file == rpms/* ]]; then
  curl -fsSL --retry 3 "https://mirrors.tencent.com/tencentos/4.6/BaseOS/x86_64/os/Packages/${file##*/}" -o "$file"
 fi
done <"$OLDPWD/$d/runtime.sha256"
sha256sum -c "$OLDPWD/$d/runtime.sha256"
cd ..
find . -type f ! -name SHA256SUMS -print0 | LC_ALL=C sort -z | xargs -0 sha256sum > SHA256SUMS
cd ..
tar --owner=0 --group=0 -cf - bundle | gzip -1 >n9e-offline.tar.gz
sha256sum n9e-offline.tar.gz >n9e-offline.tar.gz.sha256
