// Package agent is the control plane's client of anvis-agent, the privileged node agent
// (agent/ in this repository, written in Rust). Requests are JSON lines over a unix
// socket; connections are pooled so a busy panel does not pay a connect per operation.
package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/shamshodbekdev/anvis-panel/internal/web"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Error codes the agent answers with.
const (
	CodeInvalid     = "invalid"
	CodeNotFound    = "not_found"
	CodeExists      = "exists"
	CodeRefused     = "refused"
	CodeFailed      = "failed"
	CodeBusy        = "busy"
	CodeUnsupported = "unsupported"
)

// Error is an operation the agent refused or could not complete.
type Error struct {
	Op      string
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("agent %s: %s: %s", e.Op, e.Code, e.Message) }

// IsCode reports whether err is an agent error with that code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// ErrUnavailable: the agent could not be reached (not running, socket missing, timeout).
var ErrUnavailable = errors.New("agent unavailable")

// Client talks to the agent of one node.
type Client struct {
	Socket  string        // /run/anvis/agent.sock
	Node    string        // the node's name; "" = whatever agent listens there
	Timeout time.Duration // per operation; default 2 minutes
	MaxIdle int           // pooled connections; default 8

	mu   sync.Mutex
	idle []*conn
	seq  atomic.Uint64
}

type conn struct {
	c net.Conn
	r *bufio.Reader
}

type request struct {
	ID   string `json:"id"`
	Node string `json:"node,omitempty"`
	Op   string `json:"op"`
	Args any    `json:"args"`
}

type response struct {
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

// Call runs op with args and decodes the result into out (which may be nil).
func (c *Client) Call(ctx context.Context, op string, args, out any) error {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if args == nil {
		args = struct{}{}
	}
	id := strconv.FormatUint(c.seq.Add(1), 10)
	line, err := json.Marshal(request{ID: id, Node: c.Node, Op: op, Args: args})
	if err != nil {
		return err
	}
	line = append(line, '\n')

	cn, err := c.get(ctx)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	_ = cn.c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = cn.c.SetDeadline(time.Now()) })
	defer stop()

	var resp response
	if _, err = cn.c.Write(line); err == nil {
		var raw []byte
		if raw, err = cn.r.ReadBytes('\n'); err == nil {
			err = json.Unmarshal(raw, &resp)
		}
	}
	if err != nil || resp.ID != id {
		_ = cn.c.Close()
		if err == nil {
			err = fmt.Errorf("answer to request %s, expected %s", resp.ID, id)
		}
		return fmt.Errorf("%w: %s: %v", ErrUnavailable, op, err)
	}
	c.put(cn)
	if !resp.OK {
		if resp.Error == nil {
			resp.Error = &Error{Code: CodeFailed, Message: "no error given"}
		}
		resp.Error.Op = op
		return resp.Error
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}

func (c *Client) get(ctx context.Context) (*conn, error) {
	c.mu.Lock()
	if n := len(c.idle); n > 0 {
		cn := c.idle[n-1]
		c.idle = c.idle[:n-1]
		c.mu.Unlock()
		return cn, nil
	}
	c.mu.Unlock()
	var d net.Dialer
	nc, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return &conn{c: nc, r: bufio.NewReaderSize(nc, 64<<10)}, nil
}

func (c *Client) put(cn *conn) {
	max := c.MaxIdle
	if max == 0 {
		max = 8
	}
	_ = cn.c.SetDeadline(time.Time{})
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.idle) >= max {
		_ = cn.c.Close()
		return
	}
	c.idle = append(c.idle, cn)
}

// Close drops the pooled connections.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cn := range c.idle {
		_ = cn.c.Close()
	}
	c.idle = nil
}

// ---- typed operations -------------------------------------------------------------

// Account is what account.ensure reports.
type Account struct {
	Name string `json:"name"`
	UID  int    `json:"uid"`
	GID  int    `json:"gid"`
	Home string `json:"home"`
}

// EnsureAccount creates the account (or converges an existing one).
func (c *Client) EnsureAccount(ctx context.Context, name, shell, password string) (Account, error) {
	args := map[string]any{"name": name}
	if shell != "" {
		args["shell"] = shell
	}
	if password != "" {
		args["password"] = password
	}
	var a Account
	err := c.Call(ctx, "account.ensure", args, &a)
	return a, err
}

// SetPassword stores a new password (sha512-crypt).
func (c *Client) SetPassword(ctx context.Context, name, password string) error {
	return c.Call(ctx, "account.set_password", map[string]string{"name": name, "password": password}, nil)
}

// VerifyPassword checks an account's password; legacy reports an md5-crypt hash.
func (c *Client) VerifyPassword(ctx context.Context, name, password string) (ok, legacy bool, err error) {
	var r struct{ OK, Legacy bool }
	err = c.Call(ctx, "account.verify_password", map[string]string{"name": name, "password": password}, &r)
	return r.OK, r.Legacy, err
}

// Lock suspends the account's password (and stops its processes); Unlock restores it.
func (c *Client) Lock(ctx context.Context, name string) error {
	return c.Call(ctx, "account.lock", map[string]any{"name": name, "kill_processes": true}, nil)
}

// Unlock restores a locked password.
func (c *Client) Unlock(ctx context.Context, name string) error {
	return c.Call(ctx, "account.unlock", map[string]any{"name": name}, nil)
}

// DeleteAccount removes the account; deleting a missing account succeeds.
func (c *Client) DeleteAccount(ctx context.Context, name, quotaMount string) error {
	args := map[string]any{"name": name}
	if quotaMount != "" {
		args["quota_mount"] = quotaMount
	}
	return c.Call(ctx, "account.delete", args, nil)
}

// Quota is a disk quota record (blocks in KiB).
type Quota struct {
	BlockUsedKB uint64 `json:"block_used_kb"`
	BlockSoftKB uint64 `json:"block_soft_kb"`
	BlockHardKB uint64 `json:"block_hard_kb"`
	InodeUsed   uint64 `json:"inode_used"`
	InodeSoft   uint64 `json:"inode_soft"`
	InodeHard   uint64 `json:"inode_hard"`
}

// SetQuota sets hard limits (soft = hard); 0 = unlimited.
func (c *Client) SetQuota(ctx context.Context, name, mount string, blockHardKB, inodeHard uint64) error {
	return c.Call(ctx, "quota.set", map[string]any{"name": name, "mount": mount,
		"block_hard_kb": blockHardKB, "inode_hard": inodeHard}, nil)
}

// LVE is an account's CloudLinux isolation: CageFS and its plan's LVE limits (0 = the
// node's default).
type LVE struct {
	CageFS bool   `json:"cagefs"`
	Speed  uint64 `json:"speed,omitempty"`   // % of one core
	PmemMB uint64 `json:"pmem_mb,omitempty"` // physical memory
	EP     uint64 `json:"ep,omitempty"`      // entry processes
	Nproc  uint64 `json:"nproc,omitempty"`
	IOKB   uint64 `json:"io_kb,omitempty"` // KB/s
	IOPS   uint64 `json:"iops,omitempty"`
}

// ApplyLVE puts the account in CageFS (or out) and sets its LVE limits, on a node with
// CloudLinux; elsewhere it changes nothing. remove: the account is being deleted.
func (c *Client) ApplyLVE(ctx context.Context, name string, l LVE, remove bool) error {
	args := map[string]any{"name": name, "remove": remove, "cagefs": l.CageFS, "speed": l.Speed,
		"pmem_mb": l.PmemMB, "ep": l.EP, "nproc": l.Nproc, "io_kb": l.IOKB, "iops": l.IOPS}
	return c.Call(ctx, "lve.apply", args, nil)
}

// GetQuota reads the account's quota record.
func (c *Client) GetQuota(ctx context.Context, name, mount string) (Quota, error) {
	var q Quota
	err := c.Call(ctx, "quota.get", map[string]string{"name": name, "mount": mount}, &q)
	return q, err
}

// WebApply puts a site's web server configuration in place (rendered and checked by the
// agent). changed is false when the site already looked like this.
func (c *Client) WebApply(ctx context.Context, site web.Site) (changed bool, err error) {
	var out struct {
		Changed bool `json:"changed"`
	}
	err = c.Call(ctx, "web.apply", map[string]any{"site": site}, &out)
	return out.Changed, err
}

// WebRemove takes a site's web server configuration away; its files stay.
func (c *Client) WebRemove(ctx context.Context, account, name string) (changed bool, err error) {
	var out struct {
		Changed bool `json:"changed"`
	}
	err = c.Call(ctx, "web.remove", map[string]any{"account": account, "name": name}, &out)
	return out.Changed, err
}

// SelfSignedCert makes a self-signed certificate (kept if it exists) for names.
func (c *Client) SelfSignedCert(ctx context.Context, account, name string, names []string) (created bool, err error) {
	var out struct {
		Created bool `json:"created"`
	}
	err = c.Call(ctx, "cert.selfsigned", map[string]any{"account": account, "name": name, "names": names}, &out)
	return out.Created, err
}

// InstallCert puts an issued certificate (PEM) in place as <name>.crt/.crtca/.key of
// account; changed reports whether any file differed.
func (c *Client) InstallCert(ctx context.Context, account, name string, cert, chain, key []byte) (changed bool, err error) {
	var out struct {
		Changed bool `json:"changed"`
	}
	err = c.Call(ctx, "cert.install", map[string]any{"account": account, "name": name,
		"cert": string(cert), "chain": string(chain), "key": string(key)}, &out)
	return out.Changed, err
}

// DeleteCert removes a certificate's files (refused while a site uses them).
func (c *Client) DeleteCert(ctx context.Context, account, name string) (deleted bool, err error) {
	var out struct {
		Deleted bool `json:"deleted"`
	}
	err = c.Call(ctx, "cert.delete", map[string]any{"account": account, "name": name}, &out)
	return out.Deleted, err
}
