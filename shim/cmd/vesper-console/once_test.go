package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestConfigureFinality(t *testing.T) {
	for _, outcome := range []string{"setup failure", "publication failure", "success"} {
		t.Run(outcome, func(t *testing.T) {
			dir := t.TempDir()
			lock, ready := filepath.Join(dir, "claim"), filepath.Join(dir, "ready")
			if outcome == "publication failure" {
				ready = filepath.Join(dir, "absent", "ready")
			}
			var calls, successes atomic.Int32
			c := configuration{lock: lock, ready: ready, personalize: func() error {
				calls.Add(1)
				if _, err := os.Stat(ready); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("premature publication: %v", err)
				}
				if outcome == "setup failure" {
					return errors.New("setup failed")
				}
				return nil
			}}
			var wg sync.WaitGroup
			for range 32 {
				wg.Go(func() {
					if c.execute() == nil {
						successes.Add(1)
					}
				})
			}
			wg.Wait()
			claim, err := os.Stat(lock)
			if err != nil || calls.Load() != 1 || c.execute() == nil || calls.Load() != 1 {
				t.Fatalf("claim %v, setup calls %d", err, calls.Load())
			}
			marker, err := os.Stat(ready)
			if outcome == "success" {
				if err != nil || !os.SameFile(claim, marker) || successes.Load() != 1 {
					t.Fatalf("ready %v, successes %d", err, successes.Load())
				}
			} else if !errors.Is(err, os.ErrNotExist) || successes.Load() != 0 {
				t.Fatalf("unexpected ready %v, successes %d", err, successes.Load())
			}
			if mayStart(true, err == nil) != (outcome == "success") || !mayStart(false, false) {
				t.Fatal("wrong RUN decision")
			}
		})
	}
}
