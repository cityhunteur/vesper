package dnsfwd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func query(id uint16, name string, qtype uint16) []byte {
	m := []byte{byte(id >> 8), byte(id), 0x01, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, l := range strings.Split(name, ".") {
		m = append(m, byte(len(l)))
		m = append(m, l...)
	}
	return append(m, 0, byte(qtype>>8), byte(qtype), 0, classIN)
}

var gw = net.IPv4(192, 168, 64, 1)

func refuse(string, []byte, bool, time.Duration) ([]byte, error) {
	return nil, errors.New("must not be asked")
}

func TestHostNamesAreAnsweredHere(t *testing.T) {
	v := View{HostGateway: gw, Upstreams: []string{"up:53"}}
	for _, name := range []string{"host.docker.internal", "Host.Docker.INTERNAL", "gateway.docker.internal"} {
		q := query(7, name, typeA)
		ans := Answer(q, v, false, refuse)
		if len(ans) != len(q)+16 || ans[3]&0xf != 0 || binary.BigEndian.Uint16(ans[6:8]) != 1 || !bytes.Equal(ans[len(ans)-4:], gw.To4()) || !bytes.Equal(ans[:2], q[:2]) || ans[2]&0x80 == 0 {
			t.Errorf("%s A: % x", name, ans)
		}
		ans = Answer(query(7, name, typeAAAA), View{HostGateway: gw, IPv6Route: true}, false, refuse)
		if ans[3]&0xf != 0 || binary.BigEndian.Uint16(ans[6:8]) != 0 {
			t.Errorf("%s AAAA: % x", name, ans)
		}
	}
	// Without a gateway the name still exists and has no address.
	if ans := Answer(query(7, "host.docker.internal", typeA), View{}, false, refuse); ans[3]&0xf != 0 || binary.BigEndian.Uint16(ans[6:8]) != 0 {
		t.Errorf("no gateway: % x", ans)
	}
}

func TestAAAAWithoutAnIPv6Route(t *testing.T) {
	asked := 0
	up := func(_ string, q []byte, _ bool, _ time.Duration) ([]byte, error) {
		asked++
		a := append([]byte(nil), q...)
		a[2] |= 0x80
		return a, nil
	}
	if ans := Answer(query(1, "example.com", typeAAAA), View{Upstreams: []string{"u"}}, false, up); asked != 0 || ans[3]&0xf != 0 || binary.BigEndian.Uint16(ans[6:8]) != 0 {
		t.Errorf("AAAA without a route: asked %d, % x", asked, ans)
	}
	Answer(query(1, "example.com", typeAAAA), View{Upstreams: []string{"u"}, IPv6Route: true}, false, up)
	Answer(query(1, "example.com", typeA), View{Upstreams: []string{"u"}}, false, up)
	if asked != 2 {
		t.Errorf("upstream asked %d times, want 2", asked)
	}
}

func TestForwardingTriesEachUpstreamAndChecksTheAnswer(t *testing.T) {
	q := query(0x1234, "example.com", typeA)
	good := append(append([]byte(nil), q...), 9, 9)
	good[2] |= 0x80
	var asked []string
	up := func(u string, _ []byte, _ bool, _ time.Duration) ([]byte, error) {
		asked = append(asked, u)
		switch u {
		case "down":
			return nil, errors.New("timeout")
		case "wrong-id":
			w := append([]byte(nil), good...)
			w[0] ^= 0xff
			return w, nil
		case "not-a-response":
			return q, nil
		case "other-question":
			w := query(0x1234, "example.org", typeA)
			w[2] |= 0x80
			return w, nil
		case "servfail":
			w := append([]byte(nil), q...)
			w[2] |= 0x80
			w[3] = rcodeServFail
			return w, nil
		case "too-long":
			w := append([]byte(nil), good...)
			return append(w, make([]byte, MaxUDP)...), nil
		}
		return good, nil
	}
	ans := Answer(q, View{Upstreams: []string{"down", "wrong-id", "not-a-response", "other-question", "servfail", "ok"}}, false, up)
	if !bytes.Equal(ans, good) || len(asked) != 6 {
		t.Errorf("answer % x after %v", ans, asked)
	}
	// A server failure is passed on when no upstream does better; an answer too long for UDP becomes TC.
	if ans = Answer(q, View{Upstreams: []string{"servfail", "down"}}, false, up); ans[3]&0xf != rcodeServFail || len(ans) != len(q) {
		t.Errorf("only a server failure: % x", ans)
	}
	if ans = Answer(q, View{Upstreams: []string{"too-long"}}, false, up); ans[2]&0x02 == 0 || len(ans) != len(q) {
		t.Errorf("an answer over a datagram: % x", ans)
	}
	if ans = Answer(q, View{Upstreams: []string{"too-long"}}, true, up); len(ans) <= MaxUDP {
		t.Errorf("the same answer over TCP was cut: %d bytes", len(ans))
	}
	// A question of another type is not this question's answer, though Unicode folding would call 'A' and 'a' one.
	https := query(0x1234, "example.com", 65)
	if sameQuestion(https[12:], query(0x1234, "example.com", 97)[12:]) || !sameQuestion(https[12:], query(1, "EXAMPLE.com", 65)[12:]) {
		t.Error("sameQuestion: the type must match exactly and the name without regard to case")
	}
	// One upstream that loses the first datagram is asked a second time.
	lost := 0
	once := func(string, []byte, bool, time.Duration) ([]byte, error) {
		if lost++; lost == 1 {
			return nil, errors.New("timeout")
		}
		return good, nil
	}
	if ans = Answer(q, View{Upstreams: []string{"u"}}, false, once); !bytes.Equal(ans, good) || lost != 2 {
		t.Errorf("second try: % x after %d", ans, lost)
	}
	asked = nil
	ans = Answer(q, View{Upstreams: []string{"down"}}, false, up)
	if ans[3]&0xf != rcodeServFail || !bytes.Equal(ans[:2], q[:2]) {
		t.Errorf("no upstream answered: % x", ans)
	}
	if ans = Answer(q, View{}, false, up); ans[3]&0xf != rcodeServFail {
		t.Errorf("no upstream: % x", ans)
	}
}

// A label that holds a dot is not the name its text spells; another class is not answered here.
func TestHostNameLookalikesGoUpstream(t *testing.T) {
	asked := 0
	up := func(_ string, q []byte, _ bool, _ time.Duration) ([]byte, error) {
		asked++
		a := append([]byte(nil), q...)
		a[2] |= 0x80
		return a, nil
	}
	dotted := []byte{0, 7, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 20}
	dotted = append(append(dotted, "host.docker.internal"...), 0, 0, typeA, 0, classIN)
	chaos := query(7, "host.docker.internal", typeA)
	chaos[len(chaos)-1] = 3
	for _, m := range [][]byte{dotted, chaos} {
		if ans := Answer(m, View{HostGateway: gw, Upstreams: []string{"u"}}, false, up); binary.BigEndian.Uint16(ans[6:8]) != 0 {
			t.Errorf("answered here: % x", ans)
		}
	}
	if asked != 2 {
		t.Errorf("upstream asked %d times, want 2", asked)
	}
	if ans := Answer(query(7, "host.docker.internal", typeANY), View{HostGateway: gw}, false, refuse); binary.BigEndian.Uint16(ans[6:8]) != 1 {
		t.Errorf("ANY: % x", ans)
	}
}

func TestOneSourceCannotTakeEverySlot(t *testing.T) {
	a := newAdmission(16)
	one, two, vm := net.IPv4(172, 17, 0, 2), net.IPv4(172, 17, 0, 3), net.IPv4(172, 18, 0, 1)
	n := 0
	for a.enter(one, false) {
		n++
	}
	if n != 2 || !a.enter(two, false) {
		t.Fatalf("one source took %d of 16; another could not enter", n)
	}
	for i := 0; i < 13; i++ {
		if !a.enter(vm, true) {
			t.Fatalf("the System VM's own address was refused at %d", i)
		}
	}
	if a.enter(vm, true) {
		t.Error("the total bound did not hold")
	}
	a.leave(one)
	if !a.enter(one, false) {
		t.Error("a slot given back was not free")
	}
}

func TestMalformedQueries(t *testing.T) {
	ok := query(5, "a.b", typeA)
	bad := map[string][]byte{
		"short":        ok[:11],
		"response":     append([]byte{0, 5, 0x80, 0}, ok[4:]...),
		"opcode":       append([]byte{0, 5, 0x28, 0}, ok[4:]...),
		"two":          append([]byte{0, 5, 1, 0, 0, 2}, ok[6:]...),
		"pointer":      {0, 5, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0xc0, 12, 0, 1, 0, 1},
		"label-over":   {0, 5, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 9, 'a', 0, 0, 1, 0, 1},
		"no-type":      ok[:len(ok)-3],
		"unterminated": ok[:14],
	}
	long := []byte{0, 5, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for i := 0; i < 5; i++ {
		long = append(long, 63)
		long = append(long, bytes.Repeat([]byte{'a'}, 63)...)
	}
	bad["name-over-253"] = append(long, 0, 0, 1, 0, 1)
	// 63+63+63+62 bytes of labels are 254 as text and 256 on the wire: one over.
	edge := []byte{0, 5, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, l := range []int{63, 63, 63, 62} {
		edge = append(append(edge, byte(l)), bytes.Repeat([]byte{'a'}, l)...)
	}
	bad["name-of-254"] = append(edge, 0, 0, 1, 0, 1)
	for name, m := range bad {
		ans := Answer(m, View{HostGateway: gw, Upstreams: []string{"u"}}, false, refuse)
		if len(ans) != 12 || ans[3]&0xf != rcodeFormErr || !bytes.Equal(ans[:2], m[:2]) {
			t.Errorf("%s: % x", name, ans)
		}
	}
	if Answer([]byte{1}, View{}, false, refuse) != nil {
		t.Error("a one-byte message got an answer")
	}
}

func FuzzAnswer(f *testing.F) {
	f.Add(query(1, "host.docker.internal", typeA))
	f.Add(query(1, "example.com", typeAAAA))
	f.Add([]byte{0, 5, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0xc0, 12, 0, 1, 0, 1})
	f.Fuzz(func(t *testing.T, m []byte) {
		ans := Answer(m, View{HostGateway: gw}, false, refuse)
		if len(m) >= 2 && (len(ans) < 12 || !bytes.Equal(ans[:2], m[:2]) || ans[2]&0x80 == 0) {
			t.Fatalf("% x -> % x", m, ans)
		}
	})
}

func TestSystemVMView(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"proc/net", "etc"} { // etc holds the upstream file
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("proc/net/route", "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"+
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n"+
		"eth0\t00000000\t0140A8C0\t0003\t0\t0\t202\t00000000\t0\t0\t0\n")
	write("proc/net/ipv6_route", "fe800000000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 eth0\n"+
		"00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200 lo\n")
	write("etc/resolv.conf", "search lan\nnameserver 169.254.79.1\nnameserver 127.0.0.1\nnameserver 192.168.64.1\nnameserver fe80::1\nnameserver bogus\n")
	s := &Server{Self: "169.254.79.1", Root: root, Upstream: filepath.Join(root, "etc/resolv.conf")}
	v := s.View()
	if !v.HostGateway.Equal(gw) || v.IPv6Route || len(v.Upstreams) != 2 || v.Upstreams[0] != "192.168.64.1:53" || v.Upstreams[1] != "[fe80::1]:53" {
		t.Errorf("view %+v", v)
	}
	write("proc/net/ipv6_route", "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003 eth0\n")
	s.at = time.Time{}
	if !s.View().IPv6Route {
		t.Error("an IPv6 default route on eth0 was not seen")
	}
}

// One query over UDP and two over one TCP connection through real sockets, with a real upstream for the second.
func TestServeOverSockets(t *testing.T) {
	upc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer upc.Close()
	go func() {
		buf := make([]byte, MaxUDP)
		for {
			n, from, err := upc.ReadFrom(buf)
			if err != nil {
				return
			}
			a := append([]byte(nil), buf[:n]...)
			a[2] |= 0x80
			_, _ = upc.WriteTo(append(a, 0xee), from)
		}
	}()
	s := &Server{Self: "127.0.0.1"}
	s.view, s.at = View{HostGateway: gw, IPv6Route: true, Upstreams: []string{upc.LocalAddr().String()}}, time.Now()
	u, _ := net.ListenPacket("udp", "127.0.0.1:0")
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer u.Close()
	defer l.Close()
	go s.ServeUDP(u)
	go s.ServeTCP(l)

	c, _ := net.Dial("udp", u.LocalAddr().String())
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	q := query(9, "example.com", typeA)
	_, _ = c.Write(q)
	buf := make([]byte, MaxUDP)
	n, err := c.Read(buf)
	if err != nil || n != len(q)+1 || buf[n-1] != 0xee {
		t.Fatalf("UDP forward: %v % x", err, buf[:n])
	}
	tc, _ := net.Dial("tcp", l.Addr().String())
	defer tc.Close()
	_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 2; i++ {
		if err := WriteTCP(tc, query(uint16(i), "host.docker.internal", typeA)); err != nil {
			t.Fatal(err)
		}
		ans, err := ReadTCP(tc)
		if err != nil || !bytes.Equal(ans[len(ans)-4:], gw.To4()) {
			t.Fatalf("TCP query %d: %v % x", i, err, ans)
		}
	}
}
