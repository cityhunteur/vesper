package udpframe

const (
	// Data carries one datagram of the flow.
	Data byte = 0
	// Close ends the flow: its socket is closed and its id may be used again.
	Close byte = 1
	// MaxPayload is the largest UDP payload over IPv4.
	MaxPayload = 65507
	headerLen  = 7
)

// The Gobra contracts below use the independent wire constants in section 4.2.
// @ ensures ok == ((kind == 0 && n >= 0 && n <= 65507) || (kind == 1 && n == 0))
// @ decreases
func valid(kind byte, n int) (ok bool) {
	return (kind == Data && n >= 0 && n <= MaxPayload) || (kind == Close && n == 0)
}

// @ ensures kind == head[0]
// @ ensures int(flow) == int(head[1])*16777216 + int(head[2])*65536 + int(head[3])*256 + int(head[4])
// @ ensures n == int(head[5])*256 + int(head[6])
// @ decreases
func unpack(head [headerLen]byte) (kind byte, flow uint32, n int) {
	flow = uint32(head[1])*16777216 + uint32(head[2])*65536 + uint32(head[3])*256 + uint32(head[4])
	n = int(head[5])*256 + int(head[6])
	return head[0], flow, n
}

// The header is allocated with room for all the data. The extra argument
// in the append annotation is a read permission for the verifier.
// @ requires len(payload) <= 65507
// @ requires forall i int :: 0 <= i && i < len(payload) ==> acc(&payload[i],1/2)
// @ ensures len(buf) == len(payload)+7
// @ ensures forall j int :: 0 <= j && j < len(buf) ==> acc(&buf[j])
// @ ensures forall i int :: 0 <= i && i < len(payload) ==> acc(&payload[i],1/2)
// @ ensures forall i int :: 0 <= i && i < len(payload) ==> buf[i+7] == old(payload[i]) && payload[i] == old(payload[i])
// @ ensures buf[0] == kind
// @ ensures int(flow) == int(buf[1])*16777216 + int(buf[2])*65536 + int(buf[3])*256 + int(buf[4])
// @ ensures len(payload) == int(buf[5])*256 + int(buf[6])
// @ decreases
func encode(kind byte, flow uint32, payload []byte) (buf []byte) {
	buf = make([]byte, headerLen, headerLen+len(payload))
	buf[0] = kind
	buf[1] = byte(flow / 16777216)
	buf[2] = byte(flow / 65536 % 256)
	buf[3] = byte(flow / 256 % 256)
	buf[4] = byte(flow % 256)
	buf[5] = byte(len(payload) / 256)
	buf[6] = byte(len(payload) % 256)
	return append( /*@ perm(1/2), @*/ buf, payload...)
}
