package dest

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	hhk "golang.org/x/crypto/ssh/knownhosts"
)

// Loopback SFTP tests (issue #18): a real SSH server speaking the real SFTP
// subsystem over 127.0.0.1, so dialing, host-key pinning, both auth methods,
// the realSFTP adapter, and SendSFTP's temp-then-rename all run for real.
// Spec § Destinations → sftp says no kernel mount and no shell — the test
// proves the pure-Go claim end to end. "real paperless/real servers" stays
// out of the bars in spirit; this is still loopback, hermetic, no network.

type sftpTestServer struct {
	t        *testing.T
	host     string
	port     int
	hostKey  ssh.PublicKey
	root     string
	user     string
	password string // "" rejects passwords; publickey accepts any presented key
	pubkeyOK bool
}

func newSFTPTestServer(t *testing.T, password string, pubkeyOK bool) *sftpTestServer {
	t.Helper()
	s := &sftpTestServer{t: t, user: "scanner", password: password, pubkeyOK: pubkeyOK}
	s.root = t.TempDir()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	s.hostKey = hostKey

	cfg := &ssh.ServerConfig{}
	if password != "" {
		cfg.PasswordCallback = func(_ ssh.ConnMetadata, got []byte) (*ssh.Permissions, error) {
			if string(got) == s.password {
				return nil, nil
			}
			return nil, errors.New("password rejected")
		}
	}
	if pubkeyOK {
		cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, _ ssh.PublicKey) (*ssh.Permissions, error) {
			return nil, nil
		}
	}
	cfg.AddHostKey(ssh.Signer(mustSigner(t, priv)))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.host, s.port = ln.Addr().(*net.TCPAddr).IP.String(), ln.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			n, err := ln.Accept()
			if err != nil {
				return // listener closed
			}
			go s.serve(n, cfg)
		}
	}()
	return s
}

func (s *sftpTestServer) serve(n net.Conn, cfg *ssh.ServerConfig) {
	defer n.Close()
	_ = n.SetDeadline(time.Now().Add(30 * time.Second)) // test-scoped leash
	sc, chans, reqs, err := ssh.NewServerConn(n, cfg)
	if err != nil {
		return // auth rejected or hello died: expected in negative tests
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "only sessions")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			return
		}
		go s.serveSession(ch, requests)
	}
}

func (s *sftpTestServer) serveSession(ch ssh.Channel, requests <-chan *ssh.Request) {
	defer ch.Close()
	for req := range requests {
		if req.Type != "subsystem" {
			// "shell" and friends: refuse — docscan never asks for them,
			// and refusing here is part of what the test proves.
			_ = req.Reply(false, nil)
			continue
		}
		var msg struct{ Name string }
		if err := ssh.Unmarshal(req.Payload, &msg); err != nil || msg.Name != "sftp" {
			_ = req.Reply(false, nil)
			continue
		}
		_ = req.Reply(true, nil)
		server, err := sftp.NewServer(ch)
		if err != nil {
			return
		}
		_ = server.Serve()
		server.Close()
		return
	}
}

func (s *sftpTestServer) delivery(t *testing.T, kh string) SFTPDelivery {
	t.Helper()
	return SFTPDelivery{
		Template:    pathTemplate(t, s.root+"/{name}"),
		Ctx:         testCtx(testJob),
		Host:        s.host,
		Port:        s.port,
		User:        s.user,
		PasswordEnv: "DOCSCAN_TEST_SFTP_PASSWORD",
		KnownHosts:  kh,
	}
}

// localFinal is where the loopback server (which serves the real local
// filesystem by absolute path) must have placed the document.
func (s *sftpTestServer) localFinal(t *testing.T, d SFTPDelivery) string {
	t.Helper()
	p, err := ResolvePath(d.Template, d.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.FromSlash(p)
}

// mustSigner wraps an ed25519 key as an ssh.Signer (test-only shortcut via
// PKCS#8 DER, no PEM round trip needed).
func mustSigner(t *testing.T, priv ed25519.PrivateKey) ssh.Signer {
	t.Helper()
	k, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// encryptPKCS8 writes a passphrase-protected PEM private key (legacy DEK
// header, the format ssh.ParsePrivateKeyWithPassphrase accepts) and returns
// its path.
func encryptPKCS8(t *testing.T, dir, passphrase string) string {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block, err := x509.EncryptPEMBlock(rand.Reader, "RSA PRIVATE KEY",
		x509.MarshalPKCS1PrivateKey(rsaKey), []byte(passphrase), x509.PEMCipher3DES)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "id_rsa_enc")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// knownHosts writes a known_hosts pinning the server's real key (or a
// deliberately different one) and returns the path.
func (s *sftpTestServer) knownHosts(t *testing.T, key ssh.PublicKey) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "known_hosts")
	addr := net.JoinHostPort(s.host, fmt.Sprint(s.port))
	line := hhk.Line([]string{addr}, key)
	if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSendSFTPLoopbackPasswordAuth(t *testing.T) {
	s := newSFTPTestServer(t, "hunter2", false)
	t.Setenv("DOCSCAN_TEST_SFTP_PASSWORD", "hunter2")
	src := writeSourcePDF(t, "%PDF-1.4 over the wire\n")

	d := s.delivery(t, s.knownHosts(t, s.hostKey))
	if err := SendSFTP(context.Background(), d, src); err != nil {
		t.Fatalf("SendSFTP: %v", err)
	}
	// The template resolves to <root>/<name>.pdf under the server's real
	// filesystem (the loopback server serves the host FS by absolute path).
	final := s.localFinal(t, d)
	b, err := os.ReadFile(final)
	if err != nil {
		t.Fatalf("delivered file missing: %v", err)
	}
	if string(b) != "%PDF-1.4 over the wire\n" {
		t.Errorf("delivered bytes = %q", b)
	}
	// The dot-prefixed temp name is gone: rename committed the document.
	ents, _ := os.ReadDir(s.root)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("leftover temp %q", e.Name())
		}
	}
}

func TestSendSFTPLoopbackNestedDirs(t *testing.T) {
	// {date} folder exercises real MkdirAll over SFTP.
	s := newSFTPTestServer(t, "hunter2", false)
	t.Setenv("DOCSCAN_TEST_SFTP_PASSWORD", "hunter2")
	src := writeSourcePDF(t, "%PDF-1.4 nested\n")
	d := s.delivery(t, s.knownHosts(t, s.hostKey))
	d.Template = pathTemplate(t, s.root+"/{date}/{name}")
	if err := SendSFTP(context.Background(), d, src); err != nil {
		t.Fatalf("SendSFTP: %v", err)
	}
	final := filepath.Join(s.root, "2026-01-02", filepath.Base(s.localFinal(t, d)))
	if _, err := os.Stat(final); err != nil {
		t.Fatalf("nested delivery missing: %v", err)
	}
}

func TestSendSFTPLoopbackWrongHostKeyTerminal(t *testing.T) {
	s := newSFTPTestServer(t, "hunter2", false)
	t.Setenv("DOCSCAN_TEST_SFTP_PASSWORD", "hunter2")
	src := writeSourcePDF(t, "x\n")
	// Pin a DIFFERENT key than the server presents.
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _ := ssh.NewPublicKey(other)
	_ = err
	err = SendSFTP(context.Background(), s.delivery(t, s.knownHosts(t, otherPub)), src)
	if err == nil {
		t.Fatal("mismatched host key must never send")
	}
	if IsQueue(err) {
		t.Fatalf("host key mismatch must be terminal, got queue: %v", err)
	}
	if !errors.Is(err, hostKeyRejected) {
		t.Errorf("err %v must carry hostKeyRejected", err)
	}
	if !strings.Contains(err.Error(), "host key did not match") {
		t.Errorf("panel sentence missing: %v", err)
	}
}

func TestSendSFTPLoopbackAuthRejectedTerminal(t *testing.T) {
	s := newSFTPTestServer(t, "hunter2", false)
	t.Setenv("DOCSCAN_TEST_SFTP_PASSWORD", "wrong")
	err := SendSFTP(context.Background(), s.delivery(t, s.knownHosts(t, s.hostKey)), writeSourcePDF(t, "x\n"))
	if err == nil || IsQueue(err) {
		t.Fatalf("rejected credentials must be terminal, got %v", err)
	}
	if !strings.Contains(err.Error(), "rejected the scanner's credentials") {
		t.Errorf("reason = %v", err)
	}
}

func TestSendSFTPLoopbackMissingPasswordEnvTerminal(t *testing.T) {
	s := newSFTPTestServer(t, "hunter2", false)
	err := SendSFTP(context.Background(), s.delivery(t, s.knownHosts(t, s.hostKey)), writeSourcePDF(t, "x\n"))
	if err == nil || IsQueue(err) {
		t.Fatalf("missing password env must be terminal, got %v", err)
	}
	if !strings.Contains(err.Error(), "DOCSCAN_TEST_SFTP_PASSWORD") {
		t.Errorf("error must name the variable: %v", err)
	}
}

func TestSendSFTPLoopbackConnectionRefusedQueues(t *testing.T) {
	// Bind then close a listener: a port nothing listens on → ECONNREFUSED
	// → queue verdict (spec § Startup: host down means jobs queue).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()
	t.Setenv("DOCSCAN_TEST_SFTP_PASSWORD", "whatever")
	d := SFTPDelivery{
		Template:    pathTemplate(t, "/upload/{name}"),
		Ctx:         testCtx(testJob),
		Host:        "127.0.0.1",
		Port:        addr.Port,
		User:        "scanner",
		PasswordEnv: "DOCSCAN_TEST_SFTP_PASSWORD",
		KnownHosts:  filepath.Join(t.TempDir(), "kh"),
	}
	// known_hosts only has to load with a syntactically real pin; dialing
	// fails on ECONNREFUSED before keys are ever compared.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.KnownHosts,
		[]byte(hhk.Line([]string{net.JoinHostPort("127.0.0.1", fmt.Sprint(addr.Port))}, pubKey)), 0o600); err != nil {
		t.Fatal(err)
	}
	err = SendSFTP(context.Background(), d, writeSourcePDF(t, "x\n"))
	if !IsQueue(err) {
		t.Fatalf("refused connection must queue, got %v", err)
	}
}

func TestSendSFTPLoopbackKeyAuthWithPassphrase(t *testing.T) {
	s := newSFTPTestServer(t, "", true) // publickey-only server
	pass := "correct horse"
	keyPath := encryptPKCS8(t, t.TempDir(), pass)
	t.Setenv("DOCSCAN_TEST_PASSPHRASE", pass)
	var err error

	d := s.delivery(t, s.knownHosts(t, s.hostKey))
	d.KeyPath = keyPath
	d.PassphraseEnv = "DOCSCAN_TEST_PASSPHRASE"
	d.PasswordEnv = ""

	if err := SendSFTP(context.Background(), d, writeSourcePDF(t, "keyed\n")); err != nil {
		t.Fatalf("SendSFTP with passphrase key: %v", err)
	}
	if _, err := os.Stat(s.localFinal(t, d)); err != nil {
		t.Fatalf("delivered file missing: %v", err)
	}

	// Wrong passphrase: terminal, names the failure, sends nothing.
	t.Setenv("DOCSCAN_TEST_PASSPHRASE", "wrong horse")
	err = SendSFTP(context.Background(), d, writeSourcePDF(t, "keyed\n"))
	if err == nil || IsQueue(err) || !strings.Contains(err.Error(), "passphrase did not work") {
		t.Fatalf("bad passphrase must be terminal with its sentence, got %v", err)
	}
}

func TestSendSFTPLoopbackEncryptedKeyNoPassphraseEnv(t *testing.T) {
	s := newSFTPTestServer(t, "", true)
	keyPath := encryptPKCS8(t, t.TempDir(), "some passphrase")
	var err error
	d := s.delivery(t, s.knownHosts(t, s.hostKey))
	d.KeyPath, d.PasswordEnv, d.PassphraseEnv = keyPath, "", ""
	err = SendSFTP(context.Background(), d, writeSourcePDF(t, "x\n"))
	if err == nil || IsQueue(err) || !strings.Contains(err.Error(), "is encrypted") {
		t.Fatalf("encrypted key without passphrase_env: %v", err)
	}
}

func TestSendSFTPUnparseableKeyTerminal(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "junk.key")
	if err := os.WriteFile(keyPath, []byte("-----BEGIN PRIVATE KEY-----\nnot base64 at all\n-----END PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := SFTPDelivery{
		Template:   pathTemplate(t, "/upload/{name}"),
		Ctx:        testCtx(testJob),
		Host:       "127.0.0.1",
		Port:       1, // never dialed: local key load fails first
		User:       "scanner",
		KeyPath:    keyPath,
		KnownHosts: filepath.Join(t.TempDir(), "kh"),
	}
	pub, _, kerr := ed25519.GenerateKey(rand.Reader)
	if kerr != nil {
		t.Fatal(kerr)
	}
	pubKey, kerr := ssh.NewPublicKey(pub)
	if kerr != nil {
		t.Fatal(kerr)
	}
	if err := os.WriteFile(d.KnownHosts, []byte(hhk.Line([]string{"[127.0.0.1]:1"}, pubKey)), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SendSFTP(context.Background(), d, writeSourcePDF(t, "x\n"))
	if err == nil || IsQueue(err) || !strings.Contains(err.Error(), "could not be parsed") {
		t.Fatalf("junk key must be terminal: %v", err)
	}
}

func TestSendSFTPContextCancelledTerminal(t *testing.T) {
	s := newSFTPTestServer(t, "hunter2", false)
	t.Setenv("DOCSCAN_TEST_SFTP_PASSWORD", "hunter2")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := SendSFTP(ctx, s.delivery(t, s.knownHosts(t, s.hostKey)), writeSourcePDF(t, "x\n"))
	if err == nil || IsQueue(err) || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("cancelled ctx must be terminal: %v", err)
	}
}

func TestIsRetryableNetwork(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"dns error", &net.DNSError{Err: "no such host", Name: "x"}, true},
		{"pure-go resolver string", errors.New("dial: no such host"), true},
		{"refused", fmt.Errorf("dial: %w", syscall.ECONNREFUSED), true},
		{"generic", errors.New("banana"), false},
	}
	for _, tc := range cases {
		if got := isRetryableNetwork(tc.err); got != tc.want {
			t.Errorf("%s: isRetryableNetwork = %v, want %v", tc.name, got, tc.want)
		}
	}
}
