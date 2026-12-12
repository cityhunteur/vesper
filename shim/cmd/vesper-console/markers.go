package main

import (
	"fmt"
	"os"
)

type configuration struct {
	lock, ready string
	personalize func() error
}

func (c *configuration) claim() error {
	f, err := os.OpenFile(c.lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("configure already claimed: %w", err)
	}
	// A close error consumes the claim, just like a failed setup.
	return f.Close()
}

func (c *configuration) publish() error {
	// Publish the empty lock file under a second name on the same tmpfs.
	// Unlike create followed by close, link cannot expose readiness and
	// then report a close failure. An existing destination is never replaced.
	if err := os.Link(c.lock, c.ready); err != nil {
		return fmt.Errorf("publish configured marker: %w", err)
	}
	return nil
}
