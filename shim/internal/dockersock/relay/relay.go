// Package relay carries a microVM's connections for Docker's API to the read-only view (D-127); see dockersock.
package relay

import (
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/cityhunteur/vesper/shim/internal/dockersock"
)

// Listen listens on listen, gives the socket to uid and gid (Firecracker's jail user, which connects to it) and
// passes each connection to upstream, byte for byte. Close ends the listener and every connection.
//
// The directory of listen belongs to the jail user, who may be hostile (a VMM that its guest took over) and can
// put anything under the socket's name at any moment. So nothing here follows that name: a file that is not a
// socket is never removed or replaced, and the owner and mode are set on the socket's own inode (give).
func Listen(listen, upstream string, uid, gid int) (io.Closer, error) {
	if fi, err := os.Lstat(listen); err == nil && fi.Mode()&os.ModeSocket != 0 {
		_ = os.Remove(listen) // left by an earlier start of the same container
	}
	l, err := net.Listen("unix", listen)
	if err != nil {
		return nil, err
	}
	if err := give(listen, uid, gid); err != nil {
		l.Close()
		return nil, err
	}
	r := &relay{l: l, conns: map[net.Conn]struct{}{}, slots: make(chan struct{}, dockersock.MaxConnections)}
	go r.serve(upstream)
	return r, nil
}

// Answers reports whether something accepts connections at the Unix socket path: a socket file whose server has
// gone does not.
func Answers(path string) bool {
	c, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// upstreamCloseGrace is how long a relayed connection waits for the guest client to close its sending side after
// the upstream vesper-docker-ro worker closes, before tearing down the connection so dead workers never pin the
// per-microVM connection cap (TD-118 / REL-03).
var upstreamCloseGrace = time.Second

type relay struct {
	l      net.Listener
	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
	slots  chan struct{}
}

func (r *relay) track(c net.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.conns[c] = struct{}{}
	return true
}

func (r *relay) forget(c net.Conn) {
	r.mu.Lock()
	delete(r.conns, c)
	r.mu.Unlock()
	c.Close()
}

func (r *relay) serve(upstream string) {
	for {
		c, err := r.l.Accept()
		if err != nil {
			return
		}
		select {
		case r.slots <- struct{}{}:
		default: // at the cap: the client is closed at once, as the published ports do
			c.Close()
			continue
		}
		go func() {
			defer func() { <-r.slots }()
			if !r.track(c) {
				c.Close()
				return
			}
			defer r.forget(c)
			u, err := net.Dial("unix", upstream)
			if err != nil {
				return
			}
			if !r.track(u) {
				u.Close()
				return
			}
			defer r.forget(u)
			upDone := make(chan struct{}, 1)
			clientDone := make(chan struct{}, 1)
			go func() {
				_, _ = io.Copy(c, u)
				// The guest sees the upstream end at once.
				if cw, ok := c.(interface{ CloseWrite() error }); ok {
					_ = cw.CloseWrite()
				}
				upDone <- struct{}{}
			}()
			go func() {
				_, _ = io.Copy(u, c)
				// The upstream sees the client end, and any final response can still finish.
				if cw, ok := u.(interface{ CloseWrite() error }); ok {
					_ = cw.CloseWrite()
				}
				clientDone <- struct{}{}
			}()
			select {
			case <-clientDone:
				<-upDone
			case <-upDone:
				// Upstream ended: no further response bytes can arrive. Give a polite guest client a brief
				// window to close, then tear down so stuck clients cannot hold slots after a worker restart.
				t := time.NewTimer(upstreamCloseGrace)
				select {
				case <-clientDone:
					t.Stop()
				case <-t.C:
					_ = c.Close()
					_ = u.Close()
					<-clientDone
				}
			}
		}()
	}
}

func (r *relay) Close() error {
	r.mu.Lock()
	r.closed = true
	for c := range r.conns {
		c.Close()
	}
	r.mu.Unlock()
	return r.l.Close()
}
