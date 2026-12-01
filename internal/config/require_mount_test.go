package config

import (
	"encoding/json"
	"strings"
	"testing"
)

// Issue #32: path destinations guard against unmounted mountpoints by
// default; `require_mount: false` is the bind-mount opt-out. The key is
// path-only.

func destYAML(body string) string {
	return `
scanner:
  device: auto
profiles:
  - name: Letter
    page_size: letter
    mode: gray
    resolution: 300
destinations:
` + body + `
spool:
  dir: /var/spool/docscan
state:
  db: /var/lib/docscan/state.db
`
}

func loadOneDest(t *testing.T, body string) Destination {
	t.Helper()
	cfg, err := Load(writeConfig(t, destYAML(body)))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Destinations) != 1 {
		t.Fatalf("destinations = %d", len(cfg.Destinations))
	}
	return cfg.Destinations[0]
}

func TestRequireMountDefaultOnForPath(t *testing.T) {
	d := loadOneDest(t, "  - name: Share\n    type: path\n    path: /mnt/scans/{date}/{name}\n")
	if !d.RequireMount {
		t.Fatal("require_mount must default to true for path destinations")
	}
}

func TestRequireMountExplicitFalse(t *testing.T) {
	d := loadOneDest(t, "  - name: Bind\n    type: path\n    path: /srv/scans/{name}\n    require_mount: false\n")
	if d.RequireMount {
		t.Fatal("require_mount: false must be honored")
	}
}

func TestRequireMountRejectedOnOtherTypes(t *testing.T) {
	for _, body := range []string{
		"  - name: P\n    type: paperless\n    base_url: https://paperless.example\n    require_mount: false\n",
		"  - name: S\n    type: sftp\n    host: files.example\n    user: scans\n    path: /in/{name}\n    require_mount: true\n",
	} {
		_, err := Load(writeConfig(t, destYAML(body)))
		if err == nil || !strings.Contains(err.Error(), "require_mount") {
			t.Fatalf("require_mount on a non-path destination: err = %v, want a named rejection", err)
		}
	}
}

func TestSnapshotRequireMountRoundTrip(t *testing.T) {
	on := Destination{Name: "Share", Type: DestinationPath, Path: "/mnt/s/{name}", RequireMount: true}
	raw, err := on.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDestinationSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !got.RequireMount {
		t.Fatal("guard true must survive the round trip")
	}
	off, _ := Destination{Name: "Bind", Type: DestinationPath, Path: "/srv/s/{name}"}.Snapshot()
	got2, err := ParseDestinationSnapshot(off)
	if err != nil {
		t.Fatal(err)
	}
	if got2.RequireMount {
		t.Fatal("guard false must survive the round trip")
	}
}

func TestSnapshotPreGuardJobsKeepTheGuard(t *testing.T) {
	// A snapshot written before the key existed (no require_mount field):
	// the guard stays ON — the spec's default — so a job queued across an
	// upgrade still refuses to write to an empty mountpoint.
	old, err := json.Marshal(map[string]any{
		"version": snapshotVersion,
		"name":    "Share",
		"type":    "path",
		"path":    "/mnt/scans/{date}/{name}",
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDestinationSnapshot(string(old))
	if err != nil {
		t.Fatal(err)
	}
	if !d.RequireMount {
		t.Fatal("pre-guard snapshots must parse with RequireMount=true for path")
	}
	// Non-path destinations never get it.
	oldSftp, _ := json.Marshal(map[string]any{
		"version": snapshotVersion, "name": "S", "type": "sftp",
		"host": "h", "port": 22, "user": "u", "path": "/i/{name}",
	})
	d2, err := ParseDestinationSnapshot(string(oldSftp))
	if err != nil {
		t.Fatal(err)
	}
	if d2.RequireMount {
		t.Fatal("sftp snapshots must not carry the path guard")
	}
}
