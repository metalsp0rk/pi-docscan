// Package jobs keeps job state in SQLite: the queue, retry state, and
// history. It builds and tests with CGO_ENABLED=0 through a cgo-free
// driver (spec § Jobs and spool).
package jobs
