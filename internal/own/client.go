package own

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrNotRunning: no serve answers on the socket (Health never starts one).
var ErrNotRunning = errors.New("tec-h serve is not running")

// ErrServeNotStarted: Call started serve, but its socket did not answer within 3 s (check with errors.Is).
var ErrServeNotStarted = errors.New("tec-h serve did not start within 3 s")

// Client talks to `tec-h serve` over its socket. It never calls a hook: hooks run only inside serve.
type Client struct {
	Socket string   // <RunnerRoot()>/run.sock
	Cmd    []string // argv that starts serve on demand; nil = never start one
}

// NewClient is the client of this user's daemon, starting `<this binary> serve` when none runs.
func NewClient() *Client {
	exe, _ := os.Executable()
	sock := ""
	if root := RunnerRoot(); root != "" {
		sock = filepath.Join(root, "run.sock")
	}
	return &Client{Socket: sock, Cmd: serveCmd(exe)}
}

// serveCmd starts serve from the real binary, not a `t3c` alias link (os.Executable keeps the link's name
// on macOS): run as t3c, serve would print the alias notice above its refusal row.
func serveCmd(exe string) []string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return []string{exe, "serve"}
}

// Call sends q, starting serve first when it is not running (3 s wait), and decodes the result into out
// (nil = discard). A refusal comes back as an error carrying serve's text unchanged; a start failure as
// *ServeError.
func (c *Client) Call(ctx context.Context, q Query, out any) error { return c.do(ctx, q, out, true) }

// Health reads serve's health; ErrNotRunning when it is not running (setup shows "not running yet").
func (c *Client) Health(ctx context.Context) (ServeHealth, error) {
	var h ServeHealth
	return h, c.do(ctx, Query{Op: "health"}, &h, false)
}

func (c *Client) do(ctx context.Context, q Query, out any, start bool) error {
	conn, err := c.dial(ctx, start)
	if err != nil {
		return err
	}
	defer conn.Close()
	if d, ok := ctx.Deadline(); ok {
		conn.SetDeadline(d)
	}
	if err := json.NewEncoder(conn).Encode(q); err != nil {
		return err
	}
	var r reply
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		return fmt.Errorf("tec-h serve: %w", err)
	}
	if r.Code == "busy" {
		return &codedError{r.Error, ErrChatBusy}
	}
	if r.Error != "" {
		return errors.New(r.Error)
	}
	if out == nil || r.Result == nil {
		return nil
	}
	return json.Unmarshal(r.Result, out)
}

func (c *Client) dial(ctx context.Context, start bool) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err == nil {
		return conn, nil
	}
	if !start || len(c.Cmd) == 0 {
		return nil, ErrNotRunning
	}
	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	exited, err := c.spawn()
	if err != nil {
		return nil, err
	}
	for {
		if conn, err := d.DialContext(ctx, "unix", c.Socket); err == nil {
			return conn, nil
		}
		select {
		case r := <-exited:
			exited = nil
			if r.err == nil {
				continue
			}
			msg, fix, _ := strings.Cut(r.stderr, "\n")
			if msg != errRunning.Error() {
				return nil, &ServeError{Msg: msg, Fix: fix}
			}
			// Another serve holds the lock: it is starting, or stopping (idle exit) and will not open the
			// socket again. Try once more while the budget lasts.
			time.Sleep(50 * time.Millisecond)
			if exited, err = c.spawn(); err != nil {
				return nil, err
			}
		case <-deadline:
			return nil, ErrServeNotStarted
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

type exit struct {
	err    error
	stderr string // trimmed
}

// spawn starts serve detached; the channel gets its exit and stderr if it ends.
func (c *Client) spawn() (<-chan exit, error) {
	errf, err := os.CreateTemp("", "tec-h-serve-*.err")
	if err != nil {
		return nil, err
	}
	os.Remove(errf.Name()) // the open handle keeps it readable
	cmd := exec.Command(c.Cmd[0], c.Cmd[1:]...)
	cmd.Dir, cmd.Stderr = "/", errf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // outlives this client and its terminal
	if err := cmd.Start(); err != nil {
		errf.Close()
		return nil, err
	}
	ch := make(chan exit, 1)
	go func() {
		err := cmd.Wait()
		var b []byte
		if err != nil {
			errf.Seek(0, 0)
			b = make([]byte, 4096)
			n, _ := errf.Read(b)
			b = b[:n]
		}
		errf.Close()
		ch <- exit{err, strings.TrimSpace(string(b))}
	}()
	return ch, nil
}
