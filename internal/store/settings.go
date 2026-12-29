package store

import (
	"fmt"
	"time"
)

// Settings are server-wide choices made by an admin in the console.
type Settings struct {
	PublicHost string `json:"publicHost,omitempty"` // host[:port] TVs use; empty falls back to the startup flag
	TimeZone   string `json:"timeZone,omitempty"`   // IANA name for schedules; empty means the server's own
}

// GetSettings returns the saved settings.
func (s *Store) GetSettings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Settings
}

// SetSettings validates and saves the settings.
func (s *Store) SetSettings(next Settings) error {
	loc := time.Local
	if next.TimeZone != "" {
		var err error
		if loc, err = time.LoadLocation(next.TimeZone); err != nil {
			return fmt.Errorf("unknown time zone %q; use a name like Asia/Kolkata", next.TimeZone)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.state.Settings
	s.state.Settings = next
	if err := s.saveLocked(); err != nil {
		s.state.Settings = previous
		return err
	}
	s.loc = loc
	return nil
}

// LocalNow returns the time in the zone schedules run in.
func (s *Store) LocalNow() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.now().In(s.loc)
}
