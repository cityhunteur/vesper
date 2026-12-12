package main

// Once the exclusive claim succeeds, no error path releases it. Publication
// is the last fallible step, so a failed attempt cannot leave a ready guest.
// @ requires acc(c) && c.existsErr != nil && (c.ready ==> c.claimed) && 0 <= c.calls && c.calls <= 1 && (c.calls > 0 ==> c.claimed)
// @ ensures acc(c) && (c.ready ==> c.claimed) && 0 <= c.calls && c.calls <= 1 && (c.calls > 0 ==> c.claimed)
// @ ensures c.claimed == (old(c.claimed) || old(c.openErr) == nil)
// @ ensures old(c.claimed) ==> c.claimed && c.ready == old(c.ready) && c.calls == old(c.calls) && err != nil
// @ ensures !old(c.claimed) ==> c.ready == (err == nil)
// @ ensures err == nil ==> c.calls == 1 && c.claimed && c.ready
// @ decreases
func (c *configuration) execute() (err error) {
	if err := c.claim(); err != nil {
		return err
	}
	if err := c.personalize(); err != nil {
		return err
	}
	return c.publish()
}

// @ ensures allowed == (!warm || ready)
// @ decreases
func mayStart(warm, ready bool) (allowed bool) {
	return !warm || ready
}
