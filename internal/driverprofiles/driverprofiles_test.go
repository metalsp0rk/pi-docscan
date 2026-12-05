package driverprofiles

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- tree builder -------------------------------------------------------------

type fileMap map[string]string

// writeTree materializes a profile directory and answers its root.
func writeTree(t *testing.T, slug string, files fileMap) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(root, slug, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const stubList = "device `escl:http://10.0.0.9:6363/eSCL' is a SYNTH MFP (eSCL driverless)\n"

const stubCaps = `  Device: 'escl:http://10.0.0.9:6363/eSCL' is an ADF scanner
  ADF Duplex: 'yes'
  Source: 'ADF' 'ADF Duplex' 'Flatbed' 'Default'
  Resolution: '200' '300' '600'
  Mode: 'Color' 'Gray' 'Lineart'
  Page Size: 'A4' 'Letter'
`

// minimal returns the smallest valid driverless profile tree.
func minimal(t *testing.T) string {
	t.Helper()
	return writeTree(t, "stub", fileMap{
		"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`,
		"testdata/L.txt": stubList,
		"testdata/A.txt": stubCaps,
	})
}

// --- happy paths ----------------------------------------------------------------

func TestRepoStubProfileIsValid(t *testing.T) {
	// The shipped synthetic profile IS the schema's reference: this
	// test is the pipeline's standing proof that a second, content-free
	// profile renders with zero code changes (issue #98 Done item).
	root := filepath.Join("..", "..", "image", "driver-profiles")
	p, err := Load(root, "driverless-stub")
	if err != nil {
		t.Fatalf("repo stub must validate: %v", err)
	}
	if p.Route != RouteDriverless || p.Sidecar != nil || len(p.APK) != 0 {
		t.Fatalf("stub shape wrong: %+v", p)
	}
}

func TestSidecarProfileHappy(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	root := writeTree(t, "ads1200", fileMap{
		"profile.yaml": `
route: sidecar
match: {usb: ["04f9:b25a"]}
apk: ["qemu-x86_64=8.2.0-r0"]
config:
  - {src: files/net.conf, dst: /etc/sane.d/net.conf}
sidecar:
  rootfs_sha256: ` + digest + `
  vendor_deb: vendor/fake.deb
  dll_conf_line: fakebackend
  files: [files/fakebackend.conf]
capability_floor: {feeder: true, duplex: manual, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`,
		"files/net.conf":         "localhost\n",
		"files/fakebackend.conf": "net localhost\n",
		"vendor/fake.deb":        "not-a-deb-but-not-empty",
		"testdata/L.txt":         "device `net:localhost' is a BROTHER ADS-1200 Scanner\n",
		"testdata/A.txt":         stubCaps,
	})
	p, err := Load(root, "ads1200")
	if err != nil {
		t.Fatalf("valid sidecar profile rejected: %v", err)
	}
	if p.Sidecar.Template != DefaultTemplate {
		t.Fatalf("template must default to %q, got %q", DefaultTemplate, p.Sidecar.Template)
	}
}

// --- validation table -----------------------------------------------------------

func TestValidationRejects(t *testing.T) {
	digest := strings.Repeat("cd", 32)
	base := fileMap{
		"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`,
		"testdata/L.txt": stubList,
		"testdata/A.txt": stubCaps,
	}
	cases := []struct {
		name    string
		patch   fileMap
		wantSub string
	}{
		{"unknown key", fileMap{"profile.yaml": `
route: driverless
routez: nope
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "routez"},
		{"bad route", fileMap{"profile.yaml": `
route: teleport
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "route"},
		{"no match", fileMap{"profile.yaml": `
route: driverless
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "match"},
		{"bad usb id", fileMap{"profile.yaml": `
route: driverless
match: {usb: ["04F9:B25A"]}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "lowercase"},
		{"native needs backend", fileMap{"profile.yaml": `
route: native
match: {uri_pattern: "epson2:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "backend"},
		{"unpinned apk", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
apk: ["qemu-x86_64"]
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "name=version"},
		{"dst outside tree", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
config: [{src: files/x, dst: /usr/bin/x}]
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "files/x": "x\n"}, "/usr/bin"},
		{"dst traversal", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
config: [{src: files/x, dst: /etc/sane.d/../udev/evil.rules}]
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "files/x": "x\n"}, "outside"},
		{"missing config src", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
config: [{src: files/gone, dst: /etc/sane.d/net.conf}]
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "src"},
		{"src escapes profile", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
config: [{src: ../escape, dst: /etc/sane.d/net.conf}]
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "escape"},
		{"sidecar on driverless", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
sidecar: {rootfs_sha256: ` + digest + `, vendor_deb: v.deb, dll_conf_line: x}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "v.deb": "b"}, "only allowed"},
		{"sidecar missing", fileMap{"profile.yaml": `
route: sidecar
match: {usb: ["04f9:b25a"]}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "requires a sidecar"},
		{"sidecar bad digest", fileMap{"profile.yaml": `
route: sidecar
match: {usb: ["04f9:b25a"]}
sidecar: {rootfs_sha256: "deadbeef", vendor_deb: v.deb, dll_conf_line: x}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "v.deb": "b"}, "hex"},
		{"sidecar no vendor", fileMap{"profile.yaml": `
route: sidecar
match: {usb: ["04f9:b25a"]}
sidecar: {rootfs_sha256: ` + digest + `, dll_conf_line: x}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "vendor_deb"},
		{"bad duplex word", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: sideways, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "duplex"},
		{"no sizes", fileMap{"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`}, "sizes"},
		{"missing fixture file", fileMap{
			"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "testdata/L.txt": stubList, "testdata/A.txt": "~delete~"}, "fixtures.caps"},
		{"empty fixture", fileMap{
			"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "testdata/L.txt": stubList, "testdata/A.txt": ""}, "empty"},
		{"list discovers nothing", fileMap{
			"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "testdata/L.txt": "scanimage: no devices found\n", "testdata/A.txt": stubCaps}, "not proven"},
		{"uri_pattern unmatched", fileMap{
			"profile.yaml": `
route: driverless
match: {uri_pattern: "magic:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "testdata/L.txt": stubList, "testdata/A.txt": stubCaps}, "uri_pattern"},
		{"floor size not offered", fileMap{
			"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A3]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "testdata/L.txt": stubList, "testdata/A.txt": stubCaps}, "A3"},
		{"floor claims feeder absent in caps", fileMap{
			"profile.yaml": `
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {feeder: true, duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "testdata/L.txt": stubList,
			"testdata/A.txt": `  Device: 'escl:http://10.0.0.9:6363/eSCL' is a flatbed scanner
  Source: 'Flatbed' 'Default'
  Resolution: '300'
  Mode: 'Color'
  Page Size: 'A4' 'Letter'
`}, "feeder"},
		{"slug mismatch", fileMap{"profile.yaml": `
slug: other-name
route: driverless
match: {uri_pattern: "escl:"}
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`, "testdata/L.txt": stubList, "testdata/A.txt": stubCaps}, "directory name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := fileMap{}
			for k, v := range base {
				files[k] = v
			}
			for k, v := range tc.patch {
				files[k] = v
			}
			for k, v := range files {
				if v == "~delete~" {
					delete(files, k)
				}
			}
			root := writeTree(t, "stub", files)
			if _, err := Load(root, "stub"); err == nil {
				t.Fatalf("expected rejection containing %q, got nil", tc.wantSub)
			} else if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error %q must contain %q", err, tc.wantSub)
			}
		})
	}
}

// --- enabled set ---------------------------------------------------------------

func TestLoadEnabled(t *testing.T) {
	root := minimal(t)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("enabled.txt", "# comment\nstub # trailing\n\n")
	ps, err := LoadEnabled(root, filepath.Join(root, "enabled.txt"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Slug != "stub" {
		t.Fatalf("enabled set = %v", SlugsSorted(ps))
	}

	write("enabled.txt", "stub\nstub\n")
	if _, err := LoadEnabled(root, filepath.Join(root, "enabled.txt"), ""); err == nil {
		t.Fatal("duplicate slug must be rejected")
	}

	// No enabled file: a valid, empty release build.
	ps, err = LoadEnabled(root, filepath.Join(root, "absent.txt"), "")
	if err != nil || ps != nil {
		t.Fatalf("absent enabled file must render empty, got %v, %v", ps, err)
	}

	// Override beats the file (dev/harness knob).
	write("enabled.txt", "nonesuch\n")
	ps, err = LoadEnabled(root, filepath.Join(root, "enabled.txt"), "stub")
	if err != nil || len(ps) != 1 {
		t.Fatalf("override failed: %v, %v", ps, err)
	}
}

// --- render ---------------------------------------------------------------------

func TestRenderStubOnly(t *testing.T) {
	root := filepath.Join("..", "..", "image", "driver-profiles")
	ps, err := LoadEnabled(root, filepath.Join(root, "enabled.txt"), "driverless-stub")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "driver")
	if err := Render(out, ps); err != nil {
		t.Fatal(err)
	}
	// Empty pins/sidecars but the info + manifest record the profile.
	pins, err := os.ReadFile(filepath.Join(out, "pins.txt"))
	if err != nil || len(pins) != 0 {
		t.Fatalf("stub contributes no pins: %q %v", pins, err)
	}
	info, err := os.ReadFile(filepath.Join(out, "profiles", "driverless-stub.info"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(info), "route=driverless") {
		t.Fatalf("info = %s", info)
	}
	man, _ := os.ReadFile(filepath.Join(out, "manifest.txt"))
	if !strings.Contains(string(man), "profile driverless-stub") {
		t.Fatalf("manifest = %s", man)
	}
}

func TestRenderMergesAndDetectsConflicts(t *testing.T) {
	digest := strings.Repeat("ef", 32)
	root := writeTree(t, "one", fileMap{
		"profile.yaml": `
route: sidecar
match: {usb: ["04f9:b25a"]}
apk: ["qemu-x86_64=8.2.0-r0", "shared=1.0"]
config: [{src: files/net.conf, dst: /etc/sane.d/net.conf}]
sidecar: {rootfs_sha256: ` + digest + `, vendor_deb: v.deb, dll_conf_line: be, files: [files/be.conf]}
capability_floor: {feeder: true, duplex: manual, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`,
		"files/net.conf": "localhost\n",
		"files/be.conf":  "opt=1\n",
		"v.deb":          "deb-bytes",
		"testdata/L.txt": "device `net:localhost' is a BROTHER ADS-1200 Scanner\n",
		"testdata/A.txt": stubCaps,
	})
	two := writeTree(t, "two", fileMap{
		"profile.yaml": `
route: native
match: {backend: epson2}
apk: ["shared=1.0", "extra=2.0"]
config: [{src: files/net.conf, dst: /etc/sane.d/net.conf}]
capability_floor: {duplex: none, sizes: [A4]}
fixtures: {list: testdata/L.txt, caps: testdata/A.txt}
`,
		"files/net.conf": "localhost\n",
		"testdata/L.txt": stubList,
		"testdata/A.txt": stubCaps,
	})
	ps := []*Profile{}
	for _, r := range []struct{ root, slug string }{{root, "one"}, {two, "two"}} {
		p, err := Load(r.root, r.slug)
		if err != nil {
			t.Fatal(err)
		}
		ps = append(ps, p)
	}
	out := filepath.Join(t.TempDir(), "driver")
	if err := Render(out, ps); err != nil {
		t.Fatal(err)
	}
	pins := read(t, filepath.Join(out, "pins.txt"))
	if pins != "extra=2.0\nqemu-x86_64=8.2.0-r0\nshared=1.0\n" {
		t.Fatalf("merged pins:\n%s", pins)
	}
	if got := read(t, filepath.Join(out, "files", "etc", "sane.d", "net.conf")); got != "localhost\n" {
		t.Fatalf("staged file = %q", got)
	}
	if got := read(t, filepath.Join(out, "sidecar-slugs.txt")); strings.TrimSpace(got) != "one" {
		t.Fatalf("sidecar slugs = %q", got)
	}
	// Overlay is deterministic and carries the vendor bytes.
	tarPath := filepath.Join(out, "sidecar", "overlays", "one.tar")
	first := readBytes(t, tarPath)
	second := t.TempDir()
	if err := Render(second, ps); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, readBytes(t, filepath.Join(second, "sidecar", "overlays", "one.tar"))) {
		t.Fatal("overlay tar must be byte-identical across renders")
	}
	names := tarNames(t, first)
	want := map[string]bool{
		"opt/driver/vendor.deb": true, "opt/driver/dll.conf.line": true,
		"opt/driver/meta": true, "opt/driver/etc/sane.d/be.conf": true,
	}
	if len(names) != len(want) {
		t.Fatalf("overlay entries %v", names)
	}
	for _, n := range names {
		if !want[n] {
			t.Fatalf("unexpected overlay entry %q", n)
		}
	}

	// Conflicting pins between profiles: the build refuses.
	ps[1].APK = []string{"shared=9.9"}
	if err := Render(filepath.Join(t.TempDir(), "x"), ps); err == nil ||
		!strings.Contains(err.Error(), "both") {
		t.Fatalf("conflicting pins must fail: %v", err)
	}
	ps[1].APK = []string{"shared=1.0"}

	// Same dst, different bytes: also refused.
	if err := os.WriteFile(filepath.Join(two, "two", "files", "net.conf"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2, err := Load(two, "two")
	if err != nil {
		t.Fatal(err)
	}
	ps[1] = p2
	if err := Render(filepath.Join(t.TempDir(), "y"), ps); err == nil ||
		!strings.Contains(err.Error(), "different bytes") {
		t.Fatalf("conflicting dst bytes must fail: %v", err)
	}
}

func TestDigestShapeHelper(t *testing.T) {
	// guard the digest rule itself (a weak hex64 would let typos pin
	// the wrong rootfs).
	sum := sha256.Sum256([]byte("x"))
	if !hex64(hex.EncodeToString(sum[:])) {
		t.Fatal("real sha256 rejected")
	}
	for _, bad := range []string{"", strings.Repeat("A", 64), strings.Repeat("0", 63), strings.Repeat("g", 64)} {
		if hex64(bad) {
			t.Fatalf("hex64 accepted %q", bad)
		}
	}
}

// --- helpers ----------------------------------------------------------------

func read(t *testing.T, p string) string { return string(readBytes(t, p)) }

func readBytes(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func tarNames(t *testing.T, b []byte) []string {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(b))
	var names []string
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
	}
	return names
}

// TestCheckFixtureBytesAndEmptyRender covers the harness entry point
// (live capture vs profile floor) and the honest empty build.
func TestCheckFixtureBytesAndEmptyRender(t *testing.T) {
	root := filepath.Join("..", "..", "image", "driver-profiles")
	p, err := Load(root, "driverless-stub")
	if err != nil {
		t.Fatal(err)
	}
	list, _ := os.ReadFile(filepath.Join(root, "driverless-stub", p.Fixtures.List))
	caps, _ := os.ReadFile(filepath.Join(root, "driverless-stub", p.Fixtures.Caps))
	if err := p.CheckFixtureBytes(list, caps); err != nil {
		t.Fatalf("live bytes equal to fixtures must pass: %v", err)
	}
	bad := []byte(`  Device: 'escl:http://192.168.1.50:6363/eSCL' is a flatbed scanner
  Source: 'Flatbed' 'Default'
  Resolution: '300'
  Mode: 'Color'
  Page Size: 'A4' 'Letter'
`)
	if err := p.CheckFixtureBytes(list, bad); err == nil {
		t.Fatal("flatbed caps must fail the feeder/auto-duplex floor")
	}

	// Empty enabled set: valid build, honest manifest.
	out := filepath.Join(t.TempDir(), "driver")
	if err := Render(out, nil); err != nil {
		t.Fatal(err)
	}
	man := read(t, filepath.Join(out, "manifest.txt"))
	if !strings.Contains(man, "driver_profiles: none") {
		t.Fatalf("empty manifest = %s", man)
	}
}
