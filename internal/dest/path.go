package dest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"syscall"
)

// Perms for path-destination output, per issue #10: dated folders are
// traversable by whoever consumes the share; the PDFs are world-readable but
// not world-writable.
const (
	dirPerm  = 0o755
	filePerm = 0o644
)

// queueReason is the panel sentence for a retryable delivery failure
// (spec § Display: "Upload retryable — Saved on this device. It will send
// when it can."). It is the only thing the person sees; the errno stays in
// the log via QueueError.Err.
const queueReason = "Saved on this device. It will send when it can."

// PathDelivery is one send to a path destination: the parsed config `path`
// template and the per-job values that resolve it (spec § Destinations →
// path). SMB, NFS, and AFP shares are path destinations once the operating
// system has mounted them; this code never learns which one it is writing
// to — the mount must already be there (issue #10).
type PathDelivery struct {
	Template Template // parsed path template (config key `path`), e.g. "/mnt/scans/{date}/{name}"
	Ctx      Context  // per-job values

	// RequireMount (config key `require_mount`, default true) refuses to
	// write when the destination's static root is not an actual mountpoint
	// (issue #32): an unmounted /mnt/scans is just a directory on internal
	// storage, and MkdirAll there would silently land documents on the
	// wrong disk. Set false only for intentional bind mounts.
	RequireMount bool
}

// mountRoot returns the destination's static root — the template text
// before its first placeholder, cut back to the last complete path element
// — or "" when nothing checkable is left (a relative or placeholder-first
// template). Checking this ancestor proves the mount the deeper,
// placeholder-built folders live on. Pure, so unit-tested directly.
func mountRoot(t Template) string {
	raw := t.Raw()
	lit := raw
	if i := strings.IndexByte(raw, '{'); i >= 0 {
		lit = raw[:i]
	}
	if j := strings.LastIndexByte(lit, '/'); j >= 0 {
		lit = lit[:j]
	} else {
		return ""
	}
	if lit == "" { // template lived directly under "/"
		return "/"
	}
	return lit
}

// mountedReport is the answer plus the errno for the log line; the panel
// only ever sees the retry sentence (spec § Display).
type mountedReport struct {
	Mounted bool
	Err     error
}

// mounted reports whether dir is the top of an actual filesystem mount:
// its st_dev differs from its parent's, or statfs reports a different fsid
// (issue #32 — an empty mountpoint shares both with its parent because it
// IS the parent's filesystem). Any stat failure counts as not mounted: a
// vanished or not-yet-present root is exactly the state the guard protects
// against, and "share temporarily down" is a queue verdict by spec.
func mounted(dir string) mountedReport {
	if dir == "/" { // the root filesystem is always mounted
		return mountedReport{Mounted: true}
	}
	var dirSt, parSt syscall.Stat_t
	if err := syscall.Stat(dir, &dirSt); err != nil {
		return mountedReport{Err: err}
	}
	if err := syscall.Stat(path.Dir(dir), &parSt); err != nil {
		return mountedReport{Err: err}
	}
	if dirSt.Dev != parSt.Dev {
		return mountedReport{Mounted: true}
	}
	var dirSfs, parSfs syscall.Statfs_t
	if err := syscall.Statfs(dir, &dirSfs); err != nil {
		return mountedReport{Err: err}
	}
	if err := syscall.Statfs(path.Dir(dir), &parSfs); err != nil {
		return mountedReport{Err: err}
	}
	if dirSfs.Fsid != parSfs.Fsid {
		return mountedReport{Mounted: true}
	}
	return mountedReport{}
}

// SendPath copies the finished PDF (pdfPath in the local spool; the spool
// keeps its copy) to the path the template resolves to. The write is atomic
// per spec § Destinations → path: contents are staged in a temp file in the
// same directory, fsynced, then renamed onto the final name, so a consumer
// watching the share never reads a partial file. Per-date folders created by
// the template are made as needed against the mounted filesystem.
//
// Error verdicts follow spec § Jobs and spool: a mount that is absent,
// timed out, or churned underneath us queues the job (*QueueError), a
// permission or capacity failure is terminal (a retry would only burn the
// person's time), and anything unspecified fails closed (deliver.go). The
// resolved path is containment-checked by ResolvePath.
func SendPath(ctx context.Context, d PathDelivery, pdfPath string) error {
	finalPath, err := ResolvePath(d.Template, d.Ctx)
	if err != nil {
		// A bad template or a corrupt job id: terminal, never queue.
		return queueVerdict(err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The mountpoint guard (issue #32): write nothing when the static root
	// is not a mount. An empty mountpoint would otherwise take MkdirAll's
	// word and land the PDF on internal storage — silently the wrong disk.
	// Queue, don't fail: the operator's mount command may simply be late
	// (spec § Destinations → path: "the mount must already be present").
	if d.RequireMount {
		if root := mountRoot(d.Template); root != "" {
			if rep := mounted(root); !rep.Mounted {
				cause := rep.Err
				if cause == nil {
					cause = fmt.Errorf("%s: %w", root, syscall.ENODEV)
				}
				return &QueueError{Reason: queueReason, Err: cause}
			}
		}
	}
	// The local spool read is copied whole first so a missing or unreadable
	// source fails the job outright (terminal) before anything is touched
	// on the destination mount.
	data, err := os.ReadFile(pdfPath)
	if err != nil {
		return newTerminal("The saved document could not be read.", err)
	}
	dir := path.Dir(finalPath)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return queueVerdict(err)
	}
	temp, err := tempPath(finalPath, d.Ctx.JobID)
	if err != nil {
		return queueVerdict(err)
	}
	// The temp name is deterministic per job, so an interrupted earlier
	// attempt of this same job may have left one behind; clear it because
	// the O_EXCL open below refuses to reuse it.
	_ = os.Remove(temp)
	if err := writeSynced(temp, data); err != nil {
		os.Remove(temp) // best effort; the temp name belongs to this job
		return queueVerdict(err)
	}
	if err := ctx.Err(); err != nil {
		os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, finalPath); err != nil {
		os.Remove(temp)
		return queueVerdict(err)
	}
	fsyncDir(dir)
	return nil
}

// tempPath names the staging file for one job in the final path's directory:
// "." + base + ".tmp-" + the {job} token (render.go's jobToken), so it is
// hidden, sits on the same filesystem as the rename target, and is the same
// on every retry of the same job.
func tempPath(finalPath, jobID string) (string, error) {
	token, err := jobToken(jobID)
	if err != nil {
		return "", err
	}
	return path.Join(path.Dir(finalPath), "."+path.Base(finalPath)+".tmp-"+token), nil
}

// writeSynced creates the staging file exclusively (O_EXCL: never clobber),
// writes data, and fsyncs before closing, so the bytes are durable on the
// target before the rename publishes the final name (spec § Destinations →
// path).
func writeSynced(temp string, data []byte) error {
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// fsyncDir flushes the directory entry the rename created so the new file
// survives a power loss. Some FUSE-backed mounts refuse directory syncs
// (EROFS and friends); that durability hint is cosmetic there, so every
// error is ignored.
func fsyncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	f.Close()
}

// queueVerdict is the path destination's error classifier (issue #10). It is
// pure — no IO — so the table is unit-tested against raw errnos.
//
// Queued (spec § Destinations → path: queued, not failed, on "no such
// device" or a timeout): ENODEV and ENXIO are that "no such device" family;
// ETIMEDOUT is a mount that stopped answering; ESTALE and EAGAIN mean an NFS
// mount churned or locked under us and a later attempt can succeed; the
// network errnos ENETDOWN, EHOSTDOWN, and EHOSTUNREACH cover dead network
// mounts.
//
// Terminal: EACCES and EPERM (the person cannot write to that share),
// ENOSPC (the volume is full; retrying will not fix it soon), and — fail
// closed per deliver.go — everything else, including EIO: the spec does not
// list it as retryable, and guessing wrong risks a duplicate document.
//
// context.Canceled is propagated unwrapped: the worker treats cancellation
// specially and must never read it as a queue verdict.
func queueVerdict(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	switch {
	case errors.Is(err, syscall.ENODEV),
		errors.Is(err, syscall.ENXIO),
		errors.Is(err, syscall.ETIMEDOUT),
		errors.Is(err, syscall.EAGAIN),
		errors.Is(err, syscall.ESTALE),
		errors.Is(err, syscall.ENETDOWN),
		errors.Is(err, syscall.ENETUNREACH),
		errors.Is(err, syscall.EHOSTDOWN),
		errors.Is(err, syscall.EHOSTUNREACH):
		return &QueueError{Reason: queueReason, Err: err}
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return newTerminal("Not allowed to write to that share.", err)
	case errors.Is(err, syscall.ENOSPC):
		return newTerminal("The target volume is full.", err)
	default:
		return newTerminal("The document could not be sent.", err)
	}
}
