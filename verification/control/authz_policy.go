package main

import (
	"go/ast"
	"strings"
)

// T-AZ-2 call-path check: verify checkCreate, checkVesperCreate, bindProblem,
// checkVolumeCreate, checkBuild, and Linux FUSE_SUPER_MAGIC share checks.
func az2() {
	const (
		policy = "internal/authz/policy.go"
		source = "cmd/vesper-authz/source_linux.go"
	)

	const policyRule = `package authz
	const vesperNetworksMax = 4
	` + "var dockerVolumePathRe = regexp.MustCompile(`^/var/lib/docker/(?:[0-9]+\\.[0-9]+/)?volumes(?:/|$)`)" + `
	func bindProblem(src string) string {
		if !strings.HasPrefix(src, "/") {
			return ""
		}
		if path.Clean(src) != src {
			return fmt.Sprintf("bind source %q is not a canonical path", src)
		}
		if dockerVolumePathRe.MatchString(src) {
			return fmt.Sprintf("bind source %s targets dockerd's internal volume storage; mount the named volume instead (TD-108)", src)
		}
		if dockersock.IsDockerd(src) {
			return ""
		}
		if src == dockersock.ROSocket || src == "/var"+dockersock.ROSocket {
			return fmt.Sprintf("bind source %s is internal; bind /var/run/docker.sock instead (ADR 0010)", src)
		}
		exists, creatable := MissingSourceOK(src)
		if exists || creatable {
			return ""
		}
		return fmt.Sprintf("bind source %s does not exist, and Vesper creates missing sources only inside a shared macOS directory", src)
	}
	func checkVolumeCreate(_ *url.URL, body []byte) Decision {
		if len(body) == 0 {
			return deny("volume create refused: %s", unreadable)
		}
		var v struct {
			Driver     string
			DriverOpts map[string]string
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return deny("volume create refused: its body is not valid JSON")
		}
		if p := (&driverConfig{Name: v.Driver, Options: v.DriverOpts}).problem(); p != "" {
			return deny("%s", p)
		}
		return allow
	}`

	const sourceRule = `package main
	import (
		"os"
		"path/filepath"
		"syscall"
	)
	const fuseSuperMagic = 0x65735546
	func onShare(path string) bool {
		for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
			var st syscall.Statfs_t
			if err := syscall.Statfs(dir, &st); err == nil {
				return int64(st.Type) == fuseSuperMagic
			}
			if dir == "/" {
				return false
			}
		}
	}
	func missingSourceOK(path string) (exists, creatable bool) {
		if _, err := os.Lstat(path); err == nil {
			return true, false
		}
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			var st syscall.Statfs_t
			if err := syscall.Statfs(dir, &st); err == nil {
				return false, int64(st.Type) == fuseSuperMagic
			}
			if dir == "/" {
				return false, false
			}
		}
	}`

	check(
		[]string{policy, source},
		[]string{policyRule, sourceRule},
		[]mutation{
			{policy, `case h.Privileged:`, `case false:`},
			{policy, `case len(h.Devices) > 0 || len(h.DeviceRequests) > 0:`, `case false:`},
			{policy, `case h.ReadonlyRootfs:`, `case false:`},
			{policy, `case len(h.VolumesFrom) > 0:`, `case false:`},
			{policy, `if !OnShare(src) && !dockersock.IsDockerd(src)`, `if false`},
			{policy, `if !OnShare(m.Source) && !dockersock.IsDockerd(m.Source)`, `if false`},
			{policy, `if named > volumes.Max`, `if false`},
			{policy, `if h.NetworkMode == "host" || strings.HasPrefix(h.NetworkMode, "container:")`, `if false`},
			{policy, `if netCount > vesperNetworksMax`, `if false`},
			{policy, `if !vesperCreateAllowed(`, `if false && !vesperCreateAllowed(`},
			{policy, `if h.UsernsMode != ""`, `if false`},
			{policy, `if dockerVolumePathRe.MatchString(src)`, `if false`},
			{source, `const fuseSuperMagic = 0x65735546`, `const fuseSuperMagic = 0`},
		},
		func(f *ast.File) bool {
			if f.Name.Name == "main" {
				var sawOnShare, sawMissing bool
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok {
						continue
					}
					body := canonical(fn)
					switch fn.Name.Name {
					case "onShare":
						sawOnShare = strings.Contains(body, "fuseSuperMagic")
					case "missingSourceOK":
						sawMissing = strings.Contains(body, "os.Lstat(") && strings.Contains(body, "fuseSuperMagic")
					}
				}
				return sawOnShare && sawMissing
			}
			var sawVesper, sawCreate, sawBuild bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "checkVesperCreate":
					sawVesper = strings.Contains(body, "case h.Privileged:") &&
						strings.Contains(body, "case len(h.Devices) > 0 || len(h.DeviceRequests) > 0:") &&
						strings.Contains(body, "case h.ReadonlyRootfs:") &&
						strings.Contains(body, "case len(h.VolumesFrom) > 0:") &&
						strings.Contains(body, "if !OnShare(src) && !dockersock.IsDockerd(src) {") &&
						strings.Contains(body, "if !OnShare(m.Source) && !dockersock.IsDockerd(m.Source) {") &&
						strings.Contains(body, "if named > volumes.Max {") &&
						strings.Contains(body, `if h.NetworkMode == "host" || strings.HasPrefix(h.NetworkMode, "container:") {`) &&
						strings.Contains(body, `if m.value != "" && m.value != "private" {`) &&
						strings.Contains(body, "if netCount > vesperNetworksMax {") &&
						strings.Contains(body, `if name == "host" {`) &&
						strings.Contains(body, "if !vesperCreateAllowed(")
				case "checkCreate":
					sawCreate = strings.Contains(body, "if len(body) == 0 {") &&
						strings.Contains(body, `if h.UsernsMode != "" {`) &&
						strings.Contains(body, `h.Runtime != "vesper-runc" && h.Runtime != "runc" && h.Runtime != VesperRuntime`) &&
						strings.Contains(body, "if d := checkVesperCreate(&c); !d.Allow {") &&
						strings.Contains(body, `!strings.HasPrefix(p, "linux/arm64")`) &&
						strings.Contains(body, `if h.VolumeDriver != "" && h.VolumeDriver != "local" {`) &&
						strings.Contains(body, "if p := bindProblem(src); p != \"\" {") &&
						strings.Contains(body, "if p := bindProblem(m.Source); p != \"\" {") &&
						strings.Contains(body, "if p := m.VolumeOptions.DriverConfig.problem(); p != \"\" {")
				case "checkBuild":
					sawBuild = strings.Contains(body, "rt, err := DefaultRuntime()") &&
						strings.Contains(body, "if rt == VesperRuntime {") &&
						strings.Contains(body, `if v != "" && v != "1" {`)
				}
			}
			return sawVesper && sawCreate && sawBuild
		},
	)
}

// T-AZ-3 call-path check: bind DefaultRuntime, vesperVolumeProblem,
// otherRuntimeVolumeProblem, checkStart, and joinsVesper to Ownership.tla.
func az3() {
	const (
		policy = "internal/authz/policy.go"
		dflt   = "internal/authz/defaultruntime.go"
		store  = "internal/authz/store.go"
	)

	const dfltRule = `package authz
	func DefaultRuntime() (string, error) {
		raw, err := os.ReadFile(DaemonConfig)
		if err != nil {
			return "", err
		}
		var cfg struct {
			DefaultRuntime *string ` + "`json:\"default-runtime\"`" + `
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return "", fmt.Errorf("parse %s: %w", DaemonConfig, err)
		}
		if cfg.DefaultRuntime == nil || *cfg.DefaultRuntime == "" {
			return dockerdDefaultRuntime, nil
		}
		return *cfg.DefaultRuntime, nil
	}`

	const storeRule = `package authz
	func joinsVesper(option, mode string) string {
		ref, ok := strings.CutPrefix(mode, "container:")
		if !ok {
			return ""
		}
		all, err := readStore()
		if err != nil {
			return fmt.Sprintf("%s=%s is refused: dockerd's container store could not be read (%v)", option, mode, err)
		}
		c, found := resolveContainer(ref, all)
		if !found {
			return fmt.Sprintf("%s=%s is refused: %q names no single container", option, mode, ref)
		}
		if c.runtime == VesperRuntime {
			return fmt.Sprintf("%s=%s is refused: a container cannot join the namespaces of a vesper container", option, mode)
		}
		return ""
	}`

	check(
		[]string{policy, dflt, store},
		[]string{"package authz", dfltRule, storeRule},
		[]mutation{
			{dflt, `if err != nil {`, `if err != nil && !os.IsNotExist(err) {`},
			{store, `if c.runtime == VesperRuntime`, `if false`},
			{policy, "if why := joinsVesper(m.name, m.value); why != \"\" {\n\t\t\treturn denyVesper(\"%s\", why)", "if false {\n\t\t\treturn denyVesper(\"%s\", \"\")"},
			{policy, "if why := joinsVesper(m.name, m.value); why != \"\" {\n\t\t\treturn denyVesper(\"container %s is not started: %s\", c.name, why)", "if false {\n\t\t\treturn denyVesper(\"container %s is not started: %s\", c.name, \"\")"},
			{policy, `if !volumeTransitionAllowed(true, false, owned, false, true)`, `if false`},
			{policy, `if volumes.Named(n) && slices.Contains(c.volumes, n) && !volumeTransitionAllowed(false, false, false, true, false)`, `if false`},
			{policy, "if c.runtime == VesperRuntime {\n\t\t// Judged again:", "if false {\n\t\t// Judged again:"},
			{policy, `if why := vesperVolumeProblem(n); why != ""`, `if false`},
			{policy, "if n, problem := vesperVolumeOf(c.volumes); problem != \"\" {\n\t\treturn denyVesper(\"%s\", problem)", "if n, problem := \"\", \"\"; problem != \"\" {\n\t\treturn denyVesper(\"%s\", problem)"},
			{policy, `else if n != "" && !volumeTransitionAllowed(false, true, true, false, false)`, `else if false`},
			{policy, `if h.Runtime == "" {`, `if false {`},
		},
		func(f *ast.File) bool {
			if f.Decls == nil {
				return false
			}
			var sawVP, sawOther, sawStart, sawCreate bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "vesperVolumeProblem":
					sawVP = strings.Contains(body, "owned, err := volumes.Owned(name)") &&
						strings.Contains(body, "if volumeTransitionAllowed(true, false, owned, false, false) && owned {") &&
						strings.Contains(body, "if c.runtime != VesperRuntime && slices.Contains(c.volumes, name) {") &&
						strings.Contains(body, "if !volumeTransitionAllowed(true, false, owned, false, true) {")
				case "otherRuntimeVolumeProblem":
					sawOther = strings.Contains(body, "if n, problem := vesperVolumeOf(names); problem != \"\" {") &&
						strings.Contains(body, `else if n != "" && !volumeTransitionAllowed(false, false, true, false, false) {`) &&
						strings.Contains(body, "if volumes.Named(n) && slices.Contains(c.volumes, n) && !volumeTransitionAllowed(false, false, false, true, false) {") &&
						strings.Contains(body, "if c.runtime == VesperRuntime {")
				case "checkStart":
					sawStart = strings.Contains(body, "if why := joinsVesper(m.name, m.value); why != \"\" {") &&
						strings.Contains(body, "if c.runtime == VesperRuntime {") &&
						strings.Contains(body, "if why := vesperVolumeProblem(n); why != \"\" {") &&
						strings.Contains(body, "if n, problem := vesperVolumeOf(c.volumes); problem != \"\" {") &&
						strings.Contains(body, `else if n != "" && !volumeTransitionAllowed(false, true, true, false, false) {`)
				case "checkCreate":
					sawCreate = strings.Contains(body, "if h.Runtime == \"\" {") &&
						strings.Contains(body, "rt, err := DefaultRuntime()") &&
						strings.Contains(body, "if why := joinsVesper(m.name, m.value); why != \"\" {") &&
						strings.Contains(body, "if why := otherRuntimeVolumeProblem(h); why != \"\" {")
				}
			}
			// Only policy.go defines all four functions; dflt/store are checked by exact decl rules.
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "checkStart" {
					return sawVP && sawOther && sawStart && sawCreate
				}
			}
			return true
		},
	)
}
