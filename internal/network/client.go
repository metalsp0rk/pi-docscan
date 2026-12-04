package network

import (
	"context"
	"errors"
)

// Client is the panel-facing facade over nmcli. Every method is the
// same three steps — build argv (argv.go), run it (Options.Run), map
// the outcome (errors.go) — and every method returns errors from the
// stable taxonomy: the panel switches on Is* / Error.Code and shows
// Error.Sentence, never the wrapped detail (spec § Errors the person
// sees).
type Client struct {
	opts Options
}

// NewClient builds a Client. A zero-valued Options field becomes the
// production default (constructed for o.Sudo): a bare NewClient(Options{})
// shells to the real nmcli without sudo, and NewClient(NewExecOptions(true))
// is the appliance wiring.
func NewClient(o Options) *Client {
	if o.LookPath == nil || o.Run == nil {
		prod := NewExecOptions(o.Sudo)
		if o.LookPath == nil {
			o.LookPath = prod.LookPath
		}
		if o.Run == nil {
			o.Run = prod.Run
		}
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	return &Client{opts: o}
}

// Available reports whether the binaries the canonical commands name
// are actually installed. The panel calls it once at startup and
// greys the Wi-Fi tab out when it is false; it is not a per-call gate
// (a missing binary still yields a clean nm_unavailable from every
// method, because exec says so). The context is accepted for shape
// consistency; the probe is synchronous.
func (c *Client) Available(_ context.Context) bool {
	if c.opts.LookPath == nil {
		return false
	}
	_, _, err := c.opts.LookPath()
	return err == nil
}

// Status reads NM's general status (service liveness and what it thinks
// connectivity looks like).
func (c *Client) Status(ctx context.Context) (Status, error) {
	return runParse(c, ctx, opStatus, StatusArgs(c.opts.Sudo), ParseStatus)
}

// Radio reads the Wi-Fi radio switch.
func (c *Client) Radio(ctx context.Context) (RadioState, error) {
	return runParse(c, ctx, opRadio, RadioGetArgs(c.opts.Sudo), ParseRadio)
}

// SetRadio flips the Wi-Fi radio switch. A rejected flip (sudoers rule
// missing, service down) comes back in the taxonomy like everything
// else.
func (c *Client) SetRadio(ctx context.Context, on bool) error {
	_, err := c.run(ctx, opSetRadio, RadioSetArgs(c.opts.Sudo, on))
	return err
}

// Devices lists NM's devices.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	return runParse(c, ctx, opDevices, DeviceStatusArgs(c.opts.Sudo), ParseDeviceStatus)
}

// Connections lists the configured connection profiles — the panel's
// network list.
func (c *Client) Connections(ctx context.Context) ([]Connection, error) {
	return runParse(c, ctx, opConnections, ConnectionsArgs(c.opts.Sudo), ParseConnections)
}

// ListAPs lists visible access points; rescan forces a fresh scan
// (the panel's "refresh" button) instead of serving NM's cache.
func (c *Client) ListAPs(ctx context.Context, rescan bool) ([]AccessPoint, error) {
	return runParse(c, ctx, opListAPs, WifiListArgs(c.opts.Sudo, rescan), ParseWifiList)
}

// Connect activates a configured connection by UUID. It never carries
// a password: only connections already stored in NM are addressable,
// and a profile that needs a secret comes back as nm_needs_secrets
// (contracts § Secrets).
func (c *Client) Connect(ctx context.Context, uuid string) error {
	return c.uuidCommand(ctx, opConnect, ConnectArgs, uuid)
}

// Disconnect deactivates a connection by UUID.
func (c *Client) Disconnect(ctx context.Context, uuid string) error {
	return c.uuidCommand(ctx, opDisconnect, DisconnectArgs, uuid)
}

// uuidCommand runs one of the two UUID-addressed commands. A rejected
// UUID is a caller bug (the panel passes UUIDs that came from NM), but
// it still reports through the taxonomy so callers can always expect
// an *Error, and the detail naming the field stays log-only.
func (c *Client) uuidCommand(ctx context.Context, op string, build func(bool, string) ([]string, error), uuid string) error {
	argv, err := build(c.opts.Sudo, uuid)
	if err != nil {
		return &Error{Code: codeFailed, Sentence: sentenceFailed, Op: op, Err: err}
	}
	_, err = c.run(ctx, op, argv)
	return err
}

// run is the single execution choke point: hand argv to Run, classify
// any failure through classifyRun. Callers that get a nil error also
// get the raw stdout for parsing.
func (c *Client) run(ctx context.Context, op string, argv []string) (string, error) {
	if c.opts.Run == nil {
		return "", &Error{
			Code:     codeFailed,
			Sentence: sentenceFailed,
			Op:       op,
			Err:      errors.New("network: client built without a runner"),
		}
	}
	stdout, stderr, err := c.opts.Run(ctx, argv)
	if e := classifyRun(op, err, stderr); e != nil {
		return "", e
	}
	return stdout, nil
}

// runParse is the shared build→run→map→parse skeleton behind every
// reading method, so no client method grows past a screenful.
func runParse[T any](c *Client, ctx context.Context, op string, argv []string, parse func(string) (T, error)) (T, error) {
	var zero T
	stdout, err := c.run(ctx, op, argv)
	if err != nil {
		return zero, err
	}
	value, perr := parse(stdout)
	if perr != nil {
		return zero, &Error{Code: codeFailed, Sentence: sentenceFailed, Op: op, Err: perr}
	}
	return value, nil
}
