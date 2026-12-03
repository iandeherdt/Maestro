package itch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidTarget(t *testing.T) {
	for in, want := range map[string]string{
		"ian/my-game":                  "ian/my-game",
		"https://ian.itch.io/my-game":  "ian/my-game",
		"https://ian.itch.io/my-game/": "ian/my-game",
		" ian/my_game ":                "ian/my_game",
	} {
		if got, err := ValidTarget(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "my-game", "ian/my game", "ian/a/b", "https://example.com/x", "ian/$(x)"} {
		if _, err := ValidTarget(in); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, SettingsPath)
	os.MkdirAll(filepath.Dir(file), 0o755)
	orig := "# comment\nITCH_TARGET=\nITCH_CHANNEL=html5\nITCH_BUILD_DIR=Builds/itch\n"
	os.WriteFile(file, []byte(orig), 0o644)
	if s, err := ReadSettings(dir); err != nil || s.Target != "" || s.Channel != "html5" {
		t.Fatalf("%+v %v", s, err)
	}
	if err := WriteSettings(dir, "ian/my-game", ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(file)
	if string(raw) != "# comment\nITCH_TARGET=ian/my-game\nITCH_CHANNEL=html5\nITCH_BUILD_DIR=Builds/itch\n" {
		t.Fatalf("%q", raw)
	}
	if err := WriteSettings(dir, "ian/my-game", "web-beta"); err != nil {
		t.Fatal(err)
	}
	if s, _ := ReadSettings(dir); s.Target != "ian/my-game" || s.Channel != "web-beta" {
		t.Fatalf("%+v", s)
	}
	for _, bad := range [][2]string{{"ian/x;rm", ""}, {"ian/x", "Bad Channel"}, {"$(id)", ""}} {
		if err := WriteSettings(dir, bad[0], bad[1]); err == nil {
			t.Errorf("%v was written", bad)
		}
	}
}

func TestClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good-key" {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"errors":["invalid key"]}`))
			return
		}
		switch r.URL.Path {
		case "/credentials/info":
			w.Write([]byte(`{"type":"key"}`))
		case "/profile":
			w.Write([]byte(`{"user":{"username":"ian","id":1}}`))
		case "/profile/games":
			w.Write([]byte(`{"games":[{"id":7,"title":"My Game","url":"https://ian.itch.io/my-game","type":"html","published":false},
				{"id":8,"title":"Other","url":"https://ian.itch.io/other","type":"default","published":true}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := &Client{Base: srv.URL, Key: "good-key"}
	if u, err := c.User(ctx); err != nil || u != "ian" {
		t.Fatalf("%q %v", u, err)
	}
	games, err := c.Games(ctx)
	if err != nil || len(games) != 2 {
		t.Fatalf("%v %v", games, err)
	}
	if g, ok := Find(games, "Ian/My-Game"); !ok || g.ID != 7 || g.Type != "html" {
		t.Fatalf("%+v %v", g, ok)
	}
	if _, ok := Find(games, "ian/nope"); ok {
		t.Fatal("found a page that is not there")
	}
	if info, err := c.Info(ctx); err != nil || info.Type != "key" {
		t.Fatalf("%+v %v", info, err)
	}
	if !IsScope(&APIError{Messages: []string{"api key does not permit `profile:me`"}}) || IsScope(errors.New("x")) || IsScope(&APIError{Messages: []string{"invalid key"}}) {
		t.Fatal("IsScope")
	}
	bad := &Client{Base: srv.URL, Key: "bad"}
	if _, err := bad.User(ctx); err == nil || !strings.Contains(err.Error(), "invalid key") {
		t.Fatalf("a bad key: %v", err)
	}
}
