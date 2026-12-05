//go:build linux

package backend

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"
)

const (
	driveCacheMaxEntries  = 8
	driveCacheMaxBytes    = 512 << 20 // 512 MiB of actual allocated disk blocks
	maxInitLayerEntries   = 64
	maxInitLayerFileBytes = 64 << 10
)

func driveCacheDir() string { return filepath.Join(DriveDir, ".cache") }

// dockerLowerKey returns a deterministic cache key when root is a Docker overlay2
// mount whose upperdir is completely empty (so the container rootfs equals the
// immutable image lowerdir stack plus Docker's tiny per-container -init/diff layer
// hashed by exact contents). Returns ("", false) whenever anything is non-standard
// or upperdir is non-empty.
func dockerLowerKey(root string, uids, gids []specs.LinuxIDMapping) (string, bool) {
	lower, upper, ok := overlayDirsForMount("/proc/self/mountinfo", root)
	if !ok || lower == "" || upper == "" {
		return "", false
	}
	if !strings.HasPrefix(upper, "/var/lib/docker/") {
		return "", false
	}
	entries, err := os.ReadDir(upper)
	if err != nil || len(entries) != 0 {
		return "", false
	}
	// Docker mounts overlay2 with relative lowerdir entries ("l/<short>") relative to
	// the overlay2 root, which is filepath.Dir(filepath.Dir(upper)) (upper = <root>/<id>/diff).
	overlayRoot := filepath.Dir(filepath.Dir(upper))

	h := sha256.New()
	fmt.Fprintf(h, "v2\x00allow=%d\x00", DriveAllowanceKiB)
	for _, rawDir := range strings.Split(lower, ":") {
		if rawDir == "" {
			return "", false
		}
		full := rawDir
		if !filepath.IsAbs(full) {
			full = filepath.Join(overlayRoot, full)
		}
		resolved, err := filepath.EvalSymlinks(full)
		if err != nil || !strings.HasPrefix(resolved, "/var/lib/docker/") {
			return "", false
		}
		if strings.HasSuffix(resolved, "-init/diff") {
			// Docker gives every container its own <id>-init/diff containing standard
			// mountpoint stubs (/.dockerenv, /etc/hosts, etc.). Hash its exact contents
			// so identical init layers share the lower-layer cache safely.
			if err := hashSmallDir(h, resolved); err != nil {
				return "", false
			}
		} else {
			fmt.Fprintf(h, "layer=%s\x00", resolved)
		}
	}
	for _, m := range uids {
		fmt.Fprintf(h, "u:%d:%d:%d;", m.ContainerID, m.HostID, m.Size)
	}
	h.Write([]byte{0})
	for _, m := range gids {
		fmt.Fprintf(h, "g:%d:%d:%d;", m.ContainerID, m.HostID, m.Size)
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// hashSmallDir hashes a small directory tree's exact structure, ownership, modes,
// symlink targets, and file bytes. Returns an error if the tree exceeds bounds.
func hashSmallDir(h io.Writer, root string) error {
	var paths []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if len(paths) >= maxInitLayerEntries {
			return fmt.Errorf("init layer exceeds %d entries", maxInitLayerEntries)
		}
		paths = append(paths, p)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(paths)
	fmt.Fprintf(h, "init_entries=%d\x00", len(paths))
	var totalFileBytes int64
	for _, p := range paths {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil {
			return err
		}
		// Hash all extended attributes (e.g. trusted.overlay.opaque, security.capability)
		// so differing xattrs never collide in the lower-layer cache (SEC-04).
		if err := hashEntryXattrs(h, p); err != nil {
			return err
		}
		fmt.Fprintf(h, "e=%s:%o:%d:%d:%d:%d\x00", rel, st.Mode, st.Uid, st.Gid, st.Rdev, st.Size)
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFLNK:
			tgt, err := os.Readlink(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "lnk=%s\x00", tgt)
		case unix.S_IFREG:
			if st.Size > 0 {
				totalFileBytes += st.Size
				if totalFileBytes > maxInitLayerFileBytes {
					return fmt.Errorf("init layer files exceed %d bytes", maxInitLayerFileBytes)
				}
				fd, oerr := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
				if oerr != nil {
					return oerr
				}
				f := os.NewFile(uintptr(fd), p)
				data, rerr := io.ReadAll(io.LimitReader(f, maxInitLayerFileBytes+1))
				f.Close()
				if rerr != nil {
					return rerr
				}
				if int64(len(data)) > maxInitLayerFileBytes {
					return fmt.Errorf("init layer file %s grew past bound", rel)
				}
				sum := sha256.Sum256(data)
				fmt.Fprintf(h, "sha=%x\x00", sum)
			}
		case unix.S_IFDIR:
			// Already covered by mode/uid/gid above.
		default:
			// Special node (e.g. char/fifo/whiteout): Rdev and Mode covered above.
		}
	}
	return nil
}

func hashEntryXattrs(h io.Writer, path string) error {
	sz, err := unix.Llistxattr(path, nil)
	if err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENODATA) {
			return nil
		}
		return err
	}
	if sz <= 0 {
		return nil
	}
	if sz > 16<<10 {
		return fmt.Errorf("xattr list too large (%d bytes)", sz)
	}
	buf := make([]byte, sz)
	n, err := unix.Llistxattr(path, buf)
	if err != nil {
		return err
	}
	var names []string
	for _, raw := range strings.Split(string(buf[:n]), "\x00") {
		if raw != "" {
			names = append(names, raw)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		// Skip per-mount kernel bookkeeping xattrs that never alter the merged rootfs
		// view seen by mke2fs: overlay.origin (backing inode filehandle) and
		// overlay.uuid (random per-mount UUID written by Linux 6.6+ ovl_get_upper_uuid
		// on <id>-init/diff). Security/visibility xattrs (overlay.opaque, overlay.redirect,
		// overlay.metacopy, security.capability, etc.) are always hashed.
		if isEphemeralOverlayXattr(name) {
			continue
		}
		vsz, err := unix.Lgetxattr(path, name, nil)
		if err != nil {
			return err
		}
		if vsz > 16<<10 {
			return fmt.Errorf("xattr %s too large (%d bytes)", name, vsz)
		}
		vbuf := make([]byte, vsz)
		if vsz > 0 {
			if _, err := unix.Lgetxattr(path, name, vbuf); err != nil {
				return err
			}
		}
		fmt.Fprintf(h, "xa=%s:%x\x00", name, vbuf)
	}
	return nil
}

func isEphemeralOverlayXattr(name string) bool {
	switch name {
	case "trusted.overlay.origin", "user.overlay.origin",
		"trusted.overlay.uuid", "user.overlay.uuid":
		return true
	default:
		return false
	}
}

func overlayDirsForMount(mountinfoPath, target string) (lower, upper string, ok bool) {
	cleanTarget := filepath.Clean(target)
	f, err := os.Open(mountinfoPath)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	// Long overlayfs lowerdir chains can exceed 64 KiB.
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var foundLower, foundUpper string
	for sc.Scan() {
		line := sc.Text()
		pre, post, found := strings.Cut(line, " - ")
		if !found {
			continue
		}
		preFields := strings.Fields(pre)
		if len(preFields) < 5 {
			continue
		}
		mp := unescapeMountinfo(preFields[4])
		if filepath.Clean(mp) != cleanTarget {
			continue
		}
		postFields := strings.Fields(post)
		if len(postFields) < 3 || postFields[0] != "overlay" {
			foundLower, foundUpper = "", ""
			continue
		}
		var l, u string
		for _, opt := range strings.Split(postFields[2], ",") {
			if v, has := strings.CutPrefix(opt, "lowerdir="); has {
				l = v
			} else if v, has := strings.CutPrefix(opt, "upperdir="); has {
				u = v
			}
		}
		// Keep the last matching mountinfo entry (topmost overmount, SEC-04).
		foundLower, foundUpper = l, u
	}
	if foundLower != "" && foundUpper != "" {
		return foundLower, foundUpper, true
	}
	return "", "", false
}

func unescapeMountinfo(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

// lookupDriveCache returns the verified cached ext4 path and its allocated size in KiB.
func lookupDriveCache(key string) (path string, allocKiB int64, ok bool) {
	p := filepath.Join(driveCacheDir(), key+".ext4")
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", 0, false
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Size <= 0 {
		return "", 0, false
	}
	allocBytes := st.Blocks * 512
	if allocBytes <= 0 {
		allocBytes = st.Size
	}
	return p, (allocBytes + 1023) / 1024, true
}

// sparseCopyExt4 creates a brand-new private sparse copy of srcPath at dstPath (0600)
// using SEEK_DATA/SEEK_HOLE and copy_file_range so only allocated blocks are copied.
func sparseCopyExt4(srcPath, dstPath string) (err error) {
	srcFD, err := unix.Open(srcPath, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	src := os.NewFile(uintptr(srcFD), srcPath)
	defer src.Close()

	var st unix.Stat_t
	if err := unix.Fstat(srcFD, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("%s is not a regular file", srcPath)
	}
	dstFD, err := unix.Open(dstPath, unix.O_CREAT|unix.O_EXCL|unix.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	dst := os.NewFile(uintptr(dstFD), dstPath)
	defer func() {
		dst.Close()
		if err != nil {
			_ = os.Remove(dstPath)
		}
	}()

	total := st.Size
	if err := unix.Ftruncate(dstFD, total); err != nil {
		return err
	}
	var off int64
	var copyBuf []byte
	for off < total {
		dataOff, serr := unix.Seek(srcFD, off, unix.SEEK_DATA)
		if serr != nil {
			if errors.Is(serr, unix.ENXIO) {
				break // rest of file is a hole
			}
			return serr
		}
		if dataOff >= total {
			break
		}
		holeOff, herr := unix.Seek(srcFD, dataOff, unix.SEEK_HOLE)
		if herr != nil {
			holeOff = total
		}
		if holeOff > total {
			holeOff = total
		}
		rem := holeOff - dataOff
		rOff, wOff := dataOff, dataOff
		for rem > 0 {
			chunk := int(min(rem, 4<<20))
			n, cerr := unix.CopyFileRange(srcFD, &rOff, dstFD, &wOff, chunk, 0)
			if cerr != nil {
				if errors.Is(cerr, unix.ENOSYS) || errors.Is(cerr, unix.EXDEV) || errors.Is(cerr, unix.EINVAL) {
					if copyBuf == nil {
						copyBuf = make([]byte, 256<<10)
					}
					if err := copyRangePread(src, dst, rOff, rem, copyBuf); err != nil {
						return err
					}
					break
				}
				return cerr
			}
			if n == 0 {
				return io.ErrUnexpectedEOF
			}
			rem -= int64(n)
		}
		off = holeOff
	}
	return nil
}

func copyRangePread(src, dst *os.File, start, length int64, buf []byte) error {
	off := start
	rem := length
	for rem > 0 {
		want := int(min(rem, int64(len(buf))))
		n, err := src.ReadAt(buf[:want], off)
		if n > 0 {
			if _, werr := dst.WriteAt(buf[:n], off); werr != nil {
				return werr
			}
			off += int64(n)
			rem -= int64(n)
		}
		if err != nil {
			if err == io.EOF && rem == 0 {
				return nil
			}
			return err
		}
	}
	return nil
}

// cloneFromDriveCache makes a new private container drive in root-owned 0700 drives/.cache
// (never in drives/.build which buildExt4 chowns to container UIDs, SEC-04) and returns the
// temp path ready for os.Rename.
func cloneFromDriveCache(cachePath string) (string, error) {
	dir := driveCacheDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 {
		return "", fmt.Errorf("drive cache dir %s is not a root-owned directory", dir)
	}
	_ = os.Chmod(dir, 0o700)
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	tmp := filepath.Join(dir, ".tmp-"+hex.EncodeToString(rnd[:]))
	if err := sparseCopyExt4(cachePath, tmp); err != nil {
		return "", err
	}
	now := time.Now()
	_ = os.Chtimes(cachePath, now, now)
	return tmp, nil
}

// storeDriveCache best-effort populates DriveDir/.cache/<key>.ext4 from a newly
// built container drive (only when free space comfortably exceeds reserve, REL-06)
// and prunes old entries and stale temp files.
func storeDriveCache(key, imagePath string) {
	dir := driveCacheDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	_ = os.Chmod(dir, 0o700)
	dst := filepath.Join(dir, key+".ext4")
	if _, err := os.Lstat(dst); err == nil {
		return
	}
	// Budget allocated blocks against the data disk reserve before copying (REL-06).
	var imgSt unix.Stat_t
	var fsSt unix.Statfs_t
	if unix.Stat(imagePath, &imgSt) != nil || unix.Statfs(StateDir, &fsSt) != nil {
		return
	}
	needBytes := imgSt.Blocks * 512
	freeBytes := int64(fsSt.Bavail) * int64(fsSt.Bsize)
	if freeBytes-needBytes < memTotalBytes()+driveCacheMaxBytes {
		return
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return
	}
	tmp := filepath.Join(dir, ".tmp-"+hex.EncodeToString(rnd[:]))
	if err := sparseCopyExt4(imagePath, tmp); err != nil {
		return
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return
	}
	pruneDriveCache(dir)
}

func pruneDriveCache(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	nowSec := time.Now().Unix()
	type item struct {
		path   string
		mtime  int64
		blocks int64
	}
	var items []item
	var totalBytes int64
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			continue
		}
		if strings.HasPrefix(e.Name(), ".tmp-") {
			if nowSec-st.Mtim.Sec > 300 {
				_ = os.Remove(p)
			}
			continue
		}
		if !strings.HasSuffix(e.Name(), ".ext4") {
			continue
		}
		alloc := st.Blocks * 512
		totalBytes += alloc
		items = append(items, item{path: p, mtime: st.Mtim.Sec, blocks: alloc})
	}
	if len(items) <= driveCacheMaxEntries && totalBytes <= driveCacheMaxBytes {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mtime < items[j].mtime })
	for len(items) > driveCacheMaxEntries || totalBytes > driveCacheMaxBytes {
		if len(items) == 0 {
			break
		}
		_ = os.Remove(items[0].path)
		totalBytes -= items[0].blocks
		items = items[1:]
	}
}
