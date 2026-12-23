package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	httpHeaderTimeout  = 30 * time.Second
	httpStallTimeout   = time.Minute
	httpAttemptTimeout = 15 * time.Minute
	httpRetries        = []time.Duration{time.Second, 3 * time.Second}

	errRedirect            = errors.New("refusing redirect")
	errRangeNotSatisfiable = errors.New("range not satisfiable")
)

func (c *Client) getHTTPClient() *http.Client {
	c.httpOnce.Do(func() {
		if c.opts.HTTPClient != nil {
			cloned := *c.opts.HTTPClient
			origCheck := cloned.CheckRedirect
			cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if err := checkRedirect(req, via); err != nil {
					return err
				}
				if origCheck != nil {
					return origCheck(req, via)
				}
				return nil
			}
			c.httpClient = &cloned
			return
		}
		var transport *http.Transport
		if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
			transport = dt.Clone()
		} else {
			transport = &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   30 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          100,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
			}
		}
		transport.ResponseHeaderTimeout = httpHeaderTimeout
		c.httpClient = &http.Client{
			Transport:     transport,
			CheckRedirect: checkRedirect,
		}
	})
	return c.httpClient
}

func parseHTTPSURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, fmt.Errorf("refusing to download %s: updates require HTTPS", rawURL)
	}
	return u, nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("%w: stopped after 10", errRedirect)
	}
	if req.URL.Scheme == "https" {
		return nil
	}
	if req.URL.Scheme == "http" && isLoopback(req.URL.Hostname()) && len(via) > 0 && isLoopback(via[0].URL.Hostname()) {
		return nil
	}
	return fmt.Errorf("%w to %s: updates require HTTPS", errRedirect, req.URL.Redacted())
}

func (c *Client) httpGetPlain(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	body, _, err := c.httpGetRange(ctx, rawURL, 0)
	return body, err
}

func (c *Client) httpGetRange(ctx context.Context, rawURL string, offset int64) (io.ReadCloser, bool, error) {
	if _, err := parseHTTPSURL(rawURL); err != nil {
		return nil, false, err
	}
	var headers http.Header
	if offset > 0 {
		headers = http.Header{"Range": {"bytes=" + strconv.FormatInt(offset, 10) + "-"}}
	}
	resp, err := c.httpDoWithRetries(ctx, rawURL, headers)
	if err != nil {
		return nil, false, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.Body, false, nil
	case http.StatusPartialContent:
		if offset > 0 && validContentRangeStart(resp.Header.Get("Content-Range"), offset) {
			return resp.Body, true, nil
		}
		resp.Body.Close()
		return nil, false, fmt.Errorf("GET %s: unexpected Content-Range %q", rawURL, resp.Header.Get("Content-Range"))
	default:
		resp.Body.Close()
		return nil, false, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
}

func validContentRangeStart(header string, offset int64) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(header), "bytes ")
	if !ok {
		return false
	}
	startStr, _, ok := strings.Cut(rest, "-")
	if !ok {
		return false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	return err == nil && start == offset
}

func (c *Client) httpDoWithRetries(ctx context.Context, rawURL string, headers http.Header) (*http.Response, error) {
	if _, err := parseHTTPSURL(rawURL); err != nil {
		return nil, err
	}
	client := c.getHTTPClient()
	for try := 0; ; try++ {
		reqCtx, cancel := context.WithCancel(ctx)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("User-Agent", "etch-updater")
		for k, vals := range headers {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		resp, err := client.Do(req)
		var wait time.Duration
		switch {
		case err != nil:
			cancel()
			if ctx.Err() != nil || try >= len(httpRetries) || errors.Is(err, errRedirect) {
				return nil, err
			}
		case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent:
			resp.Body = newStalledBody(resp.Body, cancel)
			return resp, nil
		case resp.StatusCode == http.StatusNotModified:
			cancel()
			return resp, nil
		default:
			resp.Body.Close()
			cancel()
			if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
				return resp, fmt.Errorf("%w: GET %s: %s", errRangeNotSatisfiable, rawURL, resp.Status)
			}
			if !transientStatus(resp.StatusCode) || try >= len(httpRetries) {
				return resp, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
			}
			wait = retryAfter(resp.Header.Get("Retry-After"))
		}
		wait = max(wait, httpRetries[try])
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

type stalledBody struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	d       time.Duration
	start   time.Time
	last    atomic.Int64 // monotonic elapsed nanoseconds since start
	stalled atomic.Bool

	mu    sync.Mutex
	done  bool
	timer *time.Timer
}

func newStalledBody(body io.ReadCloser, cancel context.CancelFunc) *stalledBody {
	d := httpStallTimeout
	b := &stalledBody{body: body, cancel: cancel, d: d, start: time.Now()}
	b.last.Store(0)
	b.mu.Lock()
	b.timer = time.AfterFunc(max(d/4, 1), b.check)
	b.mu.Unlock()
	return b
}

func (b *stalledBody) check() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done {
		return
	}
	if time.Since(b.start)-time.Duration(b.last.Load()) >= b.d {
		b.stalled.Store(true)
		b.cancel()
		return
	}
	b.timer.Reset(max(b.d/4, 1))
}

func (b *stalledBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.last.Store(int64(time.Since(b.start)))
	}
	if err != nil && b.stalled.Load() {
		return n, errors.New("the download stalled: the connection sent nothing")
	}
	return n, err
}

func (b *stalledBody) Close() error {
	b.mu.Lock()
	b.done = true
	if b.timer != nil {
		b.timer.Stop()
	}
	b.mu.Unlock()
	b.cancel()
	return b.body.Close()
}

func transientStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func retryAfter(h string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h))
	if err != nil || n <= 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, 30*time.Second)
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type progressReader struct {
	r     io.Reader
	n     int64
	base  int64
	total int64
	fn    func(downloaded, total int64)
	last  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	cur := p.base + p.n
	if p.fn != nil && (err != nil || cur >= p.total || time.Since(p.last) > 100*time.Millisecond) {
		p.last = time.Now()
		p.fn(min(cur, p.total), p.total)
	}
	return n, err
}
