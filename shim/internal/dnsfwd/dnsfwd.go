// Package dnsfwd is the System VM's DNS forwarder for containers (TD-039, D-117). dockerd names it as every
// container's resolver. It answers host.docker.internal and gateway.docker.internal with the macOS host's address,
// answers an AAAA question with no data while the System VM has no IPv6 default route, and passes every other
// question to the System VM's own resolvers unchanged. It reads one question from a message and nothing else.
package dnsfwd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"time"
)

const (
	typeA    = 1
	typeAAAA = 28
	typeANY  = 255
	classIN  = 1

	rcodeFormErr  = 1
	rcodeServFail = 2

	// MaxUDP is the largest message taken or passed over UDP; MaxTCP over TCP (its length prefix is 16 bits).
	MaxUDP = 4096
	MaxTCP = 65535

	hostTTL = 30
)

// HostNames are answered here, as Docker Desktop answers them.
var HostNames = []string{"host.docker.internal", "gateway.docker.internal"}

// Question is the one question of a query.
type Question struct {
	Name  string // lower case, no trailing dot; "" when a label holds a dot, so that it equals no name written with dots
	Type  uint16
	Class uint16
	end   int // offset after the question in the message
}

var errMalformed = errors.New("malformed query")

// ParseQuery reads the header and the single question of a standard query. A response, another opcode, a question
// count other than one, a compressed or overlong name, or a short message is malformed.
func ParseQuery(msg []byte) (Question, error) {
	var q Question
	if len(msg) < 12 {
		return q, errMalformed
	}
	flags := binary.BigEndian.Uint16(msg[2:4])
	if flags&0x8000 != 0 || (flags>>11)&0xf != 0 || binary.BigEndian.Uint16(msg[4:6]) != 1 {
		return q, errMalformed
	}
	var name strings.Builder
	dotted := false
	off := 12
	for {
		if off >= len(msg) {
			return q, errMalformed
		}
		l := int(msg[off])
		off++
		if l == 0 {
			break
		}
		if l > 63 || off+l > len(msg) {
			return q, errMalformed // a pointer (the two top bits) is over 63 too
		}
		if name.Len() > 0 {
			name.WriteByte('.')
		}
		if name.Len()+l > 253 { // 255 bytes on the wire
			return q, errMalformed
		}
		for _, c := range msg[off : off+l] {
			if c == '.' {
				dotted = true
			}
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			name.WriteByte(c)
		}
		off += l
	}
	if off+4 > len(msg) {
		return q, errMalformed
	}
	if !dotted {
		q.Name = name.String()
	}
	q.Type = binary.BigEndian.Uint16(msg[off : off+2])
	q.Class = binary.BigEndian.Uint16(msg[off+2 : off+4])
	q.end = off + 4
	return q, nil
}

// reply builds an answer to the query from its header and question: the given rcode, and one A record when ip is
// set. Recursion is reported available, as the forwarder passes questions on.
func reply(msg []byte, q Question, rcode byte, ip net.IP) []byte {
	out := make([]byte, 0, q.end+16)
	out = append(out, msg[:q.end]...)
	out[2] = 0x80 | (msg[2] & 0x01) // QR, the query's RD
	out[3] = 0x80 | rcode           // RA
	binary.BigEndian.PutUint16(out[6:8], 0)
	binary.BigEndian.PutUint16(out[8:10], 0)
	binary.BigEndian.PutUint16(out[10:12], 0)
	if ip4 := ip.To4(); ip4 != nil {
		binary.BigEndian.PutUint16(out[6:8], 1)
		out = append(out, 0xc0, 12, 0, typeA, 0, classIN, 0, 0, 0, hostTTL, 0, 4)
		out = append(out, ip4...)
	}
	return out
}

// formErr answers a message whose question could not be read: the id and a format error, when there is an id.
func formErr(msg []byte) []byte {
	if len(msg) < 2 {
		return nil
	}
	return []byte{msg[0], msg[1], 0x80, 0x80 | rcodeFormErr, 0, 0, 0, 0, 0, 0, 0, 0}
}

// View is what the forwarder knows of the System VM when a query arrives.
type View struct {
	HostGateway net.IP   // the macOS host: the IPv4 default gateway; nil when there is none
	IPv6Route   bool     // an IPv6 default route exists
	Upstreams   []string // host:port of the System VM's resolvers
}

// Exchange sends one query to one upstream and returns its answer, waiting no longer than timeout.
type Exchange func(upstream string, query []byte, tcp bool, timeout time.Duration) ([]byte, error)

// One upstream gets perUpstream, and all of them together budget: dockerd's resolver waits 4 s for its answer and
// musl 5 s, so the answer, or the failure, must leave before that.
const (
	perUpstream = 1500 * time.Millisecond
	budget      = 3500 * time.Millisecond
)

// truncated answers a UDP query whose answer does not fit a datagram: the question with TC set, so that the client
// asks again over TCP.
func truncated(msg []byte, q Question) []byte {
	out := reply(msg, q, 0, nil)
	out[2] |= 0x02
	return out
}

// Answer returns the reply to one message, or nil when nothing is sent (no id to answer to).
func Answer(msg []byte, v View, tcp bool, exchange Exchange) []byte {
	q, err := ParseQuery(msg)
	if err != nil {
		return formErr(msg)
	}
	if q.Class == classIN {
		for _, h := range HostNames {
			if q.Name == h {
				if (q.Type == typeA || q.Type == typeANY) && v.HostGateway != nil {
					return reply(msg, q, 0, v.HostGateway)
				}
				return reply(msg, q, 0, nil) // the name exists; it has no record of this type
			}
		}
		if q.Type == typeAAAA && !v.IPv6Route {
			return reply(msg, q, 0, nil)
		}
	}
	// The first answer that is not a server failure is passed on; a server failure is kept for when no other
	// upstream does better. An answer must be this question's: its id, a response, the same opcode and question.
	// The upstreams are asked in turn, twice at most: with one upstream, a lost datagram gets a second try.
	var failed []byte
	deadline := time.Now().Add(budget)
	for i := 0; i < 2*len(v.Upstreams); i++ {
		up := v.Upstreams[i%len(v.Upstreams)]
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		ans, err := exchange(up, msg, tcp, min(left, perUpstream))
		if err != nil || len(ans) < q.end || !bytes.Equal(ans[:2], msg[:2]) || ans[2]&0x80 == 0 || (ans[2]>>3)&0xf != 0 ||
			binary.BigEndian.Uint16(ans[4:6]) != 1 || !sameQuestion(ans[12:q.end], msg[12:q.end]) {
			continue
		}
		if !tcp && len(ans) > MaxUDP {
			return truncated(msg, q)
		}
		if ans[3]&0xf == rcodeServFail {
			failed = ans
			continue
		}
		return ans
	}
	if failed != nil {
		return failed
	}
	return reply(msg, q, rcodeServFail, nil)
}

// sameQuestion compares two questions of one length: the names without regard to ASCII case (a server may change
// it), the type and class exactly.
func sameQuestion(a, b []byte) bool {
	if len(a) != len(b) || len(a) < 4 {
		return false
	}
	n := len(a) - 4
	for i := 0; i < n; i++ {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return bytes.Equal(a[n:], b[n:])
}

// Dial is the real Exchange: one socket for one query, closed after its answer or after timeout.
func Dial() Exchange {
	return func(upstream string, query []byte, tcp bool, timeout time.Duration) ([]byte, error) {
		network := "udp"
		if tcp {
			network = "tcp"
		}
		end := time.Now().Add(timeout) // the connect and the exchange share it
		c, err := net.DialTimeout(network, upstream, timeout)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		_ = c.SetDeadline(end)
		if !tcp {
			if _, err := c.Write(query); err != nil {
				return nil, err
			}
			buf := make([]byte, MaxUDP+1) // one byte more shows an answer that does not fit
			n, err := c.Read(buf)
			return buf[:n], err
		}
		if err := WriteTCP(c, query); err != nil {
			return nil, err
		}
		return ReadTCP(c)
	}
}
