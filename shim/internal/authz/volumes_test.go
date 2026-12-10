package authz

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cityhunteur/vesper/shim/internal/volumes"
)

// volumeStore makes dockerd's volume directories and an image directory, and returns a function that makes a
// volume vesper's.
func volumeStore(t *testing.T, names ...string) (own func(name string)) {
	t.Helper()
	root, images := filepath.Join(t.TempDir(), "volumes"), filepath.Join(t.TempDir(), "images")
	for _, d := range append([]string{images}, func() (dirs []string) {
		for _, n := range names {
			dirs = append(dirs, filepath.Join(root, n))
		}
		return append(dirs, root)
	}()...) {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	oldRoots, oldDir := volumes.Roots, volumes.ImageDir
	volumes.Roots, volumes.ImageDir = func() []string { return []string{root} }, images
	t.Cleanup(func() { volumes.Roots, volumes.ImageDir = oldRoots, oldDir })
	return func(name string) {
		image, ok, err := volumes.ImagePath(name)
		if err != nil || !ok {
			t.Fatalf("ImagePath(%s) = %v, %v", name, ok, err)
		}
		if err := os.WriteFile(image, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// withVolume adds a container that mounts the named volume to the store.
func withVolume(t *testing.T, id, name, runtime, volume string, started bool) {
	t.Helper()
	dir := filepath.Join(StoreRoots()[0], id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	at := "0001-01-01T00:00:00Z"
	if started {
		at = "2026-12-03T10:00:00Z"
	}
	cfg := fmt.Sprintf(`{"ID":%q,"Name":"/%s","State":{"StartedAt":%q},"MountPoints":{"/data":{"Name":%q,"Type":"volume"},"/anon":{"Name":"%s","Type":"volume"},"/b":{"Name":"","Type":"bind"}}}`,
		id, name, at, volume, strings.Repeat("0a", 32))
	if err := os.WriteFile(filepath.Join(dir, "config.v2.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hostconfig.json"), []byte(fmt.Sprintf(`{"Runtime":%q}`, runtime)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestVesperNamedVolumes(t *testing.T) {
	store(t)
	own := volumeStore(t, "mine", "theirs", "idle")
	own("mine")
	withVolume(t, strings.Repeat("a", 64), "db-runc", "vesper-runc", "theirs", true)
	withVolume(t, strings.Repeat("b", 64), "created-only", "runc", "idle", false)
	withVolume(t, strings.Repeat("c", 64), "db-vesper", "vesper", "mine", true)
	withVolume(t, strings.Repeat("e", 64), "new-vesper", "vesper", "wanted", false)
	for name, tc := range map[string]struct {
		body  string
		allow bool
		want  string
	}{
		"a new volume":                   {`{"HostConfig":{"Runtime":"vesper","Binds":["fresh:/x"]}}`, true, ""},
		"a vesper volume":                {`{"HostConfig":{"Runtime":"vesper","Binds":["mine:/x:ro"]}}`, true, ""},
		"a vesper volume as a mount":     {`{"HostConfig":{"Runtime":"vesper","Mounts":[{"Type":"volume","Source":"mine","Target":"/x"}]}}`, true, ""},
		"a volume a runc container ran":  {`{"HostConfig":{"Runtime":"vesper","Binds":["theirs:/x"]}}`, false, "db-runc"},
		"the same as a mount":            {`{"HostConfig":{"Runtime":"vesper","Mounts":[{"Type":"volume","Source":"theirs","Target":"/x"}]}}`, false, "db-runc"},
		"a volume only created against":  {`{"HostConfig":{"Runtime":"vesper","Binds":["idle:/x"]}}`, false, "created-only"},
		"runc beside a vesper container": {`{"HostConfig":{"Runtime":"runc","Binds":["wanted:/x"]}}`, false, "new-vesper"},
		"runc on a vesper volume":        {`{"HostConfig":{"Runtime":"vesper-runc","Binds":["mine:/x"]}}`, false, "belongs to the vesper runtime"},
		"runc mount of a vesper volume":  {`{"HostConfig":{"Runtime":"runc","Mounts":[{"Type":"volume","Source":"mine","Target":"/x"}]}}`, false, "belongs to the vesper runtime"},
		"runc on its own volume":         {`{"HostConfig":{"Runtime":"vesper-runc","Binds":["theirs:/x"]}}`, true, ""},
		"volumes-from a vesper task":     {`{"HostConfig":{"Runtime":"vesper-runc","VolumesFrom":["db-vesper:ro"]}}`, false, "drives of its microVM"},
		"volumes-from a runc task":       {`{"HostConfig":{"Runtime":"vesper-runc","VolumesFrom":["db-runc"]}}`, true, ""},
		"volumes-from nothing":           {`{"HostConfig":{"Runtime":"vesper-runc","VolumesFrom":["nobody"]}}`, false, "names no single container"},
	} {
		d := decide("POST", create, tc.body)
		if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.want) {
			t.Errorf("%s: allow=%v reason=%q", name, d.Allow, d.Reason)
		}
	}
	// A volume that became vesper's after a runc container was created against it: that container does not start,
	// and a volumes-from of it is refused.
	own("idle")
	for _, verb := range []string{"start", "restart"} {
		if d := decide("POST", "/v1.51/containers/created-only/"+verb, ""); d.Allow || !strings.Contains(d.Reason, `"idle"`) {
			t.Errorf("%s of a runc container on a vesper volume: allow=%v reason=%q", verb, d.Allow, d.Reason)
		}
	}
	if d := decide("POST", create, `{"HostConfig":{"Runtime":"runc","VolumesFrom":["created-only"]}}`); d.Allow {
		t.Error("volumes-from a container with a vesper volume allowed")
	}
	for _, ref := range []string{"db-runc", "db-vesper", strings.Repeat("a", 12)} {
		if d := decide("POST", "/containers/"+ref+"/start", ""); !d.Allow {
			t.Errorf("start of %s refused: %s", ref, d.Reason)
		}
	}
	// A name that resolves to nothing is refused while a container exists that would be (a rename in progress).
	if d := decide("POST", "/containers/unknown/start", ""); d.Allow || !strings.Contains(d.Reason, "try again") {
		t.Errorf("start of an unknown name beside a refused container: allow=%v reason=%q", d.Allow, d.Reason)
	}
	// A vesper container created before a runc container started on its volume does not start.
	withVolume(t, strings.Repeat("d", 64), "late-vesper", "vesper", "theirs", false)
	if d := decide("POST", "/containers/late-vesper/start", ""); d.Allow || !strings.Contains(d.Reason, "db-runc") {
		t.Errorf("start of a vesper container on a runc container's volume: allow=%v reason=%q", d.Allow, d.Reason)
	}
	// docker cp into a vesper container with a named volume would write dockerd's stale directory.
	if d := decide("PUT", "/containers/late-vesper/archive?path=/data", ""); d.Allow || !strings.Contains(d.Reason, "named volume") {
		t.Errorf("docker cp to a never-started vesper container with a volume: allow=%v reason=%q", d.Allow, d.Reason)
	}
}

func TestVolumeChecksFailClosed(t *testing.T) {
	store(t)
	volumeStore(t, "v")
	withVolume(t, strings.Repeat("a", 64), "old", "runc", "v", false)
	// The volume's state cannot be read: its directory is a file.
	root := volumes.Roots()[0]
	if err := os.Remove(filepath.Join(root, "v")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "v"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]Decision{
		"vesper create": decide("POST", create, `{"HostConfig":{"Runtime":"vesper","Binds":["v:/x"]}}`),
		"runc create":   decide("POST", create, `{"HostConfig":{"Runtime":"runc","Binds":["v:/x"]}}`),
		"runc start":    decide("POST", "/containers/old/start", ""),
	} {
		if d.Allow {
			t.Errorf("%s allowed with an unreadable volume", name)
		}
	}
	// The container store cannot be read: a container's volumes are unknown.
	if err := os.WriteFile(filepath.Join(StoreRoots()[0], strings.Repeat("a", 64), "config.v2.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := decide("POST", "/containers/old/start", ""); d.Allow {
		t.Error("start allowed with an unreadable store")
	}
	if d := decide("POST", create, `{"HostConfig":{"Runtime":"vesper","Binds":["w:/x"]}}`); d.Allow {
		t.Error("a vesper volume allowed with an unreadable store")
	}
}

func TestRefusesDockerInternalVolumeBindsAndExistingDriveCP(t *testing.T) {
	store(t)
	oldMissing := MissingSourceOK
	MissingSourceOK = func(string) (bool, bool) { return true, false }
	t.Cleanup(func() { MissingSourceOK = oldMissing })

	// SEC-04 (TD-108 item 9): binding dockerd's internal volume path directly is refused on every runtime.
	for _, src := range []string{
		"/var/lib/docker/volumes/db/_data",
		"/var/lib/docker/100000.100000/volumes/db/_data",
		"/var/lib/docker/100000.100000/volumes/db/_data/sub",
	} {
		if d := decide("POST", create, fmt.Sprintf(`{"HostConfig":{"Runtime":"vesper-runc","Binds":[%q]}}`, src+":/x")); d.Allow || !strings.Contains(d.Reason, "internal volume storage") {
			t.Errorf("bind %s: allow=%v reason=%q", src, d.Allow, d.Reason)
		}
	}

	// COR-03: docker cp into an unstarted vesper container whose root drive already exists is refused.
	id := strings.Repeat("d", 64)
	withVolume(t, id, "stuck-vesper", "vesper", "", false)
	// Strip volume so only DriveExists triggers refusal.
	cfgPath := filepath.Join(StoreRoots()[0], id, "config.v2.json")
	if err := os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"ID":%q,"Name":"/stuck-vesper","State":{"StartedAt":"0001-01-01T00:00:00Z"}}`, id)), 0o600); err != nil {
		t.Fatal(err)
	}
	oldDrive := DriveExists
	DriveExists = func(got string) bool { return got == id }
	t.Cleanup(func() { DriveExists = oldDrive })
	if d := decide("PUT", "/containers/stuck-vesper/archive?path=/tmp", ""); d.Allow || !strings.Contains(d.Reason, "root drive already exists") {
		t.Errorf("docker cp with existing drive: allow=%v reason=%q", d.Allow, d.Reason)
	}

	// SEC-04: start re-checks container:<target> joins in case target was renamed onto a vesper container.
	joinID := strings.Repeat("e", 64)
	withVolume(t, joinID, "joiner-runc", "vesper-runc", "", false)
	if err := os.WriteFile(filepath.Join(StoreRoots()[0], joinID, "hostconfig.json"),
		[]byte(`{"Runtime":"vesper-runc","NetworkMode":"container:stuck-vesper"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := decide("POST", "/containers/joiner-runc/start", ""); d.Allow || !strings.Contains(d.Reason, "stuck-vesper") {
		t.Errorf("runc start joining vesper container: allow=%v reason=%q", d.Allow, d.Reason)
	}
}
