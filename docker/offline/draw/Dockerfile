# Additional layer over the regular offline runtime. Only Debian-signed APT sources.
ARG BASE
FROM ${BASE}
RUN set -eu; export DEBIAN_FRONTEND=noninteractive; \
    apt-get -o Acquire::Retries=3 -o APT::Update::Error-Mode=any update; \
    apt-get install -y --no-install-recommends bubblewrap util-linux libreoffice-draw libvisio-0.1-1 \
      poppler-utils busybox-static qemu-system-x86 seabios; \
    mkdir /opt/draw-kernel; cd /tmp; \
    kernel=$(apt-cache depends linux-image-cloud-amd64 | awk '/Depends: linux-image-[0-9]/{print $2;exit}'); \
    test -n "$kernel"; apt-get download "$kernel"; \
    dpkg-deb -x linux-image-*.deb /tmp/linux; \
    cp /tmp/linux/boot/vmlinuz-* /opt/draw-kernel/kernel; \
    for mod in virtio_ring virtio virtio_pci_legacy_dev virtio_pci_modern_dev virtio_pci virtio_blk squashfs; do \
      cp "$(find /tmp/linux/lib/modules -name "$mod.ko")" /opt/draw-kernel/; \
    done; \
    dpkg-deb -f linux-image-*.deb Package Version > /opt/draw-kernel/version; \
    rm -rf /tmp/linux /tmp/linux-image-*.deb /var/lib/apt/lists/*
