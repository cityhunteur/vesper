//go:build linux

package backend

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/containerd/log"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"

	"github.com/cityhunteur/vesper/shim/internal/bundle"
	"github.com/cityhunteur/vesper/shim/internal/dockersock"
	"github.com/cityhunteur/vesper/shim/internal/dockersock/relay"
	"github.com/cityhunteur/vesper/shim/internal/volumes"
)

const (
	// StateDir is the System VM's data disk; a Docker task's drive and jail live on it (ADR 0011 §5).
	StateDir = "/var/lib/vesper/state"
	// DriveDir holds one drive per Docker container, kept across its starts and swept when the container is gone.
	DriveDir = StateDir + "/microvm/drives"
	// DriveAllowanceKiB is the writable room each drive gets beyond its image (sparse; thin-admitted via a shared growth pool, TD-115).
	DriveAllowanceKiB = 4 << 20
	// DriveGrowthPoolBytes caps the shared sparse growth reservation across all container drives on the data disk (TD-115).
	DriveGrowthPoolBytes = DriveAllowanceKiB * 1024
	maxDockerFile        = 64 << 10
	// VolumeAllowanceKiB is the room a named volume's image gets beyond what dockerd copied into the volume when
	// the image is made (sparse and not reserved; the size is fixed from then on, D-120).
	VolumeAllowanceKiB = 8 << 20
)

// JailDir is where vesper-microvm keeps a Docker task's jail (DISK_JAIL there), and JailUID and JailGID the user
// Firecracker runs as in it (JUID and JGID there).
const (
	JailDir = StateDir + "/microvm/jailer"
	JailUID = 10000
	JailGID = 10000
)

// RelayDockerAPI listens where Firecracker passes the guest's dials of the Docker API port, in the task's jail, and
// connects each one to the read-only view of Docker's API (D-127).
func (m *MicroVM) RelayDockerAPI(id string) (io.Closer, error) {
	if !relay.Answers(dockersock.ROSocket) {
		return nil, fmt.Errorf("the service vesper-docker-ro does not answer at %s; a container that binds Docker's socket cannot start without it", dockersock.ROSocket)
	}
	// The jail root's path is longer than a Unix socket address holds (108 bytes), so the socket is named through
	// a descriptor of the directory, which stays open as long as the relay does.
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
}

// closers closes each in turn and returns the first error.
type closers []io.Closer

func (c closers) Close() error {
	var first error
	for _, x := range c {
		if err := x.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// DataDiskInUse reports whether StateDir is the data disk's ext4 mount, as vesper-vesperd's data_ok checks.
func DataDiskInUse() bool {
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 3 && fields[1] == StateDir && fields[2] == "ext4" {
			return true
		}
	}
	return false
}

// DrivePath is container id's drive.
func DrivePath(id string) string { return filepath.Join(DriveDir, id+".ext4") }

// ReadDockerFiles reads the files dockerd binds into a Docker task, each by its exact path, refusing a symbolic
// link anywhere on the way and a file over 64 KiB (ADR 0011 §4). Keys are base names.
func ReadDockerFiles(files []bundle.DockerFile) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, f := range files {
		fd, err := unix.Openat2(unix.AT_FDCWD, f.Source, &unix.OpenHow{
			Flags: unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
		})
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.Source, err)
		}
		file := os.NewFile(uintptr(fd), f.Source)
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			file.Close()
			return nil, fmt.Errorf("%s is not a regular file", f.Source)
		}
		data, err := io.ReadAll(io.LimitReader(file, maxDockerFile+1))
		file.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.Source, err)
		}
		if len(data) > maxDockerFile {
			return nil, fmt.Errorf("%s is over 64 KiB", f.Source)
		}
		out[filepath.Base(f.Source)] = data
	}
	return out, nil
}

// PrepareDocker returns container id's drive, building it from dockerd's rootfs on its first start. mke2fs runs in
// a user namespace with the spec's own mapping, so the guest sees the image's owners as the container sees them. It
// runs as the mapping's root, so it writes by path, under a random name, into drives/.build, which that root owns
// only while it builds; drives/ and microvm/ can be passed through but not listed (ADR 0011 §5). The published
// drive is then given to the jail user by launch, which links it into the jail. built is false for a reused drive.
func (m *MicroVM) PrepareDocker(ctx context.Context, id, root string, uids, gids []specs.LinuxIDMapping) (image string, built bool, err error) {
	image = DrivePath(id)
	if _, err := os.Stat(image); err == nil {
		return image, false, nil
	}
	if !DataDiskInUse() {
		return "", false, diagnose("place the drive", fmt.Errorf("the vesper runtime needs the System VM's data disk"), "start the System VM with its data disk (docs/operate/systemvm-bringup.md)")
	}
	// microvm/ and drives/ can be passed through but not listed; drives are root-only files. The build, which runs
	// as the mapping's root, writes under a random name in drives/.build, which only it owns (ADR 0011 §5).
	if err := os.MkdirAll(DriveDir, 0o711); err != nil {
		return "", false, diagnose("create the drive directory", err, "")
	}
	_ = os.Chmod(filepath.Dir(DriveDir), 0o711)
	_ = os.Chmod(DriveDir, 0o711)
	cacheKey, cacheEligible := dockerLowerKey(root, uids, gids)
	// Admission and the build's file are one step under a lock, so two Creates do not both count the same free space
	// (council SEC-3, REL-6).
	lock, err := os.OpenFile(filepath.Join(DriveDir, ".admit"), os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return "", false, diagnose("open the drive admission lock", err, "")
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return "", false, diagnose("take the drive admission lock", err, "")
	}
	if cacheEligible {
		if cachePath, cachedAllocKiB, hit := lookupDriveCache(cacheKey); hit {
			if err := admitSwept(ctx, cachedAllocKiB, DriveGrowthPoolBytes); err != nil {
				return "", false, err
			}
			tmp, cerr := cloneFromDriveCache(cachePath)
			if cerr == nil {
				if err = os.Rename(tmp, image); err != nil {
					_ = os.Remove(tmp)
					return "", false, diagnose("publish the drive", err, "")
				}
				return image, true, nil
			}
			log.G(ctx).WithError(cerr).Warn("drive cache clone failed; rebuilding")
		}
	}
	used, err := diskUsageKiB(root)
	if err != nil {
		return "", false, diagnose("size the rootfs", err, "")
	}
	seed := used + used/5 + 4096
	size := seed + DriveAllowanceKiB
	if err := admitSwept(ctx, seed, DriveGrowthPoolBytes); err != nil {
		return "", false, err
	}
	tmp, err := buildExt4(ctx, root, "vesper-task", "root_owner=0:0", false, size, uids, gids)
	if err != nil {
		return "", false, err
	}
	if err = os.Rename(tmp, image); err != nil {
		_ = os.Remove(tmp)
		return "", false, diagnose("publish the drive", err, "")
	}
	if cacheEligible {
		// Re-verify upperdir is still empty and lower key unchanged AFTER buildExt4 under .admit lock
		// so no concurrent write into upperdir can ever enter the shared lower-layer cache (SEC-04).
		if postKey, ok := dockerLowerKey(root, uids, gids); ok && postKey == cacheKey {
			storeDriveCache(cacheKey, image)
		}
	}
	return image, true, nil
}

// buildExt4 makes an ext4 image of size KiB from the tree at src, under a random name in drives/.build, and returns
// that name; the caller publishes it with a rename. mke2fs runs in a user namespace with the mapping, so the image
// holds the owners the container sees. rootOpts are mke2fs's extended options for the image's root directory;
// noLostFound removes the lost+found that mke2fs makes, with debugfs in the same namespace, so that no tool of the
// System VM's root reads a file the mapping's root could write.
func buildExt4(ctx context.Context, src, label, rootOpts string, noLostFound bool, size int64, uids, gids []specs.LinuxIDMapping) (_ string, err error) {
	host := func(maps []specs.LinuxIDMapping) (uint32, uint32, bool) {
		for _, mp := range maps {
			if mp.ContainerID == 0 {
				return mp.HostID, mp.Size, true
			}
		}
		return 0, 0, false
	}
	hu, su, okU := host(uids)
	hg, sg, okG := host(gids)
	build := filepath.Join(DriveDir, ".build")
	if err := os.Mkdir(build, 0o700); err != nil && !os.IsExist(err) {
		return "", diagnose("create the build directory", err, "")
	}
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", diagnose("name the build", err, "")
	}
	tmp := filepath.Join(build, hex.EncodeToString(rnd[:]))
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return "", diagnose("create the drive", err, "")
	}
	defer func() {
		out.Close()
		_ = os.Chown(build, 0, 0)
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	var attr *syscall.SysProcAttr
	if okU && okG {
		// The namespace's root is the mapping's host id: it owns the build directory and the output file, and
		// reaches dockerd's rootfs as dockerd's remapped root does (group traversal of /var/lib/docker).
		if err := os.Chown(build, int(hu), int(hg)); err != nil {
			return "", diagnose("give the build directory to the build", err, "")
		}
		if err := out.Chown(int(hu), int(hg)); err != nil {
			return "", diagnose("give the drive to the build", err, "")
		}
		attr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: int(hu), Size: int(su)}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: int(hg), Size: int(sg)}},
			// Become the namespace's root before exec: the creator keeps its host uid, which is unmapped there, and
			// an unmapped uid loses every capability at exec.
			Credential: &syscall.Credential{Uid: 0, Gid: 0, NoSetGroups: true},
		}
	}
	args := []string{"-q", "-F", "-t", "ext4", "-d", src, "-L", label}
	if rootOpts != "" {
		args = append(args, "-E", rootOpts)
	}
	cmd := exec.CommandContext(ctx, "mke2fs", append(args, tmp, strconv.FormatInt(size, 10)+"K")...)
	cmd.SysProcAttr = attr
	if b, e := cmd.CombinedOutput(); e != nil {
		return "", diagnose("build the drive", fmt.Errorf("mke2fs: %w: %s", e, strings.TrimSpace(string(b))), "an owner outside the container's mapping cannot be shifted")
	}
	if noLostFound {
		cmd := exec.CommandContext(ctx, "debugfs", "-w", "-R", "rmdir lost+found", tmp)
		cmd.SysProcAttr = attr
		if b, e := cmd.CombinedOutput(); e != nil || strings.Contains(string(b), "rmdir:") {
			return "", diagnose("finish the drive", fmt.Errorf("debugfs: %v: %s", e, strings.TrimSpace(string(b))), "")
		}
	}
	if err := out.Chown(0, 0); err != nil {
		return "", diagnose("give the drive back to root", err, "")
	}
	// What is published is the file this build wrote, not whatever the name points at now (council SEC-4).
	var a, b unix.Stat_t
	if err = unix.Fstat(int(out.Fd()), &a); err == nil {
		err = unix.Lstat(tmp, &b)
	}
	if err != nil || a.Dev != b.Dev || a.Ino != b.Ino {
		if err == nil {
			err = fmt.Errorf("the build's file was replaced")
		}
		return "", diagnose("check the drive", err, "")
	}
	return tmp, nil
}

// PrepareVolume returns the image of the named volume whose data directory dockerd has at source, making it on the
// volume's first use by a vesper container from what that directory holds (dockerd's copy of the image's files, or
// what containers of another runtime left). From then on the image is the volume (D-120). The build is as the root
// drive's; the image's root directory keeps the directory's owner and mode, and has no lost+found, which a database
// would take for a foreign file.
func (m *MicroVM) PrepareVolume(ctx context.Context, name, source string, uids, gids []specs.LinuxIDMapping) (string, error) {
	if n, ok := volumes.FromSource(source); !ok || n != name || !volumes.Named(name) {
		return "", diagnose("place the volume", fmt.Errorf("%s is not the data directory of a named volume %q", source, name), "")
	}
	if !DataDiskInUse() {
		return "", diagnose("place the volume", fmt.Errorf("the vesper runtime needs the System VM's data disk"), "start the System VM with its data disk (docs/operate/systemvm-bringup.md)")
	}
	for _, dir := range []string{DriveDir, volumes.Dir} {
		if err := os.MkdirAll(dir, 0o711); err != nil {
			return "", diagnose("create the volume directory", err, "")
		}
	}
	_ = os.Chmod(filepath.Dir(DriveDir), 0o711)
	_ = os.Chmod(DriveDir, 0o711)
	// Images are root's alone: launch links one into a jail and gives that link's file to the jail user.
	if err := os.Chmod(volumes.Dir, 0o700); err != nil {
		return "", diagnose("close the volume directory", err, "")
	}
	lock, err := os.OpenFile(filepath.Join(DriveDir, ".admit"), os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return "", diagnose("open the drive admission lock", err, "")
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return "", diagnose("take the drive admission lock", err, "")
	}
	_, preserved := volumes.Sweep()
	for _, p := range preserved {
		log.G(ctx).WithField("preserved_image", p).Warn("named volume image generation mismatch; preserved earlier image instead of unlinking (REL-01, TD-108)")
	}
	image, ok, err := volumes.ImagePath(name)
	if err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("dockerd has no volume %q", name)
		}
		return "", diagnose("find the volume", err, "")
	}
	if filepath.Dir(source) != mustVolumeDir(name) {
		return "", diagnose("place the volume", fmt.Errorf("%s is not dockerd's directory for the volume %q", source, name), "")
	}
	if _, err := os.Lstat(image); err == nil {
		return image, nil
	}
	if err := checkPreservedVolume(name, image); err != nil {
		return "", err
	}
	used, err := diskUsageKiB(source)
	if err != nil {
		return "", diagnose("size the volume", err, "")
	}
	// A volume's image is thin: admission counts what the volume holds now, not the room it may grow into. Counting
	// the room, as for a container's drive, admitted two volumes on a 64 GiB data disk (measured 2026-12-03); a full
	// data disk is then an I/O error in the guest, as it is a write error for a container of another runtime.
	seed := used + used/5 + 4096
	size := seed + VolumeAllowanceKiB
	if err := admitSwept(ctx, seed, 0); err != nil {
		return "", err
	}
	// The image's root directory is the volume's: the owner and mode dockerd gave the data directory (those of the
	// image's directory at the mount point), as the container sees them.
	var st unix.Stat_t
	if err := unix.Lstat(source, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		if err == nil {
			err = fmt.Errorf("not a directory")
		}
		return "", diagnose("read the volume's directory", err, "")
	}
	uid, okU := containerID(uids, st.Uid)
	gid, okG := containerID(gids, st.Gid)
	if !okU || !okG {
		return "", diagnose("read the volume's directory", fmt.Errorf("its owner %d:%d is outside the container's mapping", st.Uid, st.Gid), "")
	}
	// mke2fs makes a lost+found that a database would take for a foreign file; a seed's own lost+found stays.
	_, lfErr := os.Lstat(filepath.Join(source, "lost+found"))
	tmp, err := buildExt4(ctx, source, volumes.Label(name), fmt.Sprintf("root_owner=%d:%d,root_perms=%o", uid, gid, st.Mode&0o7777), os.IsNotExist(lfErr), size, uids, gids)
	if err != nil {
		return "", err
	}
	// The image is the volume's only copy from here: it reaches the disk before it gets its name, and its name does
	// too. An image that could not be made durable is not published, and the next start makes it again.
	publish := func() error {
		f, err := os.Open(tmp)
		if err != nil {
			return err
		}
		err = f.Sync()
		f.Close()
		if err != nil {
			return err
		}
		if err := os.Rename(tmp, image); err != nil {
			return err
		}
		d, err := os.Open(volumes.Dir)
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Sync()
	}
	if err := publish(); err != nil {
		_ = os.Remove(tmp)
		_ = os.Remove(image)
		return "", diagnose("publish the volume", err, "")
	}
	return image, nil
}

// checkPreservedVolume refuses to silently reseed a volume from dockerd's stale directory when an earlier-generation
// image was preserved for that volume name (COR-01, TD-108). An operator must explicitly restore the preserved image
// or remove it from PreservedDir() before a new image is seeded.
func checkPreservedVolume(name, wantImage string) error {
	prev, err := volumes.PreservedFor(name)
	if err != nil {
		return diagnose("check preserved volume images", err, "")
	}
	if len(prev) == 0 {
		return nil
	}
	return fmt.Errorf(
		"vesper: named volume %q has preserved earlier-generation image(s) (%s) and no image for the current directory generation; "+
			"refusing to reseed from dockerd's directory to avoid serving stale data (COR-01, TD-108). "+
			"Restore the preserved image to %s to keep its data, or run 'docker volume rm %s' to discard it and start fresh",
		name, strings.Join(prev, ", "), wantImage, name,
	)
}

// containerID is host id as the mapping's container sees it.
func containerID(maps []specs.LinuxIDMapping, host uint32) (uint32, bool) {
	if len(maps) == 0 {
		return host, true
	}
	for _, mp := range maps {
		if host >= mp.HostID && host-mp.HostID < mp.Size {
			return mp.ContainerID + (host - mp.HostID), true
		}
	}
	return 0, false
}

// mustVolumeDir is dockerd's directory for the volume, or "" when it has none.
func mustVolumeDir(name string) string {
	for _, root := range volumes.Roots() {
		if st, err := os.Lstat(filepath.Join(root, name)); err == nil && st.IsDir() {
			return filepath.Join(root, name)
		}
	}
	return ""
}

// admitSwept is admitDrive, tried again after a sweep when it refuses: the drive of a removed container stays until
// the reaper's next pass, and counted, it refused the containers of a stack started just after another was removed
// (measured with the Compose corpus on 2026-12-03, D-120).
func admitSwept(ctx context.Context, needKiB, extraRoomBytes int64) error {
	err := admitDrive(needKiB, extraRoomBytes)
	if err == nil {
		return nil
	}
	if out, e := exec.CommandContext(ctx, microvmBin, "drives-sweep").CombinedOutput(); e != nil {
		log.G(ctx).WithError(e).Warnf("drives-sweep before a second admission: %s", strings.TrimSpace(string(out)))
		return err
	}
	return admitDrive(needKiB, extraRoomBytes)
}

// admitDrive refuses a drive that would leave less than the reserve plus a bounded shared growth pool free on the
// data disk (TD-115). Container drives are thin-admitted like named volumes (D-120): each drive's real allocated
// blocks already reduce Statfs free space, and the unallocated sparse tails across all container drives share a
// single growth pool capped at DriveGrowthPoolBytes (4 GiB) rather than reserving 4 GiB per container.
// HostFreePath is where vesper-agent writes the launcher's periodic macOS volume free-space report
// (`<bytes> <unix_seconds>`, TD-053, ARC-05). Overridable in tests.
var HostFreePath = "/run/vesper/hostfree"

const hostFreeMaxAge = 120 * time.Second

// hostFreeBytes parses vesper-agent's HOSTFREE file when present and at most 120 s old, matching vesper-vesperd.
func hostFreeBytes(path string, now time.Time) (int64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0, false
	}
	b, err1 := strconv.ParseInt(fields[0], 10, 64)
	ts, err2 := strconv.ParseInt(fields[1], 10, 64)
	if err1 != nil || err2 != nil || b < 0 || ts <= 0 {
		return 0, false
	}
	age := now.Unix() - ts
	if age < -5 || age > int64(hostFreeMaxAge.Seconds()) {
		return 0, false
	}
	return b, true
}

func admitDrive(needKiB, extraRoomBytes int64) error {
	var st unix.Statfs_t
	if err := unix.Statfs(StateDir, &st); err != nil {
		return diagnose("check the data disk's free space", err, "")
	}
	free := int64(st.Bavail) * int64(st.Bsize)
	if hf, ok := hostFreeBytes(HostFreePath, time.Now()); ok && hf < free {
		free = hf
	}
	var existingRoom int64
	entries, _ := os.ReadDir(DriveDir)
	for _, e := range entries {
		var fs unix.Stat_t
		if !strings.HasSuffix(e.Name(), ".ext4") || unix.Stat(filepath.Join(DriveDir, e.Name()), &fs) != nil {
			continue
		}
		if room := fs.Size - fs.Blocks*512; room > 0 {
			existingRoom += room
			if existingRoom >= DriveGrowthPoolBytes {
				existingRoom = DriveGrowthPoolBytes
				break
			}
		}
	}
	return admitDriveCheck(free, needKiB, existingRoom, extraRoomBytes, memTotalBytes())
}

func admitDriveCheck(freeBytes, needKiB, existingRoomBytes, extraRoomBytes, reserveBytes int64) error {
	if needKiB < 0 || existingRoomBytes < 0 || extraRoomBytes < 0 || reserveBytes < 0 {
		return diagnose("admit the drive", fmt.Errorf("invalid negative disk space parameter"), "")
	}
	if needKiB > (1<<53)-1 {
		return diagnose("admit the drive", fmt.Errorf("requested drive size %d KiB overflows byte budget", needKiB), "")
	}
	needBytes := needKiB * 1024
	growthPool := existingRoomBytes
	if extraRoomBytes > 0 {
		if growthPool > DriveGrowthPoolBytes-extraRoomBytes {
			growthPool = DriveGrowthPoolBytes
		} else {
			growthPool += extraRoomBytes
		}
	}
	if growthPool > DriveGrowthPoolBytes {
		growthPool = DriveGrowthPoolBytes
	}
	if freeBytes-growthPool-needBytes < reserveBytes {
		return diagnose("admit the drive", fmt.Errorf("the data disk has %d MiB free, the shared growth pool holds %d MiB, and this drive needs %d MiB with a reserve of %d MiB", freeBytes>>20, growthPool>>20, needKiB>>10, reserveBytes>>20),
			"remove unused containers (docker container prune) or enlarge the data disk")
	}
	return nil
}

func memTotalBytes() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			kib, _ := strconv.ParseInt(f[1], 10, 64)
			return kib * 1024
		}
	}
	return 0
}
