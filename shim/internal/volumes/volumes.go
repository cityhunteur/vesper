// Package volumes names the drive that holds a Docker named volume for vesper containers (D-120, TD-108). A named
// volume of dockerd's local driver is a directory on the System VM; a vesper container cannot reach it, so the
// first vesper container that names the volume gets an ext4 image seeded from that directory, and from then on the
// image is the volume: the authorisation plugin keeps containers of the other runtimes off it. The image's name
// carries the volume directory's generation, so a volume removed and made again under the same name starts empty.
package volumes

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Dir holds the images; root-only, on the data disk beside the jails that link them.
const Dir = "/var/lib/vesper/state/microvm/volumes"

// Max is how many named volumes one container may have: each is a drive of its microVM.
const Max = 8

// Roots are dockerd's volume directories: under userns-remap /var/lib/docker/<uid>.<gid>/volumes. Tests point this
// and ImageDir elsewhere.
var Roots = func() []string {
	if roots, _ := filepath.Glob("/var/lib/docker/[0-9]*.[0-9]*/volumes"); len(roots) > 0 {
		return roots
	}
	return []string{"/var/lib/docker/volumes"}
}

// ImageDir is Dir, replaceable in tests.
var ImageDir = Dir

var (
	nameRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	anonRe   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sourceRe = regexp.MustCompile(`^/var/lib/docker/(?:[0-9]+\.[0-9]+/)?volumes/([^/]+)/_data$`)
)

// Anonymous reports whether name is shaped like the names dockerd gives an image's own volumes (64 hex digits).
// Such a volume is not shared: its directory in the container's drive stands in (ADR 0011 §4).
func Anonymous(name string) bool { return anonRe.MatchString(name) }

// Named reports whether name is a named volume a vesper container may have.
func Named(name string) bool { return nameRe.MatchString(name) && !Anonymous(name) }

// FromSource is the volume a bind source of dockerd's names, when the source is a volume's data directory.
func FromSource(src string) (string, bool) {
	m := sourceRe.FindStringSubmatch(src)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// Label is the ext4 label of name's image, which the guest checks before the workload starts: at most 16 bytes.
func Label(name string) string {
	sum := sha256.Sum256([]byte(name))
	return "vv" + hex.EncodeToString(sum[:7])
}

// volumeDir finds name's directory among dockerd's. ok is false when dockerd has no such volume.
func volumeDir(name string) (string, bool, error) {
	if !nameRe.MatchString(name) {
		return "", false, fmt.Errorf("%q is not a volume name", name)
	}
	for _, root := range Roots() {
		dir := filepath.Join(root, name)
		st, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		if !st.IsDir() {
			return "", false, fmt.Errorf("%s is not a directory", dir)
		}
		return dir, true, nil
	}
	return "", false, nil
}

// ImagePath is where the image of name's present generation is, or would be. ok is false when dockerd has no
// volume of that name.
func ImagePath(name string) (image string, ok bool, err error) {
	dir, ok, err := volumeDir(name)
	if err != nil || !ok {
		return "", false, err
	}
	gen, err := generation(dir)
	if err != nil {
		return "", false, err
	}
	return filepath.Join(ImageDir, name+"@"+gen+".ext4"), true, nil
}

// Owned reports whether name is a vesper volume: an image of its present generation exists. A volume dockerd does
// not have is not owned. An error means it could not be decided, and a caller that guards a boundary refuses.
func Owned(name string) (bool, error) {
	image, ok, err := ImagePath(name)
	if err != nil || !ok {
		return false, err
	}
	if _, err := os.Lstat(image); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// PreservedDir holds earlier-generation volume images whose volume directory still exists in dockerd (REL-01,
// TD-108). Moving a mismatched image here instead of unlinking it prevents silent data loss if dockerd's volume
// root is copied or restored with new inodes, while still letting a recreated volume start clean.
func PreservedDir() string { return filepath.Join(ImageDir, ".preserved") }

// Sweep removes each image whose volume dockerd no longer has, unless a jail still links it. When dockerd still
// has a volume of that name with a different generation (for example after a file-level copy or restore of dockerd's
// root), the earlier image is preserved in PreservedDir() instead of unlinked (REL-01, TD-108). Sweep does nothing
// when no volume directory of dockerd's can be read: an image moves or goes only on evidence (as drives do).
func Sweep() (removed int, preserved []string) {
	readable := false
	for _, root := range Roots() {
		if _, err := os.ReadDir(root); err == nil {
			readable = true
		}
	}
	entries, err := os.ReadDir(ImageDir)
	if !readable || err != nil {
		return 0, nil
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		base, isImage := strings.CutSuffix(e.Name(), ".ext4")
		name, _, hasGen := strings.Cut(base, "@")
		if !isImage || !hasGen {
			continue
		}
		path := filepath.Join(ImageDir, e.Name())
		want, ok, err := ImagePath(name)
		if err != nil || (ok && want == path) {
			continue
		}
		if n, err := links(path); err != nil || n != 1 {
			continue
		}
		if ok {
			// Volume directory still exists under a new generation: preserve rather than unlink.
			pdir := PreservedDir()
			if os.MkdirAll(pdir, 0o700) != nil {
				continue
			}
			dst := filepath.Join(pdir, e.Name())
			for i := 1; ; i++ {
				if _, stErr := os.Lstat(dst); os.IsNotExist(stErr) {
					break
				}
				dst = filepath.Join(pdir, fmt.Sprintf("%s.%d.ext4", base, i))
			}
			if os.Rename(path, dst) == nil {
				preserved = append(preserved, dst)
			}
			continue
		}
		if os.Remove(path) == nil {
			removed++
		}
	}
	return removed, preserved
}
