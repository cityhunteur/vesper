package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/cityhunteur/vesper/shim/internal/udpframe"
)

type closedOutput struct{}

func (closedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestConnectionEndsOnEitherFailure(t *testing.T) {
	// A tiny buffer fails inside Write. A large one fails on Flush.
	for _, size := range []int{1, 4096} {
		ctx, cancel := context.WithCancel(context.Background())
		r := &relay{out: bufio.NewWriterSize(closedOutput{}, size), stop: cancel}
		r.send(udpframe.Data, 42, []byte("reply"))
		if ctx.Err() == nil {
			t.Errorf("buffer %d: writer failure did not stop the relay", size)
		}
		cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &relay{out: bufio.NewWriter(io.Discard), stop: cancel}
	r.send(udpframe.Close, 42, nil)
	if ctx.Err() != nil {
		t.Fatal("valid write ended the connection")
	}
	r.read(bufio.NewReader(bytes.NewReader(nil)))
	if ctx.Err() == nil {
		t.Fatal("EOF did not stop the relay")
	}
}
