package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
