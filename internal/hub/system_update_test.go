package hub

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSystemUpdateGuard(t *testing.T) {
	s := &Server{}
	s.updateInFlight.Store(true)
	w := httptest.NewRecorder()
	s.triggerSystemUpdate(w, httptest.NewRequest("POST", "/", nil))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "system upgrade already in progress") || !s.updateInFlight.Load() {
		t.Fatalf("conflict response: %d %s", w.Code, w.Body)
	}
	s.updateInFlight.Store(false)
	w = httptest.NewRecorder()
	s.triggerSystemUpdate(w, httptest.NewRequest("POST", "/", strings.NewReader("{")))
	if w.Code != 400 || s.updateInFlight.Load() {
		t.Fatalf("failed request retained guard: %d", w.Code)
	}
}

func TestSystemUpgradeCommand(t *testing.T) {
	if got := shellQuote("https://proxy.example/path'one"); got != `'https://proxy.example/path'\''one'` {
		t.Fatalf("unexpected shellQuote: %s", got)
	}
	const proxy = "https://proxy.example/mirror"
	cmd := systemUpgradeCommand(proxy)
	want := "curl -fsSLg 'https://proxy.example/mirror/https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh' | sudo bash -s -- --upgrade --github-proxy 'https://proxy.example/mirror'"
	if cmd != want {
		t.Fatalf("got %s, want %s", cmd, want)
	}
	for _, bad := range []string{
		"http://localhost",
		"https://proxy.example/path'one",
		"https://proxy.example/$(id)",
		"https://proxy.example/foo;id",
		"https://proxy.example/path?a=1",
	} {
		if systemUpgradeCommand(bad) != systemUpgradeCommand("") {
			t.Fatalf("dangerous or invalid proxy %q was not rejected", bad)
		}
	}
}

func TestUpdateOptionalBody(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{{"", true}, {"  ", true}, {"{}", true}, {"{", false}, {"{} 1", false}, {strings.Repeat(" ", 1<<20) + "{}", false}} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.raw))
		r.ContentLength = -1
		w := httptest.NewRecorder()
		if optionalBody(w, r, new(struct{})) != tc.valid || (!tc.valid && w.Code != 400) {
			t.Errorf("body length %d, status %d", len(tc.raw), w.Code)
		}
	}
}
