package settings

// Version zero denotes the original unversioned settings document.
const settingsFormatVersion = 1

// WireIndexCache applies the active preference and follows successful settings
// writes. Settings does not depend on the file engine or expose the hook to RPC.
func WireIndexCache(s *Service, apply func(bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applyIndexCache = apply
	current := s.loadNormalizedLocked()
	s.setIndexCacheLocked(s.loadErr == nil && !current.DisableIndexCache)
}

func (s *Service) setIndexCacheLocked(enabled bool) {
	if s.applyIndexCache != nil {
		s.applyIndexCache(enabled)
	}
}

// RetryLoad rechecks the same primary file after the user repairs it or
// restores access. A failed retry cannot authorize a later write.
func (s *Service) RetryLoad() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadErr = nil
	current := s.loadNormalizedLocked()
	if s.loadErr != nil {
		return s.loadErr
	}
	s.setIndexCacheLocked(!current.DisableIndexCache)
	return nil
}

// LoadForProvider makes a failed settings read fatal to an outbound request.
// A fallback theme is harmless, but a fallback provider may be unintended.
func LoadForProvider(source interface{ Load() Settings }) (Settings, error) {
	if s, ok := source.(*Service); ok {
		s.mu.Lock()
		defer s.mu.Unlock()
		current := s.loadNormalizedLocked()
		if s.loadErr != nil {
			return Settings{}, s.loadErr
		}
		return current, nil
	}
	return source.Load(), nil
}
