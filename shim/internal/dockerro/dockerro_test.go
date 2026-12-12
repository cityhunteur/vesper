package dockerro

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAllowed(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/_ping", true},
		{"HEAD", "/_ping", true},
		{"GET", "/version", true},
		{"GET", "/v1.47/version", true},
		{"GET", "/info", true},
		{"GET", "/v1.24/events", true},
		{"GET", "/containers/json", true},
		{"GET", "/v1.51/containers/json", true},
		{"GET", "/containers/0123abcd/json", true},
		{"GET", "/containers/my_app.web-1/json", true},
		{"GET", "/networks", true},
		{"GET", "/networks/bridge", true},
		{"GET", "/images/json", true},
		{"GET", "/volumes", true},
		{"GET", "/volumes/data", true},
		// Anything that changes state.
		{"POST", "/containers/create", false},
		{"POST", "/v1.47/containers/abc/start", false},
		{"DELETE", "/containers/abc", false},
		{"PUT", "/containers/abc/archive", false},
		{"POST", "/_ping", false},
		{"HEAD", "/containers/json", false},
		// A read of what a container holds or prints, or a way into it.
		{"GET", "/containers/abc/logs", false},
		{"GET", "/containers/abc/archive", false},
		{"GET", "/containers/abc/export", false},
		{"GET", "/containers/abc/attach/ws", false},
		{"GET", "/containers/abc/top", false},
		{"GET", "/containers/abc/stats", false},
		{"GET", "/containers/abc/changes", false},
		{"GET", "/exec/abc/json", false},
		{"GET", "/images/get", false},
		{"GET", "/images/alpine/get", false},
		{"GET", "/images/alpine/json", false},
		{"GET", "/session", false},
		{"GET", "/grpc", false},
		{"GET", "/swarm", false},
		{"GET", "/secrets", false},
		{"GET", "/configs", false},
		{"GET", "/plugins", false},
		// A path that dockerd could read in another way than the check does.
		{"GET", "", false},
		{"GET", "/", false},
		{"GET", "/containers/json/", false},
		{"GET", "//containers/json", false},
		{"GET", "/containers/../containers/json", false},
		{"GET", "/containers/./json", false},
		{"GET", "/containers/abc%2Fattach/json", false},
		{"GET", "/containers/abc%2f..%2fdef/json", false},
		{"GET", "/%63ontainers/json", false},
		{"GET", "/containers/a\\b/json", false},
		{"GET", "/containers/-abc/json", false},
		{"GET", "/containers/a b/json", false},
		{"GET", "/v1.47", false},
		{"GET", "/v1.47/", false},
		{"GET", "/v1.47/v1.47/version", false},
		{"GET", "/vX/version", false},
		{"GET", "/version/extra", false},
		{"GET", "/networks/a/b", false},
		{"get", "/version", false},
		{"CONNECT", "/version", false},
		{"GET /version HTTP/1.1\r\nGET", "/version", false},
	} {
		if got := Allowed(c.method, c.path); got != c.want {
			t.Errorf("Allowed(%q, %q) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

// upstream is a stand-in for dockerd that counts what reaches it.
func upstream(t *testing.T, h http.HandlerFunc) (string, *atomic.Int64) {
	t.Helper()
	sock := filepath.Join(shortTemp(t), "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var seen atomic.Int64
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen.Add(1); h(w, r) })}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { _ = s.Close() })
	return sock, &seen
}

// shortTemp is a directory whose socket paths fit in a socket address (104 bytes on macOS).
func shortTemp(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func serve(t *testing.T, up string) string {
	t.Helper()
	sock := filepath.Join(shortTemp(t), "ro.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	// One test process is one client: these tests open more than MaxPerClient connections, so they name no client.
	go func() { _ = serveWith(l, &Handler{Upstream: up}, nil) }()
	t.Cleanup(func() { _ = l.Close() })
	return sock
}

// raw sends bytes as they are and returns the reply's status line and the rest.
func raw(t *testing.T, sock, request string) (string, string) {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	status, _ := br.ReadString('\n')
	rest, _ := io.ReadAll(br)
	return strings.TrimSpace(status), string(rest)
}

func TestReadsPassAndTheRestStopsHere(t *testing.T) {
	up, seen := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Private", "not passed")
		fmt.Fprintf(w, `{"path":%q,"query":%q,"auth":%q,"agent":%q}`, r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Registry-Auth"), r.Header.Get("User-Agent"))
	})
	ro := serve(t, up)

	status, rest := raw(t, ro, "GET /v1.47/containers/json?all=1 HTTP/1.1\r\nHost: d\r\nX-Registry-Auth: secret\r\nConnection: close\r\n\r\n")
	if !strings.Contains(status, " 200 ") || !strings.Contains(rest, `"path":"/v1.47/containers/json","query":"all=1","auth":"","agent":"vesper-docker-ro"`) {
		t.Fatalf("a list: %s / %s", status, rest)
	}
	if !strings.Contains(rest, "Api-Version: 1.47") || strings.Contains(rest, "X-Private") {
		t.Fatalf("headers of the reply: %s", rest)
	}
	before := seen.Load()
	for name, req := range map[string]string{
		"create":          "POST /containers/create HTTP/1.1\r\nHost: d\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}",
		"delete":          "DELETE /containers/abc HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n",
		"logs":            "GET /containers/abc/logs?stdout=1 HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n",
		"attach":          "POST /containers/abc/attach?stream=1 HTTP/1.1\r\nHost: d\r\nUpgrade: tcp\r\nConnection: Upgrade\r\n\r\n",
		"escaped path":    "GET /containers/abc%2F..%2F..%2Fexec/json HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n",
		"dot segments":    "GET /containers/json/../../exec/x/json HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n",
		"absolute target": "GET http://d/containers/abc/logs HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n",
		"a body on a GET": "GET /containers/json HTTP/1.1\r\nHost: d\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}",
		"a chunked GET":   "GET /containers/json HTTP/1.1\r\nHost: d\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n0\r\n\r\n",
		"an upgrade":      "GET /events HTTP/1.1\r\nHost: d\r\nUpgrade: h2c\r\nConnection: Upgrade\r\n\r\n",
	} {
		status, rest := raw(t, ro, req)
		if !strings.Contains(status, " 403 ") && !strings.Contains(status, " 400 ") {
			t.Errorf("%s: %s / %s", name, status, rest)
		}
	}
	// A second request hidden in the first one's body never reaches dockerd either.
	status, _ = raw(t, ro, "GET /version HTTP/1.1\r\nHost: d\r\nContent-Length: 44\r\n\r\nPOST /containers/create HTTP/1.1\r\nHost: d\r\n\r\n")
	if !strings.Contains(status, " 400 ") {
		t.Errorf("a request in a body: %s", status)
	}
	if got := seen.Load(); got != before {
		t.Fatalf("%d refused requests reached dockerd", got-before)
	}
}

func TestAnEventsStreamArrivesAsItIsSent(t *testing.T) {
	release := make(chan struct{})
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"status":"start"}`)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	ro := serve(t, up)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", ro)
	}}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://d/events", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, "start") {
		t.Fatalf("the first event while the stream is open: %q, %v", line, err)
	}
}

// A client that closes its sending side after the request still gets the reply (socat and nc do this).
func TestAHalfClosedClientGetsItsReply(t *testing.T) {
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond) // the end of the client's input is seen before the reply is ready
		fmt.Fprint(w, "late")
	})
	ro := serve(t, up)
	c, err := net.Dial("unix", ro)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "GET /version HTTP/1.0\r\n\r\n")
	_ = c.(*net.UnixConn).CloseWrite()
	all, _ := io.ReadAll(c)
	if !strings.HasPrefix(string(all), "HTTP/1.0 200 ") || !strings.HasSuffix(string(all), "late") {
		t.Fatalf("the reply to a half-closed client: %q", all)
	}
}

// An events stream with no event yet still gives its status at once (council COR-02).
func TestAQuietStreamGivesItsStatus(t *testing.T) {
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	ro := serve(t, up)
	c, err := net.Dial("unix", ro)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "GET /events HTTP/1.1\r\nHost: d\r\n\r\n")
	if status, err := bufio.NewReader(c).ReadString('\n'); err != nil || !strings.Contains(status, " 200 ") {
		t.Fatalf("the status of a quiet stream: %q, %v", status, err)
	}
}

// A quiet stream whose client has gone gives its connection back after the grace, with no event (council COR-03).
func TestAQuietStreamEndsAfterItsClientIsGone(t *testing.T) {
	ended := make(chan struct{})
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(ended)
	})
	sock := filepath.Join(shortTemp(t), "ro.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() { _ = serveWith(l, &Handler{Upstream: up, Grace: 300 * time.Millisecond}, nil) }()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, "GET /events HTTP/1.1\r\nHost: d\r\n\r\n")
	if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("a quiet stream outlived its client")
	}
}

// A stream whose client has gone ends when the next piece cannot be written, and dockerd's request ends with it.
func TestAStreamEndsWhenItsClientIsGone(t *testing.T) {
	ended := make(chan struct{})
	next := make(chan struct{})
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "one")
		w.(http.Flusher).Flush()
		<-next
		for i := 0; i < 50; i++ { // more than the socket buffers hold, so a write fails
			if _, err := fmt.Fprintln(w, strings.Repeat("x", 64<<10)); err != nil {
				break
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				close(ended)
				return
			default:
			}
		}
		<-r.Context().Done()
		close(ended)
	})
	ro := serve(t, up)
	c, err := net.Dial("unix", ro)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, "GET /events HTTP/1.1\r\nHost: d\r\n\r\n")
	br := bufio.NewReader(c)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(line) == "one" {
			break
		}
	}
	c.Close()
	close(next)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("dockerd's request outlived the client")
	}
}

// A redirect from dockerd is passed on and not followed, and the events streams leave room for other requests.
func TestRedirectsAndTheStreamShare(t *testing.T) {
	release := make(chan struct{})
	up, seen := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			http.Redirect(w, r, "/containers/abc/logs", http.StatusMovedPermanently)
		case "/events", "/v1.47/events":
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			fmt.Fprint(w, "ok")
		}
	})
	defer close(release)
	ro := serve(t, up)
	if status, _ := raw(t, ro, "GET /version HTTP/1.0\r\n\r\n"); !strings.Contains(status, " 301 ") {
		t.Fatalf("a redirect: %s", status)
	}
	if got := seen.Load(); got != 1 {
		t.Fatalf("dockerd saw %d requests for one redirect", got)
	}
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for i := 0; i < MaxStreams; i++ {
		c, err := net.Dial("unix", ro)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		_, _ = io.WriteString(c, "GET /v1.47/events HTTP/1.1\r\nHost: d\r\n\r\n")
		if status, err := bufio.NewReader(c).ReadString('\n'); err != nil || !strings.Contains(status, " 200 ") {
			t.Fatalf("stream %d: %q, %v", i, status, err)
		}
	}
	if status, _ := raw(t, ro, "GET /events HTTP/1.0\r\n\r\n"); !strings.Contains(status, " 503 ") {
		t.Fatalf("one stream too many: %s", status)
	}
	if status, _ := raw(t, ro, "GET /_ping HTTP/1.0\r\n\r\n"); !strings.Contains(status, " 200 ") {
		t.Fatalf("a ping beside the streams: %s", status)
	}
}

func TestNoUpstream(t *testing.T) {
	ro := serve(t, filepath.Join(shortTemp(t), "absent.sock"))
	if status, _ := raw(t, ro, "GET /version HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n"); !strings.Contains(status, " 502 ") {
		t.Fatalf("without dockerd: %s", status)
	}
}

// TD-118: one client holds at most MaxPerClient connections; the next is answered 503 and another client is served.
func TestOneClientDoesNotTakeEveryConnection(t *testing.T) {
	up, _ := upstream(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	sock := filepath.Join(shortTemp(t), "ro.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var who atomic.Value
	who.Store("a")
	go func() { _ = serveWith(l, &Handler{Upstream: up}, func(net.Conn) string { return who.Load().(string) }) }()
	t.Cleanup(func() { _ = l.Close() })
	// Client "a" opens its share of connections and sends nothing on them.
	var held []net.Conn
	for i := 0; i < MaxPerClient; i++ {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	defer func() {
		for _, c := range held {
			_ = c.Close()
		}
	}()
	// A request on a held connection shows that the server took them all before the next connect is judged.
	if _, err := io.WriteString(held[MaxPerClient-1], "GET /_ping HTTP/1.1\r\nHost: d\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	_ = held[MaxPerClient-1].SetReadDeadline(time.Now().Add(5 * time.Second))
	if line, _ := bufio.NewReader(held[MaxPerClient-1]).ReadString('\n'); !strings.Contains(line, "200") {
		t.Fatalf("a held connection answered %q", line)
	}
	if status, body := raw(t, sock, "GET /_ping HTTP/1.1\r\nHost: d\r\n\r\n"); !strings.Contains(status, "503") || !strings.Contains(body, "too many connections") {
		t.Fatalf("over the cap: %q %q", status, body)
	}
	// A connection whose process has ended is refused, whatever else is open.
	who.Store(gone)
	if status, _ := raw(t, sock, "GET /_ping HTTP/1.1\r\nHost: d\r\n\r\n"); !strings.Contains(status, "503") {
		t.Fatalf("an ended process: %q", status)
	}
	// A client over its cap that sends nothing does not stop the next one from getting its answer (REL-02).
	who.Store("a")
	silent, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	if status, _ := raw(t, sock, "GET /_ping HTTP/1.1\r\nHost: d\r\n\r\n"); !strings.Contains(status, "503") {
		t.Fatalf("over the cap beside a silent client: %q", status)
	}
	who.Store("b")
	if status, _ := raw(t, sock, "GET /_ping HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n"); !strings.Contains(status, "200") {
		t.Fatalf("another client: %q", status)
	}
	// A closed connection gives its place back.
	who.Store("a")
	_ = held[0].Close()
	ok := false
	for i := 0; i < 50 && !ok; i++ {
		status, _ := raw(t, sock, "GET /_ping HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n")
		ok = strings.Contains(status, "200")
		time.Sleep(20 * time.Millisecond)
	}
	if !ok {
		t.Fatal("a closed connection did not give its place back")
	}
}

func TestClientOf(t *testing.T) {
	id := strings.Repeat("ab", 32)
	for _, c := range []struct{ cgroup, want string }{
		{"0::/docker/" + id + "\n", id},
		{"12:pids:/docker/" + id + "\n11:cpu:/docker/" + id + "\n", id},
		{"0::/system.slice/docker-" + id + ".scope\n", id},
		{"0::/\n", "pid:7"},
		{"", "pid:7"},
		{"0::/docker/" + id[:63] + "\n", "pid:7"},
	} {
		if got := clientOf(7, c.cgroup); got != c.want {
			t.Errorf("clientOf(%q) = %q, want %q", c.cgroup, got, c.want)
		}
	}
}

func TestRefuseUpstreamProtocolSwitch(t *testing.T) {
	up, seen := upstream(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "test")
		w.WriteHeader(http.StatusSwitchingProtocols)
	})
	status, rest := raw(t, serve(t, up), "GET /events HTTP/1.1\r\nHost: d\r\nConnection: close\r\n\r\n")
	if seen.Load() != 1 || !strings.Contains(status, " 403 ") || strings.Contains(strings.ToLower(rest), "upgrade: test") {
		t.Fatalf("upstream protocol switch: %s / %s", status, rest)
	}
}

func TestAdmissionPrecedence(t *testing.T) {
	for _, tc := range []struct {
		method    string
		listed    bool
		length    int64
		transfers int
		upgrade   string
		want      int
	}{
		{"POST", true, 0, 0, "", refuseRoute},
		{"GET", false, 1, 1, "websocket", refuseRoute},
		{"GET", true, -1, 0, "", refuseBody},
		{"GET", true, 0, 1, "websocket", refuseBody},
		{"HEAD", true, 0, 0, "websocket", refuseUpgrade},
		{"HEAD", true, 0, 0, "", forward},
		{"GET", true, 0, 0, "", forward},
	} {
		if got := admission(tc.method, tc.listed, tc.length, tc.transfers, tc.upgrade); got != tc.want {
			t.Errorf("admission(%+v) = %d", tc, got)
		}
	}
}

// Return a real connection or a terminal error without involving the
// scheduler in admission order. Each successful call gets a fresh pipe.
type pipeListener struct {
	net.Listener
	stop bool
}

func (l *pipeListener) Accept() (net.Conn, error) {
	if l.stop {
		return nil, net.ErrClosed
	}
	c, other := net.Pipe()
	_ = other.Close()
	return c, nil
}

func TestSlotConservation(t *testing.T) {
	raw := &pipeListener{}
	key := ""
	l := &limited{Listener: raw, peer: func(net.Conn) string { return key },
		slots: make(chan struct{}, MaxConnections), held: map[string]int{},
		rejecting: make(chan struct{}, MaxPerClient)}
	var active []net.Conn
	for i := 0; i < MaxConnections; i++ {
		if i < MaxConnections-1 {
			key = fmt.Sprint(i / MaxPerClient)
		} else {
			key = ""
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		active = append(active, c)
	}
	if len(l.slots) != 64 || l.held["0"] != 16 || len(l.held) != 4 || l.held[""] != 0 {
		t.Fatalf("invalid counts after fill: slots=%d held=%v", len(l.slots), l.held)
	}
	// Duplicate concurrent closes must not free a different peer's place.
	done := make(chan struct{}, 2*len(active))
	for _, c := range active {
		for range 2 {
			go func() { _ = c.Close(); done <- struct{}{} }()
		}
	}
	timeout := time.After(5 * time.Second)
	for range cap(done) {
		select {
		case <-done:
		case <-timeout:
			t.Fatal("connection release blocked")
		}
	}
	if len(l.held) != 0 || len(l.slots) != 0 {
		t.Fatalf("leaked slots=%d held=%v", len(l.slots), l.held)
	}
	raw.stop = true
	if c, err := l.Accept(); err != net.ErrClosed || c != nil || len(l.slots) != 0 {
		t.Fatalf("failed accept left %d slots, connection %v, error %v", len(l.slots), c, err)
	}
}
