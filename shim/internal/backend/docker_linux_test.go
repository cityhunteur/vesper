//go:build linux

package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdmitDriveCheckThinSharedGrowthPool(t *testing.T) {
	const (
		gib = int64(1 << 30)
		mib = int64(1 << 20)
	)
	// TD-115: 10 existing sparse drives (40 GiB unallocated room) on a 64 GiB disk
	// with 44 GiB free must admit an 11th container whose seed is 12 MiB.
	if err := admitDriveCheck(44*gib, 12*1024, 40*gib, DriveGrowthPoolBytes, 2*gib); err != nil {
		t.Fatalf("11th container should be admitted with 44 GiB free: %v", err)
	}

	// On an 8 GiB System VM (8 GiB reserve), 14 GiB free with 4 GiB shared growth pool
	// still admits a 100 MiB seed (14 - 4 - 0.1 = 9.9 GiB >= 8 GiB).
	if err := admitDriveCheck(14*gib, 100*1024, 28*gib, DriveGrowthPoolBytes, 8*gib); err != nil {
		t.Fatalf("stack container on 8 GiB VM should be admitted: %v", err)
	}

	// Low disk: 5.5 GiB free, 4 GiB shared growth pool, 2 GiB reserve -> must refuse.
	err := admitDriveCheck(5*gib+512*mib, 12*1024, 4*gib, DriveGrowthPoolBytes, 2*gib)
	if err == nil {
		t.Fatal("expected refusal when free space drops below reserve + growth pool")
	}
	if !strings.Contains(err.Error(), "shared growth pool") || !strings.Contains(err.Error(), "docker container prune") {
		t.Fatalf("unexpected error wording: %v", err)
	}

	// Named volume (extraRoomBytes=0) with no existing container drives: 3 GiB free,
	// 512 MiB seed, 2 GiB reserve -> admitted.
	if err := admitDriveCheck(3*gib, 512*1024, 0, 0, 2*gib); err != nil {
		t.Fatalf("named volume with no existing container drives should be admitted: %v", err)
	}

	// Named volume respects existing container drives' bounded growth pool:
	// 5 GiB free, 4 GiB existing room, 512 MiB seed, 2 GiB reserve -> refused.
	if err := admitDriveCheck(5*gib, 512*1024, 16*gib, 0, 2*gib); err == nil {
		t.Fatal("expected named volume refusal when existing growth pool + reserve exceed free space")
	}

	// Invalid / overflow inputs refused.
	if err := admitDriveCheck(100*gib, -1, 0, 0, 0); err == nil {
		t.Fatal("expected refusal on negative needKiB")
	}
	if err := admitDriveCheck(100*gib, 1<<55, 0, 0, 0); err == nil {
		t.Fatal("expected refusal on overflowing needKiB")
	}
}

func TestHostFreeBytesClampsAdmission(t *testing.T) {
	now := time.Unix(1_700_000_200, 0)
	p := filepath.Join(t.TempDir(), "hostfree")

	// Fresh report within 120 s is accepted.
	if err := os.WriteFile(p, []byte(fmt.Sprintf("%d %d\n", 1<<30, now.Unix()-30)), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, ok := hostFreeBytes(p, now); !ok || b != 1<<30 {
		t.Fatalf("fresh hostfree: got (%d, %v), want (%d, true)", b, ok, 1<<30)
	}

	// Stale report older than 120 s is ignored.
	if err := os.WriteFile(p, []byte(fmt.Sprintf("%d %d\n", 1<<20, now.Unix()-121)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := hostFreeBytes(p, now); ok {
		t.Fatal("stale hostfree (>120s) should be ignored")
	}

	// Malformed or missing file is ignored cleanly.
	if err := os.WriteFile(p, []byte("not-a-number\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := hostFreeBytes(p, now); ok {
		t.Fatal("malformed hostfree should be ignored")
	}
	if _, ok := hostFreeBytes(p+".missing", now); ok {
		t.Fatal("missing hostfree should be ignored")
	}
}
