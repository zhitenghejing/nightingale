#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
export PATH=/opt/n9e-engine/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
unset DOCKER_HOST DOCKER_CONTEXT
[[ $(id -u) == 0 && $(uname -m) == x86_64 ]] || { echo '请在 x86_64 服务器以 root 运行'; exit 1; }
sha256sum -c SHA256SUMS
if ! command -v docker >/dev/null; then
  [[ ! -e /var/run/docker.sock && ! -e /etc/systemd/system/n9e-engine.service ]] || { echo '已有 Docker，请检查服务'; exit 1; }
  if ! command -v iptables >/dev/null || ! command -v ip >/dev/null; then
    rpm --import /etc/pki/rpm-gpg/RPM-GPG-KEY-TencentOS-4
    rpm -K runtime/rpms/*.rpm
    dnf -y --disablerepo='*' --setopt=localpkg_gpgcheck=1 --setopt=install_weak_deps=False install runtime/rpms/*.rpm
  fi
  command -v iptables
  command -v ip
  mkdir -p /opt/n9e-engine/bin
  tar --no-same-owner -xzf runtime/docker.tgz -C /opt/n9e-engine/bin --strip-components=1
  install -m644 n9e-engine.service /etc/systemd/system/
  systemctl daemon-reload
  systemctl enable --now n9e-engine
fi
for i in {1..60}; do docker info >/dev/null 2>&1 && break; sleep 1; done
docker info >/dev/null
docker load -i images.tar.gz
while read -r image arch digest; do
  [[ $arch == amd64 && $(docker image inspect --format '{{.Architecture}} {{.Id}}' "$image") == "$arch $digest" ]] || { echo "镜像不匹配 $image"; exit 1; }
done <images.txt
if [[ ! -e .env ]]; then
  bash prepare.sh "${1:-/data/nightingale}" "${2:-0.0.0.0}" "${3:-}"
elif [[ -n ${3:-} ]]; then
  echo '已有 .env，保留现有网络选择。请按安装手册调整出口。' >&2
  exit 1
fi
bash manage.sh init
echo '基础监控安装验证完成。root 初始密码见数据目录 initial-root，请及时更换。'
if ! bash manage.sh oidc-check; then
  echo '警告：OIDC 未通过验证。基础监控已运行，请检查出口和认证服务后执行 bash manage.sh oidc-check，勿重复安装。' >&2
fi
