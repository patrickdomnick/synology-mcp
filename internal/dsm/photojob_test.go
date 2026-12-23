package dsm

import (
	"context"
	"errors"
	"testing"
)

// A stopped job counts as stopped whatever error the interrupted request returns.
func TestStoppedPhotoJob(t *testing.T) {
	for _, stop := range []bool{true, false} {
		c := newWriteTestClient(t, newMockDSM(t), true)
		running, end := make(chan struct{}), make(chan struct{})
		plan, err := c.PlanPhotoJob("move", "", false, 1, nil, func(ctx context.Context, _ *PhotoJob) error {
			close(running)
			select {
			case <-ctx.Done():
			case <-end:
			}
			return errors.New("connection closed")
		})
		if err != nil {
			t.Fatal(err)
		}
		applied := make(chan error, 1)
		go func() {
			_, err := c.ApplyWrite(t.Context(), plan.PlanID)
			applied <- err
		}()
		<-running
		want := "stopped"
		if !stop {
			want = "failed"
			close(end)
			<-applied
		}
		if status, ok := c.PhotoJobStatus(stop); !ok || status.State != want {
			t.Errorf("stop %v: state %q, want %q", stop, status.State, want)
		}
	}
}
