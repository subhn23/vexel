package store

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Schedule kinds.
const (
	ScheduleContent  = "content"   // play Spec from Start until End
	SchedulePowerOn  = "power_on"  // wake at Start
	SchedulePowerOff = "power_off" // turn off at Start
)

// GroupPrefix marks a target that means every TV in a group.
const GroupPrefix = "group:"

const maxSchedules = 200

// Schedule is a weekly rule for one TV, a group ("group:Lobby") or "all".
type Schedule struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Target    string    `json:"target"`
	Days      []int     `json:"days"`          // 0 = Sunday; the day the window starts
	Start     string    `json:"start"`         // "HH:MM"
	End       string    `json:"end,omitempty"` // content only; at or before Start means the next day
	Spec      *PlaySpec `json:"spec,omitempty"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt int64     `json:"updatedAt"`
}

func parseClock(v string) (hour, minute int, err error) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return 0, 0, fmt.Errorf("time %q must look like 09:30", v)
	}
	return t.Hour(), t.Minute(), nil
}

// Validate checks a schedule and clears fields its kind does not use.
func (sc *Schedule) Validate() error {
	sc.Name = strings.TrimSpace(sc.Name)
	if sc.Name == "" {
		return errors.New("give the schedule a name")
	}
	if sc.Target == "" || sc.Target == GroupPrefix {
		return errors.New("choose which displays the schedule is for")
	}
	if len(sc.Days) == 0 {
		return errors.New("choose at least one day")
	}
	seen := map[int]bool{}
	for _, d := range sc.Days {
		if d < 0 || d > 6 || seen[d] {
			return errors.New("days must be different numbers from 0 (Sunday) to 6")
		}
		seen[d] = true
	}
	if _, _, err := parseClock(sc.Start); err != nil {
		return err
	}
	switch sc.Kind {
	case ScheduleContent:
		if _, _, err := parseClock(sc.End); err != nil {
			return err
		}
		if sc.Spec == nil || len(sc.Spec.MediaIDs) == 0 {
			return errors.New("choose at least one video or photo")
		}
	case SchedulePowerOn, SchedulePowerOff:
		sc.End, sc.Spec = "", nil
	default:
		return fmt.Errorf("unknown schedule kind %q", sc.Kind)
	}
	return nil
}

func (sc *Schedule) onDay(d time.Weekday) bool {
	for _, day := range sc.Days {
		if day == int(d) {
			return true
		}
	}
	return false
}

// startOn returns the start time on the calendar day offset days from now.
func (sc *Schedule) startOn(now time.Time, offset int) (time.Time, bool) {
	h, m, err := parseClock(sc.Start)
	if err != nil {
		return time.Time{}, false
	}
	y, mon, d := now.Date()
	st := time.Date(y, mon, d+offset, h, m, 0, 0, now.Location())
	return st, sc.onDay(st.Weekday())
}

// activeSince returns when the current content window began.
func (sc *Schedule) activeSince(now time.Time) (time.Time, bool) {
	if !sc.Enabled || sc.Kind != ScheduleContent || sc.Spec == nil {
		return time.Time{}, false
	}
	eh, em, err := parseClock(sc.End)
	if err != nil {
		return time.Time{}, false
	}
	for _, offset := range []int{0, -1} { // yesterday's window may run past midnight
		start, ok := sc.startOn(now, offset)
		if !ok {
			continue
		}
		y, mon, d := start.Date()
		end := time.Date(y, mon, d, eh, em, 0, 0, now.Location())
		if !end.After(start) {
			end = time.Date(y, mon, d+1, eh, em, 0, 0, now.Location())
		}
		if !now.Before(start) && now.Before(end) {
			return start, true
		}
	}
	return time.Time{}, false
}

// firesBetween reports whether a power schedule falls in (from, to].
func (sc *Schedule) firesBetween(from, to time.Time) bool {
	if !sc.Enabled || sc.Kind == ScheduleContent {
		return false
	}
	for _, offset := range []int{0, -1} { // -1 covers a check that spans midnight
		if at, ok := sc.startOn(to, offset); ok && at.After(from) && !at.After(to) {
			return true
		}
	}
	return false
}

// specificity ranks how narrowly target names tv; 0 means it does not apply.
func specificity(target string, tv *TV) int {
	switch {
	case target == tv.ID:
		return 3
	case strings.HasPrefix(target, GroupPrefix) && strings.EqualFold(target[len(GroupPrefix):], tv.Group):
		return 2
	case target == "all":
		return 1
	}
	return 0
}

// activeScheduleLocked picks the content schedule in charge of tv now: the
// narrowest target wins, then the latest start. Content sent to the TV after the
// window began takes over until the window ends; older overrides yield.
func (s *Store) activeScheduleLocked(tv *TV) *Schedule {
	now := s.now().In(s.loc)
	var best *Schedule
	var bestRank int
	var bestStart time.Time
	for _, sc := range s.state.Schedules {
		rank := specificity(sc.Target, tv)
		if rank == 0 || rank < bestRank {
			continue
		}
		start, ok := sc.activeSince(now)
		if !ok || (tv.Override != nil && tv.Override.UpdatedAt >= start.UnixMilli()) {
			continue
		}
		if best == nil || rank > bestRank || start.After(bestStart) {
			best, bestRank, bestStart = sc, rank, start
		}
	}
	return best
}

// DuePower lists the TVs that power schedules switch on or off in (from, to].
func (s *Store) DuePower(from, to time.Time) (on, off []*TV) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	from, to = from.In(s.loc), to.In(s.loc)
	for _, tv := range s.state.TVs {
		for _, sc := range s.state.Schedules {
			if specificity(sc.Target, tv) == 0 || !sc.firesBetween(from, to) {
				continue
			}
			if sc.Kind == SchedulePowerOn {
				on = append(on, s.snapshotLocked(tv))
			} else {
				off = append(off, s.snapshotLocked(tv))
			}
			break
		}
	}
	return on, off
}

// ListSchedules returns copies of all schedules in the order they were added.
func (s *Store) ListSchedules() []Schedule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Schedule, 0, len(s.state.Schedules))
	for _, sc := range s.state.Schedules {
		out = append(out, *sc)
	}
	return out
}

// SaveSchedule adds a schedule, or replaces the one with the same ID.
func (s *Store) SaveSchedule(sc Schedule) (Schedule, error) {
	if err := sc.Validate(); err != nil {
		return sc, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sc.UpdatedAt = s.now().UnixMilli()
	if sc.Spec != nil {
		spec := *sc.Spec
		spec.UpdatedAt = sc.UpdatedAt
		sc.Spec = &spec
	}
	if sc.ID == "" {
		if len(s.state.Schedules) >= maxSchedules {
			return sc, fmt.Errorf("no more than %d schedules are allowed", maxSchedules)
		}
		suffix, err := randomHex(4)
		if err != nil {
			return sc, err
		}
		sc.ID = "sch-" + suffix
		s.state.Schedules = append(s.state.Schedules, &sc)
		return sc, s.saveLocked()
	}
	for i, existing := range s.state.Schedules {
		if existing.ID == sc.ID {
			s.state.Schedules[i] = &sc
			return sc, s.saveLocked()
		}
	}
	return sc, fmt.Errorf("schedule %q not found", sc.ID)
}

// DeleteSchedule removes a schedule.
func (s *Store) DeleteSchedule(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, sc := range s.state.Schedules {
		if sc.ID == id {
			s.state.Schedules = append(s.state.Schedules[:i], s.state.Schedules[i+1:]...)
			return s.saveLocked()
		}
	}
	return fmt.Errorf("schedule %q not found", id)
}
