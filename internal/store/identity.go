package store

import (
	"fmt"
	"strings"
)

// isStubLocked reports whether tv was only seen on the network or typed in by an
// admin: no player has ever been admitted for it, so a player may take it over.
func (s *Store) isStubLocked(tv *TV) bool {
	return s.secrets.TVDeviceTokens[tv.ID] == "" &&
		(strings.HasPrefix(tv.ID, "ssdp-") || strings.HasPrefix(tv.ID, "manual-"))
}

// resolveIDLocked maps an ID sent by a player to a registry key. An exact match
// comes first because discovered IDs are longer than the ones sanitizeID allows.
func (s *Store) resolveIDLocked(id string) string {
	if s.state.TVs[id] != nil {
		return id
	}
	return sanitizeID(id)
}

func (s *Store) stubAtLocked(ip string) *TV {
	if ip == "" {
		return nil
	}
	for _, tv := range s.state.TVs {
		if tv.IP == ip && s.isStubLocked(tv) {
			return tv
		}
	}
	return nil
}

// knownTVLocked finds the record a connecting player already has: by the ID in
// its launch URL, else by MAC. A record whose player is connected never matches,
// so a second device cannot displace a live one.
func (s *Store) knownTVLocked(id, mac string) *TV {
	if tv := s.state.TVs[id]; tv != nil && !tv.Online {
		return tv
	}
	if mac != "" {
		for _, tv := range s.state.TVs {
			if !tv.Online && strings.EqualFold(tv.MAC, mac) {
				return tv
			}
		}
	}
	return nil
}

// KnownTV returns the record that approving this player would reuse, so the
// admin can see it before deciding.
func (s *Store) KnownTV(preferredID, mac string) (*TV, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tv := s.knownTVLocked(s.resolveIDLocked(preferredID), mac)
	if tv == nil {
		return nil, false
	}
	return cloneTV(tv), true
}

// renameTVLocked moves a record, and everything that refers to it, to a new ID.
func (s *Store) renameTVLocked(tv *TV, id string) {
	old := tv.ID
	if old == id {
		return
	}
	delete(s.state.TVs, old)
	tv.ID = id
	s.state.TVs[id] = tv
	for _, m := range []map[string]string{s.secrets.TVClientKeys, s.secrets.TVTLSFingerprints, s.secrets.TVDeviceTokens} {
		if v, ok := m[old]; ok {
			m[id] = v
			delete(m, old)
		}
	}
	for _, u := range s.state.Users {
		for i, allowed := range u.AllowedTVs {
			if allowed == old {
				u.AllowedTVs[i] = id
			}
		}
	}
	for _, sc := range s.state.Schedules {
		if sc.Target == old {
			sc.Target = id
		}
	}
	_ = s.saveSecretsLocked()
}

// absorbStubLocked folds what a stub learned about the TV into its real record.
func (s *Store) absorbStubLocked(tv, stub *TV) {
	if tv.SSDPUSN == "" {
		tv.SSDPUSN = stub.SSDPUSN
	}
	if tv.MAC == "" {
		tv.MAC = stub.MAC
	}
	if tv.Model == "" {
		tv.Model = stub.Model
	}
	for _, m := range []map[string]string{s.secrets.TVClientKeys, s.secrets.TVTLSFingerprints} {
		if m[tv.ID] == "" && m[stub.ID] != "" {
			m[tv.ID] = m[stub.ID]
		}
	}
	s.dropTVLocked(stub.ID)
	_ = s.saveSecretsLocked()
}

func (s *Store) dropTVLocked(id string) {
	delete(s.state.TVs, id)
	delete(s.secrets.TVClientKeys, id)
	delete(s.secrets.TVTLSFingerprints, id)
	delete(s.secrets.TVDeviceTokens, id)
	delete(s.launchNotes, id)
}

// claimIPLocked makes sure no other TV holds ip, folding in a stub that does.
func (s *Store) claimIPLocked(tv *TV, ip string) error {
	if ip == "" {
		return nil
	}
	if stub := s.stubAtLocked(ip); stub != nil && stub != tv {
		s.absorbStubLocked(tv, stub)
	}
	for _, other := range s.state.TVs {
		if other != tv && other.IP == ip {
			return fmt.Errorf("%s is already used by %q; change or remove that display first", ip, other.Name)
		}
	}
	return nil
}

// AddTV registers a TV by address, for networks where discovery cannot reach it.
func (s *Store) AddTV(name, group, ip, mac string) (*TV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.state.TVs {
		if other.IP == ip {
			return nil, fmt.Errorf("%s is already registered as %q", ip, other.Name)
		}
	}
	s.pruneIfFullLocked()
	// Random, because an address can be reused after a TV is renumbered.
	suffix, err := randomHex(4)
	if err != nil {
		return nil, err
	}
	tv := &TV{
		ID:          "manual-" + suffix,
		Name:        nonEmpty(name, fmt.Sprintf("LG TV (%s)", ip)),
		Group:       nonEmpty(group, "Default"),
		DisplayType: "consumer",
		IP:          ip,
		IPManual:    true,
		MAC:         strings.ToUpper(mac),
		LastSeen:    s.now(),
	}
	s.state.TVs[tv.ID] = tv
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return s.snapshotLocked(tv), nil
}

// FillTVDetails records what a TV reports about itself, without replacing
// anything an admin entered.
func (s *Store) FillTVDetails(id, model, mac string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tv, ok := s.state.TVs[id]
	if !ok || ((tv.Model != "" || model == "") && (tv.MAC != "" || mac == "")) {
		return
	}
	tv.Model = nonEmpty(tv.Model, model)
	tv.MAC = nonEmpty(tv.MAC, strings.ToUpper(mac))
	_ = s.saveLocked()
}

// SetLaunchNote records auto-launch progress and reports whether it changed.
func (s *Store) SetLaunchNote(id, note string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.launchNotes[id] == note {
		return false
	}
	if note == "" {
		delete(s.launchNotes, id)
	} else {
		s.launchNotes[id] = note
	}
	return true
}

// snapshotLocked copies a TV and fills in the fields derived from other state.
func (s *Store) snapshotLocked(tv *TV) *TV {
	cp := cloneTV(tv)
	cp.Paired = s.secrets.TVClientKeys[tv.ID] != ""
	cp.AutoLaunchNote = s.launchNotes[tv.ID]
	if sc := s.activeScheduleLocked(tv); sc != nil {
		cp.ActiveSchedule = sc.Name
	}
	return cp
}
