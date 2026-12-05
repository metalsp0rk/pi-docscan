// Command driverprofiles is the image pipeline's one reader of
// scanner-driver profiles (issue #98). The builder calls exactly:
//
//	go run ./cmd/driverprofiles render -dir image/driver-profiles \
//	    -out <stage>/driver [-enabled <file>] [-profiles a,b]
//
// and consumes only the rendered staging tree (see the driverprofiles
// package doc); nothing else in the pipeline parses a profile.
// `validate` is the same gate the builder runs, callable standalone
// (CI, probes). Exit is non-zero on any schema violation.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/metalsp0rk/pi-docscan/internal/driverprofiles"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "validate":
		err = run(os.Args[1], flag.NewFlagSet("validate", flag.ExitOnError))
	case "render":
		err = run(os.Args[1], flag.NewFlagSet("render", flag.ExitOnError))
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: driverprofiles validate|render -dir <driver-profiles> [-enabled <file>] [-profiles slug,slug] [-out <stagedir>]")
	os.Exit(2)
}

func run(cmd string, fs *flag.FlagSet) error {
	dir := fs.String("dir", "image/driver-profiles", "driver-profiles root")
	enabled := fs.String("enabled", "", "enabled-set file (default: <dir>/enabled.txt)")
	profiles := fs.String("profiles", "", "override the enabled set (comma-separated slugs)")
	out := fs.String("out", "", "staging directory to write (render only)")
	if err := fs.Parse(os.Args[2:]); err != nil {
		return err
	}
	if cmd == "render" && *out == "" {
		return fmt.Errorf("render requires -out")
	}
	enabledFile := *enabled
	if enabledFile == "" {
		enabledFile = filepath.Join(*dir, "enabled.txt")
	}
	ps, err := driverprofiles.LoadEnabled(*dir, enabledFile, *profiles)
	if err != nil {
		return err
	}
	if cmd == "validate" {
		fmt.Printf("driver-profiles: %d profile(s) valid\n", len(ps))
		return nil
	}
	if err := driverprofiles.Render(*out, ps); err != nil {
		return err
	}
	fmt.Printf("driver-profiles: rendered %d profile(s) to %s\n", len(ps), *out)
	return nil
}
