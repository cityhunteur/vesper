//go:build formal

package udpframe

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"testing"
)

// Stream every payload length from Rust without retaining a 2 GiB fixture.
func TestRustWire(t *testing.T) {
	cmd := exec.Command(os.Getenv("VESPER_WIRE_DRIVER"))
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		pipe.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	in := bufio.NewReaderSize(pipe, 128*1024)
	data := make([]byte, 65507)
	for i := range data {
		data[i] = byte(i)
	}
	var expected bytes.Buffer
	for n := 0; n <= len(data); n++ {
		raw, err := in.Peek(7 + n)
		if err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
		expected.Reset()
		if err := Write(&expected, Data, ^uint32(n), data[:n]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, expected.Bytes()) {
			t.Fatalf("encoders disagree at %d", n)
		}
		k, f, p, err := Read(in)
		if err != nil || k != 0 || f != ^uint32(n) || !bytes.Equal(p, data[:n]) {
			t.Fatalf("read length %d: %d %d %d %v", n, k, f, len(p), err)
		}
	}
	k, f, p, err := Read(in)
	if err != nil || k != 1 || f != 42 || len(p) != 0 {
		t.Fatal("bad CLOSE", err)
	}
	if _, err := in.ReadByte(); err != io.EOF {
		t.Fatal("unexpected trailer", err)
	}
}
