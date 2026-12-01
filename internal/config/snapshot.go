package config

import (
	"encoding/json"
	"fmt"
)

// snapshotVersion is stamped into every snapshot so a future format change
// can be detected instead of silently misread.
const snapshotVersion = 1

// snapshotDest is the on-the-wire form of a Destination snapshot. Secrets
// are structurally impossible here: the fields hold only the *names* of
// environment variables (spec § Security).
type snapshotDest struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Type    string `json:"type"`

	// paperless
	BaseURL             string  `json:"base_url,omitempty"`
	Tags                []int   `json:"tags,omitempty"`
	Correspondent       *int    `json:"correspondent,omitempty"`
	DocumentType        *int    `json:"document_type,omitempty"`
	StoragePath         *int    `json:"storage_path,omitempty"`
	Title               string  `json:"title,omitempty"`
	TLSInsecure         bool    `json:"tls_insecure,omitempty"`
	CustomFields        *string `json:"custom_fields,omitempty"`
	ArchiveSerialNumber *uint32 `json:"archive_serial_number,omitempty"`

	// sftp
	Host          string `json:"host,omitempty"`
	Port          int    `json:"port,omitempty"`
	User          string `json:"user,omitempty"`
	KeyPath       string `json:"key_path,omitempty"`
	PasswordEnv   string `json:"password_env,omitempty"`
	PassphraseEnv string `json:"passphrase_env,omitempty"`
	KnownHosts    string `json:"known_hosts,omitempty"`

	// path + sftp
	Path string `json:"path,omitempty"`

	// path only. A pointer so snapshots written before the guard existed
	// (field absent) keep the guard on, the spec-default behavior
	// (issue #32).
	RequireMount *bool `json:"require_mount,omitempty"`
}

// Snapshot serializes the destination for jobs.Spec.DestinationSnapshot.
// Exactly one destination is copied onto a job when Scan is pressed, so a
// later config edit does not redirect a queued job (spec § Destinations).
func (d Destination) Snapshot() (string, error) {
	if d.Name == "" {
		return "", fmt.Errorf("config: destination snapshot: name is required")
	}
	if d.Type != DestinationPaperless && d.Type != DestinationSFTP && d.Type != DestinationPath {
		return "", fmt.Errorf("config: destination snapshot: unknown type %q", d.Type)
	}
	s := snapshotDest{
		Version:             snapshotVersion,
		Name:                d.Name,
		Type:                string(d.Type),
		BaseURL:             d.BaseURL,
		Tags:                append([]int(nil), d.Tags...),
		Correspondent:       d.Correspondent,
		DocumentType:        d.DocumentType,
		StoragePath:         d.StoragePath,
		Title:               d.Title,
		TLSInsecure:         d.TLSInsecure,
		CustomFields:        d.CustomFields,
		ArchiveSerialNumber: d.ArchiveSerialNumber,
		Host:                d.Host,
		Port:                d.Port,
		User:                d.User,
		KeyPath:             d.KeyPath,
		PasswordEnv:         d.PasswordEnv,
		PassphraseEnv:       d.PassphraseEnv,
		KnownHosts:          d.KnownHosts,
		Path:                d.Path,
	}
	if d.Type == DestinationPath {
		rm := d.RequireMount
		s.RequireMount = &rm
	}
	data, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("config: destination snapshot: %w", err)
	}
	return string(data), nil
}

// ParseDestinationSnapshot rebuilds the exact Destination a job was created
// with. It validates presence, version, and type; field validity was proven
// when the snapshot was taken from an already-validated config.
func ParseDestinationSnapshot(raw string) (Destination, error) {
	var s snapshotDest
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return Destination{}, fmt.Errorf("config: destination snapshot: %w", err)
	}
	if s.Version != snapshotVersion {
		return Destination{}, fmt.Errorf("config: destination snapshot: unsupported version %d", s.Version)
	}
	if s.Name == "" {
		return Destination{}, fmt.Errorf("config: destination snapshot: name is missing")
	}
	dtype := DestinationType(s.Type)
	if dtype != DestinationPaperless && dtype != DestinationSFTP && dtype != DestinationPath {
		return Destination{}, fmt.Errorf("config: destination snapshot: unknown type %q", s.Type)
	}
	return Destination{
		Name:                s.Name,
		Type:                dtype,
		BaseURL:             s.BaseURL,
		Tags:                s.Tags,
		Correspondent:       s.Correspondent,
		DocumentType:        s.DocumentType,
		StoragePath:         s.StoragePath,
		Title:               s.Title,
		TLSInsecure:         s.TLSInsecure,
		CustomFields:        s.CustomFields,
		ArchiveSerialNumber: s.ArchiveSerialNumber,
		Host:                s.Host,
		Port:                s.Port,
		User:                s.User,
		KeyPath:             s.KeyPath,
		PasswordEnv:         s.PasswordEnv,
		PassphraseEnv:       s.PassphraseEnv,
		KnownHosts:          s.KnownHosts,
		Path:                s.Path,
		// Absent on pre-guard snapshots: the guard on, its default (issue #32).
		RequireMount: dtype == DestinationPath && (s.RequireMount == nil || *s.RequireMount),
	}, nil
}
