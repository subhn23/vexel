package store

// GetBranding returns the saved white-label settings.
func (s *Store) GetBranding() Branding {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Branding
}

// UpdateBranding changes the saved white-label settings and persists them.
func (s *Store) UpdateBranding(change func(*Branding)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.state.Branding
	change(&s.state.Branding)
	if err := s.saveLocked(); err != nil {
		s.state.Branding = previous
		return err
	}
	return nil
}
