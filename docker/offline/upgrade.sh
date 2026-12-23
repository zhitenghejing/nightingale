#!/bin/bash
# Run in a new bundle for compatible, same-major upgrades.
set -euo pipefail
cd "$(dirname "$0")"
old=${1:?原安装目录}
backup=${2:?新备份文件绝对路径}
[[ $(id -u) == 0 && $old == /* && -f $old/.env && ! -e .env ]]
sha256sum -c SHA256SUMS
bash check-draw.sh --load
bash "$old/manage.sh" backup "$backup"
bash "$old/manage.sh" down
umask 077
sed "s/^BUILD=.*/BUILD=$(head -c8 VERSION)/" "$old/.env" >.env
bash install.sh
