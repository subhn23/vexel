package web

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"vexel/internal/store"
)

func TestBrandingSettings(t *testing.T) {
	ts, st, _ := newTestServer(t)
	do := func(method, path, body string, admin bool) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if admin {
			req.Header.Set("Authorization", "Bearer test-admin-secret")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
	expect := func(want int, method, path, body string, admin bool, contains string) {
		t.Helper()
		if code, out := do(method, path, body, admin); code != want || !strings.Contains(out, contains) {
			t.Fatalf("%s %s: got %d %s", method, path, code, out)
		}
	}

	expect(401, "PUT", "/api/branding", `{"name":"x"}`, false, "")
	expect(401, "PUT", "/api/branding/logo", "<svg/>", false, "")
	expect(401, "PUT", "/api/branding/color", `{"color":"#000000"}`, false, "")
	expect(400, "PUT", "/api/branding/color", `{"color":"red;}body{"}`, true, "")
	expect(200, "PUT", "/api/branding/color", `{"color":"#FFEE00"}`, true, `"color":"#ffee00"`)
	expect(200, "GET", "/brand/theme.css", "", false, "--accent-brand: #")
	expect(200, "PUT", "/api/branding/color", `{"color":""}`, true, `"color":""`)

	// Signed-in non-admins cannot change branding either.
	if _, err := st.CreateUser("mgr", "password123", store.RoleManager, nil, nil, "", false); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	manager := &http.Client{Jar: jar}
	login, err := manager.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"mgr","password":"password123"}`))
	if err != nil || login.StatusCode != http.StatusOK {
		t.Fatalf("manager login failed: %v", err)
	}
	_ = login.Body.Close()
	for _, c := range [][2]string{{"PUT", "/api/branding"}, {"PUT", "/api/branding/color"}, {"PUT", "/api/branding/logo"}, {"DELETE", "/api/branding/logo"}} {
		req, _ := http.NewRequest(c[0], ts.URL+c[1], strings.NewReader(`{}`))
		res, err := manager.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s as manager: got %d, want 403", c[0], c[1], res.StatusCode)
		}
	}
	expect(200, "PUT", "/api/branding", `{"name":" Example Hospital "}`, true, `"name":"Example Hospital"`)
	expect(400, "PUT", "/api/branding", `{"name":"`+strings.Repeat("a", 61)+`"}`, true, "")
	expect(400, "PUT", "/api/branding/logo", "<html><svg></html>", true, "")
	expect(200, "PUT", "/api/branding/logo", `<svg xmlns="http://www.w3.org/2000/svg"/>`, true, `"logo":true`)
	expect(200, "GET", "/brand/logo", "", false, "<svg")
	// One upload serves both themes; a second takes over its own theme only.
	expect(200, "GET", "/brand/logo?theme=dark", "", false, "<svg")
	expect(200, "PUT", "/api/branding/logo?theme=dark", `<svg xmlns="http://www.w3.org/2000/svg" id="d"/>`, true, `"dark":true`)
	expect(200, "GET", "/brand/logo?theme=dark", "", false, `id="d"`)
	if _, out := do("GET", "/brand/logo", "", false); strings.Contains(out, `id="d"`) {
		t.Fatal("light theme must keep its own logo")
	}
	expect(200, "DELETE", "/api/branding/logo", "", true, `"logo":true`)
	expect(200, "GET", "/brand/logo", "", false, `id="d"`)
	expect(200, "DELETE", "/api/branding/logo?theme=dark", "", true, `"logo":false`)
	expect(404, "GET", "/brand/logo", "", false, "")
}
