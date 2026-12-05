//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cityhunteur/vesper/shim/internal/bundle"
	"github.com/cityhunteur/vesper/shim/internal/shares"
)

// prepareRun consolidates the four per-RUN setup helpers (shares mount, volumes check,
// docker files + net sysctls, and shares refresh) into a single Go invocation that
// parses config.json once and fails closed on every check (PERF-03, SEC-07).
// Returns (stage, err) where stage matches vesper-guest-session's ERROR stage names.
func prepareRun(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return "start", fmt.Errorf("read config: %w", err)
	}
	var spec struct{ Annotations map[string]string }
	if err := json.Unmarshal(raw, &spec); err != nil {
		return "start", fmt.Errorf("parse config: %w", err)
	}
	hasShares := spec.Annotations[shares.Annotation] != "" || spec.Annotations[shares.CoversAnnotation] != ""
	if hasShares {
		if err := shares.MountAll(dir, "/newroot"); err != nil {
			return "shares", err
		}
	}
	if spec.Annotations[bundle.VolumesAnnotation] != "" {
		if err := checkVolumes(dir); err != nil {
			return "volumes", err
		}
	}
	if spec.Annotations[bundle.NetSysctlsAnnotation] != "" || spec.Annotations[bundle.FilesAnnotation] != "" {
		if err := writeDockerFiles(dir); err != nil {
			return "files", err
		}
	}
	if hasShares {
		fmt.Fprintln(os.Stderr, refreshShares(dir))
	}
	return "", nil
}
