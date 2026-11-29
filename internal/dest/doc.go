// Package dest delivers a finished PDF to its destination: paperless via
// its HTTP API, path to an already-mounted directory, and sftp in pure
// Go. Secrets come from the environment; config carries only the names
// of environment variables (spec § Destinations, § Security).
package dest
