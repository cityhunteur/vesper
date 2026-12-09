package bundle

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

const cid = "1915acf2fb8f4b5c4a82357ce17b202ef7c58af7b19db4dee80c61a7b679a710"

// dockerSpec is shaped like the spec dockerd gave containerd in the B1 spike (run/B1/spec.txt).
func dockerSpec() *specs.Spec {
	rec := "/var/lib/docker/100000.100000/containers/" + cid + "/"
	return &specs.Spec{
		Version:  "1.2.1",
		Hostname: "1915acf2fb8f",
		Root:     &specs.Root{Path: "/var/lib/docker/100000.100000/overlay2/9bf742b076ce/merged"},
		Process:  &specs.Process{Args: []string{"sleep", "3600"}, Cwd: "/", User: specs.User{UID: 0, GID: 0, AdditionalGids: []uint32{0, 1, 2}}, OOMScoreAdj: new(int)},
		Mounts: []specs.Mount{
			{Destination: "/proc", Type: "proc", Source: "proc"},
			{Destination: "/dev", Type: "tmpfs", Source: "tmpfs", Options: []string{"nosuid", "mode=755", "size=65536k"}},
			{Destination: "/dev/shm", Type: "tmpfs", Source: "shm", Options: []string{"size=67108864"}},
			{Destination: "/sys", Type: "sysfs", Source: "sysfs", Options: []string{"ro"}},
			{Destination: "/etc/resolv.conf", Type: "bind", Source: rec + "resolv.conf", Options: []string{"rbind", "rprivate"}},
			{Destination: "/etc/hostname", Type: "bind", Source: rec + "hostname", Options: []string{"rbind", "rprivate"}},
			{Destination: "/etc/hosts", Type: "bind", Source: rec + "hosts", Options: []string{"rbind", "rprivate"}},
		},
		Linux: &specs.Linux{
			Namespaces:    []specs.LinuxNamespace{{Type: "mount"}, {Type: "network"}, {Type: "uts"}, {Type: "pid"}, {Type: "ipc"}, {Type: "user"}, {Type: "cgroup"}},
			UIDMappings:   []specs.LinuxIDMapping{{ContainerID: 0, HostID: 100000, Size: 65536}},
			Sysctl:        map[string]string{"net.ipv4.ip_unprivileged_port_start": "0"},
			MaskedPaths:   []string{"/proc/kcore"},
			ReadonlyPaths: []string{"/proc/sys"},
			Resources:     &specs.LinuxResources{Devices: []specs.LinuxDeviceCgroup{{Allow: false, Access: "rwm"}}},
		},
	}
}

func TestDockerRootAndFiles(t *testing.T) {
	s := dockerSpec()
	if root, ok := DockerRoot(s); !ok || !strings.HasSuffix(root, "/merged") {
		t.Fatalf("DockerRoot = %q %v", root, ok)
	}
	if _, ok := DockerRoot(&specs.Spec{Root: &specs.Root{Path: "rootfs"}}); ok {
		t.Error("a ctr bundle was taken for dockerd's")
	}
	files, _, err := CheckDocker(s, cid, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("files = %v", files)
	}
}

func TestCheckDockerRefusals(t *testing.T) {
	cases := map[string]func(*specs.Spec){
		"read-only root":   func(s *specs.Spec) { s.Root.Readonly = true },
		"a hook":           func(s *specs.Spec) { s.Hooks = &specs.Hooks{Prestart: []specs.Hook{{Path: "/x"}}} },
		"a device":         func(s *specs.Spec) { s.Linux.Devices = []specs.LinuxDevice{{Path: "/dev/kvm"}} },
		"a namespace path": func(s *specs.Spec) { s.Linux.Namespaces[1].Path = "/proc/1/ns/net" },
		"a host bind": func(s *specs.Spec) {
			s.Mounts = append(s.Mounts, specs.Mount{Destination: "/x", Type: "bind", Source: "/etc"})
		},
		"another container's file": func(s *specs.Spec) {
			s.Mounts[4].Source = strings.Replace(s.Mounts[4].Source, cid, strings.Repeat("a", 64), 1)
		},
	}
	for name, change := range cases {
		s := dockerSpec()
		change(s)
		if _, _, err := CheckDocker(s, cid, nil); err == nil {
			t.Errorf("%s allowed", name)
		} else if !strings.Contains(err.Error(), "ADR 0011") {
			t.Errorf("%s: %v does not name ADR 0011", name, err)
		}
	}
	s := dockerSpec()
	s.Mounts = append(s.Mounts,
		specs.Mount{Destination: "/data", Type: "bind", Source: "/var/lib/docker/100000.100000/volumes/abc/_data"},
		specs.Mount{Destination: "/sbin/docker-init", Type: "bind", Source: "/usr/bin/docker-init"})
	if _, _, err := CheckDocker(s, cid, nil); err != nil {
		t.Errorf("an anonymous volume and --init refused: %v", err)
	}
}

func TestGuestDockerConfig(t *testing.T) {
	s := dockerSpec()
	s.Process.NoNewPrivileges = true
	s.Process.Capabilities = &specs.LinuxCapabilities{Bounding: []string{"CAP_NET_BIND_SERVICE"}, Effective: []string{"CAP_NET_BIND_SERVICE"}}
	s.Linux.Seccomp = &specs.LinuxSeccomp{DefaultAction: specs.ActErrno}
	s.Mounts = append(s.Mounts, specs.Mount{Destination: "/sbin/docker-init", Type: "bind", Source: "/usr/bin/docker-init"},
		specs.Mount{Destination: "/data", Type: "bind", Source: "/var/lib/docker/100000.100000/volumes/abc/_data"})
	raw, err := GuestDockerConfig(s, map[string][]byte{"hosts": []byte("127.0.0.1 localhost\n")}, nil, "/run/sessions/p1028", map[string]string{"io.vesper.shares": "[]"})
	if err != nil {
		t.Fatal(err)
	}
	var g specs.Spec
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if !g.Process.NoNewPrivileges || len(g.Process.Capabilities.Effective) != 1 || g.Process.Capabilities.Effective[0] != "CAP_NET_BIND_SERVICE" {
		t.Errorf("guest docker process security posture not preserved: %+v", g.Process)
	}
	if g.Linux.Seccomp == nil || g.Linux.Seccomp.DefaultAction != specs.ActErrno {
		t.Errorf("guest docker seccomp profile not preserved: %+v", g.Linux.Seccomp)
	}
	if g.Annotations["io.vesper.shares"] != "[]" {
		t.Errorf("the share list annotation is missing: %v", g.Annotations)
	}
	if g.Root.Path != "/newroot" || g.Hostname != "1915acf2fb8f" {
		t.Errorf("root %q hostname %q", g.Root.Path, g.Hostname)
	}
	for _, ns := range g.Linux.Namespaces {
		if ns.Type == specs.UserNamespace {
			t.Error("the guest spec keeps a user namespace")
		}
		if ns.Type == specs.NetworkNamespace && ns.Path != "/proc/1/ns/net" {
			t.Errorf("network namespace %q", ns.Path)
		}
	}
	if len(g.Linux.UIDMappings) != 0 || g.Linux.Sysctl["net.ipv4.ip_unprivileged_port_start"] != "" || len(g.Linux.MaskedPaths) != 1 ||
		!strings.Contains(g.Annotations[NetSysctlsAnnotation], "ip_unprivileged_port_start") {
		t.Errorf("linux = %+v", g.Linux)
	}
	binds := map[string]string{}
	for _, m := range g.Mounts {
		if m.Type == "bind" {
			binds[m.Destination] = m.Source
		}
	}
	want := map[string]string{"/etc/resolv.conf": "/run/sessions/p1028/files/resolv.conf", "/etc/hostname": "/run/sessions/p1028/files/hostname",
		"/etc/hosts": "/run/sessions/p1028/files/hosts", "/sbin/docker-init": GuestInit}
	for d, src := range want {
		if binds[d] != src {
			t.Errorf("bind %s = %q, want %q", d, binds[d], src)
		}
	}
	if binds["/sys"] != "/sys" {
		t.Errorf("/sys = %q, want a bind of the guest's /sys", binds["/sys"])
	}
	if _, ok := binds["/data"]; ok {
		t.Error("a volume bind reached the guest")
	}
	if !strings.Contains(g.Annotations[FilesAnnotation], `"hosts"`) {
		t.Errorf("annotation = %q", g.Annotations[FilesAnnotation])
	}
}

// ADR 0011 slice 4: a bind the share plan maps is allowed, unless the guest's runc would mount over it.
func TestCheckDockerShareBinds(t *testing.T) {
	share := specs.Mount{Destination: "/src", Type: "bind", Source: "/Users/me/src"}
	s := dockerSpec()
	s.Mounts = append(s.Mounts, share)
	if _, _, err := CheckDocker(s, cid, map[string]bool{"/src": true}); err != nil {
		t.Errorf("a share bind refused: %v", err)
	}
	if _, _, err := CheckDocker(s, cid, nil); err == nil || !strings.Contains(err.Error(), "shared macOS directory") {
		t.Errorf("a bind outside the plan: %v", err)
	}
	for _, dest := range []string{"/dev/x", "/proc/y", "/sys", "/run/z"} {
		s := dockerSpec()
		s.Mounts = append(s.Mounts, specs.Mount{Destination: "/run", Type: "tmpfs", Source: "tmpfs"},
			specs.Mount{Destination: dest, Type: "bind", Source: "/Users/me/src"})
		if _, _, err := CheckDocker(s, cid, map[string]bool{dest: true}); err == nil || !strings.Contains(err.Error(), "mounts") {
			t.Errorf("a share at %s under a guest mount: %v", dest, err)
		}
	}
}

func TestNamedVolumes(t *testing.T) {
	anon := "/var/lib/docker/100000.100000/volumes/" + strings.Repeat("0a", 32) + "/_data"
	s := dockerSpec()
	s.Mounts = append(s.Mounts,
		specs.Mount{Destination: "/var/lib/db/", Type: "bind", Source: "/var/lib/docker/100000.100000/volumes/proj_db/_data", Options: []string{"rbind"}},
		specs.Mount{Destination: "/conf", Type: "bind", Source: "/var/lib/docker/100000.100000/volumes/conf/_data", Options: []string{"rbind", "ro"}},
		specs.Mount{Destination: "/anon", Type: "bind", Source: anon, Options: []string{"rbind"}})
	_, vols, err := CheckDocker(s, cid, nil)
	if err != nil || len(vols) != 2 || vols[0].Name != "proj_db" || vols[0].Dest != "/var/lib/db" || vols[0].ReadOnly || !vols[1].ReadOnly {
		t.Fatalf("CheckDocker = %+v, %v", vols, err)
	}
	enc, err := EncodeVolumes(vols)
	if err != nil || vols[0].Device != "/dev/vdb" || vols[1].Device != "/dev/vdc" || len(vols[0].Label) != 16 {
		t.Fatalf("EncodeVolumes = %s, %v", enc, err)
	}
	raw, err := GuestDockerConfig(s, nil, nil, "/run/sessions/p1028", map[string]string{VolumesAnnotation: enc})
	if err != nil {
		t.Fatal(err)
	}
	var out specs.Spec
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range out.Mounts {
		if m.Type == "ext4" {
			got = append(got, m.Source+" "+m.Destination+" "+strings.Join(m.Options, ","))
		}
		if m.Destination == "/anon" {
			t.Error("the anonymous volume got a mount")
		}
	}
	if strings.Join(got, "; ") != "/dev/vdb /var/lib/db nosuid,nodev; /dev/vdc /conf nosuid,nodev,ro,noload" {
		t.Errorf("guest mounts = %q", got)
	}
	if back, err := DecodeVolumes(out.Annotations[VolumesAnnotation]); err != nil || len(back) != 2 || back[1].Label != vols[1].Label {
		t.Errorf("the annotation did not reach the guest config: %+v, %v", back, err)
	}
	// Refused: a share under a volume, a volume the guest covers, a volume twice, too many.
	if _, _, err := CheckDocker(s, cid, map[string]bool{"/var/lib/db/sub": true}); err == nil || !strings.Contains(err.Error(), "mounts over it") {
		t.Errorf("a share under a volume: %v", err)
	}
	for name, m := range map[string]specs.Mount{
		"covered": {Destination: "/dev/shm/v", Type: "bind", Source: "/var/lib/docker/volumes/v/_data"},
		"twice":   {Destination: "/again", Type: "bind", Source: "/var/lib/docker/100000.100000/volumes/proj_db/_data"},
	} {
		s2 := dockerSpec()
		s2.Mounts = append(s2.Mounts, s.Mounts[len(s.Mounts)-3], m)
		if _, _, err := CheckDocker(s2, cid, nil); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	s3 := dockerSpec()
	for i := 0; i < 9; i++ {
		s3.Mounts = append(s3.Mounts, specs.Mount{Destination: fmt.Sprintf("/v%d", i), Type: "bind", Source: fmt.Sprintf("/var/lib/docker/volumes/v%d/_data", i)})
	}
	if _, _, err := CheckDocker(s3, cid, nil); err == nil || !strings.Contains(err.Error(), "at most 8") {
		t.Errorf("nine volumes: %v", err)
	}
}

// An anonymous volume in a share is a cover; one elsewhere is not; a read-only one is refused (council SEC-02).
func TestCovers(t *testing.T) {
	anon := func(n string) string {
		return "/var/lib/docker/100000.100000/volumes/" + strings.Repeat(n, 32) + "/_data"
	}
	s := dockerSpec()
	s.Mounts = append(s.Mounts,
		specs.Mount{Destination: "/app", Type: "bind", Source: "/Users/me/app"},
		specs.Mount{Destination: "/app/node_modules/", Type: "bind", Source: anon("0a"), Options: []string{"rbind"}},
		specs.Mount{Destination: "/application/cache", Type: "bind", Source: anon("0b"), Options: []string{"rbind"}},
		specs.Mount{Destination: "/app/data", Type: "bind", Source: "/var/lib/docker/100000.100000/volumes/proj_db/_data", Options: []string{"rbind"}})
	got := Covers(s, map[string]bool{"/app": true})
	if len(got) != 1 || got[0] != "/app/node_modules" {
		t.Errorf("covers = %v, want [/app/node_modules]", got)
	}
	if got := Covers(s, nil); len(got) != 0 {
		t.Errorf("covers without shares = %v", got)
	}
	ro := dockerSpec()
	ro.Mounts = append(ro.Mounts, specs.Mount{Destination: "/cache", Type: "bind", Source: anon("0c"), Options: []string{"rbind", "ro"}})
	if _, _, err := CheckDocker(ro, cid, nil); err == nil || !strings.Contains(err.Error(), "read-only anonymous volume") {
		t.Errorf("a read-only anonymous volume: %v", err)
	}
}
