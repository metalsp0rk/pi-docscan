package driverprofiles

import (
	"fmt"
	"strings"

	"github.com/metalsp0rk/pi-docscan/internal/scan"
)

// checkFixtures proves the route against captured output USING THE
// APP'S OWN DISCOVERY PARSERS (internal/scan): if the app can drive
// these bytes, the profile's claim holds. This is the whole point of
// fixtures — the pipeline never trusts a route the capture does not.
func (p *Profile) checkFixtures(where, listRaw, capsRaw string) error {
	devs, err := scan.ParseDevices(listRaw)
	if err != nil {
		return fmt.Errorf("driverprofiles: %s: fixtures.list does not parse as scanimage -L: %w", where, err)
	}
	if len(devs) == 0 {
		return fmt.Errorf("driverprofiles: %s: fixtures.list discovers no device — the route is not proven", where)
	}
	if p.Route != RouteUnsupported && p.Match.URIPattern != "" {
		found := false
		for _, d := range devs {
			if strings.Contains(d.Name, p.Match.URIPattern) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("driverprofiles: %s: no discovered device contains match.uri_pattern %q", where, p.Match.URIPattern)
		}
	}

	caps, err := scan.ParseCapabilities(capsRaw)
	if err != nil {
		return fmt.Errorf("driverprofiles: %s: fixtures.caps does not parse as scanimage -A: %w", where, err)
	}
	if p.CapabilityFloor.Feeder && !caps.Feeder {
		return fmt.Errorf("driverprofiles: %s: capability_floor claims a feeder but the -A fixture shows none", where)
	}
	if p.CapabilityFloor.Duplex == "auto" && !caps.Duplex {
		return fmt.Errorf("driverprofiles: %s: capability_floor claims auto duplex but the -A fixture shows none", where)
	}
	offered := map[string]bool{}
	for _, v := range caps.PageSizeValues {
		offered[strings.ToLower(v)] = true
	}
	for _, want := range p.CapabilityFloor.Sizes {
		if !offered[strings.ToLower(want)] {
			return fmt.Errorf("driverprofiles: %s: capability_floor claims size %q but the -A fixture never offers it", where, want)
		}
	}
	return nil
}

// CheckFixtureBytes re-runs the fixture proof against caller-supplied
// capture bytes (the harness re-checks live captures against the
// profile's floor with this call; issue #98 harness integration).
func (p *Profile) CheckFixtureBytes(listRaw, capsRaw []byte) error {
	return p.checkFixtures("profile "+p.Slug, string(listRaw), string(capsRaw))
}
