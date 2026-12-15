package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cityhunteur/vesper/shim/internal/bundle"
)

var volumeDevice = regexp.MustCompile(`^/dev/vd[b-i]$`)

// checkVolumes checks the drives of the session's named volumes (bundle.VolumesAnnotation): each device is there and
// holds an ext4 file system with the label the config names. The task's runc then mounts them. A drive that is not
// the volume named must never be mounted in its place, so every doubt is an error (D-120).
func checkVolumes(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return fmt.Errorf("volumes: read config: %w", err)
	}
	var spec struct{ Annotations map[string]string }
	if err := json.Unmarshal(raw, &spec); err != nil {
		return fmt.Errorf("volumes: parse config: %w", err)
	}
	vols, err := bundle.DecodeVolumes(spec.Annotations[bundle.VolumesAnnotation])
	if err != nil {
		return fmt.Errorf("volumes: %w", err)
	}
	for _, v := range vols {
		if !volumeDevice.MatchString(v.Device) || v.Label == "" {
			return fmt.Errorf("volumes: %s has no proper device or label in the config", v.Name)
		}
		var label string
		var dirty bool
		// The kernel may still be finding a further drive when the session starts.
		for end := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if label, dirty, err = ext4Label(v.Device); err == nil || time.Now().After(end) {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("volumes: the drive of %s (%s): %w", v.Name, v.Device, err)
		}
		if !volumeMountAllowed(true, label == v.Label, v.ReadOnly, dirty) {
			if label != v.Label {
				return fmt.Errorf("volumes: the drive at %s is not the volume %s (label %q, want %q)", v.Device, v.Name, label, v.Label)
			}
			// A read-only volume is a read-only drive, on which the journal cannot be replayed: after an unclean stop of
			// a writer the files may be stale, so the start is refused and not served without the journal.
			return fmt.Errorf("volumes: the volume %s was not unmounted cleanly and cannot be mounted read-only; start a container that mounts it read-write once, then try again", v.Name)
		}
	}
	return nil
}

// ext4Label reads the volume label from the superblock of the ext4 file system on path, and whether its journal
// needs recovery (the incompatible-feature bit 0x4).
func ext4Label(path string) (label string, needsRecovery bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	sb := make([]byte, 1024)
	if _, err := f.ReadAt(sb, 1024); err != nil {
		return "", false, fmt.Errorf("read the superblock: %w", err)
	}
	magicOK, dirty := ext4SuperblockCheck(sb[0x38], sb[0x39], sb[0x60])
	if !magicOK {
		return "", false, fmt.Errorf("no ext4 file system")
	}
	name := sb[0x78 : 0x78+16]
	if i := bytes.IndexByte(name, 0); i >= 0 {
		name = name[:i]
	}
	return string(name), dirty, nil
}

// volumeSyncFD holds an open directory fd on a mounted read-write named-volume ext4 filesystem (COR-02, REL-03,
// TD-108). Mounting the volume before runc starts keeps its ext4 superblock alive across runc's mount-namespace
// teardown and samples sb->s_wb_err before any workload write; unix.Syncfs after runc exits then flushes dirty
// ext4 inodes and the journal and returns any writeback error before EXIT is emitted.
type volumeSyncFD struct {
	name       string
	device     string
	mountPoint string
	fd         int
}

type volumeSyncOps struct {
	mount   func(source, target, fstype string, flags uintptr, data string) error
	openDir func(path string) (int, error)
	syncfs  func(fd int) error
	closeFD func(fd int) error
	unmount func(target string, flags int) error
}

var defaultVolumeSyncOps = volumeSyncOps{
	mount: unix.Mount,
	openDir: func(p string) (int, error) {
		return unix.Open(p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	},
	syncfs:  unix.Syncfs,
	closeFD: unix.Close,
	unmount: unix.Unmount,
}

func openVolumeSyncFDs(dir string) ([]volumeSyncFD, error) {
	return openVolumeSyncFDsWith(dir, defaultVolumeSyncOps)
}

func openVolumeSyncFDsWith(dir string, ops volumeSyncOps) ([]volumeSyncFD, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil, fmt.Errorf("volumes: read config: %w", err)
	}
	var spec struct{ Annotations map[string]string }
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("volumes: parse config: %w", err)
	}
	vols, err := bundle.DecodeVolumes(spec.Annotations[bundle.VolumesAnnotation])
	if err != nil {
		return nil, fmt.Errorf("volumes: %w", err)
	}
	var fds []volumeSyncFD
	seen := make(map[string]bool)
	for _, v := range vols {
		if v.ReadOnly || seen[v.Device] {
			continue
		}
		seen[v.Device] = true
		mp := filepath.Join(dir, "volsync", filepath.Base(v.Device))
		if err := os.MkdirAll(mp, 0o700); err != nil {
			closeVolumeSyncFDsWith(fds, ops)
			return nil, fmt.Errorf("volumes: mkdir sync mount for %s (%s): %w", v.Name, v.Device, err)
		}
		if err := ops.mount(v.Device, mp, "ext4", unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
			_ = os.Remove(mp)
			closeVolumeSyncFDsWith(fds, ops)
			return nil, fmt.Errorf("volumes: mount %s (%s) for sync: %w", v.Name, v.Device, err)
		}
		fd, err := ops.openDir(mp)
		if err != nil {
			_ = ops.unmount(mp, 0)
			_ = os.Remove(mp)
			closeVolumeSyncFDsWith(fds, ops)
			return nil, fmt.Errorf("volumes: open mounted %s (%s) for sync: %w", v.Name, v.Device, err)
		}
		fds = append(fds, volumeSyncFD{name: v.Name, device: v.Device, mountPoint: mp, fd: fd})
	}
	return fds, nil
}

func closeVolumeSyncFDs(fds []volumeSyncFD) {
	closeVolumeSyncFDsWith(fds, defaultVolumeSyncOps)
}

func closeVolumeSyncFDsWith(fds []volumeSyncFD, ops volumeSyncOps) {
	for _, vf := range fds {
		if vf.fd >= 0 {
			_ = ops.closeFD(vf.fd)
		}
		if vf.mountPoint != "" {
			_ = ops.unmount(vf.mountPoint, 0)
			_ = os.Remove(vf.mountPoint)
		}
	}
}

func syncVolumeFDs(fds []volumeSyncFD) error {
	return syncVolumeFDsWith(fds, defaultVolumeSyncOps)
}

func syncVolumeFDsWith(fds []volumeSyncFD, ops volumeSyncOps) error {
	var firstErr error
	for _, vf := range fds {
		serr := ops.syncfs(vf.fd)
		_ = ops.closeFD(vf.fd)
		var uerr error
		if vf.mountPoint != "" {
			uerr = ops.unmount(vf.mountPoint, 0)
			_ = os.Remove(vf.mountPoint)
		}
		if serr != nil && firstErr == nil {
			firstErr = fmt.Errorf("sync volume %s (%s): %w", vf.name, vf.device, serr)
		} else if uerr != nil && firstErr == nil {
			firstErr = fmt.Errorf("unmount volume %s (%s): %w", vf.name, vf.device, uerr)
		}
	}
	return firstErr
}
