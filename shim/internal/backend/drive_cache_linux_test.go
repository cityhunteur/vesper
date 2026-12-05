//go:build linux

package backend

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestOverlayDirsForMount(t *testing.T) {
	dir := t.TempDir()
	mi := filepath.Join(dir, "mountinfo")
	sample := "" +
		"55 28 0:41 / /var/lib/docker/overlay2/abc/merged rw,relatime shared:3 - overlay overlay rw,lowerdir=/var/lib/docker/overlay2/l/L1:/var/lib/docker/overlay2/l/L2,upperdir=/var/lib/docker/overlay2/abc/diff,workdir=/var/lib/docker/overlay2/abc/work\n" +
		"56 28 8:1 / /var/lib/vesper/state rw,relatime - ext4 /dev/vda rw\n"
	if err := os.WriteFile(mi, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	lower, upper, ok := overlayDirsForMount(mi, "/var/lib/docker/overlay2/abc/merged")
	if !ok {
		t.Fatal("expected overlay mount match")
	}
	if lower != "/var/lib/docker/overlay2/l/L1:/var/lib/docker/overlay2/l/L2" {
		t.Fatalf("unexpected lower: %q", lower)
	}
	if upper != "/var/lib/docker/overlay2/abc/diff" {
		t.Fatalf("unexpected upper: %q", upper)
	}
	if _, _, ok := overlayDirsForMount(mi, "/var/lib/vesper/state"); ok {
		t.Fatal("ext4 mount must not match overlay")
	}
	// Topmost overmount (last matching line) must win (SEC-04).
	sampleOver := sample + "57 55 0:42 / /var/lib/docker/overlay2/abc/merged rw,relatime - overlay overlay rw,lowerdir=/var/lib/docker/overlay2/l/NEW,upperdir=/var/lib/docker/overlay2/abc/newdiff,workdir=/var/lib/docker/overlay2/abc/work\n"
	if err := os.WriteFile(mi, []byte(sampleOver), 0o600); err != nil {
		t.Fatal(err)
	}
	lower, upper, ok = overlayDirsForMount(mi, "/var/lib/docker/overlay2/abc/merged")
	if !ok || lower != "/var/lib/docker/overlay2/l/NEW" || upper != "/var/lib/docker/overlay2/abc/newdiff" {
		t.Fatalf("overmount mismatch: ok=%v lower=%q upper=%q", ok, lower, upper)
	}
}

func TestHashSmallDirDeterministic(t *testing.T) {
	d1 := t.TempDir()
	d2 := t.TempDir()
	for _, d := range []string{d1, d2} {
		if err := os.MkdirAll(filepath.Join(d, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, ".dockerenv"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/proc/mounts", filepath.Join(d, "etc", "mtab")); err != nil {
			t.Fatal(err)
		}
	}
	var b1, b2 bytes.Buffer
	if err := hashSmallDir(&b1, d1); err != nil {
		t.Fatalf("hashSmallDir d1: %v", err)
	}
	if err := hashSmallDir(&b2, d2); err != nil {
		t.Fatalf("hashSmallDir d2: %v", err)
	}
	if !bytes.Equal(b1.Bytes(), b2.Bytes()) {
		t.Fatalf("identical init trees hashed differently:\n%q\nvs\n%q", b1.String(), b2.String())
	}
	// Mutating a file must change the hash.
	if err := os.WriteFile(filepath.Join(d2, ".dockerenv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var b3 bytes.Buffer
	if err := hashSmallDir(&b3, d2); err != nil {
		t.Fatalf("hashSmallDir d2 mutated: %v", err)
	}
	if bytes.Equal(b1.Bytes(), b3.Bytes()) {
		t.Fatal("mutated init tree produced same hash")
	}
}

func TestSparseCopyExt4PreservesDataAndSize(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.ext4")
	dst := filepath.Join(dir, "dst.ext4")

	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	const total = 16 << 20 // 16 MiB sparse file
	if err := f.Truncate(total); err != nil {
		t.Fatal(err)
	}
	head := []byte("ext4-head-block-data")
	mid := []byte("ext4-middle-block-data")
	if _, err := f.WriteAt(head, 4096); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(mid, 8<<20); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if err := sparseCopyExt4(src, dst); err != nil {
		t.Fatalf("sparseCopyExt4 failed: %v", err)
	}
	st, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != total {
		t.Fatalf("dst size = %d, want %d", st.Size(), total)
	}
	out, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	buf := make([]byte, len(head))
	if _, err := out.ReadAt(buf, 4096); err != nil || !bytes.Equal(buf, head) {
		t.Fatalf("head mismatch: %q %v", buf, err)
	}
	buf2 := make([]byte, len(mid))
	if _, err := out.ReadAt(buf2, 8<<20); err != nil || !bytes.Equal(buf2, mid) {
		t.Fatalf("mid mismatch: %q %v", buf2, err)
	}
}

func TestIsEphemeralOverlayXattr(t *testing.T) {
	for _, skip := range []string{
		"trusted.overlay.origin", "user.overlay.origin",
		"trusted.overlay.uuid", "user.overlay.uuid",
	} {
		if !isEphemeralOverlayXattr(skip) {
			t.Fatalf("%q must be treated as ephemeral", skip)
		}
	}
	for _, keep := range []string{
		"trusted.overlay.opaque", "user.overlay.opaque",
		"trusted.overlay.redirect", "trusted.overlay.metacopy",
		"security.capability", "user.custom",
	} {
		if isEphemeralOverlayXattr(keep) {
			t.Fatalf("%q must NOT be skipped", keep)
		}
	}
}
