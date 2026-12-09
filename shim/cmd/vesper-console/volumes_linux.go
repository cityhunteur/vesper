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
		if label != v.Label {
			return fmt.Errorf("volumes: the drive at %s is not the volume %s (label %q, want %q)", v.Device, v.Name, label, v.Label)
		}
		// A read-only volume is a read-only drive, on which the journal cannot be replayed: after an unclean stop of
		// a writer the files may be stale, so the start is refused and not served without the journal.
		if v.ReadOnly && dirty {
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
	if sb[0x38] != 0x53 || sb[0x39] != 0xEF {
		return "", false, fmt.Errorf("no ext4 file system")
	}
	name := sb[0x78 : 0x78+16]
	if i := bytes.IndexByte(name, 0); i >= 0 {
		name = name[:i]
	}
	return string(name), sb[0x60]&0x4 != 0, nil
}

// volumeSyncFD holds a read-only fd on a read-write named-volume block device opened before runc starts. Keeping
// the fd open across the container's lifetime samples Linux errseq_t before any write occurs, so unix.Fsync after
// runc exits surfaces ext4/virtio-blk writeback errors (REL-03, TD-108).
type volumeSyncFD struct {
	name   string
	device string
	fd     int
}

func openVolumeSyncFDs(dir string) ([]volumeSyncFD, error) {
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
	for _, v := range vols {
		if v.ReadOnly {
			continue
		}
		fd, err := unix.Open(v.Device, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			closeVolumeSyncFDs(fds)
			return nil, fmt.Errorf("volumes: open %s (%s) for sync: %w", v.Name, v.Device, err)
		}
		fds = append(fds, volumeSyncFD{name: v.Name, device: v.Device, fd: fd})
	}
	return fds, nil
}

func closeVolumeSyncFDs(fds []volumeSyncFD) {
	for _, vf := range fds {
		_ = unix.Close(vf.fd)
	}
}

func syncVolumeFDs(fds []volumeSyncFD) error {
	var firstErr error
	for _, vf := range fds {
		err := unix.Fsync(vf.fd)
		_ = unix.Close(vf.fd)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("sync volume %s (%s): %w", vf.name, vf.device, err)
		}
	}
	return firstErr
}
