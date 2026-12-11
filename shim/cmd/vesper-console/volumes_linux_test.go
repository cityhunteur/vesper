package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func superblock(t *testing.T, label string, magic bool) string {
	t.Helper()
	img := make([]byte, 4096)
	if magic {
		img[1024+0x38], img[1024+0x39] = 0x53, 0xEF
	}
	copy(img[1024+0x78:], label)
	p := filepath.Join(t.TempDir(), "img")
	if err := os.WriteFile(p, img, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExt4Label(t *testing.T) {
	if l, dirty, err := ext4Label(superblock(t, "vv0123456789abcd", true)); err != nil || l != "vv0123456789abcd" || dirty {
		t.Errorf("a full label: %q, %v", l, err)
	}
	if l, _, err := ext4Label(superblock(t, "short", true)); err != nil || l != "short" {
		t.Errorf("a short label: %q, %v", l, err)
	}
	p := superblock(t, "x", true)
	raw, _ := os.ReadFile(p)
	raw[1024+0x60] |= 0x4
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, dirty, err := ext4Label(p); err != nil || !dirty {
		t.Errorf("a journal that needs recovery: dirty=%v, %v", dirty, err)
	}
	if _, _, err := ext4Label(superblock(t, "x", false)); err == nil {
		t.Error("no magic was accepted")
	}
	if _, _, err := ext4Label(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("a missing device was accepted")
	}
}

func TestCheckVolumesRefusesABadConfig(t *testing.T) {
	for name, ann := range map[string]string{
		"a device outside the range": `[{"name":"db","dest":"/d","device":"/dev/vda","label":"vvx"}]`,
		"a path as the device":       `[{"name":"db","dest":"/d","device":"/tmp/x","label":"vvx"}]`,
		"no label":                   `[{"name":"db","dest":"/d","device":"/dev/vdb","label":""}]`,
		"not JSON":                   `[`,
	} {
		dir := t.TempDir()
		cfg := `{"annotations":{"io.vesper.volumes":` + strconvQuote(ann) + `}}`
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkVolumes(dir); err == nil || !strings.HasPrefix(err.Error(), "volumes:") {
			t.Errorf("%s: %v", name, err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkVolumes(dir); err != nil {
		t.Errorf("no volumes: %v", err)
	}
}

func strconvQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func TestVolumeSyncFDs(t *testing.T) {
	dir := t.TempDir()
	// Duplicate RW device entry plus an RO entry: mount/open/syncfs/unmount must run once for /dev/vdb and skip /dev/vdc.
	ann := `[{"name":"rwvol","dest":"/rw1","device":"/dev/vdb","label":"vv1","ro":false},{"name":"rwvol","dest":"/rw2","device":"/dev/vdb","label":"vv1","ro":false},{"name":"rovol","dest":"/ro","device":"/dev/vdc","label":"vv2","ro":true}]`
	cfg := `{"annotations":{"io.vesper.volumes":` + strconvQuote(ann) + `}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	var mounted, synced, unmounted []string
	ops := volumeSyncOps{
		mount: func(source, target, fstype string, flags uintptr, data string) error {
			if fstype != "ext4" || flags != unix.MS_NOSUID|unix.MS_NODEV {
				t.Errorf("unexpected mount args: fstype=%q flags=%#x", fstype, flags)
			}
			mounted = append(mounted, source+"->"+target)
			return nil
		},
		openDir: func(p string) (int, error) {
			return unix.Open(p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		},
		syncfs: func(fd int) error {
			if err := unix.Syncfs(fd); err != nil {
				return err
			}
			synced = append(synced, "ok")
			return nil
		},
		closeFD: unix.Close,
		unmount: func(target string, flags int) error {
			unmounted = append(unmounted, target)
			return nil
		},
	}
	fds, err := openVolumeSyncFDsWith(dir, ops)
	if err != nil {
		t.Fatalf("openVolumeSyncFDsWith: %v", err)
	}
	if len(fds) != 1 || fds[0].name != "rwvol" || len(mounted) != 1 {
		t.Fatalf("got fds=%+v mounted=%v, want 1 unique rw volume", fds, mounted)
	}
	if err := syncVolumeFDsWith(fds, ops); err != nil {
		t.Fatalf("syncVolumeFDsWith on mounted dir fd: %v", err)
	}
	if len(synced) != 1 || len(unmounted) != 1 {
		t.Fatalf("expected 1 syncfs and 1 unmount, got synced=%v unmounted=%v", synced, unmounted)
	}

	// Writeback error from Syncfs must surface explicitly naming the volume and device (COR-02, REL-03).
	failSyncOps := ops
	failSyncOps.syncfs = func(int) error { return unix.EIO }
	failSyncOps.closeFD = func(int) error { return nil }
	err = syncVolumeFDsWith([]volumeSyncFD{{name: "db", device: "/dev/vdb", mountPoint: filepath.Join(dir, "m1"), fd: 42}}, failSyncOps)
	if err == nil || !strings.Contains(err.Error(), "sync volume db (/dev/vdb)") {
		t.Fatalf("expected sync error naming volume and device, got %v", err)
	}

	// Unmount error after Syncfs must also surface explicitly.
	failUnmountOps := ops
	failUnmountOps.syncfs = func(int) error { return nil }
	failUnmountOps.closeFD = func(int) error { return nil }
	failUnmountOps.unmount = func(string, int) error { return errors.New("busy") }
	err = syncVolumeFDsWith([]volumeSyncFD{{name: "db", device: "/dev/vdb", mountPoint: filepath.Join(dir, "m2"), fd: 42}}, failUnmountOps)
	if err == nil || !strings.Contains(err.Error(), "unmount volume db (/dev/vdb)") {
		t.Fatalf("expected unmount error naming volume and device, got %v", err)
	}
}
