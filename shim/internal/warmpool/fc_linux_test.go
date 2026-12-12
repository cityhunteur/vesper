//go:build linux

package warmpool

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPatchAndConfigure(t *testing.T) {
	dir := t.TempDir()
	apiSock := filepath.Join(dir, "fc.sock")
	vsockSock := filepath.Join(dir, "v.sock")

	apiLn, err := net.Listen("unix", apiSock)
	if err != nil {
		t.Fatal(err)
	}
	defer apiLn.Close()

	var patchedDrive string
	go func() {
		conn, err := apiLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		body, _ := io.ReadAll(req.Body)
		req.Body.Close()
		var m map[string]string
		_ = json.Unmarshal(body, &m)
		if req.Method == "PATCH" && req.URL.Path == "/drives/rootfs" {
			patchedDrive = m["path_on_host"]
		}
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 204 No Content\r\nContent-Length: 0\r\n\r\n")
	}()

	vsockLn, err := net.Listen("unix", vsockSock)
	if err != nil {
		t.Fatal(err)
	}
	defer vsockLn.Close()

	var gotReq ConfigureReq
	go func() {
		conn, err := vsockLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		line, err := br.ReadString('\n')
		if err != nil || strings.TrimSpace(line) != "CONNECT 1025" {
			return
		}
		_, _ = fmt.Fprintf(conn, "OK 1025\n")
		hdr, err := br.ReadString('\n')
		if err != nil {
			return
		}
		var op string
		var port, sz, tty int
		_, _ = fmt.Sscanf(hdr, "%s %d %d %d", &op, &port, &sz, &tty)
		payload := make([]byte, sz)
		_, _ = io.ReadFull(br, payload)
		_ = json.Unmarshal(payload, &gotReq)
		_, _ = fmt.Fprintf(conn, "OK\n")
	}()

	err = PatchAndConfigure(apiSock, vsockSock, uint32(os.Getuid()), os.Getpid(), true, "/c.ext4", ConfigureReq{
		MAC:             "02:aa:bb:cc:dd:ee",
		Addr:            "172.17.0.2/16",
		Gateway:         "172.17.0.1",
		MTU:             1500,
		ExpectedSectors: 8388608,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("PatchAndConfigure failed: %v", err)
	}
	if patchedDrive != "/c.ext4" {
		t.Fatalf("patchedDrive = %q, want /c.ext4", patchedDrive)
	}
	if gotReq.MAC != "02:aa:bb:cc:dd:ee" || len(gotReq.EntropyHex) != EntropyBytes*2 || gotReq.ClockUnixNS <= 0 {
		t.Fatalf("unexpected ConfigureReq: %+v", gotReq)
	}
}

func TestVerifyPeerIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peer.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	uid, pid := uint32(os.Geteuid()), os.Getpid()
	for _, tc := range []struct {
		uid  uint32
		pid  int
		want string
	}{{uid, pid, ""}, {uid + 1, pid, "unexpected peer uid"}, {uid, pid + 1, "unexpected peer pid"}} {
		c, err := dialVerified(path, tc.uid, tc.pid, true, time.Now().Add(3*time.Second))
		if c != nil {
			c.Close()
		}
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("uid=%d pid=%d: got %v, want %q", tc.uid, tc.pid, err, tc.want)
		}
	}
}
