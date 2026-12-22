package tunnel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const token = "zct_test-token-0123456789abcdefghijklmnopqrstu"

type control struct {
	conn  net.Conn
	lines *bufio.Scanner
}

func (c *control) send(t *testing.T, m message) {
	t.Helper()
	if _, err := c.conn.Write(encode(m)); err != nil {
		t.Fatal(err)
	}
}

func (c *control) next(t *testing.T, kind string) message {
	t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for c.lines.Scan() {
		var m message
		if err := json.Unmarshal(c.lines.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if m.Type == kind {
			return m
		}
	}
	t.Fatalf("no %s message: %v", kind, c.lines.Err())
	return message{}
}

// fakeServer speaks the server side of the protocol; tests drive it through the channels.
type fakeServer struct {
	*httptest.Server
	target   Target
	controls chan *control
	streams  chan net.Conn
	headers  chan http.Header
}

func hijack(w http.ResponseWriter) net.Conn {
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		panic(err)
	}
	_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: zen-tunnel\r\nConnection: Upgrade\r\n\r\n")
	_ = buf.Flush()
	return conn
}

func newFakeServer(t *testing.T, target Target) *fakeServer {
	f := &fakeServer{target: target, controls: make(chan *control, 4), streams: make(chan net.Conn, 4), headers: make(chan http.Header, 4)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Upgrade") != "zen-tunnel" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"connector token not valid"}`))
			return
		}
		switch {
		case r.URL.Path == "/v1/connect":
			f.headers <- r.Header.Clone()
			conn := hijack(w)
			c := &control{conn: conn, lines: bufio.NewScanner(conn)}
			target := f.target
			c.send(t, message{Type: "hello", Service: "Laptop DB", Target: &target, PingMs: 20_000})
			f.controls <- c
		case strings.HasPrefix(r.URL.Path, "/v1/stream/"):
			f.streams <- hijack(w)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func echoServer(t *testing.T) Target {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(conn, conn); conn.Close() }()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return Target{Host: "127.0.0.1", Port: addr.Port}
}

func testClient() *Client {
	c := New("test")
	c.Logger = log.New(io.Discard, "", 0)
	return c
}

func start(t *testing.T, server *fakeServer, svc Service) (*control, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- testClient().Run(ctx, svc) }()
	select {
	case c := <-server.controls:
		return c, done
	case err := <-done:
		t.Fatalf("connector stopped: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("connector did not connect")
	}
	return nil, done
}

func TestStreamsReachTheTargetAndPingsAreAnswered(t *testing.T) {
	server := newFakeServer(t, echoServer(t))
	c, _ := start(t, server, Service{Server: server.URL, Token: token})
	headers := <-server.headers
	if headers.Get("Zen-Tunnel-Protocol") != Protocol || !strings.HasPrefix(headers.Get("User-Agent"), "zen-tunnel/test (") {
		t.Fatalf("unexpected headers: %v", headers)
	}
	c.send(t, message{Type: "ping"})
	c.next(t, "pong")
	c.send(t, message{Type: "open", Stream: "s1"})
	var stream net.Conn
	select {
	case stream = <-server.streams:
	case <-time.After(5 * time.Second):
		t.Fatal("no stream")
	}
	defer stream.Close()
	if _, err := stream.Write([]byte("select 1")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 8)
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(stream, reply); err != nil || string(reply) != "select 1" {
		t.Fatalf("echo: %q %v", reply, err)
	}
}

func TestRefusedTargetsAreReportedNotDialed(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	for _, tc := range []struct {
		name   string
		target Target
		only   string
		reason string
	}{
		{"nothing listening", Target{Host: "127.0.0.1", Port: port}, "", "refused"},
		{"cloud metadata", Target{Host: "169.254.169.254", Port: 80}, "", "blocked"},
		{"not the --only target", Target{Host: "127.0.0.1", Port: port}, "127.0.0.1:5432", "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newFakeServer(t, tc.target)
			c, _ := start(t, server, Service{Server: server.URL, Token: token, Only: tc.only})
			c.send(t, message{Type: "open", Stream: "s1"})
			if m := c.next(t, "failed"); m.Stream != "s1" || m.Reason != tc.reason {
				t.Fatalf("got %+v, want reason %s", m, tc.reason)
			}
		})
	}
}

func TestReconnectsAfterADroppedLineAndStopsWhenRevoked(t *testing.T) {
	server := newFakeServer(t, echoServer(t))
	c, done := start(t, server, Service{Server: server.URL, Token: token})
	c.conn.Close()
	var again *control
	select {
	case again = <-server.controls:
	case <-time.After(5 * time.Second):
		t.Fatal("no reconnect")
	}
	again.send(t, message{Type: "bye", Reason: "revoked"})
	select {
	case err := <-done:
		var fatal *Fatal
		if !errors.As(err, &fatal) {
			t.Fatalf("want a fatal error, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("connector kept running after revocation")
	}
}

func TestInvalidTokenIsFatalWithTheServersReason(t *testing.T) {
	server := newFakeServer(t, echoServer(t))
	err := testClient().Run(context.Background(), Service{Server: server.URL, Token: "zct_wrong-token-0123456789abcdefghijklmnop"})
	var fatal *Fatal
	if !errors.As(err, &fatal) || !strings.Contains(err.Error(), "connector token not valid") {
		t.Fatalf("got %v", err)
	}
	_, err = testClient().Check(context.Background(), Service{Server: "ftp://x", Token: token})
	if !errors.As(err, &fatal) {
		t.Fatalf("bad server URL: got %v", err)
	}
}

func TestCheckReturnsTheServiceAndTarget(t *testing.T) {
	target := echoServer(t)
	server := newFakeServer(t, target)
	hello, err := testClient().Check(context.Background(), Service{Server: server.URL, Token: token})
	if err != nil || hello.Service != "Laptop DB" || hello.Target != target {
		t.Fatalf("got %+v %v", hello, err)
	}
}

func TestUnsafe(t *testing.T) {
	for host, want := range map[string]bool{
		"169.254.169.254": true, "metadata.google.internal": true, "fe80::1": true, "0.0.0.0": true,
		"localhost": false, "127.0.0.1": false, "10.0.0.12": false, "db.corp.internal": false,
	} {
		if Unsafe(host) != want {
			t.Errorf("Unsafe(%q) = %v", host, !want)
		}
	}
}
