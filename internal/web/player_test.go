package web

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The player has to start on webOS 3 (Chromium 38). One unsupported token stops
// the whole script, so look for the newer syntax that is easy to type by habit.
func TestPlayerRunsOnOldTVs(t *testing.T) {
	newJS := regexp.MustCompile("(?m)^\\s+\\w+,$|=>|`|\\?\\.|\\?\\?|\\.\\.\\.[\\w\\[]|\\b(const|let|class|async|await)\\s|\\bfor\\s*\\([^;)]*\\sof\\s|new (URL|Promise|URLSearchParams)\\b|\\bfetch\\(")
	comment := regexp.MustCompile(`(?m)(^|\s)//.*$`)
	newCSS := regexp.MustCompile(`(?m)^\s*(inset|gap|aspect-ratio):`)

	check := func(name string, src []byte) {
		src = comment.ReplaceAll(src, nil)
		bad := newJS
		if filepath.Ext(name) == ".css" {
			bad = newCSS
		}
		if m := bad.FindIndex(src); m != nil {
			t.Errorf("%s:%d: %q does not work on older TVs", name, 1+bytes.Count(src[:m[0]], []byte("\n")), src[m[0]:m[1]])
		}
	}
	for _, name := range []string{"player.js", "cache.js", "brand.js", "styles.css"} {
		src, err := fs.ReadFile(embeddedStatic, "static/player/"+name)
		if err != nil {
			t.Fatal(err)
		}
		check(name, src)
		packaged, err := os.ReadFile("../../webos-app/" + name)
		if name != "brand.js" && (err != nil || !bytes.Equal(src, packaged)) {
			t.Errorf("webos-app/%s differs from the player's copy; run webos-app/scripts/package-ipk.sh", name)
		}
	}
	for _, name := range []string{"config.js", "platform.js"} {
		src, err := os.ReadFile("../../webos-app/" + name)
		if err != nil {
			t.Fatal(err)
		}
		check(name, src)
	}
}
