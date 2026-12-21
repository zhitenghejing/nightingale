#!/bin/bash
# With no argument this does not load packages, initialize databases or start services.
set -euo pipefail
cd "$(dirname "$0")"
unset DOCKER_HOST DOCKER_CONTEXT
export PATH=/opt/n9e-engine/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
rev=$(cat VERSION)
[[ $rev =~ ^[0-9a-f]{40}$ ]]
image=local/n9e-app:${rev:0:8}
if [[ ${1:-} == --load ]]; then
  sha256sum -c SHA256SUMS
  docker load -i images.tar.gz
fi
while read -r name arch digest; do
  [[ $arch == amd64 && $(docker image inspect --format '{{.Architecture}} {{.Id}}' "$name") == "$arch $digest" ]] || { echo "镜像不匹配 $name"; exit 1; }
done <images.txt
grep -Fxq "$image amd64 $(docker image inspect --format '{{.Id}}' "$image")" images.txt
docker run --rm --pull never --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges --memory 2304m --pids-limit 128 \
  --tmpfs /tmp:rw,noexec,nosuid,nodev,size=180m --entrypoint /app/draw-check "$image"
