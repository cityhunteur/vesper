package volumes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) (root string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "volumes")
	images := filepath.Join(t.TempDir(), "images")
	for _, d := range []string{root, images} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	oldRoots, oldDir := Roots, ImageDir
	Roots, ImageDir = func() []string { return []string{root} }, images
	t.Cleanup(func() { Roots, ImageDir = oldRoots, oldDir })
	return root
}

func TestNames(t *testing.T) {
	hex64 := strings.Repeat("0a", 32)
	for name, want := range map[string]bool{"db_data": true, "a": true, "proj_db-data.1": true, hex64: false, "": false, "../x": false, "a/b": false, "a@b": false, "-a": false} {
		if got := Named(name); got != want {
			t.Errorf("Named(%q) = %v, want %v", name, got, want)
		}
	}
	if !Anonymous(hex64) || Anonymous("db") {
		t.Error("Anonymous is wrong")
	}
	if n, ok := FromSource("/var/lib/docker/100000.100000/volumes/db/_data"); !ok || n != "db" {
		t.Errorf("FromSource = %q, %v", n, ok)
	}
	if n, ok := FromSource("/var/lib/docker/volumes/db/_data"); !ok || n != "db" {
		t.Errorf("FromSource without remap = %q, %v", n, ok)
	}
	for _, src := range []string{"/var/lib/docker/volumes/db", "/var/lib/docker/volumes/a/b/_data", "/x/volumes/db/_data"} {
		if _, ok := FromSource(src); ok {
			t.Errorf("FromSource(%q) matched", src)
		}
	}
	if l := Label("db_data"); len(l) != 16 || l == Label("db_datb") {
		t.Errorf("Label = %q", l)
	}
}

func TestOwnedFollowsTheGeneration(t *testing.T) {
	root := setup(t)
	if owned, err := Owned("db"); owned || err != nil {
		t.Fatalf("a volume dockerd does not have: owned=%v err=%v", owned, err)
	}
	if err := os.Mkdir(filepath.Join(root, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	image, ok, err := ImagePath("db")
	if err != nil || !ok || !strings.HasPrefix(filepath.Base(image), "db@") {
		t.Fatalf("ImagePath = %q, %v, %v", image, ok, err)
	}
	if owned, _ := Owned("db"); owned {
		t.Fatal("owned before any image")
	}
	if err := os.WriteFile(image, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if owned, err := Owned("db"); !owned || err != nil {
		t.Fatalf("owned=%v err=%v with an image", owned, err)
	}
	if _, _, err := ImagePath("../db"); err == nil {
		t.Error("a path as a name was accepted")
	}
}

func TestSweep(t *testing.T) {
	root := setup(t)
	for _, n := range []string{"keep", "busy"} {
		if err := os.Mkdir(filepath.Join(root, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keep, _, _ := ImagePath("keep")
	gone := filepath.Join(ImageDir, "gone@1-2-3.ext4")
	old := filepath.Join(ImageDir, "keep@0-0-0.ext4") // an earlier generation of a volume that exists
	busy := filepath.Join(ImageDir, "busy@0-0-0.ext4")
	other := filepath.Join(ImageDir, ".admit")
	for _, p := range []string{keep, gone, busy, other} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(old, []byte("authoritative-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(busy, filepath.Join(t.TempDir(), "jail-link")); err != nil {
		t.Skip("no hard links here")
	}
	removed, preserved := Sweep()
	if removed != 1 {
		t.Errorf("Sweep removed %d, want 1 (only gone)", removed)
	}
	wantPreserved := filepath.Join(PreservedDir(), "keep@0-0-0.ext4")
	if len(preserved) != 1 || preserved[0] != wantPreserved {
		t.Fatalf("Sweep preserved = %v, want [%s]", preserved, wantPreserved)
	}
	gotData, err := os.ReadFile(wantPreserved)
	if err != nil || string(gotData) != "authoritative-data" {
		t.Errorf("preserved image data = %q, err=%v", gotData, err)
	}
	for p, want := range map[string]bool{keep: true, gone: false, old: false, busy: true, other: true} {
		if _, err := os.Lstat(p); (err == nil) != want {
			t.Errorf("%s: present=%v, want %v", filepath.Base(p), err == nil, want)
		}
	}
	// No readable volume directory: nothing goes or moves.
	if err := os.WriteFile(gone, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	Roots = func() []string { return []string{filepath.Join(root, "missing")} }
	if n, p := Sweep(); n != 0 || len(p) != 0 {
		t.Errorf("Sweep removed=%d preserved=%v with no readable volume directory", n, p)
	}
}

func TestPreservedForAndSweepRemoved(t *testing.T) {
	root := setup(t)
	if err := os.Mkdir(filepath.Join(root, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "db2"), 0o700); err != nil {
		t.Fatal(err)
	}
	goneImg := filepath.Join(ImageDir, "deleted@1-1-1.ext4")
	mismatchedImg := filepath.Join(ImageDir, "db@0-0-0.ext4")
	otherImg := filepath.Join(ImageDir, "db2@0-0-0.ext4")
	for _, p := range []string{goneImg, mismatchedImg, otherImg} {
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// SweepRemoved only removes images whose dockerd volume directory is gone; live volumes stay untouched.
	if n := SweepRemoved(); n != 1 {
		t.Fatalf("SweepRemoved = %d, want 1", n)
	}
	if _, err := os.Lstat(goneImg); !os.IsNotExist(err) {
		t.Fatalf("gone image still exists: %v", err)
	}
	if _, err := os.Lstat(mismatchedImg); err != nil {
		t.Fatalf("mismatched live volume image should remain untouched by SweepRemoved: %v", err)
	}
	_, preserved := Sweep()
	if len(preserved) != 2 {
		t.Fatalf("Sweep preserved %v, want 2 images", preserved)
	}
	gotDB, err := PreservedFor("db")
	if err != nil || len(gotDB) != 1 || filepath.Base(gotDB[0]) != "db@0-0-0.ext4" {
		t.Fatalf("PreservedFor(db) = %v, %v; want exact prefix match without db2", gotDB, err)
	}
	gotNone, err := PreservedFor("fresh")
	if err != nil || len(gotNone) != 0 {
		t.Fatalf("PreservedFor(fresh) = %v, %v; want empty", gotNone, err)
	}
}
