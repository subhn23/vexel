package store

import (
	"path/filepath"
	"testing"
	"time"
)

func scheduleStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	tmp := t.TempDir()
	st, err := New(filepath.Join(tmp, "data", "state.json"), filepath.Join(tmp, "media"), 8)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSettings(Settings{TimeZone: "Asia/Kolkata"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.now = func() time.Time { return now }
	return st, &now
}

func TestContentSchedules(t *testing.T) {
	st, now := scheduleStore(t)
	at := func(day, hour, min int) { *now = time.Date(2026, 12, day, hour, min, 0, 0, st.loc) } // the 28th is a Monday
	active := func() string { tv, _ := st.GetTV("tv-1"); return tv.ActiveSchedule }
	add := func(sc Schedule) {
		t.Helper()
		sc.Kind, sc.Enabled = ScheduleContent, true
		sc.Spec = &PlaySpec{Mode: "playlist", MediaIDs: []string{sc.Name}}
		if _, err := st.SaveSchedule(sc); err != nil {
			t.Fatal(err)
		}
	}
	at(28, 6, 0)
	st.UpsertPlayerTV("tv-1", "10.0.0.1", "", "browser", "")
	add(Schedule{Name: "all day", Target: "all", Days: []int{1}, Start: "08:00", End: "20:00"})
	add(Schedule{Name: "lunch", Target: "group:default", Days: []int{1}, Start: "12:00", End: "13:00"})
	add(Schedule{Name: "night", Target: "tv-1", Days: []int{1}, Start: "22:00", End: "02:00"})

	for _, c := range []struct {
		day, hour, min int
		want           string
	}{
		{28, 7, 59, ""}, {28, 8, 0, "all day"}, {28, 12, 30, "lunch"}, {28, 13, 0, "all day"},
		{28, 20, 0, ""}, {28, 23, 0, "night"}, {29, 1, 59, "night"}, {29, 2, 0, ""}, {29, 9, 0, ""},
	} {
		at(c.day, c.hour, c.min)
		if got := active(); got != c.want {
			t.Errorf("day %d %02d:%02d: active = %q, want %q", c.day, c.hour, c.min, got, c.want)
		}
	}

	// Content sent earlier yields to a schedule; content sent during it takes over.
	at(28, 7, 0)
	if _, err := st.SetTVOverride("tv-1", &PlaySpec{Mode: "video"}); err != nil {
		t.Fatal(err)
	}
	at(28, 9, 0)
	if got := active(); got != "all day" {
		t.Errorf("an older override blocked the schedule: %q", got)
	}
	if _, err := st.SetTVOverride("tv-1", &PlaySpec{Mode: "video"}); err != nil {
		t.Fatal(err)
	}
	if got := active(); got != "" {
		t.Errorf("content sent now was ignored in favour of %q", got)
	}
}

func TestPowerSchedules(t *testing.T) {
	st, now := scheduleStore(t)
	*now = time.Date(2026, 12, 28, 6, 0, 0, 0, st.loc)
	st.UpsertPlayerTV("tv-1", "10.0.0.1", "", "browser", "")
	for kind, start := range map[string]string{SchedulePowerOn: "07:00", SchedulePowerOff: "00:00"} {
		if _, err := st.SaveSchedule(Schedule{Name: kind, Kind: kind, Target: "all", Days: []int{1, 2}, Start: start, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	due := func(day, hour, min, sec int) (int, int) {
		to := time.Date(2026, 12, day, hour, min, sec, 0, st.loc)
		on, off := st.DuePower(to.Add(-5*time.Second).UTC(), to.UTC())
		return len(on), len(off)
	}
	if on, off := due(28, 7, 0, 0); on != 1 || off != 0 {
		t.Errorf("07:00:00: on=%d off=%d", on, off)
	}
	if on, _ := due(28, 7, 0, 5); on != 0 {
		t.Error("the same minute fired twice")
	}
	if _, off := due(29, 0, 0, 3); off != 1 {
		t.Error("midnight did not fire")
	}
	if on, off := due(30, 7, 0, 0); on+off != 0 {
		t.Error("fired on a day that was not chosen")
	}
}

func TestRenameKeepsReferences(t *testing.T) {
	st, _ := scheduleStore(t)
	stub, err := st.AddTV("Lobby", "", "10.0.0.9", "")
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser("casty", "password1", RoleCast, []string{stub.ID}, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSchedule(Schedule{Name: "x", Kind: SchedulePowerOn, Target: stub.ID, Days: []int{1}, Start: "07:00"}); err != nil {
		t.Fatal(err)
	}
	tv, _, err := st.ApprovePendingTV("tv-real", "10.0.0.9", "", "consumer", "", "", "")
	if err != nil || tv.ID != "tv-real" || tv.Name != "Lobby" {
		t.Fatalf("tv=%+v err=%v", tv, err)
	}
	if got, _ := st.GetUser(u.ID); got.AllowedTVs[0] != "tv-real" {
		t.Error("the user lost access to the TV")
	}
	if st.ListSchedules()[0].Target != "tv-real" {
		t.Error("the schedule lost its TV")
	}
}
