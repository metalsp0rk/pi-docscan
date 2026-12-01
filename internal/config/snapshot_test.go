package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSnapshotRoundTripPaperless(t *testing.T) {
	corr := 3
	dtype := 2
	fields := `{"7":"value"}`
	asn := uint32(42)
	d := Destination{
		Name:                "Paperless",
		Type:                DestinationPaperless,
		BaseURL:             "https://paperless.example",
		Tags:                []int{4, 9},
		Correspondent:       &corr,
		DocumentType:        &dtype,
		Title:               "{date} {profile}",
		CustomFields:        &fields,
		ArchiveSerialNumber: &asn,
		TLSInsecure:         true,
	}
	raw, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDestinationSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != d.Name || got.Type != d.Type || got.BaseURL != d.BaseURL {
		t.Fatalf("identity lost: %+v", got)
	}
	if len(got.Tags) != 2 || got.Tags[0] != 4 || got.Tags[1] != 9 {
		t.Fatalf("tags lost: %v", got.Tags)
	}
	if got.Correspondent == nil || *got.Correspondent != corr {
		t.Fatalf("correspondent lost: %v", got.Correspondent)
	}
	if got.DocumentType == nil || *got.DocumentType != dtype {
		t.Fatalf("document_type lost: %v", got.DocumentType)
	}
	if got.CustomFields == nil || *got.CustomFields != fields {
		t.Fatalf("custom_fields lost: %v", got.CustomFields)
	}
	if got.ArchiveSerialNumber == nil || *got.ArchiveSerialNumber != asn {
		t.Fatalf("asn lost: %v", got.ArchiveSerialNumber)
	}
	if !got.TLSInsecure {
		t.Fatal("tls_insecure lost")
	}
	if got.StoragePath != nil {
		t.Fatalf("unset pointer must stay nil, got %v", got.StoragePath)
	}
}

func TestSnapshotRoundTripSFTP(t *testing.T) {
	d := Destination{
		Name:          "Archive",
		Type:          DestinationSFTP,
		Host:          "files.example",
		Port:          2222,
		User:          "scans",
		KeyPath:       "/etc/docscan/keys/archive",
		PasswordEnv:   "DOCSCAN_SFTP_ARCHIVE_PASSWORD",
		PassphraseEnv: "DOCSCAN_SFTP_ARCHIVE_PASSPHRASE",
		KnownHosts:    "/etc/docscan/known_hosts",
		Path:          "/incoming/{date}/{name}",
	}
	raw, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDestinationSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, d) {
		t.Fatalf("round trip lost data:\n got %+v\nwant %+v", got, d)
	}
}

func TestSnapshotRoundTripPath(t *testing.T) {
	d := Destination{Name: "Share", Type: DestinationPath, Path: "/mnt/scans/{date}/{name}"}
	raw, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDestinationSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, d) {
		t.Fatalf("round trip: got %+v want %+v", got, d)
	}
}

func TestSnapshotIsFrozenAtPressTime(t *testing.T) {
	// The panel copies the snapshot onto the job when Scan is pressed.
	// Editing the config afterwards must not change what the job carries.
	d := Destination{Name: "Paperless", Type: DestinationPaperless,
		BaseURL: "https://old.example", Title: "{date} {profile}"}
	raw, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	d.BaseURL = "https://redirected.example"
	d.Name = "Whatever"
	got, err := ParseDestinationSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != "https://old.example" || got.Name != "Paperless" {
		t.Fatalf("snapshot followed later edits: %+v", got)
	}
}

func TestSnapshotContainsOnlyEnvNames(t *testing.T) {
	// Spec § Security: snapshots must not carry secret values — the type
	// cannot, and the serialized form must only name variables.
	d := Destination{Name: "Archive", Type: DestinationSFTP, Host: "h", Port: 22,
		User: "u", PasswordEnv: "DOCSCAN_SFTP_PASSWORD", Path: "/in/{name}"}
	raw, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["password_env"].(string); !ok || v != "DOCSCAN_SFTP_PASSWORD" {
		t.Fatalf("password_env must name the variable, got %v", m["password_env"])
	}
	for _, forbidden := range []string{"token", "secret", "passphrase\""} {
		if strings.Contains(strings.ToLower(raw), forbidden) {
			t.Fatalf("snapshot mentions %q: %s", forbidden, raw)
		}
	}
}

func TestSnapshotRejectsBadInput(t *testing.T) {
	if _, err := (Destination{Type: DestinationPath, Path: "/x"}).Snapshot(); err == nil {
		t.Fatal("want error: missing name")
	}
	if _, err := (Destination{Name: "x"}).Snapshot(); err == nil {
		t.Fatal("want error: missing type")
	}
	if _, err := (Destination{Name: "x", Type: "carrier-pigeon"}).Snapshot(); err == nil {
		t.Fatal("want error: unknown type")
	}
	bad := []struct {
		name, raw string
	}{
		{"not json", "not json"},
		{"empty", ""},
		{"wrong version", `{"version":99,"name":"a","type":"path"}`},
		{"missing version", `{"name":"a","type":"path"}`},
		{"missing name", `{"version":1,"type":"path"}`},
		{"unknown type", `{"version":1,"name":"a","type":"pigeon"}`},
		{"missing type", `{"version":1,"name":"a"}`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseDestinationSnapshot(tc.raw); err == nil {
				t.Fatalf("ParseDestinationSnapshot(%q) succeeded, want error", tc.raw)
			}
		})
	}
}
