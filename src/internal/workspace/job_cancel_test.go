package workspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"novera/internal/jobs"
)

func TestRunTrackedWiresJobCancellationContext(t *testing.T) {
	s := New()
	ledger := jobs.New()
	WireJobsAndArtifacts(s, ledger, nil)

	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.runTracked(t.Context(), "dump-test", "cancellable dump", func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("tracked operation did not start")
	}
	list := ledger.ListJobs()
	if len(list) != 1 {
		t.Fatalf("jobs = %+v, want one running job", list)
	}
	if err := ledger.CancelJob(list[0].ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runTracked error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tracked operation did not stop after cancellation")
	}
	job, err := ledger.GetJob(list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != jobs.StatusCanceled {
		t.Fatalf("job status = %q, want canceled", job.Status)
	}
}

func TestRunTrackedFinishesPanicAndRecordsArtifactWarning(t *testing.T) {
	s := New()
	ledger := jobs.New()
	WireJobsAndArtifacts(s, ledger, nil)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected producer panic")
			}
		}()
		_ = s.runTracked(t.Context(), "test", "panic", func(context.Context) error { panic("producer") })
	}()
	if ledger.ListJobs()[0].Status != jobs.StatusFailed {
		t.Fatal("interrupted job still running")
	}
	if err := s.runTracked(t.Context(), "test", "warning", func(context.Context) error { return errArtifactWarning }); err != nil {
		t.Fatal(err)
	}
	job, err := ledger.GetJob(ledger.ListJobs()[0].ID)
	if err != nil || job.Status != jobs.StatusSuccess || len(job.Log) == 0 {
		t.Fatalf("warning was not recorded: %+v %v", job, err)
	}
}

func TestJobObservesCallerCancellation(t *testing.T) {
	s := &Service{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := s.runTracked(ctx, "test", "cancel", func(work context.Context) error {
		cancel()
		return work.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("caller did not cancel job: %v", err)
	}
}
