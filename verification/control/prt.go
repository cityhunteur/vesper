package main

import (
	"go/ast"
	"strings"
)

// T-PRT-2 Go adapter check: bind udpframe.Read/Write and vesper-udp-relay
// send/read error shutdown to the Gobra-verified codec operations.
func prt2() {
	const (
		frame = "internal/udpframe/udpframe.go"
		relay = "cmd/vesper-udp-relay/main.go"
	)

	const frameRule = `package udpframe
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
	}`

	const relayRule = `package main
	import (
		"bufio"
		"context"
		"errors"
		"fmt"
		"net"
		"os"
		"strconv"
		"sync"
		"syscall"
		"time"
		"github.com/cityhunteur/vesper/shim/internal/udpframe"
	)
	func (r *relay) send(kind byte, id uint32, payload []byte) {
		r.wmu.Lock()
		defer r.wmu.Unlock()
		if udpframe.Write(r.out, kind, id, payload) != nil || r.out.Flush() != nil {
			r.stop()
		}
	}`

	check(
		[]string{frame, relay},
		[]string{frameRule, relayRule},
		[]mutation{
			{frame, `if !valid(kind, len(payload))`, `if false`},
			{frame, `if err == nil && n != len(buf)`, `if false`},
			{frame, `if !valid(kind, n)`, `if false`},
			{frame, `io.ErrUnexpectedEOF`, `nil`},
			{frame, `return kind, flow, payload, nil`, `return kind, flow, nil, nil`},
			{relay, `r.out.Flush() != nil`, `false`},
			{relay, `defer r.stop()`, `defer func() {}()`},
		},
		func(f *ast.File) bool {
			if f.Name.Name != "main" {
				return true
			}
			var sawMain, sawRead bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "main":
					sawMain = strings.Contains(body, "<-ctx.Done()") &&
						strings.Contains(body, "go r.read(")
				case "read":
					sawRead = strings.Contains(body, "defer r.stop()") &&
						strings.Contains(body, "kind, id, payload, err := udpframe.Read(in)") &&
						strings.Contains(body, "if err != nil {\n\t\t\treturn\n\t\t}")
				}
			}
			return sawMain && sawRead
		},
	)
}

// T-PRT-3 Go guest relay capacity check: enforce MaxFlows = 1280 under r.mu.
func prt3() {
	const relay = "cmd/vesper-udp-relay/main.go"
	const relayRule = `package main
	import (
		"bufio"
		"context"
		"errors"
		"fmt"
		"net"
		"os"
		"strconv"
		"sync"
		"syscall"
		"time"
		"github.com/cityhunteur/vesper/shim/internal/udpframe"
	)
	const (
		MaxFlows  = 1280
		IdleClose = 120 * time.Second
	)`

	check(
		[]string{relay},
		[]string{relayRule},
		[]mutation{
			{relay, `MaxFlows  = 1280`, `MaxFlows = 1281`},
			{relay, `len(r.flows) < MaxFlows`, `len(r.flows) <= MaxFlows`},
			{relay, `time.Since(f.last) > IdleClose`, `false`},
			{relay, `delete(r.flows, id)`, `_ = id`},
		},
		func(f *ast.File) bool {
			var sawRead, sawDrop, sawJanitor bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "read":
					lockIdx := strings.Index(body, "r.mu.Lock()")
					capIdx := strings.Index(body, "if f == nil && len(r.flows) < MaxFlows {")
					unlockIdx := strings.Index(body, "r.mu.Unlock()")
					sawRead = lockIdx > 0 && capIdx > lockIdx && unlockIdx > capIdx
				case "drop":
					sawDrop = strings.Contains(body, "r.mu.Lock()") &&
						strings.Contains(body, "delete(r.flows, id)") &&
						strings.Contains(body, "r.mu.Unlock()")
				case "janitor":
					sawJanitor = strings.Contains(body, "time.Since(f.last) > IdleClose") &&
						strings.Contains(body, "r.drop(id, true)")
				}
			}
			return sawRead && sawDrop && sawJanitor
		},
	)
}
