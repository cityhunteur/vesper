//go:build !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "vesper-warm runs inside the Linux System VM")
	os.Exit(2)
}
