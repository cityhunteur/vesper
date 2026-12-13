// Package udpframe is the frame format that carries UDP datagrams over the vsock bridge's byte stream (TD-037,
// D-077): kind (1 byte), flow id (4 bytes, big-endian), length (2 bytes, big-endian), then the payload. The frame
// carries no address: the guest relay sends every flow to the one port named in its preface. The host side is
// src/ports/udp.rs; the two must agree.
package udpframe

import (
	"fmt"
	"io"
)

// Write sends one frame. A Close frame has no payload.
func Write(w io.Writer, kind byte, flow uint32, payload []byte) error {
	if !valid(kind, len(payload)) {
		return fmt.Errorf("udpframe: bad frame kind %d with %d bytes", kind, len(payload))
	}
	buf := encode(kind, flow, payload)
	n, err := w.Write(buf)
	if err == nil && n != len(buf) {
		return io.ErrShortWrite
	}
	return err
}

// Read reads one frame. An unknown kind, a Close with a payload or a length over MaxPayload is an error: the stream
// is then closed, never resynchronised.
func Read(r io.Reader) (kind byte, flow uint32, payload []byte, err error) {
	var head [headerLen]byte
	if _, err = io.ReadFull(r, head[:]); err != nil {
		return 0, 0, nil, err
	}
	kind, flow, n := unpack(head)
	if !valid(kind, n) {
		return 0, 0, nil, fmt.Errorf("udpframe: bad frame kind %d length %d", kind, n)
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(r, payload); err != nil {
		return 0, 0, nil, io.ErrUnexpectedEOF
	}
	return kind, flow, payload, nil
}
