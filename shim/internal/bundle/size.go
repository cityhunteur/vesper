package bundle

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// SizeOf reads the machine from a spec. systemCPUs is how many CPUs the System VM has and systemMemMiB how much
// memory (each zero when unknown).
//
// The guest's memory is always an even number of MiB: a guest of 779 or 985 MiB started in 5.5 s and one of 780 or
// 988 MiB in 1.4 s, in every run (2026-12-04, TD-116).
//
// A memory limit and a CPU set are refused when they cannot be honoured: the workload could not reach the limit in
// a smaller guest, and a set names CPUs that must exist. A CPU quota is only an upper bound, so a quota of more
// CPUs than there are gets as many vCPUs as there are, as a container with that quota would (council COR-1).
func SizeOf(spec *specs.Spec, systemCPUs, systemMemMiB int) (Size, error) {
	s := Size{MemMiB: guestMemMiB(0, DefaultVCPUs, systemMemMiB), VCPUs: DefaultVCPUs}
	if spec == nil || spec.Linux == nil || spec.Linux.Resources == nil {
		return s, nil
	}
	r := spec.Linux.Resources
	if err := s.readCPUs(r, systemCPUs); err != nil {
		return Size{}, err
	}
	limit := memoryLimit(r)
	s = finishSizing(s, limit, systemMemMiB)
	if s.MemMiB == 0 {
		return Size{}, fmt.Errorf("memory limit %d bytes is too large (at most %d MiB)", limit, maxLimitMiB)
	}
	return s, nil
}

// readCPUs sets the vCPUs and the quota from the spec's CPU resources.
func (s *Size) readCPUs(r *specs.LinuxResources, systemCPUs int) error {
	if r.CPU == nil {
		return nil
	}
	if r.CPU.Quota != nil && *r.CPU.Quota > 0 {
		q, p := uint64(*r.CPU.Quota), cpuPeriod(r)
		if p < minCPUPeriod || p > maxCPUPeriod || q < minCPUQuota {
			return fmt.Errorf("a CPU quota of %d in each %d µs is outside what the kernel takes (a period of %d to %d µs, a quota of at least %d)", q, p, minCPUPeriod, maxCPUPeriod, minCPUQuota)
		}
		s.VCPUs, s.CPUQuota, s.CPUPeriod = quotaSize(q, p, systemCPUs), q, p
	}
	if r.CPU.Cpus != "" { // the set decides how many CPUs the workload sees, the quota how much of them it gets
		n, err := countCPUs(r.CPU.Cpus)
		if err != nil {
			return err
		}
		s.VCPUs = n
	}
	return nil
}

// SystemCPUs is how many CPUs this process may run on. The shim runs in the System VM, so it is the System VM's
// count, the most vCPUs vesper-microvm gives a microVM.
func SystemCPUs() int { return runtime.NumCPU() }

// SystemMemMiB is the System VM's memory (MemTotal of /proc/meminfo), or zero when it cannot be read.
func SystemMemMiB() int {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, err := strconv.Atoi(f[1])
			if err != nil || kb < 0 {
				return 0
			}
			return kb / 1024
		}
	}
	return 0
}

func memoryLimit(r *specs.LinuxResources) int64 {
	if r.Memory == nil || r.Memory.Limit == nil {
		return 0
	}
	return *r.Memory.Limit
}

// cpuPeriod is the spec's CFS period, or the kernel's default of 100 ms.
func cpuPeriod(r *specs.LinuxResources) uint64 {
	if r.CPU.Period != nil && *r.CPU.Period > 0 {
		return *r.CPU.Period
	}
	return 100000
}

// countCPUs counts the CPUs in a cpuset list such as "0-2,4".
func countCPUs(list string) (int, error) {
	bad := func() (int, error) { return 0, fmt.Errorf("CPU set %q is not a list such as 0-2,4", list) }
	seen := map[int]bool{}
	for _, part := range strings.Split(list, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 0 {
			return bad()
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return bad()
			}
		}
		if !insertRange(seen, a, b) {
			return 0, fmt.Errorf("CPU set %q names more than %d CPUs; a microVM has at most %d", list, MaxVCPUs, MaxVCPUs)
		}
	}
	return len(seen), nil
}

// LaunchArgs are the vesper-microvm launch arguments for a size: none for vesper-microvm's default machine.
func (s Size) LaunchArgs() []string {
	var a []string
	if s.MemMiB != DefaultMemMiB {
		a = append(a, "--mem-mib", strconv.Itoa(s.MemMiB))
	}
	if s.VCPUs != DefaultVCPUs {
		a = append(a, "--vcpus", strconv.Itoa(s.VCPUs))
	}
	if s.CPUQuota != 0 {
		a = append(a, "--cpu-quota", strconv.FormatUint(s.CPUQuota, 10)+":"+strconv.FormatUint(s.CPUPeriod, 10))
	}
	if s.Reserved {
		a = append(a, "--reserve-memory")
	}
	return a
}

// GuestResources are the limits runc applies to the workload's cgroup inside the guest: the memory limit and the CPU
// quota with its period. Nothing else is carried. A CPU set names the System VM's CPUs, not the guest's, and is
// answered by the vCPU count; device rules are not the guest's to apply (the microVM is the boundary, ADR 0006);
// the process limit, swap, weights and the other controllers have no runtime test yet (TD-048 residuals). It
// returns nil when the spec sets neither.
func GuestResources(spec *specs.Spec) *specs.LinuxResources {
	if spec == nil || spec.Linux == nil || spec.Linux.Resources == nil {
		return nil
	}
	r, out := spec.Linux.Resources, &specs.LinuxResources{}
	any := false
	if l := memoryLimit(r); l > 0 {
		out.Memory, any = &specs.LinuxMemory{Limit: &l}, true
	}
	if r.CPU != nil && r.CPU.Quota != nil && *r.CPU.Quota > 0 {
		q, p := *r.CPU.Quota, cpuPeriod(r)
		out.CPU, any = &specs.LinuxCPU{Quota: &q, Period: &p}, true
	}
	if !any {
		return nil
	}
	return out
}
