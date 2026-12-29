package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"vexel/internal/lg"
	"vexel/internal/store"
)

const (
	vexelAppID = "com.vexel.player"

	scheduleTick   = 5 * time.Second
	maxCatchUp     = 2 * time.Minute // after a stall, skip power actions older than this
	autoLaunchTick = 20 * time.Second
	launchWait     = time.Minute // first retry delay; doubles up to launchWaitMax
	launchWaitMax  = 15 * time.Minute
	wakeGrace      = 5 * time.Minute // a TV we just woke has nobody watching it
)

// Run applies schedules and auto-launch until ctx ends.
func (s *Server) Run(ctx context.Context) {
	go s.runAutoLaunch(ctx)
	last := time.Now()
	tick := time.NewTicker(scheduleTick)
	defer tick.Stop()
	for {
		s.applySchedules()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// Round strips the monotonic clock, which stops while a machine sleeps.
			now := time.Now().Round(0)
			from := last.Round(0)
			if now.Sub(from) > maxCatchUp {
				from = now.Add(-maxCatchUp)
			}
			s.runPowerSchedules(ctx, from, now)
			last = now
		}
	}
}

// applySchedules re-syncs every connected TV whose schedule has just changed.
func (s *Server) applySchedules() {
	s.playingMu.Lock()
	defer s.playingMu.Unlock()
	if s.playing == nil {
		s.playing = map[string]string{}
	}
	changed := false
	for _, tv := range s.store.ListTVs() {
		if s.hub.IsCasting(tv.ID) {
			continue // a sync would end the cast; stopping it syncs anyway
		}
		spec, _ := s.store.EffectivePlaySpec(tv.ID)
		key := fmt.Sprintf("%s|%d", tv.ActiveSchedule, spec.UpdatedAt)
		if s.playing[tv.ID] == key {
			continue
		}
		s.playing[tv.ID] = key
		s.hub.SyncTV(tv.ID)
		changed = true
	}
	if changed {
		s.hub.BroadcastAdminState()
	}
}

func (s *Server) runPowerSchedules(ctx context.Context, from, to time.Time) {
	on, off := s.store.DuePower(from, to)
	for _, tv := range on {
		go func() {
			// Wake-on-LAN gets no reply and can be lost, so send it a few times.
			for i := 0; i < 3; i++ {
				if err := s.wakeTV(tv); err != nil {
					log.Printf("Scheduled wake failed: tv=%s err=%v", tv.ID, err)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
			log.Printf("Scheduled wake sent: tv=%s", tv.ID)
		}()
	}
	for _, tv := range off {
		go func() {
			ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			log.Printf("Scheduled power off: tv=%s err=%v", tv.ID, s.powerOffTV(ctx, tv, true))
		}()
	}
}

func (s *Server) handleSaveSchedule(w http.ResponseWriter, r *http.Request) {
	var sc store.Schedule
	if err := decodeJSONBody(w, r, &sc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sc.ID = r.PathValue("id") // empty when adding
	sc.Name = truncateStr(strings.TrimSpace(sc.Name), 80)
	if sc.Spec != nil {
		if err := normalizePlaySpec(sc.Spec, s.cfg.DefaultSlideSec); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	saved, err := s.store.SaveSchedule(sc)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.applySchedules()
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"schedule": saved})
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteSchedule(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.applySchedules()
	s.hub.BroadcastAdminState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// launchTry tracks auto-launch attempts for one TV.
type launchTry struct {
	next time.Time
	wait time.Duration
	busy bool
}

func (s *Server) runAutoLaunch(ctx context.Context) {
	tries := map[string]*launchTry{}
	var mu sync.Mutex
	tick := time.NewTicker(autoLaunchTick)
	defer tick.Stop()
	for {
		for _, tv := range s.store.ListTVs() {
			mu.Lock()
			try := tries[tv.ID]
			if !tv.AutoLaunch || tv.Online {
				if try == nil || !try.busy {
					delete(tries, tv.ID)
					s.setLaunchNote(tv.ID, "")
				}
				mu.Unlock()
				continue
			}
			if try == nil {
				try = &launchTry{wait: launchWait}
				tries[tv.ID] = try
			}
			if try.busy || time.Now().Before(try.next) {
				mu.Unlock()
				continue
			}
			try.busy = true
			mu.Unlock()

			go func() {
				note, launched, err := s.autoLaunch(ctx, tv)
				mu.Lock()
				defer mu.Unlock()
				try.busy = false
				switch {
				case launched || err != nil:
					try.next = time.Now().Add(try.wait)
					try.wait = min(try.wait*2, launchWaitMax)
				default: // off or in use: keep looking, and start afresh when that ends
					try.next = time.Time{}
					try.wait = launchWait
				}
				if err != nil {
					note = err.Error()
					log.Printf("Auto-launch: tv=%s err=%v", tv.ID, err)
				}
				s.setLaunchNote(tv.ID, note)
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) setLaunchNote(id, note string) {
	if s.store.SetLaunchNote(id, note) {
		s.hub.BroadcastAdminState()
	}
}

// autoLaunch opens the player on tv if the TV is on and nobody is using it.
func (s *Server) autoLaunch(ctx context.Context, tv *store.TV) (note string, launched bool, err error) {
	switch {
	case tv.IP == "":
		return "Auto-launch needs the TV's IP address", false, nil
	case !tv.Paired:
		return "Auto-launch needs the TV to be paired first", false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !lg.Reachable(ctx, tv.IP, s.cfg.SSAPPort) {
		return "Waiting for the TV to come online", false, nil
	}
	err = s.withTV(ctx, tv, true, func(c *lg.Session) error {
		power, err := c.Power(ctx)
		if err != nil {
			return err
		}
		if !(lg.Status{Power: power}).On() {
			note = "TV is in standby"
			return nil
		}
		app, err := c.ForegroundApp(ctx)
		if err != nil {
			return err // unknown is not the same as free
		}
		if app == vexelAppID {
			note = "The Vexel app is open but not connected yet"
			return nil
		}
		if !isIdleApp(app) && !s.links.wokenWithin(tv.ID, wakeGrace) {
			note = "Not launched: " + app + " is on screen"
			return nil
		}
		launched = true
		note = "Player launched; waiting for it to connect"
		log.Printf("Auto-launch: tv=%s replacing=%q", tv.ID, app)
		return c.Launch(ctx, lg.BrowserAppID, map[string]any{"target": playerURL(s.publicHost(nil, tv.IP), tv.ID)})
	})
	return note, launched, err
}

// isIdleApp reports whether an app is what a TV shows when nobody is using it.
func isIdleApp(id string) bool {
	switch id {
	case "", "com.webos.app.home", "com.webos.app.homeconnect", "com.webos.app.screensaver":
		return true
	}
	return false
}
