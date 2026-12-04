package runcwrap

import (
	"encoding/json"
	"reflect"
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

func TestSwapDockerSocket(t *testing.T) {
	in := `{"ociVersion":"1.2.0","process":{"args":["traefik"],"rlimits":[{"type":"RLIMIT_NOFILE","hard":18446744073709551615,"soft":1024}]},
	"mounts":[{"destination":"/proc","type":"proc","source":"proc"},
	{"destination":"/var/run/docker.sock","type":"bind","source":"/var/run/docker.sock","options":["rbind","ro"]},
	{"destination":"/d2.sock","type":"bind","source":"/run/docker.sock","options":["rbind"]},
	{"destination":"/data","type":"bind","source":"/var/lib/docker/volumes/v/_data","options":["rbind"]}],
	"linux":{"uidMappings":[{"containerID":0,"hostID":100000,"size":65536}]},"x-unknown":{"kept":true}}`
	out, n, err := SwapDockerSocket([]byte(in))
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	var got specs.Spec
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want := []specs.Mount{
		{Destination: "/proc", Type: "proc", Source: "proc"},
		{Destination: "/var/run/docker.sock", Type: "bind", Source: "/run/vesper/docker-ro.sock", Options: []string{"rbind", "ro"}},
		{Destination: "/d2.sock", Type: "bind", Source: "/run/vesper/docker-ro.sock", Options: []string{"rbind"}},
		{Destination: "/data", Type: "bind", Source: "/var/lib/docker/volumes/v/_data", Options: []string{"rbind"}},
	}
	if !reflect.DeepEqual(got.Mounts, want) {
		t.Fatalf("mounts: %+v", got.Mounts)
	}
	// What the wrapper does not read is kept as it was, to the digit.
	var a, b map[string]json.RawMessage
	_ = json.Unmarshal([]byte(in), &a)
	_ = json.Unmarshal(out, &b)
	for _, k := range []string{"ociVersion", "process", "linux", "x-unknown"} {
		if string(a[k]) != string(b[k]) {
			t.Errorf("%s changed: %s -> %s", k, a[k], b[k])
		}
	}
	// No socket mount: the same bytes come back.
	plain := []byte(`{"mounts":[{"destination":"/x","type":"bind","source":"/run/docker.sock.d"}],"process":{}}`)
	if out, n, err := SwapDockerSocket(plain); err != nil || n != 0 || string(out) != string(plain) {
		t.Fatalf("a config without the socket: n=%d err=%v %s", n, err, out)
	}
	if out, n, err := SwapDockerSocket([]byte(`{"process":{}}`)); err != nil || n != 0 || string(out) != `{"process":{}}` {
		t.Fatalf("a config without mounts: n=%d err=%v %s", n, err, out)
	}
	if _, _, err := SwapDockerSocket([]byte(`not json`)); err == nil {
		t.Fatal("a config that is not JSON was accepted")
	}
}
