# OpenRC init scripts

`docscan` is the init script (supervise-daemon: unlimited respawns 2s
apart, 30s stop timeout — same semantics as the systemd unit), `docscan.confd`
is its documented `/etc/conf.d` override, and `docscan-mount` is the
optional share-mount oneshot (spec § Display and service). The scripts
assume nothing about systemd unit names; order comes from `depend()`.

Enable: `rc-update add seatd default && rc-update add docscan default`
(plus `docscan-mount` if used). Confirm `id docscan` shows the seat,
video, input, render, and scanner groups before reporting seat bugs —
older OpenRC drops privileges without supplementary groups.
