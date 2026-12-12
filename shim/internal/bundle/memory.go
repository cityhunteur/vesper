package bundle

const (
	// DefaultMemMiB and DefaultVCPUs are vesper-microvm's machine without --mem-mib and --vcpus, and the least
	// machine of a task.
	DefaultMemMiB = 256
	DefaultVCPUs  = 1
	// OpenMaxMiB is the most memory the guest of a task without a memory limit gets, and openShare the part of the
	// System VM's memory it gets below that (D-125): a quarter, at least DefaultMemMiB. A container without a limit can
	// use the memory of the machine it runs on, and a 256 MiB guest killed a development server at its start (the
	// Compose corpus, 2026-12-04). The size is not booked, and the shared cap of D-107 holds what the guests use
	// together. It is not free: the guest's kernel keeps a page array for all of its memory, so an idle guest of
	// 986 MiB held about 20 MiB more than one of 256 MiB, and ten of them filled the default System VM's cap. That
	// is why the share is a quarter and not a half. The bound is 1024 MiB because a larger guest starts slower: with
	// guests of 1984 MiB the corpus measured `docker run --rm alpine true` at p50 1703 ms, against 1463 ms before.
	OpenMaxMiB = 1024
	openShare  = 4
	// MaxVCPUs is Firecracker's limit; vesper-microvm also refuses more than the System VM has.
	MaxVCPUs = 32
	// What the guest needs beside the workload, fitted to MemAvailable as the workload read it in guests for limits
	// of 512 MiB to 4 GiB with 1, 4 and 6 vCPUs (run/TD-048/measurements.txt, 2026-11-18). The terms were chosen
	// so that MemAvailable was above the limit by 16 MiB or more in all 24 cases measured again with them.
	//
	// guestBaseMiB: the kernel, the unpacked initramfs and the session tools (151 MiB at a 512 MiB limit), plus 8 MiB:
	// a 1 GiB guest on 2 vCPUs, a shape the fit did not measure, left the workload 9 MiB above its limit in one run and
	// 1 MiB under it in another (TD-087).
	guestBaseMiB = 160
	// guestPerMiB: one MiB more for every guestPerMiB MiB of limit, for the kernel's page array and the memory it
	// keeps free (overhead grew by 23 MiB from a 512 MiB limit to a 1536 MiB one).
	guestPerMiB = 32
	// guestPerVCPUMiB: for each vCPU after the first (5 to 10 MiB in single rows of the measurements).
	guestPerVCPUMiB = 8
	// guestHighMiB: a guest over guestHighAtMiB has memory above 4 GiB, because its RAM starts at 2 GiB. The kernel
	// then keeps a 64 MiB bounce buffer, and about 40 MiB more went at the same step.
	guestHighMiB, guestHighAtMiB = 112, 2048
	// maxLimitMiB bounds the arithmetic; the System VM's memory budget refuses a microVM long before it.
	maxLimitMiB = 1 << 20
	mib         = 1 << 20
)

// guestMemMiB returns zero for an oversized limit. Check the limit before
// summing anything so that it cannot wrap into a small machine. The Gobra
// postconditions refer to independent integer formulas in verification/memory.gobra.
// @ requires 1 <= v && v <= 32 && 0 <= sys
// @ ensures (l > 1099511627776) == (m == 0)
// @ ensures l <= 1099511627776 ==> m >= 256 + 8*(v-1) && m%2 == 0
// @ ensures 0 < l && l <= 1099511627776 ==> integer(m) == targetMiB(integer(l), integer(v))
// @ ensures l <= 0 ==> integer(m) == openTarget(integer(v), integer(sys)) && m <= 1024
// @ decreases
func guestMemMiB(l int64, v, sys int) (m int) {
	if l > maxLimitMiB*mib {
		return 0
	}
	perVCPU := (v - 1) * guestPerVCPUMiB
	if l <= 0 {
		m = sys/openShare + perVCPU
		if m > OpenMaxMiB {
			m = OpenMaxMiB
		}
	} else {
		lm := (l + mib - 1) / mib
		m = int(lm+guestBaseMiB+(lm+guestPerMiB-1)/guestPerMiB) + perVCPU
		if m > guestHighAtMiB {
			m += guestHighMiB
		}
	}
	if least := DefaultMemMiB + perVCPU; m < least {
		m = least
	}
	return m + m%2
}
