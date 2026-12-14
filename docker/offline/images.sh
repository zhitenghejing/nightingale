#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
w=${1:?absolute staging directory}
b=$w/bundle
rev=$(git rev-parse HEAD)
tag=${rev:0:8}
mkdir -p "$w/collector" "$b"
tar -xzf agents/categraf/categraf-linux-amd64.tar.gz -C "$w/collector" --strip-components=1 --wildcards '*/categraf' '*/conf/input.cpu/*' '*/conf/input.mem/*' '*/conf/input.system/*'
docker build --network none -t local/n9e-collector:$tag -f docker/offline/Dockerfile.collector "$w/collector"
docker build --network none -t local/n9e-app:$tag --build-arg BASE=n9e-offline-runtime:$tag -f docker/offline/Dockerfile "$w/app"
sh docker/site-vpn/build.sh "local/n9e-site-vpn:$tag"
docker tag postgres:17-alpine local/n9e-pg:$tag
docker tag prom/prometheus:v3.15.1 local/n9e-prom:$tag
docker tag redis:7.4-alpine local/n9e-redis:$tag
docker tag nginx:1.30.4-alpine local/n9e-web:$tag
echo "$rev" >"$b/VERSION"
cp etc/config.toml "$b/config.template"
cp docker/compose-postgres/categraf/conf/config.toml "$b/collector.template"
cp "$w/app/frontend-build.json" LICENSE archives/renderer/NOTICE "$b/"
images=(local/n9e-{pg,prom,redis,web,collector,app,site-vpn}:$tag)
docker image inspect --format '{{.Architecture}} {{.Id}}' "${images[@]}" | paste -d' ' <(printf '%s\n' "${images[@]}") - >"$b/images.txt"
docker save "${images[@]}" | gzip -1 >"$b/images.tar.gz"
