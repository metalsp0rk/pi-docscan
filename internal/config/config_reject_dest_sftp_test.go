package config

import "testing"

func sfthro(body string) string {
	return "profiles:\n  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\ndestinations:\n" + body + "\n"
}

var sftpCases = []struct {
	name string
	body string
	want []string
}{
	{"missing user", "  - name: Archive\n    type: sftp\n    host: files.example\n    path: /incoming/{date}\n", []string{"user"}},
	{"missing path", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n", []string{"path"}},
	{"missing host", "  - name: Archive\n    type: sftp\n    user: scans\n    path: /incoming/{date}\n", []string{"host"}},
	{"bad port zero", "  - name: Archive\n    type: sftp\n    host: files.example\n    port: 0\n    user: scans\n    path: /incoming/{date}\n", []string{"port"}},
	{"bad port too large", "  - name: Archive\n    type: sftp\n    host: files.example\n    port: 70000\n    user: scans\n    path: /incoming/{date}\n", []string{"port"}},
	{"host with space", "  - name: Archive\n    type: sftp\n    host: two words\n    user: scans\n    path: /incoming/{date}\n", []string{"host"}},
	{"host with slash", "  - name: Archive\n    type: sftp\n    host: files.example/\n    user: scans\n    path: /incoming/{date}\n", []string{"host"}},
	{"bad password_env", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    password_env: not valid!\n    path: /incoming/{date}\n", []string{"password_env"}},
	{"bad passphrase_env", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    passphrase_env: nope!\n    path: /incoming/{date}\n", []string{"passphrase_env"}},
	{"known_hosts empty", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    known_hosts: \"\"\n    path: /incoming/{date}\n", []string{"known_hosts"}},
	{"path bad template", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    path: /incoming/../evil/{name}\n", []string{"path"}},
	{"sftp rejects base_url", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    base_url: https://paperless.example\n    path: /incoming/{date}\n", []string{"base_url"}},
	{"sftp rejects tags", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    tags: [4]\n    path: /incoming/{date}\n", []string{"tags"}},
	{"sftp rejects title", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    title: \"{date}\"\n    path: /incoming/{date}\n", []string{"title"}},
	{"sftp rejects custom_fields", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    custom_fields: \"[1]\"\n    path: /incoming/{date}\n", []string{"custom_fields"}},
	{"sftp rejects archive_serial_number", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    archive_serial_number: 42\n    path: /incoming/{date}\n", []string{"archive_serial_number"}},
	{"key_path empty", "  - name: Archive\n    type: sftp\n    host: files.example\n    user: scans\n    key_path: \"\"\n    path: /incoming/{date}\n", []string{"key_path"}},
	{"missing name", "  - type: sftp\n    host: files.example\n    user: scans\n    path: /incoming/{date}\n", []string{"name"}},
	{"missing type", "  - name: Archive\n    host: files.example\n    user: scans\n    path: /incoming/{date}\n", []string{"type"}},
	{"bad type", "  - name: Archive\n    type: ftp\n    host: files.example\n    user: scans\n    path: /incoming/{date}\n", []string{"type"}},
}

func TestRejectsSFTP(t *testing.T) {
	for _, tt := range sftpCases {
		t.Run(tt.name, func(t *testing.T) {
			expectRejection(t, writeConfig(t, sfthro(tt.body)), tt.want)
		})
	}
}

func pathDest(body string) string {
	return "profiles:\n  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\ndestinations:\n" + body + "\n"
}

var pathDestCases = []struct {
	name string
	body string
	want []string
}{
	{"missing path", "  - name: Share\n    type: path\n", []string{"path"}},
	{"bad path", "  - name: Share\n    type: path\n    path: /mnt/scans/{bogus}\n", []string{"path"}},
	{"path rejects host", "  - name: Share\n    type: path\n    path: /mnt/scans/{date}/{name}\n    host: files.example\n", []string{"host"}},
	{"path rejects tags", "  - name: Share\n    type: path\n    path: /mnt/scans/{date}/{name}\n    tags: [4]\n", []string{"tags"}},
	{"path rejects port", "  - name: Share\n    type: path\n    path: /mnt/scans/{date}/{name}\n    port: 1234\n", []string{"port"}},
	{"path rejects title", "  - name: Share\n    type: path\n    path: /mnt/scans/{date}/{name}\n    title: \"{date}\"\n", []string{"title"}},
	{"path rejects known_hosts", "  - name: Share\n    type: path\n    path: /mnt/scans/{date}/{name}\n    known_hosts: /etc/docscan/known_hosts\n", []string{"known_hosts"}},
	{"missing name", "  - type: path\n    path: /mnt/scans/{date}\n", []string{"name"}},
	{"missing type", "  - name: Share\n    path: /mnt/scans/{date}\n", []string{"type"}},
	{"bad type", "  - name: Share\n    type: ftp\n    path: /mnt/scans/{date}\n", []string{"type"}},
}

func TestRejectsPathDest(t *testing.T) {
	for _, tt := range pathDestCases {
		t.Run(tt.name, func(t *testing.T) {
			expectRejection(t, writeConfig(t, pathDest(tt.body)), tt.want)
		})
	}
}
