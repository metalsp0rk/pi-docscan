// Package driverprofiles reads and enforces the scanner-driver profile
// schema (issue #98, spec § Appliance image → Scanner drivers on
// arm64): device support is DATA, not architecture. A profile is a
// directory under image/driver-profiles/<slug>/ whose profile.yaml
// declares how a device is reached (route), what the image must
// install for it (pins, config, udev, sidecar overlay), and what
// captured scanimage output (fixtures) proves the claim. The image
// builder and the QEMU harness consume profiles ONLY through this
// package — no device-specific conditionals ever enter the pipeline.
package driverprofiles

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Routes are the discovery paths onboarding tries, in order (spec
// § Scanner): driverless (eSCL/WSD via sane-escl) first, then an
// in-tree backend, then the x86 sidecar. "unsupported" is the honest
// outcome a freshly probed profile keeps until classified.
const (
	RouteDriverless  = "driverless"
	RouteNative      = "native"
	RouteSidecar     = "sidecar"
	RouteUnsupported = "unsupported"
)

var routes = []string{RouteDriverless, RouteNative, RouteSidecar, RouteUnsupported}

// slugRE is a profile directory name: lowercase, filesystem-safe,
// bounded — slugs land in image paths and the MANIFEST.
var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// pinRE is one apk pin: name=version, the same grammar as
// image/packages.txt (name first, exactly one '=', no whitespace).
var pinRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*=[^=/]+$`)

// usbIDRE is a lowercase USB vendor:product pair.
var usbIDRE = regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{4}$`)

// Profile is one profile.yaml, validated. Zero values mean "absent";
// strict loading rejects every key this struct does not carry, so a
// typo can never silently drop a requirement (the schema is the
// contract; the pipeline must not guess).
type Profile struct {
	// Slug defaults to the profile directory name.
	Slug string `yaml:"slug"`

	// Match identifies devices the profile claims. All predicates are
	// alternatives: a device matches if ANY matches.
	Match Match `yaml:"match"`

	// Route is the discovery path the profile serves.
	Route string `yaml:"route"`

	// APK lists pins this profile contributes to the image, each
	// name=version (image/packages.txt grammar).
	APK []string `yaml:"apk"`

	// Config are host-side config files installed verbatim: Src is
	// profile-dir-relative, Dst is absolute and inside an allowed tree.
	Config []ConfigFile `yaml:"config"`

	// Sidecar is required iff Route == sidecar, forbidden otherwise.
	Sidecar *Sidecar `yaml:"sidecar"`

	// CapabilityFloor states what the device must offer for the
	// § Scanner table to hold for it; the -A fixture must contain it.
	CapabilityFloor CapabilityFloor `yaml:"capability_floor"`

	// Fixtures are captured scanimage outputs proving the route:
	// a -L listing that resolves the device and the -A capability
	// dump. They live in the profile's testdata/ and are asserted by
	// discovery tests, exactly like the app's own fixtures.
	Fixtures Fixtures `yaml:"fixtures"`

	dir  string // profile directory on disk (set by Load)
	file string // profile.yaml path (error messages)
}

// Match is the device-identity block of a profile.
type Match struct {
	// USB lists USB vendor:product ids (lowercase hex) the device answers to.
	USB []string `yaml:"usb"`
	// Backend is the in-tree SANE backend name (route: native).
	Backend string `yaml:"backend"`
	// URIPattern is a substring a discovered device URI must contain
	// (e.g. "escl:" or "net:192.168.").
	URIPattern string `yaml:"uri_pattern"`
}

// ConfigFile is one host-side file a profile contributes.
type ConfigFile struct {
	Src string `yaml:"src"`
	Dst string `yaml:"dst"`
}

// Sidecar declares the x86 sidecar parts (spec § Appliance image):
// the shared template (image/driver-profiles/_sidecar) builds one
// digest-pinned amd64 rootfs; a profile contributes only the vendor
// bytes and the backend registration — never plumbing.
type Sidecar struct {
	// Template is the shared template directory name; "_sidecar" unless
	// a second template ever exists.
	Template string `yaml:"template"`
	// RootfsSHA256 pins the digest-pinned template rootfs this profile
	// was built against.
	RootfsSHA256 string `yaml:"rootfs_sha256"`
	// VendorDeb is a profile-dir-relative path to the vendor package
	// bytes (a runtime chroot artifact; spec § Limitations keeps it
	// forever out of the app build).
	VendorDeb string `yaml:"vendor_deb"`
	// DLLConfLine is appended to the chroot's dll.conf to enable the
	// vendor backend.
	DLLConfLine string `yaml:"dll_conf_line"`
	// Files are profile-dir-relative backend configs installed into
	// the chroot's /etc/sane.d.
	Files []string `yaml:"files"`
}

// CapabilityFloor is the § Scanner table, per device: what discovery
// must find before a scan is ever offered.
type CapabilityFloor struct {
	// Feeder: the device has an automatic document feeder.
	Feeder bool `yaml:"feeder"`
	// Duplex: "none", "manual" (two passes) or "auto" (one pass).
	Duplex string `yaml:"duplex"`
	// Sizes are page sizes the -A fixture must list (A4, Letter, …).
	Sizes []string `yaml:"sizes"`
}

// Fixtures names the captured outputs inside the profile directory.
type Fixtures struct {
	// List holds `scanimage -L` output containing the device.
	List string `yaml:"list"`
	// Caps holds `scanimage -A -d <device>` output for that device.
	Caps string `yaml:"caps"`
}

// Allowed trees for config destinations. A profile may place files
// where the scanner stack reads them — nowhere else. /var/lib/docscan
// covers sidecar state the service seeds at boot.
var allowedDstPrefixes = []string{"/etc/sane.d/", "/etc/udev/rules.d/", "/etc/conf.d/", "/var/lib/docscan/"}

// Duplex values for the capability floor.
var duplexes = []string{"none", "manual", "auto"}

// Load reads, validates and returns one profile from
// <root>/<slug>/profile.yaml. The directory name must equal the slug.
func Load(root, slug string) (*Profile, error) {
	if !slugRE.MatchString(slug) {
		return nil, fmt.Errorf("driverprofiles: invalid slug %q (must match %s)", slug, slugRE)
	}
	dir := filepath.Join(root, slug)
	file := filepath.Join(dir, "profile.yaml")
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("driverprofiles: read profile: %w", err)
	}
	p := &Profile{dir: dir, file: file}
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true) // the schema is the contract; unknown keys are bugs
	if err := dec.Decode(p); err != nil {
		return nil, fmt.Errorf("driverprofiles: %s: %w", file, err)
	}
	if p.Slug == "" {
		p.Slug = slug
	}
	if p.Slug != slug {
		return nil, fmt.Errorf("driverprofiles: %s: slug %q must equal directory name %q", file, p.Slug, slug)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

// Validate checks every schema rule, including the on-disk artifacts
// the profile points at (fixture files, config sources, vendor bytes).
func (p *Profile) Validate() error {
	where := p.file
	if where == "" {
		where = "profile " + p.Slug
	}
	if !slugRE.MatchString(p.Slug) {
		return fmt.Errorf("driverprofiles: %s: invalid slug", where)
	}
	if !contains(routes, p.Route) {
		return fmt.Errorf("driverprofiles: %s: route %q not one of %s", where, p.Route, strings.Join(routes, "|"))
	}
	if err := p.validateMatch(where); err != nil {
		return err
	}
	for _, pin := range p.APK {
		if !pinRE.MatchString(pin) {
			return fmt.Errorf("driverprofiles: %s: apk pin %q not name=version (packages.txt grammar)", where, pin)
		}
	}
	if err := p.validateConfig(where); err != nil {
		return err
	}
	if err := p.validateSidecar(where); err != nil {
		return err
	}
	if err := p.validateFloor(where); err != nil {
		return err
	}
	return p.validateFixtures(where)
}

func (p *Profile) validateMatch(where string) error {
	if len(p.Match.USB) == 0 && p.Match.Backend == "" && p.Match.URIPattern == "" {
		return fmt.Errorf("driverprofiles: %s: match needs at least one of usb, backend, uri_pattern", where)
	}
	for _, id := range p.Match.USB {
		if !usbIDRE.MatchString(id) {
			return fmt.Errorf("driverprofiles: %s: usb id %q not lowercase vvvv:pppp", where, id)
		}
	}
	if p.Route == RouteNative && p.Match.Backend == "" {
		return fmt.Errorf("driverprofiles: %s: route native requires match.backend", where)
	}
	return nil
}

func (p *Profile) validateConfig(where string) error {
	seen := map[string]bool{}
	for i, cf := range p.Config {
		if cf.Src == "" || cf.Dst == "" {
			return fmt.Errorf("driverprofiles: %s: config[%d] needs both src and dst", where, i)
		}
		if !filepath.IsAbs(cf.Dst) {
			return fmt.Errorf("driverprofiles: %s: config[%d] dst %q must be absolute", where, i, cf.Dst)
		}
		ok := false
		for _, pre := range allowedDstPrefixes {
			if strings.HasPrefix(cf.Dst, pre) && filepath.Clean(cf.Dst) == cf.Dst {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("driverprofiles: %s: config[%d] dst %q outside %s", where, i, cf.Dst, strings.Join(allowedDstPrefixes, ", "))
		}
		if seen[cf.Dst] {
			return fmt.Errorf("driverprofiles: %s: config dst %q listed twice", where, cf.Dst)
		}
		seen[cf.Dst] = true
		if _, err := p.readProfileFile(cf.Src); err != nil {
			return fmt.Errorf("driverprofiles: %s: config[%d] src: %w", where, i, err)
		}
	}
	return nil
}

func (p *Profile) validateSidecar(where string) error {
	if p.Route != RouteSidecar {
		if p.Sidecar != nil {
			return fmt.Errorf("driverprofiles: %s: sidecar block only allowed with route: sidecar", where)
		}
		return nil
	}
	if p.Sidecar == nil {
		return fmt.Errorf("driverprofiles: %s: route sidecar requires a sidecar block", where)
	}
	if p.Sidecar.Template == "" {
		p.Sidecar.Template = DefaultTemplate
	}
	if p.Sidecar.Template != DefaultTemplate {
		return fmt.Errorf("driverprofiles: %s: sidecar template %q must be %q (shared template; overlays live in the profile)", where, p.Sidecar.Template, DefaultTemplate)
	}
	if !hex64(p.Sidecar.RootfsSHA256) {
		return fmt.Errorf("driverprofiles: %s: sidecar.rootfs_sha256 must be 64 lowercase hex (the template digest this profile pins)", where)
	}
	if p.Sidecar.VendorDeb == "" {
		return fmt.Errorf("driverprofiles: %s: sidecar.vendor_deb required (the vendor bytes the chroot installs)", where)
	}
	if _, err := p.readProfileFile(p.Sidecar.VendorDeb); err != nil {
		return fmt.Errorf("driverprofiles: %s: sidecar.vendor_deb: %w", where, err)
	}
	if p.Sidecar.DLLConfLine == "" || strings.ContainsAny(p.Sidecar.DLLConfLine, "\n\r") {
		return fmt.Errorf("driverprofiles: %s: sidecar.dll_conf_line must be one line (the backend name for the chroot's dll.conf)", where)
	}
	for _, f := range p.Sidecar.Files {
		if _, err := p.readProfileFile(f); err != nil {
			return fmt.Errorf("driverprofiles: %s: sidecar file: %w", where, err)
		}
	}
	return nil
}

func (p *Profile) validateFloor(where string) error {
	if !contains(duplexes, p.CapabilityFloor.Duplex) {
		return fmt.Errorf("driverprofiles: %s: capability_floor.duplex %q not one of %s", where, p.CapabilityFloor.Duplex, strings.Join(duplexes, "|"))
	}
	if len(p.CapabilityFloor.Sizes) == 0 {
		return fmt.Errorf("driverprofiles: %s: capability_floor.sizes must name at least one page size the device offers", where)
	}
	return nil
}

func (p *Profile) validateFixtures(where string) error {
	if p.Fixtures.List == "" || p.Fixtures.Caps == "" {
		return fmt.Errorf("driverprofiles: %s: fixtures.list and fixtures.caps are required (captured scanimage output is the proof of the route)", where)
	}
	listRaw, err := p.readProfileFile(p.Fixtures.List)
	if err != nil {
		return fmt.Errorf("driverprofiles: %s: fixtures.list: %w", where, err)
	}
	capsRaw, err := p.readProfileFile(p.Fixtures.Caps)
	if err != nil {
		return fmt.Errorf("driverprofiles: %s: fixtures.caps: %w", where, err)
	}
	return p.checkFixtures(where, string(listRaw), string(capsRaw))
}

// DefaultTemplate is the one shared sidecar template (issue #98:
// profiles contribute overlays, never duplicated plumbing).
const DefaultTemplate = "_sidecar"

func contains(set []string, v string) bool {
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

func hex64(s string) bool { return len(s) == 64 && strings.ToLower(s) == s && allHex(s) }

func allHex(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return s != ""
}

// readProfileFile reads a path relative to the profile directory and
// refuses to escape it (a profile is data, but data must not roam).
func (p *Profile) readProfileFile(rel string) ([]byte, error) {
	if filepath.IsAbs(rel) {
		return nil, fmt.Errorf("path %q must be profile-dir-relative", rel)
	}
	full := filepath.Clean(filepath.Join(p.dir, rel))
	if full != p.dir && !strings.HasPrefix(full, p.dir+string(os.PathSeparator)) {
		return nil, fmt.Errorf("path %q escapes the profile directory", rel)
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("file %q is empty", rel)
	}
	return b, nil
}

// SlugsSorted orders profiles deterministically for rendering.
func SlugsSorted(ps []*Profile) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Slug
	}
	sort.Strings(out)
	return out
}
