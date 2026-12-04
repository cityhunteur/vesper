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
