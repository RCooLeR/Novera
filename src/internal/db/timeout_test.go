package db

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDatabaseOperationTimeoutDistinguishesOwnedLimitFromCallerCancellation(t *testing.T) {
	parent := t.Context()
	expired, cancel := context.WithDeadline(parent, time.Now().Add(-time.Second))
	defer cancel()
	err := databaseOperationTimeout(parent, expired, "Query", queryTimeout)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "Query timed out after 30s") {
		t.Fatalf("owned timeout = %v", err)
	}
	canceled, stop := context.WithCancel(parent)
	stop()
	if err := databaseOperationTimeout(canceled, canceled, "Query", queryTimeout); err != context.Canceled {
		t.Fatalf("caller cancellation = %v", err)
	}
	callerExpired, stopExpired := context.WithDeadline(parent, time.Now().Add(-time.Second))
	defer stopExpired()
	if err := databaseOperationTimeout(callerExpired, expired, "Query", queryTimeout); err != context.DeadlineExceeded {
		t.Fatalf("caller deadline = %v", err)
	}
	if err := databaseOperationTimeout(parent, parent, "Query", queryTimeout); err != nil {
		t.Fatalf("healthy operation = %v", err)
	}
}
