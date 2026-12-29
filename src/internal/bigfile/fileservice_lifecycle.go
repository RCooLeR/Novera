package bigfile

import (
	"context"
	"errors"
	"time"
)

var ErrServiceStopped = errors.New("big-file service is shutting down")

func (s *FileService) ensureServiceRunning() error {
	if s == nil || s.reg == nil {
		return ErrServiceStopped
	}
	s.serviceMu.Lock()
	stopping := s.serviceStopping
	s.serviceMu.Unlock()
	if stopping {
		return ErrServiceStopped
	}
	return nil
}

func (s *FileService) beginServiceShutdown() (bool, chan struct{}) {
	if s == nil {
		done := make(chan struct{})
		close(done)
		return false, done
	}
	s.serviceMu.Lock()
	if s.serviceStopDone == nil {
		s.serviceStopDone = make(chan struct{})
	}
	done := s.serviceStopDone
	if s.serviceStopping {
		s.serviceMu.Unlock()
		return false, done
	}
	s.serviceStopping = true
	s.serviceMu.Unlock()
	return true, done
}

// ServiceShutdown permanently closes service admission, cancels interactive
// searches and the active transform job, cancels all indexers, then drains
// retained leases. A blocked storage device must not hold the main thread
// indefinitely. Cleanup keeps ownership of leases if the caller times out.
func (s *FileService) ServiceShutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.shutdownContext(ctx)
}

func (s *FileService) shutdownContext(ctx context.Context) error {
	if s == nil {
		return nil
	}
	owner, done := s.beginServiceShutdown()
	if owner {
		go s.drainService(done)
	}
	select {
	case <-done:
	case <-ctx.Done():
		select {
		case <-done:
		default:
			return ctx.Err()
		}
	}
	s.serviceMu.Lock()
	defer s.serviceMu.Unlock()
	return s.serviceStopErr
}

func (s *FileService) drainService(done chan struct{}) {
	s.cancelAllSearchRequests()
	jobDone := s.jobs().stop()
	registryDone := s.reg.BeginShutdown()
	<-jobDone
	<-registryDone
	registryErr := s.reg.Shutdown(context.Background())

	s.sqlMu.Lock()
	s.sqlSummary = make(map[string]cachedSQLSummary)
	s.sqlMu.Unlock()
	s.editMu.Lock()
	s.preparedEdits = make(map[string]struct{})
	s.editMu.Unlock()

	s.serviceMu.Lock()
	s.serviceStopErr = registryErr
	close(done)
	s.serviceMu.Unlock()
}
