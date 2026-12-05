package relay

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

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
