//go:build formal

package bundle

import (
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// Compare SizeOf with the specification at both ends of every ceil-MiB
// interval and every supported CPU count. The separate SMT model covers
// the interval interiors. This is a correspondence test, not a Go proof.
func TestReservedSizingIntervals(t *testing.T) {
	const unit = 1 << 20
	var limit, quota int64
	r := &specs.LinuxResources{
		Memory: &specs.LinuxMemory{Limit: &limit},
		CPU:    &specs.LinuxCPU{Quota: &quota},
	}
	spec := &specs.Spec{Linux: &specs.Linux{Resources: r}}
	for v := 1; v <= 32; v++ {
		quota = int64(v) * 100000
		for m := 1; m <= unit; m++ {
			want := m + 160 + (m-1)/32 + 1 + 8*(v-1)
			if want > 2048 {
				want += 112
			}
			want = max(256+8*(v-1), want)
			want = (want + 1) &^ 1
			for _, limit = range [2]int64{int64(m-1)*unit + 1, int64(m) * unit} {
				s, err := SizeOf(spec, 32, 0)
				if err != nil || !s.Reserved || s.VCPUs != v || s.MemMiB != want {
					t.Fatalf("limit %d, CPUs %d: want %d MiB, got %+v, %v", limit, v, want, s, err)
				}
			}
		}
	}
	limit = 1<<40 + 1
	if _, err := SizeOf(spec, 32, 0); err == nil {
		t.Fatal("accepted more than 1 TiB")
	}
}

// Exercise the external parser contracts where machine boundaries coincide.
func TestSizingInputBounds(t *testing.T) {
	const highest = 1<<63 - 1
	const last = "9223372036854775807"
	for _, tc := range []struct {
		cpus  string
		count int
	}{
		{"", 32},
		{last, 1},
		{"9223372036854775806-" + last + "," + last, 2},
		{"0-30,0-29," + last, 32},
		{"0-31," + last, 0},
		{"0-" + last, 0},
		{last + "-1", 0},
		{"9223372036854775808", 0},
	} {
		got, err := SizeOf(resources(1<<40, highest, 1000, tc.cpus, 0), highest, highest)
		if tc.count == 0 {
			if err == nil {
				t.Fatalf("accepted %q", tc.cpus)
			}
			continue
		}
		if err != nil || !got.Reserved || got.VCPUs != tc.count || got.CPUQuota != uint64(tc.count*1000) || got.MemMiB != 1081616+8*(tc.count-1) {
			t.Fatalf("%q: %+v, %v", tc.cpus, got, err)
		}
	}
}
