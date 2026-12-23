#!/bin/bash
# Build guest assets from the same Debian runtime as the app, never from the host.
set -euo pipefail
cd "$(dirname "$0")/../../.."
w=${1:?absolute staging directory}
[[ $w == /* && ! -e "$w/app/draw" ]]
tag=$(git rev-parse --short=8 HEAD)
runtime=n9e-offline-runtime:$tag
d=docker/offline/draw
out=$w/app/draw
umask 022
mkdir -p "$out"
tmp=$(mktemp -d "$w/guest.XXXXXXXX")
cid=$(docker create --network none "$runtime")
trap 'docker rm "$cid" >/dev/null; rm -rf -- "$tmp"' EXIT
ram=$tmp/ram
mkdir -p "$tmp/root" "$ram"/{tools,modules,base,dev,etc,usr,proc,sys,tmp}
docker cp "$cid:/opt/draw-kernel/." "$ram/modules/"
mv "$ram/modules/kernel" "$out/kernel"
mv "$ram/modules/version" "$out/kernel-version"
docker cp "$cid:/bin/busybox" "$ram/busybox"
for name in bin sbin lib lib64; do ln -s "usr/$name" "$ram/$name"; done
cp "$d/init" "$ram/init"
CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o "$ram/render" "./$d/guest"
CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o "$w/app/draw-check" "./$d/check"
cp "$d"/testdata/*.vsdx "$out/"
(cd "$ram"; find . -print0 | LC_ALL=C sort -z | cpio --null -o -H newc -R 0:0 --quiet) > "$out/initrd"
docker export "$cid" | tar -C "$tmp/root" -xf - --no-same-owner \
  --exclude='usr/local' --exclude='usr/share/doc' --exclude='usr/share/man' \
  --exclude='usr/share/locale' --exclude='usr/share/qemu' --exclude='usr/bin/qemu-*' \
  usr etc/fonts etc/libreoffice etc/alternatives etc/ld.so.cache
mkdir -p "$tmp/root/usr/local"
mksquashfs "$tmp/root" "$out/root.squashfs" -all-root -noappend -processors 3 -comp zstd -no-progress
chmod 755 "$out" "$w/app/draw-check"
chmod 644 "$out"/*
