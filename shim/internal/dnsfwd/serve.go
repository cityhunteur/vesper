package dnsfwd

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// Bounds: a container can send as fast as its link allows, so in-flight work is capped and the rest is dropped. One
// source address holds at most an eighth of each cap, so one container cannot take the forwarder from the others.
// The System VM's own addresses are not held to that share: dockerd's resolver sends the questions of every
// container on a user-defined network from them (a container there is bounded by dockerd, not here).
const (
	maxInFlightUDP = 256
	maxTCPConns    = 64
	perSourceShare = 8
	tcpIdle        = 10 * time.Second
	tcpLife        = 30 * time.Second
	viewAge        = 5 * time.Second
)

// admission counts the work in flight, in all and for each source address.
type admission struct {
	mu     sync.Mutex
	max    int
	total  int
	source map[string]int
}

func newAdmission(max int) *admission { return &admission{max: max, source: map[string]int{}} }

func (a *admission) enter(ip net.IP, local bool) bool {
	k := ip.String()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.total >= a.max || (!local && a.source[k] >= a.max/perSourceShare) {
		return false
	}
	a.total++
	a.source[k]++
	return true
}

func (a *admission) leave(ip net.IP) {
	k := ip.String()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.total--
	if a.source[k]--; a.source[k] <= 0 {
		delete(a.source, k)
	}
}

func addrIP(a net.Addr) net.IP {
	switch v := a.(type) {
	case *net.UDPAddr:
		return v.IP
	case *net.TCPAddr:
		return v.IP
	}
	return nil
}

// ReadTCP reads one length-prefixed message; WriteTCP writes one.
func ReadTCP(r io.Reader) ([]byte, error) {
	var l [2]byte
	if _, err := io.ReadFull(r, l[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, binary.BigEndian.Uint16(l[:]))
	_, err := io.ReadFull(r, msg)
	return msg, err
}

func WriteTCP(w io.Writer, msg []byte) error {
	if len(msg) > MaxTCP {
		return errors.New("message too long")
	}
	out := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(out, uint16(len(msg)))
	copy(out[2:], msg)
	_, err := w.Write(out)
	return err
}

// Server serves the forwarder on one address.
type Server struct {
	Self     string   // the listening IP, never used as an upstream
	Root     string   // prefix of /proc, for tests; "" in service
	Upstream string   // the resolv.conf that names the System VM's resolvers
	Exchange Exchange // Dial() when nil

	mu    sync.Mutex
	view  View
	local map[string]bool // the System VM's own addresses, read with the view
	at    time.Time
}

// isLocal reports a source that is one of the System VM's own addresses.
func (s *Server) isLocal(ip net.IP) bool {
	s.View()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.local[ip.String()]
}

// View returns the System VM's state, read again when it is older than viewAge.
func (s *Server) View() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.at) < viewAge && !s.at.IsZero() {
		return s.view
	}
	s.view = View{HostGateway: defaultGateway4(s.Root + "/proc/net/route"), IPv6Route: defaultRoute6(s.Root + "/proc/net/ipv6_route"),
		Upstreams: upstreams(s.Upstream, s.Self)}
	s.local = map[string]bool{}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				s.local[n.IP.String()] = true
			}
		}
	}
	s.at = time.Now()
	return s.view
}

func (s *Server) exchange() Exchange {
	if s.Exchange != nil {
		return s.Exchange
	}
	return Dial()
}

// ServeUDP answers datagrams until the socket closes.
func (s *Server) ServeUDP(c net.PacketConn) error {
	adm := newAdmission(maxInFlightUDP)
	buf := make([]byte, MaxUDP+1) // one byte more shows a datagram that does not fit
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			return err
		}
		ip := addrIP(from)
		if n > MaxUDP || ip == nil || !adm.enter(ip, s.isLocal(ip)) {
			continue // too long, or over a bound: the client asks again
		}
		msg := append([]byte(nil), buf[:n]...)
		go func() {
			defer adm.leave(ip)
			if ans := Answer(msg, s.View(), false, s.exchange()); ans != nil {
				_, _ = c.WriteTo(ans, from)
			}
		}()
	}
}

// ServeTCP answers connections until the listener closes; each connection's queries are answered in order.
func (s *Server) ServeTCP(l net.Listener) error {
	adm := newAdmission(maxTCPConns)
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		ip := addrIP(c.RemoteAddr())
		if ip == nil || !adm.enter(ip, s.isLocal(ip)) {
			c.Close()
			continue
		}
		go func() {
			defer func() { adm.leave(ip); c.Close() }()
			end := time.Now().Add(tcpLife) // a connection that keeps asking still ends
			for time.Now().Before(end) {
				_ = c.SetDeadline(time.Now().Add(tcpIdle))
				msg, err := ReadTCP(c)
				if err != nil {
					return
				}
				ans := Answer(msg, s.View(), true, s.exchange())
				if ans == nil {
					return
				}
				_ = c.SetDeadline(time.Now().Add(tcpIdle))
				if WriteTCP(c, ans) != nil {
					return
				}
			}
		}()
	}
}

// defaultGateway4 reads the IPv4 default route's gateway from /proc/net/route (fields: iface, destination, gateway,
// flags, ...; addresses are little-endian hex). The route must be up and have a gateway.
func defaultGateway4(path string) net.IP {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		w := strings.Fields(sc.Text())
		if len(w) < 8 || w[1] != "00000000" || w[7] != "00000000" {
			continue
		}
		gw, err := hex.DecodeString(w[2])
		fl, err2 := hex.DecodeString("0000"[:4-min(len(w[3]), 4)] + w[3])
		if err != nil || err2 != nil || len(gw) != 4 || len(fl) != 2 || fl[1]&0x3 != 0x3 {
			continue
		}
		return net.IPv4(gw[3], gw[2], gw[1], gw[0])
	}
	return nil
}

// defaultRoute6 reports an IPv6 default route (::/0) that is not on the loopback and is not a reject route.
func defaultRoute6(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		w := strings.Fields(sc.Text())
		if len(w) < 10 || w[0] != strings.Repeat("0", 32) || w[1] != "00" || w[9] == "lo" {
			continue
		}
		fl, err := hex.DecodeString(w[8])
		if err != nil || len(fl) != 4 || fl[3]&0x1 == 0 || fl[2]&0x02 != 0 { // RTF_UP; RTF_REJECT is 0x0200
			continue
		}
		return true
	}
	return false
}

// upstreams reads the nameserver lines of resolv.conf, without the forwarder's own address, at most three.
func upstreams(path, self string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		w := strings.Fields(line)
		if len(w) < 2 || w[0] != "nameserver" {
			continue
		}
		ip := net.ParseIP(w[1])
		if ip == nil || ip.IsLoopback() || ip.Equal(net.ParseIP(self)) {
			continue
		}
		out = append(out, net.JoinHostPort(ip.String(), "53"))
		if len(out) == 3 {
			break
		}
	}
	return out
}
