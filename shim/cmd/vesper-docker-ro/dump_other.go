//go:build !linux

package main

// The deployed service runs on Linux.
func prepareWorker(string) error { return nil }
