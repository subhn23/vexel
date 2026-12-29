package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStoreAutoMergeAndEffectivePlaySpec(t *testing.T) {
	tmp := t.TempDir()
	mediaDir := filepath.Join(tmp, "media")
	dataFile := filepath.Join(tmp, "data", "state.json")

	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "promo.mp4"), []byte("fakevideo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "slide1.jpg"), []byte("fakeimg"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := New(dataFile, mediaDir, 10)
	if err != nil {
		t.Fatalf("New store failed: %v", err)
	}

	// Discovered first via SSDP with DHCP IP, then player connects with same IP and upgrades record.
	st.UpsertSSDPTV("uuid:lg-123", "192.168.1.44", "LG OLED")
	tv := st.UpsertPlayerTV("tv-lobby", "192.168.1.44", "aa:bb:cc:dd:ee:ff", "consumer", "OLED55")
	if tv.ID != "tv-lobby" || tv.IP != "192.168.1.44" || tv.MAC != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("unexpected merged TV: %+v", tv)
	}
	if got := len(st.ListTVs()); got != 1 {
		t.Fatalf("expected 1 merged TV, got %d", got)
	}

	// Default content auto-expands to all media when MediaIDs is empty.
	spec, items := st.EffectivePlaySpec("tv-lobby")
	if spec.SlideDurationSec != 10 || len(items) != 2 {
		t.Fatalf("unexpected default effective spec=%+v items=%d", spec, len(items))
	}

	// Per-TV override plays specific media, then reverting restores default.
	if _, err := st.SetTVOverride("tv-lobby", &PlaySpec{Mode: "video", MediaIDs: []string{"promo.mp4"}, Loop: true}); err != nil {
		t.Fatal(err)
	}
	_, ovItems := st.EffectivePlaySpec("tv-lobby")
	if len(ovItems) != 1 || ovItems[0].ID != "promo.mp4" {
		t.Fatalf("expected override item promo.mp4, got %+v", ovItems)
	}

	if _, err := st.SetTVOverride("tv-lobby", nil); err != nil {
		t.Fatal(err)
	}
	_, revertedItems := st.EffectivePlaySpec("tv-lobby")
	if len(revertedItems) != 2 {
		t.Fatalf("expected 2 default items after revert, got %d", len(revertedItems))
	}

	// Verify state.json and secrets.json permissions and key separation.
	st.SetClientKey("tv-lobby", "pair-secret-123")
	if st.GetClientKey("tv-lobby") != "pair-secret-123" {
		t.Fatal("expected GetClientKey to return persisted key")
	}
	if runtime.GOOS == "windows" {
		return // Windows has no Unix permission bits to check
	}
	info, err := os.Stat(dataFile)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected state.json mode 0600, got %o", perm)
	}
	secInfo, err := os.Stat(filepath.Join(filepath.Dir(dataFile), "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := secInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected secrets.json mode 0600, got %o", perm)
	}
}
