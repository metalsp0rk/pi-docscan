# systemd units

`docscan.service` is the spec's listing (§ Display and service): seatd
first, drop to the `docscan` user before cage opens the display,
`EnvironmentFile=/etc/docscan/environment` for secrets, restart on failure
with a 30s stop window. `docscan-mount.service` is the optional oneshot
over `/etc/docscan/fstab.docscan` (see `init/fstab.docscan.example`);
shares in `/etc/fstab` need no helper. Enable: `systemctl enable --now
seatd docscan`, plus `docscan-mount` if you use it.
