package bundle

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	specs "github.com/opencontainers/runtime-spec/specs-go"

	"github.com/cityhunteur/vesper/shim/internal/dockersock"
	"github.com/cityhunteur/vesper/shim/internal/volumes"
)

// FilesAnnotation carries the files dockerd binds into a container (resolv.conf, hosts, hostname) to the guest,
// which writes them under the session's files/ directory before runc starts (ADR 0011 §4).
const FilesAnnotation = "io.vesper.docker-files"

// GuestInit is the guest's tini, which stands in for dockerd's docker-init bind (--init).
const GuestInit = "/sbin/tini-static"

// NetSysctlsAnnotation carries a Docker task's net.* sysctls, which the guest sets itself: the task shares the
// guest's own network namespace, where runc refuses them (ADR 0011 §4).
const NetSysctlsAnnotation = "io.vesper.net-sysctls"

// The bind sources dockerd uses: the container's own record and its volumes, with or without userns-remap.
var (
	dockerFileRe   = regexp.MustCompile(`^/var/lib/docker/(?:[0-9]+\.[0-9]+/)?containers/([0-9a-f]{64})/(resolv\.conf|hosts|hostname)$`)
	dockerVolumeRe = regexp.MustCompile(`^/var/lib/docker/(?:[0-9]+\.[0-9]+/)?volumes/[^/]+/_data$`)
	dockerRootRe   = regexp.MustCompile(`^/var/lib/docker/(?:[0-9]+\.[0-9]+/)?(?:overlay2|vfs|fuse-overlayfs)/[^/]+/merged$`)
)

// DockerRoot is the rootfs dockerd mounted itself, when the spec is dockerd's (ADR 0011 gap 3).
func DockerRoot(spec *specs.Spec) (string, bool) {
	if spec == nil || spec.Root == nil || !dockerRootRe.MatchString(spec.Root.Path) {
		return "", false
	}
	return spec.Root.Path, true
}

// VolumesAnnotation carries a Docker task's named volumes to the guest: each is a drive of the microVM, which the
// guest's runc mounts at the destination, after vesper-console has checked the drive's label (D-120).
const VolumesAnnotation = "io.vesper.volumes"

// DockerVolume is one named volume of a Docker task: dockerd's directory for it and where the container mounts it.
type DockerVolume struct {
	Name     string `json:"name"`
	Dest     string `json:"dest"`
	Source   string `json:"-"`
	ReadOnly bool   `json:"ro,omitempty"`
	// Device and Label are the guest's: the drive that holds the volume and the ext4 label it must carry.
	Device string `json:"device"`
	Label  string `json:"label"`
}

// EncodeVolumes gives each volume its device, in the order the drives are attached after the root drive
// (/dev/vdb, /dev/vdc, ...), and returns the annotation's value.
func EncodeVolumes(vols []DockerVolume) (string, error) {
	if len(vols) > volumes.Max {
		return "", fmt.Errorf("%d named volumes: a vesper container has at most %d (ADR 0011)", len(vols), volumes.Max)
	}
	for i := range vols {
		vols[i].Device = "/dev/vd" + string(rune('b'+i))
		vols[i].Label = volumes.Label(vols[i].Name)
	}
	enc, err := json.Marshal(vols)
	return string(enc), err
}

// DecodeVolumes reads the annotation's value.
func DecodeVolumes(v string) ([]DockerVolume, error) {
	var vols []DockerVolume
	if v == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(v), &vols); err != nil {
		return nil, fmt.Errorf("parse %s: %w", VolumesAnnotation, err)
	}
	return vols, nil
}

// DockerFile is one file the guest must write: its destination in the container and where dockerd keeps it.
type DockerFile struct {
	Dest   string
	Source string
}

// CheckDocker applies ADR 0011 §4 to dockerd's spec for task id and returns the files to read for the guest.
// shareDests holds the destinations the share plan maps to the microVM's share server (slice 4): those binds are
// allowed, unless runc would mount over them in the guest (under /proc, /sys, /dev or a tmpfs); every other bind of
// a System VM path is refused. It also returns the task's named volumes, each of which becomes a drive (D-120).
func CheckDocker(spec *specs.Spec, id string, shareDests map[string]bool) ([]DockerFile, []DockerVolume, error) {
	files, vols, err := checkDocker(spec, id, shareDests)
	if err != nil {
		return nil, nil, err
	}
	// The guest mounts the shares first and runc mounts the volumes after: a share under a volume would be covered.
	for _, v := range vols {
		for d := range shareDests {
			if strings.HasPrefix(d, strings.TrimSuffix(v.Dest, "/")+"/") {
				return nil, nil, fmt.Errorf("the bind at %s is refused for the vesper runtime: it lies in the named volume %s at %s, which the guest mounts over it (ADR 0011)", d, v.Name, v.Dest)
			}
		}
	}
	if len(vols) > volumes.Max {
		return nil, nil, fmt.Errorf("%d named volumes: a vesper container has at most %d (ADR 0011)", len(vols), volumes.Max)
	}
	return files, vols, nil
}

func checkDocker(spec *specs.Spec, id string, shareDests map[string]bool) ([]DockerFile, []DockerVolume, error) {
	if spec.Root != nil && spec.Root.Readonly {
		return nil, nil, fmt.Errorf("a read-only root filesystem is refused for the vesper runtime (ADR 0011)")
	}
	if spec.Hooks != nil && (len(spec.Hooks.Prestart) > 0 || len(spec.Hooks.CreateRuntime) > 0 || len(spec.Hooks.CreateContainer) > 0 ||
		len(spec.Hooks.StartContainer) > 0 || len(spec.Hooks.Poststart) > 0 || len(spec.Hooks.Poststop) > 0) {
		return nil, nil, fmt.Errorf("OCI hooks are refused for the vesper runtime (ADR 0011)")
	}
	if spec.Linux != nil {
		if len(spec.Linux.Devices) > 0 {
			return nil, nil, fmt.Errorf("devices are refused for the vesper runtime (ADR 0011)")
		}
		for _, ns := range spec.Linux.Namespaces {
			if ns.Path != "" {
				return nil, nil, fmt.Errorf("a %s namespace path (%s) is refused for the vesper runtime (ADR 0011)", ns.Type, ns.Path)
			}
		}
	}
	var files []DockerFile
	var vols []DockerVolume
	for _, m := range spec.Mounts {
		if m.Type != "bind" && !hasOpt(m.Options, "bind") && !hasOpt(m.Options, "rbind") {
			continue
		}
		switch {
		case dockerFileRe.MatchString(m.Source):
			if got := dockerFileRe.FindStringSubmatch(m.Source)[1]; got != id {
				return nil, nil, fmt.Errorf("bind %s is another container's file (ADR 0011)", m.Source)
			}
			files = append(files, DockerFile{Dest: m.Destination, Source: m.Source})
		case dockerVolumeRe.MatchString(m.Source):
			// An anonymous volume of the image: its directory in the container's drive stands in (ADR 0011 §4). A
			// named volume is a drive of its own (D-120); dockerd names an anonymous one with 64 hexadecimal digits,
			// and the plugin refuses that shape for a named one.
			name, _ := volumes.FromSource(m.Source)
			if !volumes.Named(name) {
				// Nothing is mounted for it in the guest, so "ro" cannot be honoured.
				if hasOpt(m.Options, "ro") {
					return nil, nil, fmt.Errorf("the read-only anonymous volume at %s is refused for the vesper runtime: its directory in the container's drive stands in, and that is writable (ADR 0011)", m.Destination)
				}
				continue
			}
			dest := path.Clean(m.Destination)
			if under := hiddenBy(spec, dest); under != "" {
				return nil, nil, fmt.Errorf("the named volume %s at %s is refused for the vesper runtime: the guest mounts %s over it (ADR 0011)", name, dest, under)
			}
			for _, v := range vols {
				if v.Name == name {
					return nil, nil, fmt.Errorf("the named volume %s is mounted twice: a vesper container mounts a volume at one place (ADR 0011)", name)
				}
			}
			vols = append(vols, DockerVolume{Name: name, Dest: dest, Source: m.Source, ReadOnly: hasOpt(m.Options, "ro")})
		case m.Destination == "/sbin/docker-init":
		case dockersock.IsDockerd(m.Source):
			// dockerd's socket: the guest's runc binds the guest's listener for the read-only view of Docker's
			// API there (D-127). It is made after the shares are mounted, so one in a share would make its mount
			// point on the Mac.
			dest := path.Clean(m.Destination)
			if under := hiddenBy(spec, dest); under != "" {
				return nil, nil, fmt.Errorf("bind %s:%s is refused for the vesper runtime: the guest mounts %s over it (ADR 0011)", m.Source, m.Destination, under)
			}
			for d := range shareDests {
				if dest == d || strings.HasPrefix(dest, strings.TrimSuffix(d, "/")+"/") {
					return nil, nil, fmt.Errorf("bind %s:%s is refused for the vesper runtime: it lies in the shared directory at %s (ADR 0011)", m.Source, m.Destination, d)
				}
			}
		case shareDests[path.Clean(m.Destination)]:
			if under := hiddenBy(spec, path.Clean(m.Destination)); under != "" {
				return nil, nil, fmt.Errorf("bind %s:%s is refused for the vesper runtime: the guest mounts %s over it (ADR 0011)", m.Source, m.Destination, under)
			}
		default:
			return nil, nil, fmt.Errorf("bind %s:%s is refused for the vesper runtime: only a bind from a shared macOS directory reaches its microVM (ADR 0011)", m.Source, m.Destination)
		}
	}
	return files, vols, nil
}

// WantsDockerAPI reports whether the task binds dockerd's socket, and so gets the read-only view of Docker's API
// (D-127): its microVM is launched with --docker-api.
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
}

// Covers lists the destinations of the anonymous volumes that lie in a share (Compose's `.:/app` with
// `/app/node_modules`). The guest binds the directory of the container's drive over each one after it mounts the
// shares (shares.CoversAnnotation): without that the share would show through, and writes meant for the volume
// would reach the Mac.
func Covers(spec *specs.Spec, shareDests map[string]bool) []string {
	var out []string
	for _, m := range spec.Mounts {
		if m.Type != "bind" && !hasOpt(m.Options, "bind") && !hasOpt(m.Options, "rbind") {
			continue
		}
		name, ok := volumes.FromSource(m.Source)
		if !ok || volumes.Named(name) || !dockerVolumeRe.MatchString(m.Source) {
			continue
		}
		dest := path.Clean(m.Destination)
		for d := range shareDests {
			if strings.HasPrefix(dest, strings.TrimSuffix(d, "/")+"/") {
				out = append(out, dest)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// hiddenBy names what the guest's runc mounts at or above dest after the shares are mounted: /proc, /sys, /dev and
// the spec's tmpfs mounts. A share there would be covered and its writes would land in the cover.
func hiddenBy(spec *specs.Spec, dest string) string {
	for _, top := range []string{"/proc", "/sys", "/dev"} {
		if dest == top || strings.HasPrefix(dest, top+"/") {
			return top
		}
	}
	for _, m := range spec.Mounts {
		d := path.Clean(m.Destination)
		if m.Type == "tmpfs" && (dest == d || strings.HasPrefix(dest, d+"/")) {
			return "a tmpfs at " + d
		}
	}
	return ""
}

func hasOpt(opts []string, want string) bool {
	for _, o := range opts {
		if o == want {
			return true
		}
	}
	return false
}

// GuestDockerConfig is the guest's runc spec for a Docker task: dockerd's process, hostname, kernel mounts,
// namespaces (without the user namespace; the network is the guest's own), masked and read-only paths and sysctls;
// its three files bound from sessionDir/files; resources as the guest applies them (ADR 0011 §4). annotations (the
// share list, shares.Annotation) are added as they are: the guest's vesper-console mounts the shares under the root
// before runc starts, so share binds are left out of the mounts here, like every other System VM bind.
func GuestDockerConfig(spec *specs.Spec, files map[string][]byte, resources *specs.LinuxResources, sessionDir string, annotations map[string]string) ([]byte, error) {
	process, err := GuestProcess(spec.Process)
	if err != nil {
		return nil, err
	}
	out := &specs.Spec{Version: specs.Version, Process: process, Root: &specs.Root{Path: "/newroot"}, Hostname: spec.Hostname}
	vols, err := DecodeVolumes(annotations[VolumesAnnotation])
	if err != nil {
		return nil, err
	}
	for _, m := range spec.Mounts {
		switch {
		case m.Type == "bind" || hasOpt(m.Options, "bind") || hasOpt(m.Options, "rbind"):
			base := filepath.Base(m.Source)
			if name, ok := volumes.FromSource(m.Source); ok {
				// A named volume: its drive, in the place dockerd gave the bind among the mounts.
				for _, v := range vols {
					if v.Name == name && v.Dest == path.Clean(m.Destination) {
						opts := []string{"nosuid", "nodev"}
						if v.ReadOnly {
							// The drive itself is read-only, so the journal cannot be replayed (noload).
							opts = append(opts, "ro", "noload")
						}
						out.Mounts = append(out.Mounts, specs.Mount{Destination: v.Dest, Type: "ext4", Source: v.Device, Options: opts})
					}
				}
			} else if dockerFileRe.MatchString(m.Source) {
				opts := []string{"rbind", "rprivate"}
				if hasOpt(m.Options, "ro") {
					opts = append(opts, "ro")
				}
				out.Mounts = append(out.Mounts, specs.Mount{Destination: m.Destination, Type: "bind", Source: filepath.Join(sessionDir, "files", base), Options: opts})
			} else if m.Destination == "/sbin/docker-init" {
				out.Mounts = append(out.Mounts, specs.Mount{Destination: m.Destination, Type: "bind", Source: GuestInit, Options: []string{"rbind", "ro"}})
			} else if dockersock.IsDockerd(m.Source) {
				// The read-only view of Docker's API (D-127): the guest's own listener, wherever the container asked
				// for dockerd's socket. "ro" on a socket's bind does not stop a connect, and nothing here needs it to.
				out.Mounts = append(out.Mounts, specs.Mount{Destination: m.Destination, Type: "bind", Source: dockersock.GuestSocket, Options: []string{"bind", "rprivate"}})
			}
		case m.Type == "sysfs":
			// sysfs belongs to a network namespace, and the task shares the guest's, where a second, read-only
			// sysfs is refused (EBUSY): the guest's /sys is bound read-only instead, as for a host-network container.
			out.Mounts = append(out.Mounts, specs.Mount{Destination: m.Destination, Type: "bind", Source: "/sys", Options: []string{"rbind", "ro", "nosuid", "nodev", "noexec"}})
		default: // proc, cgroup, devpts, mqueue, tmpfs (/dev, /dev/shm, --tmpfs): made by the guest's runc
			out.Mounts = append(out.Mounts, m)
		}
	}
	linux := &specs.Linux{Resources: resources}
	var netSysctls map[string]string
	if spec.Linux != nil {
		linux.MaskedPaths, linux.ReadonlyPaths = spec.Linux.MaskedPaths, spec.Linux.ReadonlyPaths
		linux.Seccomp = spec.Linux.Seccomp
		for k, v := range spec.Linux.Sysctl {
			if strings.HasPrefix(k, "net.") {
				if netSysctls == nil {
					netSysctls = map[string]string{}
				}
				netSysctls[k] = v
				continue
			}
			if linux.Sysctl == nil {
				linux.Sysctl = map[string]string{}
			}
			linux.Sysctl[k] = v
		}
		for _, ns := range spec.Linux.Namespaces {
			switch ns.Type {
			case specs.UserNamespace:
			case specs.NetworkNamespace:
				linux.Namespaces = append(linux.Namespaces, specs.LinuxNamespace{Type: specs.NetworkNamespace, Path: "/proc/1/ns/net"})
			default:
				linux.Namespaces = append(linux.Namespaces, specs.LinuxNamespace{Type: ns.Type})
			}
		}
	}
	out.Linux = linux
	if len(files) > 0 || len(netSysctls) > 0 || len(annotations) > 0 {
		out.Annotations = map[string]string{}
	}
	for k, v := range annotations {
		out.Annotations[k] = v
	}
	if len(files) > 0 {
		enc, err := json.Marshal(files)
		if err != nil {
			return nil, err
		}
		out.Annotations[FilesAnnotation] = string(enc)
	}
	if len(netSysctls) > 0 {
		enc, err := json.Marshal(netSysctls)
		if err != nil {
			return nil, err
		}
		out.Annotations[NetSysctlsAnnotation] = string(enc)
	}
	if strings.ContainsRune(out.Hostname, 0) {
		return nil, fmt.Errorf("hostname contains NUL")
	}
	return json.Marshal(out)
}
