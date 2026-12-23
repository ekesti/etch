package ctl

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const (
	defaultDialTimeout    = 1 * time.Second
	defaultCommandTimeout = 2 * time.Second
)

// Client sends live commands or consumes NDJSON streams from a probe ctl Server.
type Client struct {
	conn       net.Conn
	rd         *bufio.Scanner
	cmdTimeout time.Duration
}

var _ DevClient = (*Client)(nil)

// Dial connects to a local ctl Server at addr ("unix:///...", "/path.sock", or "127.0.0.1:PORT").
func Dial(addr string) (*Client, error) {
	return DialTimeout(addr, defaultDialTimeout)
}

// DialTimeout connects to a local ctl Server at addr with the specified dial timeout.
func DialTimeout(addr string, timeout time.Duration) (*Client, error) {
	network, target, err := parseLocalAddr(addr)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = defaultDialTimeout
	}
	conn, err := net.DialTimeout(network, target, timeout)
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4096), 8*1024*1024)
	return &Client{conn: conn, rd: sc, cmdTimeout: defaultCommandTimeout}, nil
}

// SetCommandTimeout overrides the per-command I/O deadline on c (<=0 disables deadlines).
func (c *Client) SetCommandTimeout(d time.Duration) {
	if c != nil {
		c.cmdTimeout = d
	}
}

// Close closes the underlying local connection.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// Command sends one line command and decodes the single-line JSON Response.
func (c *Client) Command(line string) (Response, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return Response{}, fmt.Errorf("ctl: empty command")
	}
	if c.cmdTimeout > 0 && c.conn != nil {
		_ = c.conn.SetDeadline(time.Now().Add(c.cmdTimeout))
		defer func() { _ = c.conn.SetDeadline(time.Time{}) }()
	}
	if _, err := fmt.Fprintln(c.conn, line); err != nil {
		return Response{}, err
	}
	return c.ReadNext()
}

// DoJSON executes one command line and decodes resp.Data into dst when non-nil.
func (c *Client) DoJSON(line string, dst any) error {
	resp, err := c.Command(line)
	if err != nil {
		return err
	}
	if !resp.OK {
		if resp.Error != "" {
			return errors.New(resp.Error)
		}
		return errors.New("ctl: command failed")
	}
	if dst != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, dst, ctlJSONOptions); err != nil {
			return err
		}
	}
	return nil
}

// Capabilities queries supported DevTools capabilities, falling back cleanly to
// querying `commands` when connected to a legacy standalone server.
func (c *Client) Capabilities() (Capabilities, error) {
	var caps Capabilities
	err := c.DoJSON(CmdCapabilities, &caps)
	if err == nil {
		return caps, nil
	}
	var cmds []string
	if ferr := c.DoJSON("commands", &cmds); ferr != nil {
		return Capabilities{}, err
	}
	return Capabilities{Commands: cmds}, nil
}

// Complete queries the live control server for dynamic completion candidates.
func (c *Client) Complete(args []string, prefix string) (CompletionResult, error) {
	payload, err := json.Marshal(completeRequest{Args: args, Prefix: prefix})
	if err != nil {
		return CompletionResult{}, err
	}
	var out CompletionResult
	if err := c.DoJSON(CmdComplete+" "+string(payload), &out); err != nil {
		return CompletionResult{}, err
	}
	return out, nil
}

// StartStream writes a stream command without closing; read events via ReadNext().
func (c *Client) StartStream(intervalMs int, sinceSeq uint64) error {
	_, err := fmt.Fprintf(c.conn, "stream %d %d\n", intervalMs, sinceSeq)
	return err
}

// ReadNext reads and unmarshals the next JSON Response line from c.
func (c *Client) ReadNext() (Response, error) {
	if !c.rd.Scan() {
		if err := c.rd.Err(); err != nil {
			return Response{}, err
		}
		return Response{}, fmt.Errorf("ctl: connection closed: %w", io.EOF)
	}
	var resp Response
	if err := json.Unmarshal(c.rd.Bytes(), &resp); err != nil {
		return Response{}, err
	}
	return resp, nil
}
