package main

// uid is the user and group the service runs as: its own, shared with no other service, so that no other process
// of the System VM may trace or signal it (council SEC-02). It has no entry in /etc/passwd and needs none.
const uid = 10040

// Check the actual identity after exec, independently of the supervisor.
// @ ensures ok == (real == 10040 && effective == 10040 && saved == 10040 && group == 10040 && effectiveGroup == 10040 && savedGroup == 10040 && count == 1 && supplementary == docker && docker > 0)
// @ decreases
func workerIdentity(real, effective, saved, group, effectiveGroup, savedGroup, count, supplementary, docker int) (ok bool) {
	return real == uid && effective == uid && saved == uid &&
		group == uid && effectiveGroup == uid && savedGroup == uid &&
		count == 1 && supplementary == docker && docker > 0
}
