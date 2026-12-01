package dest

// SFTP delivery (spec § Destinations → sftp): pure-Go SSH through
// golang.org/x/crypto/ssh and github.com/pkg/sftp, so no shell is ever
// opened on the remote host and no kernel mount has to exist first. Host key
// verification is mandatory against a known_hosts file with no
// trust-on-first-use; authentication is a private key or a password read
// from the environment variable NAMED on the destination; the upload is
// write-temp-then-rename in the remote directory.
//
// The client sits behind the sftpClient seam so the upload logic is testable
// without a server; dialing, auth, and error classification are separate,
// independently testable steps.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	hhk "golang.org/x/crypto/ssh/knownhosts"
)

// Fallbacks for hand-built SFTPDelivery values. The config package applies
// the same defaults when a real config loads (spec § Configuration: port 22,
// password_env default DOCSCAN_SFTP_PASSWORD, known_hosts default
// /etc/docscan/known_hosts), so production never consults these. The
// password-env name is restated, not imported: dest must not import config
// because config imports dest.
const (
	defaultSFTPPort        = 22
	defaultSFTPPasswordEnv = "DOCSCAN_SFTP_PASSWORD"

	// sftpQueueReason is the fixed panel sentence for a retryable send
	// (spec § Jobs and spool, § Errors the person sees).
	sftpQueueReason = "Saved on this device. It will send when it can."
)

// hostKeyRejected marks every error produced by this package's host key
// callback so the transport classifier can tell a security failure from a
// network failure. Spec: an unknown or mismatched host key is terminal.
// Never queue — queueing would re-try the same unverified host forever and
// the retry itself is the attack surface.
var hostKeyRejected = errors.New("dest: sftp host key verification failed")

// SFTPDelivery is one resolved sftp destination: everything SendSFTP needs,
// with no secrets. Secret-bearing fields hold the NAMES of environment
// variables, never values (spec § Configuration: config contains names of
// variables, never values; § Security). Port, PasswordEnv, and KnownHosts
// arrive already defaulted by the config package.
type SFTPDelivery struct {
	Template Template // validated sftp path template
	Ctx      Context  // per-job render values

	Host string
	Port int // already defaulted to 22 by config
	User string

	KeyPath       string // empty ⇒ password auth
	PasswordEnv   string // env var NAME (default DOCSCAN_SFTP_PASSWORD)
	PassphraseEnv string // env var NAME, may be ""
	KnownHosts    string // pinned host keys (default /etc/docscan/known_hosts)
}

// SendSFTP uploads the PDF at pdfPath to the sftp destination (spec §
// Destinations → sftp). The resolved remote path is containment-checked by
// ResolvePath, so it stays under the destination's remote root, and the
// upload is write-temp-then-rename, so a consumer never sees a partial file.
//
// Error contract (deliver.go): only transport-level failures queue; host key
// problems, credential problems, configuration problems, and anything
// unknown are terminal, fail closed. Secret values never appear in any
// error; the wrapped causes name files and variable names only.
func SendSFTP(ctx context.Context, d SFTPDelivery, pdfPath string) error {
	finalPath, err := ResolvePath(d.Template, d.Ctx)
	if err != nil {
		return newTerminal("The destination path for this job could not be prepared.", err)
	}
	token, err := jobToken(d.Ctx.JobID)
	if err != nil {
		return newTerminal("This job is not well-formed. The document was not sent.", err)
	}
	hostKeys, err := hostKeyChecker(d.KnownHosts)
	if err != nil {
		// An unreadable or unparseable known_hosts means the host key
		// CANNOT be verified: security first, terminal, never queue.
		return newTerminal("This device could not check the server's host key. Nothing was sent.", err)
	}
	client, err := dialSFTP(ctx, d, hostKeys)
	if err != nil {
		return err // dialSFTP already returned a queued or terminal error
	}
	// Release the transport on every path. After uploadVia returns nil the
	// rename has committed the document: a Close error at that point is
	// transport noise, not a failed send, and surfacing it would mark a
	// delivered job terminal.
	defer func() { _ = client.Close() }()

	dir := path.Dir(finalPath)
	// The temp name is dot-prefixed and carries the job token so concurrent
	// jobs never share a temp file; the leading dot keeps it out of the
	// consumer's way until the rename (spec: write-temp then rename).
	tmpName := "." + path.Base(finalPath) + ".tmp-" + token
	return uploadVia(client, dir, finalPath, pdfPath, tmpName)
}

// sftpWriteFile is the remote-file surface uploadVia needs. *sftp.File
// satisfies it.
type sftpWriteFile interface {
	io.Writer
	io.Closer
}

// sftpClient is the seam under the SFTP client: the tests drive a fake, and
// only realSFTP pulls in the network stack.
type sftpClient interface {
	MkdirAll(path string) error
	Create(path string) (sftpWriteFile, error)
	Rename(oldPath, newPath string) error
	Remove(path string) error
	Close() error
}

// realSFTP adapts the real client pair to the seam. Closing the SFTP session
// does not reliably close the SSH transport underneath, so both are closed
// here and the error is kept for the log.
type realSFTP struct {
	cs   *sftp.Client
	conn *ssh.Client
}

func (r *realSFTP) MkdirAll(p string) error { return r.cs.MkdirAll(p) }

func (r *realSFTP) Create(p string) (sftpWriteFile, error) {
	f, err := r.cs.Create(p)
	if err != nil {
		// A typed-nil *sftp.File must not escape as a non-nil interface.
		return nil, err
	}
	return f, nil
}

func (r *realSFTP) Rename(oldPath, newPath string) error { return r.cs.Rename(oldPath, newPath) }

func (r *realSFTP) Remove(p string) error { return r.cs.Remove(p) }

func (r *realSFTP) Close() error {
	err := r.cs.Close()
	if cerr := r.conn.Close(); err == nil {
		err = cerr
	}
	return err
}

// sftpDialTimeout bounds the TCP connect and the SSH handshake. The upload
// itself is not bounded by it (the deadline is cleared after the
// handshake): a slow archive over a slow link is legitimate; a slow hello
// is not.
const sftpDialTimeout = 10 * time.Second

// dialSFTP performs dial plus auth and returns a live client. The host key
// callback is injected so this function cannot forget verification; every
// error leaving it is already classified queued or terminal. x/crypto/ssh
// has no context-aware Dial, so we dial with net.Dialer.DialContext (which
// honors cancellation) and hand the live connection to ssh.NewClientConn.
func dialSFTP(ctx context.Context, d SFTPDelivery, hostKeys ssh.HostKeyCallback) (sftpClient, error) {
	auths, err := authMethods(d)
	if err != nil {
		return nil, err // already terminal: key or env resolution failed locally
	}
	addr := addrFor(d)
	conn, err := (&net.Dialer{Timeout: sftpDialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, classifyTransportError(err)
	}
	if err := conn.SetDeadline(time.Now().Add(sftpDialTimeout)); err != nil {
		_ = conn.Close()
		return nil, classifyTransportError(err)
	}
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User:            d.User,
		Auth:            auths,
		HostKeyCallback: hostKeys,
	})
	if err != nil {
		_ = conn.Close()
		return nil, classifyTransportError(err)
	}
	_ = conn.SetDeadline(time.Time{}) // uploads keep their own pace
	client := ssh.NewClient(sc, chans, reqs)
	cs, err := sftp.NewClient(client)
	if err != nil {
		// The transport worked but SFTP was refused (for example the
		// subsystem is off): not a transient network condition, so the
		// classifier's fail-closed default (terminal) applies.
		_ = client.Close()
		return nil, classifyTransportError(err)
	}
	return &realSFTP{cs: cs, conn: client}, nil
}

// hostKeyChecker loads the pinned keys and wraps the known_hosts callback so
// every verification failure — unknown key, mismatched key, anything —
// carries the hostKeyRejected marker. There is no trust-on-first-use path
// (spec § Destinations → sftp). A missing or unparseable known_hosts file is
// a config error and surfaces here as an error, which SendSFTP turns into a
// terminal failure.
func hostKeyChecker(knownHostsPath string) (ssh.HostKeyCallback, error) {
	inner, err := hhk.New(knownHostsPath)
	if err != nil {
		return nil, fmt.Errorf("sftp known_hosts %s: %w", knownHostsPath, err)
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := inner(hostname, remote, key); err != nil {
			return fmt.Errorf("%w: %w", hostKeyRejected, err)
		}
		return nil
	}, nil
}

// addrFor builds the dial address. Remote paths are POSIX "path"; the
// address is net.JoinHostPort so IPv6 hosts bracket correctly. Port is 0
// only for hand-built deliveries; config always defaults it to 22.
func addrFor(d SFTPDelivery) string {
	port := d.Port
	if port == 0 {
		port = defaultSFTPPort
	}
	return net.JoinHostPort(d.Host, strconv.Itoa(port))
}

// classifyTransportError turns a transport-layer error into the two verdicts
// deliver.go understands. A network-level failure means the document waits:
// the spool is intact and the temp file is removed, so a retry cannot
// duplicate anything. Everything else — host key, credentials, cancellation,
// and anything unknown — is terminal (fail closed): a duplicate or a
// compromised channel is worse than a job that waits for the person.
func classifyTransportError(err error) error {
	switch {
	case isHostKeyFailure(err):
		return newTerminal("The server's host key did not match the pinned key in known_hosts. Nothing was sent.", err)
	case errors.Is(err, context.Canceled):
		// The job or the program was cancelled: never queue. A stale spool
		// re-queues on restart without a stored task id anyway (spec § Jobs
		// and spool).
		return newTerminal("The send was cancelled.", err)
	case errors.Is(err, context.DeadlineExceeded):
		return &QueueError{Reason: sftpQueueReason, Err: err}
	case isAuthRejected(err):
		// The password and key live in the right places; if the server says
		// no, a human has to change one. A retry would lock accounts.
		return newTerminal("The server rejected the scanner's credentials.", err)
	case isRetryableNetwork(err):
		return &QueueError{Reason: sftpQueueReason, Err: err}
	default:
		return newTerminal("The document could not be sent.", err)
	}
}

// isHostKeyFailure reports an error that came out of host key verification.
// The hostKeyChecker wrapper puts the sentinel in the chain, and the
// handshake preserves it (x/crypto/ssh wraps callback failures with %w).
// This is terminal; and since every unknown error is also terminal, a
// missed match here still fails closed.
func isHostKeyFailure(err error) bool {
	return errors.Is(err, hostKeyRejected)
}

// isAuthRejected reports the ssh library's "authentication refused" error.
// Current x/crypto/ssh builds it as a formatted error ("ssh: unable to
// authenticate, attempted methods ..., no supported methods remain"), not
// a typed one; the message lists attempted METHOD names, never secret
// values.
func isAuthRejected(err error) bool {
	return strings.Contains(err.Error(), "unable to authenticate")
}

// isRetryableNetwork recognises the transient dial failures: timeouts, DNS
// misses, and the unreachable-host errnos. Spec § Configuration treats a
// missing destination host as "jobs queue", not "jobs fail".
func isRetryableNetwork(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	switch {
	case errors.Is(err, syscall.ECONNREFUSED),
		errors.Is(err, syscall.ETIMEDOUT),
		errors.Is(err, syscall.EHOSTUNREACH),
		errors.Is(err, syscall.ENETDOWN),
		errors.Is(err, syscall.EAGAIN),
		errors.Is(err, syscall.EHOSTDOWN):
		return true
	}
	// A pure-Go resolver reports DNS failure as a bare string error, not a
	// *net.DNSError, when cgo-free resolution is used.
	return strings.Contains(err.Error(), "no such host")
}

// authMethods picks the auth order from config: a private key wins when
// key_path is set; otherwise the password comes from the env var NAMED on
// the destination, which is exactly why the name is configured per
// destination (spec: two SFTP destinations never share a secret by accident).
func authMethods(d SFTPDelivery) ([]ssh.AuthMethod, error) {
	if d.KeyPath != "" {
		signer, err := loadSigner(d)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	password, err := resolvePassword(d)
	if err != nil {
		return nil, err
	}
	return []ssh.AuthMethod{ssh.Password(password)}, nil
}

// loadSigner reads and parses the destination's private key. A passphrase,
// when one is needed, comes from the env var named by passphrase_env. None
// of the error paths can carry the passphrase or the key bytes: the wrapped
// causes name the config field and the file only.
func loadSigner(d SFTPDelivery) (ssh.Signer, error) {
	pem, err := os.ReadFile(d.KeyPath)
	if err != nil {
		return nil, newTerminal("The SSH key for this destination could not be read from this device.", err)
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err == nil {
		return signer, nil
	}
	var pme *ssh.PassphraseMissingError
	if errors.As(err, &pme) {
		passphrase, perr := resolvePassphrase(d)
		if perr != nil {
			return nil, perr
		}
		signer, perr := ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
		if perr != nil {
			return nil, newTerminal("The SSH key passphrase did not work. The document was not sent.", perr)
		}
		return signer, nil
	}
	return nil, newTerminal("The SSH key for this destination could not be parsed.", err)
}

// resolvePassword reads the password from the environment variable NAMED on
// the destination. A missing or empty variable is terminal and names the
// variable so the operator can fix it — spec § Configuration: never log the
// values, and the panel shows fixed sentences only.
func resolvePassword(d SFTPDelivery) (string, error) {
	name := d.PasswordEnv
	if name == "" {
		name = defaultSFTPPasswordEnv
	}
	value := os.Getenv(name)
	if value == "" {
		return "", newTerminal(
			fmt.Sprintf("The SFTP password is not set in the %s environment variable.", name),
			fmt.Errorf("environment variable %s is not set or empty", name))
	}
	return value, nil
}

// resolvePassphrase reads the key passphrase from the env var named by
// passphrase_env, with the same naming rule as resolvePassword: an error
// says which variable to set and never carries a value.
func resolvePassphrase(d SFTPDelivery) (string, error) {
	if d.PassphraseEnv == "" {
		return "", newTerminal(
			"The SSH key is encrypted. Set passphrase_env on the destination to the name of the environment variable that holds the passphrase.",
			errors.New("destination has no passphrase_env configured"))
	}
	value := os.Getenv(d.PassphraseEnv)
	if value == "" {
		return "", newTerminal(
			fmt.Sprintf("The SSH key passphrase is not set in the %s environment variable.", d.PassphraseEnv),
			fmt.Errorf("environment variable %s is not set or empty", d.PassphraseEnv))
	}
	return value, nil
}

// uploadVia writes localPath to dir/tmpName and renames it onto finalPath.
// The rename IS the atomicity guarantee: SFTP offers no fsync, and spec §
// Destinations → sftp asks for write-temp-then-rename only. A reader on the
// remote side never observes a partial document, and a failed attempt leaves
// the named file untouched.
//
// dir comes from path.Dir of the ResolvePath output, so every directory
// creation stays under the destination's remote root. MkdirAll takes no
// mode: the file server's umask decides (spec leaves remote permissions to
// the server).
func uploadVia(client sftpClient, dir, finalPath, localPath, tmpName string) error {
	if err := client.MkdirAll(dir); err != nil {
		return classifyTransportError(err)
	}
	tmpPath := path.Join(dir, tmpName)
	remote, err := client.Create(tmpPath)
	if err != nil {
		return classifyTransportError(err)
	}
	if err := writeRemote(remote, localPath); err != nil {
		// Best-effort cleanup. A leftover temp file would be untidy but
		// harmless — it is dot-prefixed, never renamed, and the next
		// attempt truncates its own name. Cleanup errors deliberately do
		// not replace err, so errors.Is still finds the real cause.
		_ = remote.Close()
		_ = client.Remove(tmpPath)
		return err
	}
	if err := remote.Close(); err != nil {
		_ = client.Remove(tmpPath)
		return classifyTransportError(err)
	}
	if err := client.Rename(tmpPath, finalPath); err != nil {
		_ = client.Remove(tmpPath)
		return classifyTransportError(err)
	}
	return nil
}

// writeRemote copies the local PDF to the already-created remote temp. A
// local read failure is terminal — the spool copy is gone and a retry has
// nothing to send. A write failure is transport-level and classifies: a drop
// mid-stream queues, and because the spool copy is intact and the temp file
// is removed, the retry cannot duplicate anything.
func writeRemote(dst io.Writer, localPath string) error {
	src, err := os.Open(localPath)
	if err != nil {
		return newTerminal("The spooled document could not be read from this device.", err)
	}
	defer func() { _ = src.Close() }()
	if _, err := io.Copy(dst, src); err != nil {
		return classifyTransportError(err)
	}
	return nil
}
