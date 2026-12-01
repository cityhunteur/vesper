package task

import (
	"context"
	"testing"

	taskAPI "github.com/containerd/containerd/api/runtime/task/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestCheckpointAndUpdateAreRefused locks the recorded refusals (TD-042, D-114): checkpoint, a Create that restores
// from a checkpoint and Update answer Unimplemented and reach no backend.
func TestCheckpointAndUpdateAreRefused(t *testing.T) {
	ctx := context.Background()
	s, b := runningService(t)
	if _, err := s.Checkpoint(ctx, &taskAPI.CheckpointTaskRequest{ID: "init", Path: t.TempDir()}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("Checkpoint: got %v, want Unimplemented", err)
	}
	if _, err := s.Update(ctx, &taskAPI.UpdateTaskRequest{ID: "init"}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("Update: got %v, want Unimplemented", err)
	}
	if len(b.paused) != 0 || len(b.signals) != 0 {
		t.Fatalf("a refusal reached the backend: paused=%v signals=%v", b.paused, b.signals)
	}
	for _, r := range []*taskAPI.CreateTaskRequest{
		{ID: "restore", Bundle: t.TempDir(), Checkpoint: "/checkpoints/one"},
		{ID: "restore", Bundle: t.TempDir(), ParentCheckpoint: "/checkpoints/parent"},
	} {
		fresh, err := NewService(ctx, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fresh.Create(ctx, r); status.Code(err) != codes.Unimplemented {
			t.Fatalf("Create checkpoint=%q parent=%q: got %v, want Unimplemented", r.Checkpoint, r.ParentCheckpoint, err)
		}
	}
}
