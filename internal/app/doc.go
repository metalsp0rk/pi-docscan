// Package app is the screen state machine: it decides which screen is
// showing and what pressing Scan means. It imports no Gio and reaches the
// rest of the system only through interfaces for capture, stages, and
// upload, which keeps the scan flow testable with no panel and no scanner
// (spec § How a scan runs).
package app
