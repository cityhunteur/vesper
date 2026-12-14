package task

// The Gobra contracts below formally verify exec session port allocation,
// port recycling non-aliasing (T-SHM-3), and the ErrBeforeExec fresh-drive
// discard boundary (T-SHM-4).

const (
	initSessionPort = 1028
	minExecPort     = 1032
	maxExecPort     = 65528
	execPortStep    = 4
)

// nextExecPortStep computes the next exec port from either the LIFO free list
// (`hasFree`) or the monotonic allocator `nextPort`.
//
// @ requires !hasFree ==> (nextPort >= 1032 && nextPort <= 65532 && nextPort % 4 == 0)
// @ requires hasFree ==> (topFree >= 1032 && topFree <= 65528 && topFree % 4 == 0)
// @ ensures ok ==> (port >= 1032 && port <= 65528 && port % 4 == 0 && port != 1028)
// @ ensures hasFree ==> (ok && fromFree && port == topFree && newNext == nextPort)
// @ ensures (!hasFree && nextPort <= 65528) ==> (ok && !fromFree && port == nextPort && newNext == nextPort + 4)
// @ ensures (!hasFree && nextPort > 65528) ==> (!ok && !fromFree && newNext == nextPort)
// @ decreases
func nextExecPortStep(hasFree bool, topFree, nextPort uint32) (port, newNext uint32, fromFree, ok bool) {
	if hasFree {
		return topFree, nextPort, true, true
	}
	if nextPort > maxExecPort {
		return 0, nextPort, false, false
	}
	return nextPort, nextPort + execPortStep, false, true
}

// canRecycleExecPort reports whether `port` may be pushed onto `freePorts`
// without risking aliasing an active guest `/run/sessions/p<port>` directory.
//
// @ ensures ok == (port >= 1032 && port <= 65528 && port % 4 == 0 && (!guestKnows || releaseOK))
// @ ensures ok ==> port != 1028
// @ decreases
func canRecycleExecPort(port uint32, guestKnows, releaseOK bool) (ok bool) {
	if port < minExecPort || port > maxExecPort || port%execPortStep != 0 {
		return false
	}
	if guestKnows && !releaseOK {
		return false
	}
	return true
}

// shouldDiscardFreshDrive decides whether a Start failure may remove a newly
// built container root drive (T-SHM-4 / COR-03).
//
// @ ensures discard == (isDocker && builtDrive && hasImage && errBeforeExec)
// @ ensures !errBeforeExec ==> !discard
// @ decreases
func shouldDiscardFreshDrive(isDocker, builtDrive, hasImage, errBeforeExec bool) (discard bool) {
	return isDocker && builtDrive && hasImage && errBeforeExec
}
