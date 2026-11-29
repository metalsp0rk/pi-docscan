// Command docscan is the document scan panel: it drives the scanner,
// processes the pages, and sends one PDF per job to a destination.
//
// On the appliance it runs fullscreen under cage; in development it runs
// as an ordinary window (spec § Decisions). Configuration loading,
// logging, and the headless --once mode land here as they are built
// (spec § Code shape, issue #19).
package main

import "fmt"

// version is stamped by the build (spec § Build and install).
var version = "dev"

func main() {
	fmt.Println("docscan", version)
}
