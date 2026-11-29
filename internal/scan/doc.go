// Package scan drives scanimage: device discovery by parsing the -L
// listing and the -A capability set, and capture of document-level
// requests — sides, stack, page size — without ever exposing a SANE
// option name to callers (spec § Scanner).
package scan
