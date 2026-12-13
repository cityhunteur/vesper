package main

import (
	"go/ast"
	"strings"
)

// SYS-02 composition call-path check: bind both container socket routing
// paths (vesper-runc swap and vesper microVM relay) to dockersock.ROSocket
// and verify that authz refuses direct binds of ROSocket.
func sys02() {
	const (
		dsock   = "internal/dockersock/dockersock.go"
		wrap    = "internal/runcwrap/dockersock.go"
		runc    = "cmd/vesper-runc/main.go"
		bundle  = "internal/bundle/docker.go"
		backend = "internal/backend/docker_linux.go"
		relay   = "internal/dockersock/relay/relay.go"
		give    = "internal/dockersock/relay/give_linux.go"
		task    = "internal/task/service.go"
		policy  = "internal/authz/policy.go"
	)

	const dsockRule = `package dockersock
	const (
		ROSocket       = "/run/vesper/docker-ro.sock"
		GuestSocket    = "/run/vesper/docker-api.sock"
		VsockPort      = 1040
		MaxConnections = 8
	)
	func IsDockerd(src string) bool {
		switch path.Clean(src) {
		case "/var/run/docker.sock", "/run/docker.sock":
			return src != ""
		}
		return false
	}
	func HostSocket(jailRoot string) string {
		return fmt.Sprintf("%s/v.sock_%d", jailRoot, VsockPort)
	}`

	const wrapRule = `package runcwrap
	func SwapDockerSocket(config []byte) ([]byte, int, error) {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(config, &doc); err != nil {
			return nil, 0, err
		}
		raw, ok := doc["mounts"]
		if !ok {
			return config, 0, nil
		}
		var mounts []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &mounts); err != nil {
			return nil, 0, err
		}
		to, err := json.Marshal(dockersock.ROSocket)
		if err != nil {
			return nil, 0, err
		}
		n := 0
		for _, m := range mounts {
			var src string
			if json.Unmarshal(m["source"], &src) == nil && dockersock.IsDockerd(src) {
				m["source"] = to
				n++
			}
		}
		if n == 0 {
			return config, 0, nil
		}
		if doc["mounts"], err = json.Marshal(mounts); err != nil {
			return nil, 0, err
		}
		out, err := json.Marshal(doc)
		if err != nil {
			return nil, 0, err
		}
		return out, n, nil
	}`

	const runcRule = `package main
	import (
		"encoding/json"
		"fmt"
		"os"
		"os/exec"
		"os/signal"
		"path/filepath"
		"strings"
		"syscall"
		"time"
		specs "github.com/opencontainers/runtime-spec/specs-go"
		"github.com/cityhunteur/vesper/shim/internal/dockersock"
		"github.com/cityhunteur/vesper/shim/internal/runcwrap"
	)
	func main() {
		args := os.Args[1:]
		call := runcwrap.Parse(args)
		if call.Command != "create" {
			err := syscall.Exec(realRunc, append([]string{realRunc}, args...), os.Environ())
			fmt.Fprintln(os.Stderr, "vesper-runc:", err)
			os.Exit(127)
		}
		swapDockerSocket(call.Bundle)
		code := create(args, call.PreserveFDs)
		if code == 0 {
			refresh(call.Bundle)
		}
		os.Exit(code)
	}`

	const bundleRule = `package bundle
	func WantsDockerAPI(spec *specs.Spec) bool {
		if spec == nil {
			return false
		}
		for _, m := range spec.Mounts {
			if (m.Type == "bind" || hasOpt(m.Options, "bind") || hasOpt(m.Options, "rbind")) && dockersock.IsDockerd(m.Source) {
				return true
			}
		}
		return false
	}`

	const backendRule = `package backend
	func (m *MicroVM) RelayDockerAPI(id string) (io.Closer, error) {
		if !relay.Answers(dockersock.ROSocket) {
			return nil, fmt.Errorf("the service vesper-docker-ro does not answer at %s; a container that binds Docker's socket cannot start without it", dockersock.ROSocket)
		}
		dir, err := os.OpenFile(filepath.Join(JailDir, "firecracker", id, "root"), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		r, err := relay.Listen(dockersock.HostSocket(fmt.Sprintf("/proc/self/fd/%d", dir.Fd())), dockersock.ROSocket, JailUID, JailGID)
		if err != nil {
			dir.Close()
			return nil, err
		}
		return closers{r, dir}, nil
	}`

	const relayRule = `package relay
	func Listen(listen, upstream string, uid, gid int) (io.Closer, error) {
		if fi, err := os.Lstat(listen); err == nil && fi.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(listen)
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
	}`

	const giveRule = `package relay
	func give(name string, uid, gid int) error {
		fd, err := unix.Open(name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return &os.PathError{Op: "open", Path: name, Err: err}
		}
		defer unix.Close(fd)
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return &os.PathError{Op: "stat", Path: name, Err: err}
		}
		if st.Mode&unix.S_IFMT != unix.S_IFSOCK {
			return fmt.Errorf("%s is not the socket that was just made", name)
		}
		if err := unix.Fchownat(fd, "", uid, gid, unix.AT_EMPTY_PATH); err != nil {
			return &os.PathError{Op: "chown", Path: name, Err: err}
		}
		if err := unix.Chmod(fmt.Sprintf("/proc/self/fd/%d", fd), 0o600); err != nil {
			return &os.PathError{Op: "chmod", Path: name, Err: err}
		}
		return nil
	}`

	check(
		[]string{dsock, wrap, runc, bundle, backend, relay, give, task, policy},
		[]string{dsockRule, wrapRule, runcRule, bundleRule, backendRule, relayRule, giveRule, "package task", "package authz"},
		[]mutation{
			{dsock, `ROSocket = "/run/vesper/docker-ro.sock"`, `ROSocket = "/var/run/docker.sock"`},
			{wrap, `m["source"] = to`, `m["source"] = m["source"]`},
			{runc, `swapDockerSocket(call.Bundle)`, `_ = call.Bundle`},
			{bundle, `Source: dockersock.GuestSocket`, `Source: m.Source`},
			{backend, `dockersock.ROSocket, JailUID`, `"/var/run/docker.sock", JailUID`},
			{relay, `if err := give(listen, uid, gid); err != nil`, `if err := give(listen, uid, gid); false`},
			{give, `st.Mode&unix.S_IFMT != unix.S_IFSOCK`, `false`},
			{task, `!bundle.WantsDockerAPI(spec)`, `true`},
			{task, `relay, err := s.backend.RelayDockerAPI(r.ID)`, `var relay io.Closer; var err error`},
			{policy, `src == dockersock.ROSocket || src == "/var"+dockersock.ROSocket`, `false`},
		},
		sys02Hooks,
	)
}

func sys02Hooks(f *ast.File) bool {
	switch f.Name.Name {
	case "bundle":
		// GuestDockerConfig must rewrite IsDockerd binds exclusively to dockersock.GuestSocket.
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "GuestDockerConfig" {
				continue
			}
			body := canonical(fn)
			return strings.Contains(body, `else if dockersock.IsDockerd(m.Source) {`) &&
				strings.Contains(body, `out.Mounts = append(out.Mounts, specs.Mount{Destination: m.Destination, Type: "bind", Source: dockersock.GuestSocket, Options: []string{"bind", "rprivate"}})`)
		}
		return false
	case "task":
		// Create disables warm standby when WantsDockerAPI and passes dockerAPIArg;
		// Start opens RelayDockerAPI before OpenSession and fails on error.
		var sawCreate, sawStart bool
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			body := canonical(fn)
			switch fn.Name.Name {
			case "createDocker":
				sawCreate = strings.Contains(body, "!bundle.WantsDockerAPI(spec)") &&
					strings.Contains(body, "if bundle.WantsDockerAPI(spec) {\n\t\tt.LaunchArgs = append(t.LaunchArgs, dockerAPIArg)\n\t}")
			case "Start":
				relayIdx := strings.Index(body, "relay, err := s.backend.RelayDockerAPI(r.ID)")
				sessIdx := strings.Index(body, "s.backend.OpenSession(")
				sawStart = relayIdx > 0 && sessIdx > relayIdx &&
					strings.Contains(body, "if r.ExecID == \"\" && hasArg(t.LaunchArgs, dockerAPIArg) {") &&
					strings.Contains(body, "if err != nil {\n\t\t\t_ = s.backend.Cleanup(context.Background(), r.ID, false)\n\t\t\tdiscardUnusedDrive(t)\n\t\t\treturn nil, errgrpc.ToGRPCf(errdefs.ErrFailedPrecondition, \"the read-only view of Docker's API: %v\", err)\n\t\t}")
			}
		}
		return sawCreate && sawStart
	case "authz":
		// bindProblem must deny direct mounts of ROSocket and /var+ROSocket.
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "bindProblem" {
				continue
			}
			body := canonical(fn)
			return strings.Contains(body, `if src == dockersock.ROSocket || src == "/var"+dockersock.ROSocket {`)
		}
		return false
	case "relay":
		// serve must dial only upstream, never a literal docker.sock path.
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "serve" {
				continue
			}
			body := canonical(fn)
			return strings.Contains(body, `u, err := net.Dial("unix", upstream)`) &&
				!strings.Contains(body, "docker.sock")
		}
		return true
	}
	return true
}
