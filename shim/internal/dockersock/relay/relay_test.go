package relay

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cityhunteur/vesper/shim/internal/dockerro"
	"github.com/cityhunteur/vesper/shim/internal/dockersock"
)

func TestRelay(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "rl") // short: a socket address holds 104 bytes on macOS
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	up := filepath.Join(dir, "up.sock")
	ul, err := net.Listen("unix", up)
	if err != nil {
		t.Fatal(err)
	}
	defer ul.Close()
	go func() {
		for {
			c, err := ul.Accept()
			if err != nil {
				return
			}
			go func() { // answers one line, then waits for the client's end and says goodbye
				defer c.Close()
				br := bufio.NewReader(c)
				line, _ := br.ReadString('\n')
				_, _ = io.WriteString(c, "echo "+line)
				_, _ = io.Copy(io.Discard, br)
				_, _ = io.WriteString(c, "bye\n")
			}()
		}
	}()
	listen := dockersock.HostSocket(dir)
	if err := os.WriteFile(listen, nil, 0o600); err != nil { // a file that is not a socket stays in the way
		t.Fatal(err)
	}
	if _, err := Listen(listen, up, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("a file that is not a socket was replaced")
	}
	_ = os.Remove(listen)
	r, err := Listen(listen, up, os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(listen); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the socket's mode: %v, %v", fi.Mode(), err)
	}
	c, err := net.Dial("unix", listen)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "hello\n")
	br := bufio.NewReader(c)
	if line, _ := br.ReadString('\n'); line != "echo hello\n" {
		t.Fatalf("the reply: %q", line)
	}
	// The client's end reaches the server, and the server's last words still come back.
	_ = c.(*net.UnixConn).CloseWrite()
	if line, _ := br.ReadString('\n'); line != "bye\n" {
		t.Fatalf("after the client's end: %q", line)
	}
	c.Close()

	// Close ends an open connection too.
	c2, err := net.Dial("unix", listen)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_, _ = io.WriteString(c2, "x\n")
	br2 := bufio.NewReader(c2)
	_, _ = br2.ReadString('\n')
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	_ = c2.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br2.ReadString('\n'); err == nil {
		t.Fatal("a connection outlived the relay")
	}
	if _, err := net.Dial("unix", listen); err == nil {
		t.Fatal("the relay still listens")
	}
}

func TestRelayReclaimsSlotsWhenUpstreamCloses(t *testing.T) {
	prev := upstreamCloseGrace
	if prev != time.Second {
		t.Fatalf("default upstreamCloseGrace = %v, want 1s (T-DRO-4)", prev)
	}
	upstreamCloseGrace = 100 * time.Millisecond
	t.Cleanup(func() { upstreamCloseGrace = prev })

	dir, err := os.MkdirTemp("/tmp", "rlcap")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	up := filepath.Join(dir, "up.sock")
	ul, err := net.Listen("unix", up)
	if err != nil {
		t.Fatal(err)
	}
	// First "worker" accepts MaxConnections and closes them immediately without reading EOF.
	serverAccepted := make(chan net.Conn, dockersock.MaxConnections)
	go func() {
		for i := 0; i < dockersock.MaxConnections; i++ {
			c, err := ul.Accept()
			if err != nil {
				return
			}
			serverAccepted <- c
		}
	}()

	listen := dockersock.HostSocket(dir)
	r, err := Listen(listen, up, os.Getuid(), os.Getgid())
	if err != nil {
		ul.Close()
		t.Fatal(err)
	}
	defer r.Close()

	// Fill every slot with guest clients that keep their sending side open.
	var clients []net.Conn
	for i := 0; i < dockersock.MaxConnections; i++ {
		c, err := net.Dial("unix", listen)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		clients = append(clients, c)
		sc := <-serverAccepted
		sc.Close() // upstream worker ends while guest client stays open
	}
	defer func() {
		for _, c := range clients {
			c.Close()
		}
	}()

	// Simulate worker restart: accept a new connection on the same upstream socket and echo.
	go func() {
		c, err := ul.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		line, _ := br.ReadString('\n')
		_, _ = io.WriteString(c, "new:"+line)
	}()
	defer ul.Close()

	// Wait past upstreamCloseGrace; all 8 slots must be reclaimed so a fresh client succeeds.
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.Dial("unix", listen)
		if err == nil {
			_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
			_, _ = io.WriteString(c, "ping\n")
			line, rerr := bufio.NewReader(c).ReadString('\n')
			c.Close()
			if rerr == nil && line == "new:ping\n" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("relay slots were not reclaimed after upstream closed with stuck guest clients")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// TestRelayToDockerROPreservesState exercises the SYS-02 microVM relay path end to end:
// guest -> relay.Listen -> dockerro.Serve -> mock dockerd, across read routes, mutating
// requests, protocol switches, and upstream worker restarts.
func TestRelayToDockerROPreservesState(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sys02")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	var mutations atomic.Int32
	dockerSock := filepath.Join(dir, "docker.sock")
	dl, err := net.Listen("unix", dockerSock)
	if err != nil {
		t.Fatal(err)
	}
	defer dl.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			mutations.Add(1)
		}
		if r.URL.Path == "/events" || strings.HasSuffix(r.URL.Path, "/events") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"status":"start"}`+"\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	})}
	go func() { _ = srv.Serve(dl) }()
	defer srv.Close()

	roSock := filepath.Join(dir, "ro.sock")
	startView := func() net.Listener {
		_ = os.Remove(roSock)
		l, err := net.Listen("unix", roSock)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = dockerro.Serve(l, dockerSock) }()
		return l
	}
	viewListener := startView()
	defer func() { _ = viewListener.Close() }()

	jailSock := dockersock.HostSocket(dir)
	r, err := Listen(jailSock, roSock, os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", jailSock)
			},
		},
	}

	readRoutes := []struct{ method, path string }{
		{http.MethodGet, "/_ping"},
		{http.MethodHead, "/_ping"},
		{http.MethodGet, "/v1.51/_ping"},
		{http.MethodGet, "/version"},
		{http.MethodGet, "/info"},
		{http.MethodGet, "/events"},
		{http.MethodGet, "/containers/json"},
		{http.MethodGet, "/containers/c1/json"},
		{http.MethodGet, "/networks"},
		{http.MethodGet, "/networks/n1"},
		{http.MethodGet, "/images/json"},
		{http.MethodGet, "/volumes"},
		{http.MethodGet, "/volumes/v1"},
	}
	for _, tc := range readRoutes {
		req, err := http.NewRequest(tc.method, "http://docker"+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: status %d, want 200", tc.method, tc.path, resp.StatusCode)
		}
	}

	mutating := []struct{ method, path, body string }{
		{http.MethodDelete, "/volumes/v1", ""},
		{http.MethodDelete, "/v1.51/volumes/v1", ""},
		{http.MethodPost, "/containers/create", `{}`},
		{http.MethodPost, "/containers/c1/kill", ""},
		{http.MethodPut, "/containers/c1/archive", "x"},
	}
	for _, tc := range mutating {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		req, err := http.NewRequest(tc.method, "http://docker"+tc.path, body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s %s: status %d, want 403/400", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Protocol upgrade must be refused through the relay.
	upReq, err := http.NewRequest(http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		t.Fatal(err)
	}
	upReq.Header.Set("Upgrade", "tcp")
	resp, err := client.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("upgrade status %d, want 403", resp.StatusCode)
	}

	// Simulate worker restart: close listener, start a fresh one, verify retry still enforces RO.
	_ = viewListener.Close()
	viewListener = startView()
	resp, err = client.Get("http://docker/v1.51/version")
	if err != nil {
		t.Fatalf("post-restart read: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-restart read status %d, want 200", resp.StatusCode)
	}
	delReq, _ := http.NewRequest(http.MethodDelete, "http://docker/volumes/v1", nil)
	resp, err = client.Do(delReq)
	if err != nil {
		t.Fatalf("post-restart delete: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("post-restart delete status %d, want 403", resp.StatusCode)
	}

	if got := mutations.Load(); got != 0 {
		t.Fatalf("dockerd observed %d mutating request(s) through relay", got)
	}
}
