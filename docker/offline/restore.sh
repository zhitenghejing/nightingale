#!/bin/bash
# Restore only a trusted cold backup to an empty destination.
set -euo pipefail
cd "$(dirname "$0")"
file=${1:?备份文件绝对路径}
[[ $(id -u) == 0 && $file == /* && ! -e .env ]]
sha256sum -c "$file.sha256"
[[ $(tar -xOzf "$file" VERSION) == "$(cat VERSION)" ]] || { echo '请使用相同版本安装包'; exit 1; }
data=$(tar -xOzf "$file" .env | sed -n 's/^DATA=//p')
[[ $data =~ ^/[a-zA-Z0-9_/-]+$ && ! -e $data ]] || { echo '需要空目标'; exit 1; }
tar --numeric-owner -xzf "$file" -C / "${data#/}"
tar -xzf "$file" .env compose.yaml nginx.conf prometheus.yml db-init.sh
bash manage.sh start
bash manage.sh check
