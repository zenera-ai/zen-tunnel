package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Service is one connector token and the server it connects to.
type Service struct {
	Server string
	Token  string
	// Only, when set, is the one host:port this connector may dial; other targets are refused.
	Only string
}

// Client runs connectors. The zero value is not usable; use New.
type Client struct {
	Version  string
	Hostname string
	Logger   *log.Logger
	http     *http.Client
	// DialTimeout bounds connecting to a target in the local network.
	DialTimeout time.Duration
}

// New returns a client that honors HTTPS_PROXY/NO_PROXY and the system's certificates.
func New(version string) *Client {
	host, _ := os.Hostname()
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 15 * time.Second,
		// HTTP Upgrade needs HTTP/1.1; an empty map turns HTTP/2 off.
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true,
	}
	return &Client{
		Version: version, Hostname: host, Logger: log.New(os.Stderr, "", log.LstdFlags),
		http: &http.Client{Transport: transport, Timeout: 0}, DialTimeout: 5 * time.Second,
	}
}

// Fatal errors stop retrying: the token is not valid or this connector is too old.
type Fatal struct{ Message string }

func (f *Fatal) Error() string { return f.Message }

// Hello is what the server says when a connector logs in.
type Hello struct {
	Service string
	Target  Target
}

// upgrade opens one HTTP Upgrade connection and returns the raw stream after 101.
func (c *Client) upgrade(ctx context.Context, svc Service, path string) (io.ReadWriteCloser, error) {
	base, err := url.Parse(strings.TrimRight(svc.Server, "/"))
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return nil, &Fatal{fmt.Sprintf("invalid server URL %q: use https://tunnel.<your Zenera domain>", svc.Server)}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String()+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "zen-tunnel")
	req.Header.Set("Zen-Tunnel-Protocol", Protocol)
	req.Header.Set("Authorization", "Bearer "+svc.Token)
	req.Header.Set("User-Agent", fmt.Sprintf("zen-tunnel/%s (%s)", c.Version, platform()))
	req.Header.Set("Zen-Tunnel-Hostname", c.Hostname)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusSwitchingProtocols {
		body, ok := res.Body.(io.ReadWriteCloser)
		if !ok {
			res.Body.Close()
			return nil, errors.New("server switched protocols without a writable stream")
		}
		return body, nil
	}
	defer res.Body.Close()
	var detail struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&detail)
	text := detail.Error
	if text == "" {
		text = res.Status
	}
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return nil, &Fatal{"the server refused this token: " + text}
	case http.StatusUpgradeRequired:
		return nil, &Fatal{"this zen-tunnel is too old for the server: " + text}
	}
	return nil, fmt.Errorf("%s %s: %s", req.Method, path, text)
}

// Check logs in once and returns the service's name and target, then disconnects.
func (c *Client) Check(ctx context.Context, svc Service) (Hello, error) {
	conn, err := c.upgrade(ctx, svc, "/v1/connect")
	if err != nil {
		return Hello{}, err
	}
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		var m message
		if json.Unmarshal(scanner.Bytes(), &m) == nil && m.Type == "hello" && m.Target != nil {
			return Hello{Service: m.Service, Target: *m.Target}, nil
		}
	}
	return Hello{}, errors.New("the server closed the connection before saying hello")
}

// Run keeps the service's connector connected until ctx ends or the server refuses the token.
func (c *Client) Run(ctx context.Context, svc Service) error {
	backoff := time.Second
	for {
		started := time.Now()
		err := c.session(ctx, svc)
		if ctx.Err() != nil {
			return nil
		}
		var fatal *Fatal
		if errors.As(err, &fatal) {
			return err
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		wait := backoff + time.Duration(rand.Int64N(int64(backoff/2)+1))
		c.Logger.Printf("%s: disconnected (%v); reconnecting in %s", label(svc), err, wait.Round(time.Second))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

type session struct {
	client  *Client
	svc     Service
	conn    io.ReadWriteCloser
	mu      sync.Mutex
	target  atomic.Pointer[Target]
	seen    atomic.Int64
	streams sync.WaitGroup
}

func (s *session) send(m message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.conn.Write(encode(m))
}

func (c *Client) session(ctx context.Context, svc Service) error {
	conn, err := c.upgrade(ctx, svc, "/v1/connect")
	if err != nil {
		return err
	}
	s := &session{client: c, svc: svc, conn: conn}
	s.seen.Store(time.Now().UnixMilli())
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	// The server pings every pingMs; silence for three intervals means the line is dead.
	ping := atomic.Int64{}
	ping.Store(20_000)
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if time.Now().UnixMilli()-s.seen.Load() > 3*ping.Load() {
					c.Logger.Printf("%s: no word from the server for %d s; reconnecting", label(svc), 3*ping.Load()/1000)
					conn.Close()
					return
				}
			}
		}
	}()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 16*1024), 64*1024)
	for scanner.Scan() {
		s.seen.Store(time.Now().UnixMilli())
		var m message
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			continue
		}
		switch m.Type {
		case "hello":
			if m.Target == nil {
				continue
			}
			if m.PingMs > 0 {
				ping.Store(int64(m.PingMs))
			}
			previous := s.target.Swap(m.Target)
			if previous == nil {
				c.Logger.Printf("%s: connected; service %q → %s", label(svc), m.Service, m.Target)
			} else if *previous != *m.Target {
				c.Logger.Printf("%s: service %q now → %s", label(svc), m.Service, m.Target)
			}
			if Unsafe(m.Target.Host) {
				c.Logger.Printf("%s: refusing target %s: cloud metadata and link-local addresses are never dialed", label(svc), m.Target)
			} else if svc.Only != "" && svc.Only != m.Target.String() {
				c.Logger.Printf("%s: refusing target %s: this connector only dials %s (--only)", label(svc), m.Target, svc.Only)
			}
		case "ping":
			s.send(message{Type: "pong"})
		case "open":
			if m.Stream == "" {
				continue
			}
			s.streams.Add(1)
			go func(id string) {
				defer s.streams.Done()
				s.stream(ctx, id)
			}(m.Stream)
		case "bye":
			switch m.Reason {
			case "revoked":
				return &Fatal{"the token was replaced or the service removed; log in with a new token"}
			case "replaced":
				// Two connectors with one token would take turns forever: the newer one keeps it.
				return &Fatal{"another zen-tunnel logged in with this token and took over; stopping here"}
			}
			return fmt.Errorf("server said bye (%s)", m.Reason)
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return err
	}
	return errors.New("connection closed")
}

func (s *session) stream(ctx context.Context, id string) {
	target := s.target.Load()
	if target == nil {
		s.send(message{Type: "failed", Stream: id, Reason: "error"})
		return
	}
	if Unsafe(target.Host) || (s.svc.Only != "" && s.svc.Only != target.String()) {
		s.send(message{Type: "failed", Stream: id, Reason: "blocked"})
		return
	}
	dialer := net.Dialer{Timeout: s.client.DialTimeout, KeepAlive: 30 * time.Second}
	local, err := dialer.DialContext(ctx, "tcp", target.String())
	if err != nil {
		reason := dialReason(err)
		s.client.Logger.Printf("%s: connecting to %s failed (%s)", label(s.svc), target, reason)
		s.send(message{Type: "failed", Stream: id, Reason: reason})
		return
	}
	remote, err := s.client.upgrade(ctx, s.svc, "/v1/stream/"+id)
	if err != nil {
		local.Close()
		s.client.Logger.Printf("%s: opening stream failed: %v", label(s.svc), err)
		return
	}
	pipe(local, remote)
}

// pipe copies both ways; when either side finishes, both are closed.
func pipe(a net.Conn, b io.ReadWriteCloser) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()
	<-done
	a.Close()
	b.Close()
	<-done
}

func dialReason(err error) string {
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		return "dns"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return "timeout"
	}
	return "error"
}

// label names a service in logs by its token's first characters, never the whole token.
func label(svc Service) string {
	t := svc.Token
	if len(t) > 8 {
		t = t[:8] + "…"
	}
	return t
}
