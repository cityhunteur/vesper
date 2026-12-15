// Package authz is the policy of vesper-authz, dockerd's authorisation plugin in the System VM (ADR 0010).
//
// dockerd runs every container in a remapped user namespace. This policy refuses the requests that would start a
// container outside that mapping, and every request it does not know: a route is allowed only when it is in the
// table below, and a route joins the table only with a test that shows it cannot start an unmapped container.
package authz

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/cityhunteur/vesper/shim/internal/dockersock"
	"github.com/cityhunteur/vesper/shim/internal/volumes"
)

// Request is what the policy needs from dockerd's AuthZReq message.
type Request struct {
	Method string
	URI    string // the raw request URI, as the client sent it
	Body   []byte // empty when dockerd did not pass one: not JSON, no declared length, or 1 MiB and more
}

// Decision is the plugin's answer. Reason is set when Allow is false and is shown to the Docker client.
type Decision struct {
	Allow  bool
	Reason string
}

func deny(format string, a ...any) Decision {
	return Decision{Reason: "vesper: " + fmt.Sprintf(format, a...) + " (ADR 0010)"}
}

var allow = Decision{Allow: true}

// check inspects a request to an allowed route. A nil check allows it as it is.
type check func(u *url.URL, body []byte) Decision

type route struct {
	methods []string
	path    *regexp.Regexp
	check   check
}

// An object id or name: one path segment. Image and distribution names may hold slashes, so they use `.+`.
const seg = `[^/]+`

func r(methods, pattern string, c check) route {
	return route{methods: strings.Fields(methods), path: regexp.MustCompile(`^` + pattern + `$`), check: c}
}

// routes is the allow-list, on paths with the API version removed. Swarm (/swarm, /services, /nodes, /tasks,
// /secrets, /configs), managed plugins (/plugins), checkpoints and BuildKit's /session and /grpc are absent on
// purpose: none has a test yet that shows it stays inside the mapping.
var routes = []route{
	r("GET HEAD", `/_ping`, nil),
	r("GET", `/(version|info|events|system/df)`, nil),
	r("POST", `/auth`, nil),

	r("GET", `/containers/json`, nil),
	r("POST", `/containers/create`, checkCreate),
	r("POST", `/containers/prune`, nil),
	r("GET", `/containers/`+seg+`/(json|top|logs|stats|attach/ws)`, nil),
	r("GET", `/containers/`+seg+`/changes`, checkContainerFiles("docker diff")),
	r("GET", `/containers/`+seg+`/export`, checkContainerFiles("docker export")),
	r("GET HEAD PUT", `/containers/`+seg+`/archive`, checkContainerFiles("docker cp")),
	r("POST", `/containers/`+seg+`/(start|restart)`, checkStart),
	r("POST", `/containers/`+seg+`/(stop|kill|pause|unpause|wait|resize|attach|rename|update|exec)`, nil),
	r("DELETE", `/containers/`+seg, nil),
	r("POST", `/exec/`+seg+`/(start|resize)`, nil),
	r("GET", `/exec/`+seg+`/json`, nil),
	r("POST", `/commit`, checkCommit),

	r("GET", `/images/(json|search|get)`, nil),
	r("POST", `/images/(create|load|prune)`, nil),
	r("GET", `/images/.+/(json|history|get)`, nil),
	r("POST", `/images/.+/(push|tag)`, nil),
	r("DELETE", `/images/.+`, nil),
	r("GET", `/distribution/.+/json`, nil),
	r("POST", `/build`, checkBuild),
	r("POST", `/build/prune`, nil),

	r("GET", `/networks`, nil),
	r("POST", `/networks/(create|prune)`, nil),
	r("GET DELETE", `/networks/`+seg, nil),
	r("POST", `/networks/`+seg+`/(connect|disconnect)`, checkNetworkMember),

	r("GET", `/volumes`, nil),
	r("POST", `/volumes/create`, checkVolumeCreate),
	r("POST", `/volumes/prune`, nil),
	r("GET DELETE", `/volumes/`+seg, nil),
}

var versionPrefix = regexp.MustCompile(`^/v[0-9]+(\.[0-9]+)*(/|$)`)

// Decide applies the policy to one request.
func Decide(req Request) Decision {
	u, err := url.ParseRequestURI(req.URI)
	if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(u.Path, "/") {
		return deny("the request URI is not a plain path")
	}
	// dockerd's router decides on the decoded path. A path that cleaning would change (a doubled slash, a dot
	// segment) is refused, so this table and the router never read one request two ways.
	p := u.Path
	if path.Clean(p) != p {
		return deny("the request path is not in its canonical form")
	}
	if m := versionPrefix.FindString(p); m != "" {
		p = "/" + strings.TrimPrefix(p, m)
		if p == "/" {
			return deny("%s %s is not on the list of allowed Docker API routes", req.Method, u.Path)
		}
	}
	for _, rt := range routes {
		if !slices.Contains(rt.methods, req.Method) || !rt.path.MatchString(p) {
			continue
		}
		if rt.check == nil {
			return allow
		}
		return rt.check(u, req.Body)
	}
	return deny("%s %s is not on the list of allowed Docker API routes", req.Method, p)
}

// driverConfig is a volume driver and its options. With options, the local driver makes dockerd, as root on the
// System VM, perform a mount the client describes; no test bounds what that can expose, so options are refused.
type driverConfig struct {
	Name    string
	Options map[string]string
}

func (d *driverConfig) problem() string {
	if d == nil {
		return ""
	}
	if d.Name != "" && d.Name != "local" {
		return fmt.Sprintf("volume driver %q is not allowed", d.Name)
	}
	if len(d.Options) != 0 {
		return "volume driver options are not allowed"
	}
	return ""
}

// createBody has dockerd's own field names, so encoding/json matches keys here exactly as it does in dockerd:
// without regard to case, and the last of several equal keys wins.
type createBody struct {
	HostConfig       *hostConfig
	NetworkingConfig *struct {
		EndpointsConfig map[string]json.RawMessage
	}
}

type hostConfig struct {
	UsernsMode     string
	Runtime        string
	VolumeDriver   string
	Binds          []string
	Privileged     bool
	ReadonlyRootfs bool
	NetworkMode    string
	PidMode        string
	IpcMode        string
	UTSMode        string
	VolumesFrom    []string
	Devices        []json.RawMessage
	DeviceRequests []json.RawMessage
	Mounts         []struct {
		Type          string
		Source        string
		VolumeOptions *struct {
			DriverConfig *driverConfig
			Subpath      string
		}
	}
}

// vesperNetworksMax is the most networks of a vesper container: each is a tap and a device of its microVM
// (CTR_NETS_MAX in vesper-microvm, TD-111).
const vesperNetworksMax = 4

func denyVesper(format string, a ...any) Decision {
	return Decision{Reason: "vesper: " + fmt.Sprintf(format, a...) + " (ADR 0011)"}
}

// checkVesperCreate refuses what a vesper container cannot honour (ADR 0011 §1). A bind reaches a vesper container
// only from a shared macOS directory, through its microVM's share server (slice 4); a named volume reaches it as a
// drive of its own (D-120); a bind of dockerd's socket gives the read-only view of Docker's API (D-127); --tmpfs
// works via HostConfig.Tmpfs and the guest's runc (SEC-06), while --mount type=tmpfs and binds of the System VM's
// other files stay refused. The shim decides again after resolving links (CheckDocker).
func checkVesperCreate(c *createBody) Decision {
	h := c.HostConfig
	switch {
	case h.Privileged:
		return denyVesper("--privileged is refused for the vesper runtime: the microVM is the boundary")
	case len(h.Devices) > 0 || len(h.DeviceRequests) > 0:
		return denyVesper("--device and --gpus are refused for the vesper runtime: no host device reaches a microVM")
	case h.ReadonlyRootfs:
		return denyVesper("--read-only is refused for the vesper runtime")
	case len(h.VolumesFrom) > 0:
		return denyVesper("--volumes-from is refused for the vesper runtime")
	}
	named := 0
	for _, b := range h.Binds {
		// "source:target[:options]"; a source that is not a path names a volume.
		src, _, _ := strings.Cut(b, ":")
		if !strings.HasPrefix(src, "/") {
			if why := vesperVolumeProblem(src); why != "" {
				return denyVesper("%s", why)
			}
			named++
			continue
		}
		// dockerd's socket: the container gets the read-only view of Docker's API in its place (D-127).
		if !OnShare(src) && !dockersock.IsDockerd(src) {
			return denyVesper("-v %s is refused for the vesper runtime: only binds from a shared macOS directory reach its microVM", src)
		}
	}
	for _, m := range h.Mounts {
		if strings.EqualFold(m.Type, "volume") && m.Source == "" {
			// An anonymous volume (Compose writes `- /app/node_modules` this way): dockerd names it with 64
			// hexadecimal digits, and its directory in the container's drive stands in, as for an image's VOLUME
			// (ADR 0011 §4). It lives and dies with the drive.
			if m.VolumeOptions != nil && (m.VolumeOptions.Subpath != "" || m.VolumeOptions.DriverConfig != nil) {
				return denyVesper("--mount type=volume with volume options and no source is refused for the vesper runtime")
			}
			continue
		}
		if strings.EqualFold(m.Type, "volume") {
			if m.VolumeOptions != nil && m.VolumeOptions.Subpath != "" {
				return denyVesper("--mount type=volume with volume-subpath is refused for the vesper runtime")
			}
			if why := vesperVolumeProblem(m.Source); why != "" {
				return denyVesper("%s", why)
			}
			named++
			continue
		}
		if !strings.EqualFold(m.Type, "bind") {
			return denyVesper("--mount type=%s is refused for the vesper runtime: only named volumes and binds from a shared macOS directory reach its microVM", m.Type)
		}
		if !OnShare(m.Source) && !dockersock.IsDockerd(m.Source) {
			return denyVesper("--mount source=%s is refused for the vesper runtime: only binds from a shared macOS directory reach its microVM", m.Source)
		}
	}
	if named > volumes.Max {
		return denyVesper("%d named volumes are refused for the vesper runtime: each is a drive of its microVM, and it has at most %d", named, volumes.Max)
	}
	if h.NetworkMode == "host" || strings.HasPrefix(h.NetworkMode, "container:") {
		return denyVesper("--network=%s is refused for the vesper runtime: its network namespace is its own", h.NetworkMode)
	}
	for _, m := range []struct{ name, value string }{{"--pid", h.PidMode}, {"--ipc", h.IpcMode}, {"--uts", h.UTSMode}} {
		if m.value != "" && m.value != "private" {
			return denyVesper("%s=%s is refused for the vesper runtime: its namespaces are its own", m.name, m.value)
		}
	}
	netCount := 0
	hostEP := false
	if c.NetworkingConfig != nil {
		netCount = len(c.NetworkingConfig.EndpointsConfig)
		if netCount > vesperNetworksMax {
			return denyVesper("%d networks are refused for the vesper runtime: each is a device of its microVM, and it has at most %d", netCount, vesperNetworksMax)
		}
		for name := range c.NetworkingConfig.EndpointsConfig {
			if name == "host" {
				hostEP = true
				return denyVesper("network %q is refused for the vesper runtime: its network namespace is its own", name)
			}
		}
	}
	if !vesperCreateAllowed(
		h.UsernsMode != "",
		h.Privileged,
		len(h.Devices) > 0 || len(h.DeviceRequests) > 0,
		h.ReadonlyRootfs,
		len(h.VolumesFrom) > 0,
		false,
		false,
		false,
		named,
		h.NetworkMode == "host" || strings.HasPrefix(h.NetworkMode, "container:"),
		(h.PidMode != "" && h.PidMode != "private") || (h.IpcMode != "" && h.IpcMode != "private") || (h.UTSMode != "" && h.UTSMode != "private"),
		netCount,
		hostEP,
		false,
		h.VolumeDriver != "" && h.VolumeDriver != "local",
	) {
		return denyVesper("container create refused by vesper policy")
	}
	return allow
}

const unreadable = "its body is not visible to the authorisation plugin (dockerd passes only a JSON body with a declared length under 1 MiB)"

func checkCreate(u *url.URL, body []byte) Decision {
	if len(body) == 0 {
		return deny("container create refused: %s", unreadable)
	}
	var c createBody
	if err := json.Unmarshal(body, &c); err != nil {
		return deny("container create refused: its body is not valid JSON")
	}
	if c.HostConfig == nil {
		c.HostConfig = &hostConfig{} // no options: still a container of the daemon's default runtime
	}
	h := c.HostConfig
	if h.UsernsMode != "" {
		return deny("--userns=%s is refused: every container runs in the remapped user namespace", h.UsernsMode)
	}
	// vesper-runc is the default (TD-062); runc is the same runtime without the share-ownership refresh; vesper runs
	// the container in a microVM (ADR 0011).
	// A create that names no runtime gets dockerd's default, which dockerd fills in after this check; the checks
	// below must judge the runtime the container will have, so that vesper as the default is checked as vesper is.
	if h.Runtime == "" {
		rt, err := DefaultRuntime()
		if err != nil {
			return deny("container create refused: the daemon's default runtime could not be read: %v", err)
		}
		h.Runtime = rt
	}
	if h.Runtime != "vesper-runc" && h.Runtime != "runc" && h.Runtime != VesperRuntime {
		return deny("--runtime=%s is refused: only vesper-runc, runc and vesper are known to stay in the remapped user namespace", h.Runtime)
	}
	// Any runtime: joining a vesper container's namespaces reaches past its microVM (ADR 0011 §1).
	for _, m := range []struct{ name, value string }{{"--network", h.NetworkMode}, {"--pid", h.PidMode}, {"--ipc", h.IpcMode}} {
		if why := joinsVesper(m.name, m.value); why != "" {
			return denyVesper("%s", why)
		}
	}
	if h.Runtime == VesperRuntime {
		if d := checkVesperCreate(&c); !d.Allow {
			return d
		}
		// A microVM runs the System VM's own architecture; no emulator is in the guest (ADR 0011 slice 4b).
		if p := u.Query().Get("platform"); p != "" && !strings.HasPrefix(p, "linux/arm64") {
			return denyVesper("--platform %s is refused for the vesper runtime: its microVM runs linux/arm64 only; "+
				"run the container with --runtime vesper-runc, which runs other architectures under emulation", p)
		}
	}
	if h.VolumeDriver != "" && h.VolumeDriver != "local" {
		return deny("volume driver %q is not allowed", h.VolumeDriver)
	}
	if h.Runtime != VesperRuntime {
		if why := otherRuntimeVolumeProblem(h); why != "" {
			return denyVesper("%s", why)
		}
	}
	for _, b := range h.Binds {
		// "source:target[:options]"; a source that is not a path names a volume.
		src, _, _ := strings.Cut(b, ":")
		if p := bindProblem(src); p != "" {
			return deny("%s", p)
		}
	}
	for _, m := range h.Mounts {
		if strings.EqualFold(m.Type, "bind") {
			if p := bindProblem(m.Source); p != "" {
				return deny("%s", p)
			}
		}
		if m.VolumeOptions == nil {
			continue
		}
		if p := m.VolumeOptions.DriverConfig.problem(); p != "" {
			return deny("%s", p)
		}
	}
	return allow
}

// A named volume belongs to one kind of runtime (D-120). For vesper containers it is an ext4 image, a drive of the
// microVM, seeded once from dockerd's directory; a container of another runtime would read and write that directory,
// which the image left behind. So: a vesper container may take a volume that is already vesper's, or one that no
// container of another runtime mounts; a container of another runtime may not take a vesper volume, nor a volume
// that a vesper container mounts, at create or at start. Containers count whether or not they have started: dockerd
// starts a container with a restart policy itself, without asking the plugin. A store or volume that cannot be read
// refuses.

// vesperVolumeProblem is why a vesper container may not have the named volume, or "".
func vesperVolumeProblem(name string) string {
	if volumes.Anonymous(name) {
		return fmt.Sprintf("the volume %q is refused for the vesper runtime: a name of 64 hexadecimal digits is how dockerd names an image's own volumes, which are not shared", name)
	}
	if !volumes.Named(name) {
		return fmt.Sprintf("the volume name %q is refused for the vesper runtime", name)
	}
	owned, err := volumes.Owned(name)
	if err != nil {
		return fmt.Sprintf("the volume %q is refused: its state could not be read (%v)", name, err)
	}
	if volumeTransitionAllowed(true, false, owned, false, false) && owned {
		return ""
	}
	all, err := readStore()
	if err != nil && !errors.Is(err, errNoStore) {
		return fmt.Sprintf("the volume %q is refused: dockerd's container store could not be read (%v)", name, err)
	}
	for _, c := range all {
		if c.runtime != VesperRuntime && slices.Contains(c.volumes, name) {
			if !volumeTransitionAllowed(true, false, owned, false, true) {
				return fmt.Sprintf("the volume %q is refused for the vesper runtime: container %s (runtime %s) has it, and a volume belongs to containers of one kind of runtime; "+
					"remove that container first (the volume's data is then copied into the vesper volume), or use another volume", name, c.name, c.runtime)
			}
		}
	}
	return ""
}

// vesperVolumeOf names a vesper volume among names, or "". problem is set when it could not be decided.
func vesperVolumeOf(names []string) (name, problem string) {
	for _, n := range names {
		if !volumes.Named(n) {
			continue
		}
		owned, err := volumes.Owned(n)
		if err != nil {
			return n, fmt.Sprintf("the volume %q is refused: its state could not be read (%v)", n, err)
		}
		if owned {
			return n, ""
		}
	}
	return "", ""
}

const vesperVolumeAdvice = "it belongs to the vesper runtime, whose containers keep its data in a drive that this runtime cannot see; use --runtime vesper, or another volume"

// otherRuntimeVolumeProblem is why a container of another runtime may not be created with h's volumes, or "".
func otherRuntimeVolumeProblem(h *hostConfig) string {
	var names []string
	for _, b := range h.Binds {
		if src, _, _ := strings.Cut(b, ":"); !strings.HasPrefix(src, "/") {
			names = append(names, src)
		}
	}
	for _, m := range h.Mounts {
		if strings.EqualFold(m.Type, "volume") && m.Source != "" {
			names = append(names, m.Source)
		}
	}
	if n, problem := vesperVolumeOf(names); problem != "" {
		return problem
	} else if n != "" && !volumeTransitionAllowed(false, false, true, false, false) {
		return fmt.Sprintf("the volume %q is refused for --runtime %s: %s", n, h.Runtime, vesperVolumeAdvice)
	}
	if len(names) == 0 && len(h.VolumesFrom) == 0 {
		return ""
	}
	all, err := readStore()
	if err != nil && !(errors.Is(err, errNoStore) && len(h.VolumesFrom) == 0) {
		return fmt.Sprintf("a container with a named volume is refused: dockerd's container store could not be read (%v)", err)
	}
	// A vesper container that has the volume will make it vesper's when it starts, with or without the plugin.
	for _, c := range all {
		if c.runtime != VesperRuntime {
			continue
		}
		for _, n := range names {
			if volumes.Named(n) && slices.Contains(c.volumes, n) && !volumeTransitionAllowed(false, false, false, true, false) {
				return fmt.Sprintf("the volume %q is refused for --runtime %s: the vesper container %s has it, and a volume belongs to containers of one kind of runtime", n, h.Runtime, c.name)
			}
		}
	}
	for _, vf := range h.VolumesFrom {
		ref, _, _ := strings.Cut(vf, ":")
		c, found := resolveContainer(ref, all)
		if !found {
			return fmt.Sprintf("--volumes-from %s is refused: %q names no single container", vf, ref)
		}
		if c.runtime == VesperRuntime {
			return fmt.Sprintf("--volumes-from %s is refused: the volumes of a vesper container are drives of its microVM", vf)
		}
		if n, problem := vesperVolumeOf(c.volumes); problem != "" {
			return problem
		} else if n != "" {
			return fmt.Sprintf("--volumes-from %s is refused: its volume %q is refused for --runtime %s: %s", vf, n, h.Runtime, vesperVolumeAdvice)
		}
	}
	return ""
}

var startPath = regexp.MustCompile(`/containers/([^/]+)/(?:start|restart)$`)

// checkStart keeps a container of another runtime, created before a volume became vesper's, from starting on the
// directory the volume's image left behind, and a vesper container from claiming a volume that a container of
// another runtime has taken since (D-120). Create already refuses both; this is for what create could not see.
func checkStart(u *url.URL, _ []byte) Decision {
	m := startPath.FindStringSubmatch(u.Path)
	if m == nil {
		return deny("container start refused: the request path names no container")
	}
	all, err := readStore()
	if errors.Is(err, errNoStore) {
		return allow
	}
	if err != nil {
		return deny("container start refused: dockerd's container store could not be read (%v)", err)
	}
	c, found := resolveContainer(m[1], all)
	if !found {
		// dockerd answers for a container it does not have. A container that is being renamed is also not found by
		// its new name: while some container would be refused here, a name that resolves to nothing is refused too.
		for _, o := range all {
			if o.runtime == VesperRuntime {
				continue
			}
			if n, problem := vesperVolumeOf(o.volumes); n != "" || problem != "" {
				return denyVesper("container start refused: %q names no container that the authorisation plugin can read yet; try again", m[1])
			}
		}
		return allow
	}
	// Re-check container:<target> namespace joins at start in case a container was renamed onto a vesper one (SEC-04).
	for _, m := range []struct{ name, value string }{{"--network", c.networkMode}, {"--pid", c.pidMode}, {"--ipc", c.ipcMode}} {
		if why := joinsVesper(m.name, m.value); why != "" {
			return denyVesper("container %s is not started: %s", c.name, why)
		}
	}
	if c.runtime == VesperRuntime {
		// Judged again: a container of another runtime may have started on the volume since this one was created.
		for _, n := range c.volumes {
			if why := vesperVolumeProblem(n); why != "" {
				return denyVesper("container %s is not started: %s", c.name, why)
			}
		}
		return allow
	}
	if n, problem := vesperVolumeOf(c.volumes); problem != "" {
		return denyVesper("%s", problem)
	} else if n != "" && !volumeTransitionAllowed(false, true, true, false, false) {
		return denyVesper("container %s is not started: its volume %q is refused for --runtime %s: %s", c.name, n, c.runtime, vesperVolumeAdvice)
	}
	return allow
}

// MissingSourceOK reports whether dockerd may create a bind source that does not exist yet. dockerd creates a
// missing source directory itself and gives it to container root. On the System VM's own filesystems that hands a
// container a directory that a root tool may later adopt (a state directory made lazily with mkdir -p), so it is
// allowed only on a shared macOS directory. The plugin's main sets it; the default refuses every missing source.
var MissingSourceOK = func(path string) (exists, creatable bool) { return false, false }

// OnShare reports whether path, or its deepest existing ancestor, is on a shared macOS directory (virtio-fs). The
// plugin's main sets it; the default says no, so every vesper bind is refused.
var OnShare = func(path string) bool { return false }

var dockerVolumePathRe = regexp.MustCompile(`^/var/lib/docker/(?:[0-9]+\.[0-9]+/)?volumes(?:/|$)`)

func bindProblem(src string) string {
	if !strings.HasPrefix(src, "/") {
		return "" // a named volume
	}
	if path.Clean(src) != src {
		return fmt.Sprintf("bind source %q is not a canonical path", src)
	}
	if dockerVolumePathRe.MatchString(src) {
		return fmt.Sprintf("bind source %s targets dockerd's internal volume storage; mount the named volume instead (TD-108)", src)
	}
	if dockersock.IsDockerd(src) {
		return "" // dockerd's own socket: the runtime gives the container the read-only view in its place (D-127)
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
}

// checkBuild refuses dockerd's built-in builder when default-runtime is vesper (COR-04: Moby's legacy builder commits
// dockerd's RW layer, which never sees microVM root drive writes) and directs users to the BuildKit builder microVM.
// When default-runtime is vesper-runc, the legacy builder stays allowed (BuildKit v2 needs /session and /grpc, which
// are not on the allow-list; host-network builds are refused).
func checkBuild(u *url.URL, _ []byte) Decision {
	rt, err := DefaultRuntime()
	if err != nil {
		return deny("docker build refused: the daemon's default runtime could not be read: %v", err)
	}
	if rt == VesperRuntime {
		return deny("dockerd's built-in builder is refused when default-runtime is vesper (legacy RUN commits do not see microVM writes); use the BuildKit builder microVM (make docker-builder-up or vesper start --builder, BUILDX_BUILDER=vesper)")
	}
	q := u.Query()
	for _, v := range q["version"] {
		if v != "" && v != "1" {
			return deny("BuildKit builds are refused on dockerd; use the BuildKit builder microVM (make docker-builder-up, BUILDX_BUILDER=vesper) or the legacy builder (DOCKER_BUILDKIT=0)")
		}
	}
	for _, v := range q["networkmode"] {
		switch strings.ToLower(v) {
		case "", "default", "bridge", "none":
		default:
			return deny("docker build --network=%s is refused", v)
		}
	}
	return allow
}
