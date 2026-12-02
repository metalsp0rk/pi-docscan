# The QEMU harness container (spec § Tests; issue #80). One image for
# all tiers: full-system qemu (virt + raspi machines), the disk/FAT/dtb
# tools the tiers need, and qemu-user + binfmt-free chroot helpers.
FROM alpine:3.22

# The aarch64 repo key the container's own apk needs (same 616ae350 the
# image builder vendors; see image/README.md).
ADD https://alpinelinux.org/keys/alpine-devel%40lists.alpinelinux.org-616ae350.rsa.pub \
    /etc/apk/keys/alpine-devel@lists.alpinelinux.org-616ae350.rsa.pub

RUN apk add --no-cache \
    qemu-system-aarch64 qemu-system-arm \
    qemu-aarch64 qemu-arm \
    e2fsprogs e2fsprogs-extra dosfstools mtools util-linux dtc zstd \
    sed gawk coreutils
