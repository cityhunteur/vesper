// Package dockerro is the read-only view of Docker's API that a container gets when it binds dockerd's socket
// (D-127, TD-110): Traefik's Docker provider, Portainer and the like read which containers exist and follow the
// events. It serves a Unix socket of its own and passes a short list of GET requests to dockerd's socket. Every
// other request is answered here with 403 and never reaches dockerd, so a container cannot create, start, change or
// remove anything, cannot run a command in another container and cannot read another container's files or output.
//
// What a reader still learns is the configuration of every container (its environment, the paths of its binds, the
// output of its health checks), the daemon's events, which carry the command line of each exec, the daemon's own
// configuration, and the lists of images, networks and volumes: the owner accepted a read-only view with D-127, and
// docs/security/security-model.md lists what it shows.
package dockerro

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cityhunteur/vesper/shim/internal/dockersock"
)

// Socket is where vesper-docker-ro listens in the System VM. A container never names it: the plugin allows a bind of
// dockerd's own socket path, and the runtime gives the container this socket in its place.
const Socket = dockersock.ROSocket

// MaxConnections is how many client connections are served at once; the next waits. An events stream holds one for
// as long as its reader stays.
const MaxConnections = 64

// MaxStreams is how many events streams are open at once. A stream holds its connection for as long as its reader
// likes, so the rest of MaxConnections stays for requests that end (council SEC-01).
const MaxStreams = 48

// MaxPerClient is how many of those connections one client holds at once (TD-118). A client is a container (the
// control group of the process that connected) or, for a process in no container, that process: the relay of one
// microVM. A connection over the cap, or from a process that ended at once, is answered with 503 and closed, so one
// container cannot keep the view from the others; four containers that work together still can.
const MaxPerClient = 16

// isStream reports whether a checked path is the events stream.
func isStream(p string) bool {
	if m := version.FindStringSubmatch(p); m != nil {
		p = m[1]
	}
	return p == "/events"
}

// name is a container, network or volume as an id or a name: dockerd's own name pattern, so no path separator and no
// escape can be part of it.
const name = `[a-zA-Z0-9][a-zA-Z0-9_.-]*`

// allowed is every request that is passed on, as METHOD and path without the API version. Nothing that streams a
// container's output (logs, attach), reads its files (archive, export), runs in it (exec) or changes anything is here.
var allowed = regexp.MustCompile(`^(?:` + strings.Join([]string{
	`(?:GET|HEAD) /_ping`,
	`GET /version`,
	`GET /info`,
	`GET /events`,
	`GET /containers/json`,
	`GET /containers/` + name + `/json`,
	`GET /networks`,
	`GET /networks/` + name,
	`GET /images/json`,
	`GET /volumes`,
	`GET /volumes/` + name,
}, `|`) + `)$`)

var version = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/.*)$`)

// Allowed reports whether a request is passed to dockerd. p is the request's path as it was sent, not decoded: a
// path with an escape, a dot segment or a doubled slash is refused, so the path dockerd routes is the path checked.
func Allowed(method, p string) bool {
	if p == "" || strings.ContainsAny(p, "%\\") || path.Clean(p) != p {
		return false
	}
	if m := version.FindStringSubmatch(p); m != nil {
		p = m[1]
	}
	return allowed.MatchString(method + " " + p)
}

// Handler serves the read-only view. Upstream is dockerd's socket.
type Handler struct {
	Upstream string
	// Grace is how long a reply goes on after the client's end of input; zero means DefaultGrace.
	Grace   time.Duration
	once    sync.Once
	client  *http.Client
	streams chan struct{}
}

// DefaultGrace is how long a reply goes on after the client closed its sending side or went away.
const DefaultGrace = 30 * time.Second

func (h *Handler) grace() time.Duration {
	if h.Grace > 0 {
		return h.Grace
	}
	return DefaultGrace
}

func (h *Handler) init() {
	h.streams = make(chan struct{}, MaxStreams)
	// A redirect is given to the client as it is, never followed: only a checked path goes to dockerd.
	h.client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", h.Upstream)
		},
		DisableCompression:    true,
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}}
}

// refuse answers a request here and closes the connection after the answer: nothing more is read from a client
// that sent a request the view does not pass.
func refuse(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Connection", "close")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

// passed are the response headers a client of Docker's API reads.
var passed = []string{"Content-Type", "Api-Version", "Docker-Experimental", "Ostype", "Server", "Builder-Version", "Swarm", "Cache-Control", "Pragma"}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.once.Do(h.init)
	p := r.URL.EscapedPath()
	switch admission(r.Method, Allowed(r.Method, p), r.ContentLength, len(r.TransferEncoding), r.Header.Get("Upgrade")) {
	case forward:
		// Continue with the stream limit and construct a fresh request below.
	default:
		refuse(w, http.StatusForbidden, "vesper: "+r.Method+" "+p+" is refused: a container that binds Docker's socket gets a read-only view of the API (ADR 0010, D-127)")
		return
	case refuseBody:
		refuse(w, http.StatusBadRequest, "vesper: a request with a body is refused on the read-only view of Docker's API (ADR 0010, D-127)")
		return
	case refuseUpgrade:
		refuse(w, http.StatusForbidden, "vesper: a connection upgrade is refused on the read-only view of Docker's API (ADR 0010, D-127)")
		return
	}
	if isStream(p) {
		select {
		case h.streams <- struct{}{}:
			defer func() { <-h.streams }()
		default:
			refuse(w, http.StatusServiceUnavailable, "vesper: too many events streams are open on the read-only view of Docker's API; close one and try again")
			return
		}
	}
	// A new request, built from the checked path and the query: no header of the client's goes to dockerd but Accept.
	u := "http://docker" + p
	if r.URL.RawQuery != "" {
		u += "?" + r.URL.RawQuery
	}
	// A client that sends its request and then closes its sending side (socat, nc) is still reading: Go's server
	// cancels the request's context at that end of input, and the reply must not be lost to it. A client that has
	// gone looks the same. So dockerd's request lives for Grace after that end, long enough for any reply that is
	// not a stream, and an events stream whose client has gone gives its connection back then (council COR-03).
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-r.Context().Done():
		}
		select {
		case <-ctx.Done():
		case <-time.After(h.grace()):
			cancel()
		}
	}()
	out, err := http.NewRequestWithContext(ctx, r.Method, u, nil)
	if err != nil {
		refuse(w, http.StatusBadRequest, "vesper: "+err.Error())
		return
	}
	if a := r.Header.Get("Accept"); a != "" {
		out.Header.Set("Accept", a)
	}
	out.Header.Set("User-Agent", "vesper-docker-ro")
	resp, err := h.client.Do(out)
	if err != nil {
		refuse(w, http.StatusBadGateway, "vesper: Docker's API did not answer: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		refuse(w, http.StatusForbidden, "vesper: a connection upgrade is refused on the read-only view of Docker's API (ADR 0010, D-127)")
		return
	}
	for _, k := range passed {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	if !isStream(p) {
		// A reply that ends must be taken within a minute: a client that stops reading does not keep its connection.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second))
	}
	w.WriteHeader(resp.StatusCode)
	// An events stream sends a line now and then: each read goes to the client at once, and so does the status,
	// because a client waits for it before the first event (council COR-02).
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}

// Serve answers on l until it fails. At most MaxConnections clients are served at once.
func Serve(l net.Listener, upstream string) error {
	return ServeHandler(l, &Handler{Upstream: upstream})
}

// ServeHandler is Serve with a handler the caller made.
func ServeHandler(l net.Listener, h *Handler) error {
	return serveWith(l, h, peerOf)
}

func serveWith(l net.Listener, h *Handler, peer func(net.Conn) string) error {
	s := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	return s.Serve(&limited{Listener: l, slots: make(chan struct{}, MaxConnections), peer: peer, held: map[string]int{}, rejecting: make(chan struct{}, MaxPerClient)})
}

// limited is a listener that hands out at most cap(slots) connections that are open at once, and at most
// MaxPerClient of them to one client.
type limited struct {
	net.Listener
	slots chan struct{}
	// peer names the client of a connection; "" is a client that cannot be named, and has no cap of its own.
	peer func(net.Conn) string
	mu   sync.Mutex
	held map[string]int
	// rejecting bounds the answers to connections over a cap that are in work at once.
	rejecting chan struct{}
}

// busy is the answer to a connection over the client's cap.
const busy = `{"message":"vesper: this container has too many connections open on the read-only view of Docker's API; close one and try again"}` + "\n"

func (l *limited) Accept() (net.Conn, error) {
	l.slots <- struct{}{}
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			<-l.slots
			return nil, err
		}
		key := ""
		if l.peer != nil {
			key = l.peer(c)
		}
		if key == "" {
			return &slotConn{Conn: c, free: func() { <-l.slots }}, nil
		}
		l.mu.Lock()
		over := key == gone || l.held[key] >= MaxPerClient
		if !over {
			l.held[key]++
		}
		l.mu.Unlock()
		if over {
			l.reject(c)
			continue
		}
		return &slotConn{Conn: c, free: func() {
			l.mu.Lock()
			if l.held[key]--; l.held[key] <= 0 {
				delete(l.held, key)
			}
			l.mu.Unlock()
			<-l.slots
		}}, nil
	}
}

// reject answers a connection over its client's cap with 503 and closes it. The global slot stays with the
// listener for the next client. The answer comes from a goroutine, so a client that sends or reads nothing cannot
// hold the listener; it first reads the request's head, because a close before the client has written makes the
// client's write fail and the answer is then lost (council COR-04). At most cap(rejecting) answers are in work, and a
// connection beyond that is closed with no answer (REL-02).
func (l *limited) reject(c net.Conn) {
	select {
	case l.rejecting <- struct{}{}:
	default:
		_ = c.Close()
		return
	}
	go func() {
		defer func() { <-l.rejecting }()
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		// Up to the end of the head or 16 KiB, whichever comes first; what was read is not looked at.
		buf, seen := make([]byte, 1024), 0
		tail := ""
		for seen < 16<<10 {
			n, err := c.Read(buf)
			seen += n
			tail = (tail + string(buf[:n]))
			if len(tail) > 4 {
				if strings.Contains(tail, "\r\n\r\n") {
					break
				}
				tail = tail[len(tail)-3:]
			}
			if err != nil {
				break
			}
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = io.WriteString(c, "HTTP/1.1 503 Service Unavailable\r\nConnection: close\r\nContent-Type: application/json\r\nContent-Length: "+strconv.Itoa(len(busy))+"\r\n\r\n"+busy)
	}()
}

type slotConn struct {
	net.Conn
	once sync.Once
	free func()
}

func (c *slotConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.free)
	return err
}

var _ io.Closer = (*slotConn)(nil)

// gone is the name of a connection whose process had ended when the view looked: it is refused. unnamed is the one
// client of every Unix peer the kernel gave no process for.
const (
	gone    = "gone"
	unnamed = "unnamed"
)

var containerID = regexp.MustCompile(`[0-9a-f]{64}`)

// clientOf names the client a process is, from the text of its /proc/PID/cgroup: the container's id when the
// process is in a container's control group, and the process itself when it is not.
func clientOf(pid int, cgroup string) string {
	if id := containerID.FindString(cgroup); id != "" {
		return id
	}
	return "pid:" + strconv.Itoa(pid)
}
