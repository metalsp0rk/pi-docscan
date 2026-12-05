package driverprofiles

import (
	"archive/tar"
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// LoadEnabled resolves which profiles the build ships. The enabled
// set is an explicit list (image/driver-profiles/enabled.txt: one
// slug per line, '#' comments) — "release ships the enabled set"
// means exactly this file, and an empty set is a valid, honest build
// (no device-specific conditionals anywhere).
//
// override (comma-separated slugs, from DOCSCAN_DRIVER_PROFILES)
// replaces the file for dev builds and harness probes.
func LoadEnabled(root, enabledFile, override string) ([]*Profile, error) {
	var slugs []string
	if strings.TrimSpace(override) != "" {
		for _, s := range strings.Split(override, ",") {
			s = strings.TrimSpace(s)
			if s != "" {
				slugs = append(slugs, s)
			}
		}
	} else {
		raw, err := os.ReadFile(enabledFile)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil // no enabled list = no driver profiles
			}
			return nil, fmt.Errorf("driverprofiles: read enabled list: %w", err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
			if line != "" {
				slugs = append(slugs, line)
			}
		}
	}
	seen := map[string]bool{}
	var out []*Profile
	for _, slug := range slugs {
		if seen[slug] {
			return nil, fmt.Errorf("driverprofiles: %s enabled twice", slug)
		}
		seen[slug] = true
		p, err := Load(root, slug)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

// Render writes the builder-facing staging tree for a set of enabled
// profiles into outDir (created fresh). Everything the image pipeline
// consumes is HERE, in this generic shape — mkimage.sh, provision.sh
// and the L1 harness read only these artifacts, never a profile:
//
//	pins.txt                 one apk pin per line (sorted, deduped)
//	files/<dst…>             host config files, dsts under allowed trees
//	sidecar-slugs.txt        slugs contributing a sidecar (may be empty)
//	sidecar/overlays/<slug>.tar   profile overlay for the shared template
//	profiles/<slug>.info     key=value facts per profile (harness oracle)
//	manifest.txt             the MANIFEST.txt block for this build
//
// Conflicts are errors: two profiles pinning one package to different
// versions, or writing different bytes to one dst, is a data bug the
// build must never arbitrate.
func Render(outDir string, profiles []*Profile) error {
	if err := os.RemoveAll(outDir); err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	pins := map[string]string{} // name -> version
	dstBytes := map[string][]byte{}
	var sidecarSlugs []string

	for _, p := range profiles {
		for _, pin := range p.APK {
			name, version, _ := strings.Cut(pin, "=")
			if old, ok := pins[name]; ok && old != version {
				return fmt.Errorf("driverprofiles: profiles pin %s to both %q and %q", name, old, version)
			}
			pins[name] = version
		}
		for _, cf := range p.Config {
			b, err := p.readProfileFile(cf.Src)
			if err != nil {
				return err
			}
			if old, ok := dstBytes[cf.Dst]; ok && !bytes.Equal(old, b) {
				return fmt.Errorf("driverprofiles: profiles write different bytes to %s", cf.Dst)
			}
			dstBytes[cf.Dst] = b
		}
		if p.Route == RouteSidecar {
			sidecarSlugs = append(sidecarSlugs, p.Slug)
			if err := writeOverlay(outDir, p); err != nil {
				return err
			}
		}
		if err := writeInfo(outDir, p); err != nil {
			return err
		}
	}

	pinNames := make([]string, 0, len(pins))
	for n := range pins {
		pinNames = append(pinNames, n)
	}
	sort.Strings(pinNames)
	var pinLines bytes.Buffer
	for _, n := range pinNames {
		fmt.Fprintf(&pinLines, "%s=%s\n", n, pins[n])
	}
	if err := os.WriteFile(filepath.Join(outDir, "pins.txt"), pinLines.Bytes(), 0o644); err != nil {
		return err
	}
	for dst, b := range dstBytes {
		out := filepath.Join(outDir, "files", strings.TrimPrefix(dst, "/"))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(out, b, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(outDir, "sidecar-slugs.txt"),
		[]byte(strings.Join(sidecarSlugs, "\n")+boolNewline(len(sidecarSlugs) > 0)), 0o644); err != nil {
		return err
	}
	return writeManifest(outDir, pins, dstBytes, sidecarSlugs, profiles)
}

func boolNewline(b bool) string {
	if b {
		return "\n"
	}
	return ""
}

// writeOverlay tars the profile's sidecar overlay deterministically
// (sorted names, fixed time/mode): the same profile bytes must render
// to the same digest on every build machine. The layout is the shared
// template's contract (_sidecar/README.md):
//
//	opt/driver/vendor.deb          the vendor package bytes
//	opt/driver/dll.conf.line       the backend name to enable
//	opt/driver/etc/sane.d/<f>      backend config files for the chroot
//	opt/driver/meta               slug + rootfs digest (provenance)
func writeOverlay(outDir string, p *Profile) error {
	type ent struct {
		name string
		body []byte
	}
	deb, err := p.readProfileFile(p.Sidecar.VendorDeb)
	if err != nil {
		return err
	}
	ents := []ent{
		{"opt/driver/vendor.deb", deb},
		{"opt/driver/dll.conf.line", []byte(p.Sidecar.DLLConfLine + "\n")},
		{"opt/driver/meta", []byte("slug=" + p.Slug + "\nrootfs_sha256=" + p.Sidecar.RootfsSHA256 + "\n")},
	}
	for _, f := range p.Sidecar.Files {
		b, err := p.readProfileFile(f)
		if err != nil {
			return err
		}
		ents = append(ents, ent{path.Join("opt/driver/etc/sane.d", filepath.Base(f)), b})
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].name < ents[j].name })

	dir := filepath.Join(outDir, "sidecar", "overlays")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range ents {
		if err := tw.WriteHeader(&tar.Header{
			Name: e.name, Mode: 0o644, Size: int64(len(e.body)),
			Format: tar.FormatPAX,
		}); err != nil {
			return err
		}
		if _, err := tw.Write(e.body); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, p.Slug+".tar"), buf.Bytes(), 0o644)
}

// writeInfo records the per-profile facts the harness asserts against
// the built image (key=value, one profile per file).
func writeInfo(outDir string, p *Profile) error {
	dir := filepath.Join(outDir, "profiles")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "slug=%s\nroute=%s\n", p.Slug, p.Route)
	pins := append([]string(nil), p.APK...)
	sort.Strings(pins)
	for _, pin := range pins {
		fmt.Fprintf(&b, "pin=%s\n", pin)
	}
	dsts := make([]string, len(p.Config))
	for i, cf := range p.Config {
		dsts[i] = cf.Dst
	}
	sort.Strings(dsts)
	for _, d := range dsts {
		fmt.Fprintf(&b, "file=%s\n", d)
	}
	if p.Route == RouteSidecar {
		fmt.Fprintf(&b, "sidecar=%s\n", p.Sidecar.RootfsSHA256)
	}
	return os.WriteFile(filepath.Join(dir, p.Slug+".info"), []byte(b.String()), 0o644)
}

func writeManifest(outDir string, pins map[string]string, dstBytes map[string][]byte, sidecarSlugs []string, profiles []*Profile) error {
	var b strings.Builder
	if len(profiles) == 0 {
		b.WriteString("driver_profiles: none\n")
	} else {
		fmt.Fprintf(&b, "driver_profiles: %d enabled\n", len(profiles))
		for _, p := range profiles {
			nSide := "no"
			if p.Route == RouteSidecar {
				nSide = "yes"
			}
			fmt.Fprintf(&b, "  profile %-20s route=%-12s pins=%d files=%d sidecar=%s\n",
				p.Slug, p.Route, len(p.APK), len(p.Config), nSide)
		}
	}
	fmt.Fprintf(&b, "driver_pins:    %d\n", len(pins))
	fmt.Fprintf(&b, "driver_files:   %d\n", len(dstBytes))
	fmt.Fprintf(&b, "driver_sidecar: %d profile(s)\n", len(sidecarSlugs))
	return os.WriteFile(filepath.Join(outDir, "manifest.txt"), []byte(b.String()), 0o644)
}
