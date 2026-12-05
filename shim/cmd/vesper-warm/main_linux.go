//go:build linux

// vesper-warm is the chroot-confined standby microVM personalization and namespace holder helper (TD-100).
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/cityhunteur/vesper/shim/internal/warmpool"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: vesper-warm hold|patch-configure ...")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "hold":
		pid, startTime, err := warmpool.StartHolder()
		if err != nil {
			fmt.Fprintf(os.Stderr, "vesper-warm hold: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("%d %s\n", pid, startTime)
	case "patch-configure":
		fs := flag.NewFlagSet("patch-configure", flag.ExitOnError)
		jail := fs.String("jail-root", "", "jail root directory to chroot into")
		uid := fs.Uint("uid", 10000, "expected Firecracker peer uid")
		drive := fs.String("drive", "/c.ext4", "chroot-relative patched rootfs drive path")
		mac := fs.String("mac", "", "guest eth0 MAC")
		addr := fs.String("addr", "", "guest eth0 IPv4 CIDR")
		gw := fs.String("gw", "", "guest IPv4 default gateway")
		mtu := fs.Int("mtu", 1500, "guest eth0 MTU")
		sectors := fs.Uint64("sectors", 0, "expected /dev/vda 512-byte sector count")
		dns := fs.String("dns", "", "optional guest DNS link CIDR (169.254.78.2/30)")
		testNetFail := fs.Bool("test-net-fail", false, "inject network failure for testing")
		timeout := fs.Duration("timeout", 10*time.Second, "deadline")
		_ = fs.Parse(os.Args[2:])
		if *jail == "" {
			fmt.Fprintln(os.Stderr, "vesper-warm patch-configure: --jail-root is required")
			os.Exit(2)
		}
		req := warmpool.ConfigureReq{
			MAC:             *mac,
			Addr:            *addr,
			Gateway:         *gw,
			MTU:             *mtu,
			ExpectedSectors: *sectors,
			DNS:             *dns,
			TestNetFail:     *testNetFail,
		}
		if err := warmpool.ChrootJail(*jail); err != nil {
			fmt.Fprintf(os.Stderr, "vesper-warm patch-configure: %v\n", err)
			os.Exit(1)
		}
		if err := warmpool.PatchAndConfigure(warmpool.APIPath, warmpool.VsockPath, uint32(*uid), 0, true, *drive, req, *timeout); err != nil {
			fmt.Fprintf(os.Stderr, "vesper-warm patch-configure: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "vesper-warm: unknown subcommand %q\n", os.Args[1])
		os.Exit(2)
	}
}
