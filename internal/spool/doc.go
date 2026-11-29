// Package spool owns the on-disk files of one job — page images, the
// assembled PDF, and meta.json — under {spool.dir}/{job-id}/. SQLite is
// the source of truth for state; the spool holds the bytes
// (spec § Jobs and spool).
package spool
