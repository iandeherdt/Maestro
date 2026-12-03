// Package itch talks to itch.io for the itch pack: it checks an API key,
// finds the game's page, and reads and writes the pack's settings file.
// The upload itself is butler's, in conventions/itch/push.sh.
package itch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// DefaultBase is itch.io's server-side API.
const DefaultBase = "https://api.itch.io"

// SettingsPath is the pack's settings file in a checkout.
const SettingsPath = "conventions/itch/settings.sh"

var (
	targetRE  = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$`)
	channelRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	keyRE     = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
	pageRE    = regexp.MustCompile(`^https?://([A-Za-z0-9_-]+)\.itch\.io/([A-Za-z0-9_-]+)/?$`)
)

// ValidTarget checks a USER/GAME target. A page address is turned into one.
func ValidTarget(t string) (string, error) {
	t = strings.TrimSpace(t)
	if m := pageRE.FindStringSubmatch(t); m != nil {
		t = m[1] + "/" + m[2]
	}
	if !targetRE.MatchString(t) {
		return "", errors.New("write it as USER/GAME, from the page's address https://USER.itch.io/GAME")
	}
	return t, nil
}

// ValidChannel checks a channel name.
func ValidChannel(c string) error {
	if !channelRE.MatchString(c) {
		return errors.New("a channel is one word of lowercase letters, digits, - and _, such as html5")
	}
	return nil
}

// ValidKey checks the shape of an API key.
func ValidKey(k string) error {
	if !keyRE.MatchString(k) {
		return errors.New("that is not an itch.io API key; make one at https://itch.io/user/settings/api-keys")
	}
	return nil
}

// Settings are the values of the settings file that Maestro reads.
type Settings struct {
	Target  string
	Channel string
}

var lineRE = regexp.MustCompile(`(?m)^(ITCH_TARGET|ITCH_CHANNEL)=(.*)$`)

// ReadSettings reads the settings file of a checkout.
func ReadSettings(dir string) (Settings, error) {
	var s Settings
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(SettingsPath)))
	if err != nil {
		return s, err
	}
	for _, m := range lineRE.FindAllStringSubmatch(string(raw), -1) {
		v := strings.Trim(strings.TrimSpace(m[2]), `"'`)
		if m[1] == "ITCH_TARGET" {
			s.Target = v
		} else {
			s.Channel = v
		}
	}
	return s, nil
}

// WriteSettings sets the target and, when not empty, the channel in the
// settings file of a checkout. The rest of the file stays as it is.
func WriteSettings(dir, target, channel string) error {
	if target != "" {
		if _, err := ValidTarget(target); err != nil || !targetRE.MatchString(target) {
			return fmt.Errorf("target %q: write it as USER/GAME", target)
		}
	}
	if channel != "" {
		if err := ValidChannel(channel); err != nil {
			return err
		}
	}
	file := filepath.Join(dir, filepath.FromSlash(SettingsPath))
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	text := string(raw)
	set := func(name, value string) {
		re := regexp.MustCompile(`(?m)^` + name + `=.*$`)
		if re.MatchString(text) {
			text = re.ReplaceAllLiteralString(text, name+"="+value)
			return
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += name + "=" + value + "\n"
	}
	set("ITCH_TARGET", target)
	if channel != "" {
		set("ITCH_CHANNEL", channel)
	}
	return os.WriteFile(file, []byte(text), 0o644)
}

// Client is itch.io's API with one key.
type Client struct {
	Base string // DefaultBase when empty
	Key  string
	HTTP *http.Client
}

// Game is one page the key's user can edit.
type Game struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Type      string `json:"type"` // "html" for a game played in the browser
	Published bool   `json:"published"`
}

// Target is the game's USER/GAME, from its address; empty when the page
// is on a domain of its own.
func (g Game) Target() string {
	if m := pageRE.FindStringSubmatch(g.URL); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	return ""
}

func (c *Client) get(ctx context.Context, path string, into any) error {
	base := c.Base
	if base == "" {
		base = DefaultBase
	}
	u, err := url.JoinPath(base, path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Accept", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("itch.io: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("itch.io: %w", err)
	}
	var e struct {
		Errors []string `json:"errors"`
	}
	_ = json.Unmarshal(body, &e)
	if len(e.Errors) > 0 {
		return &APIError{Messages: e.Errors}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("itch.io answered %s", resp.Status)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("itch.io: an answer that is not JSON: %w", err)
	}
	return nil
}

// APIError is an error itch.io answered with.
type APIError struct{ Messages []string }

func (e *APIError) Error() string { return "itch.io: " + strings.Join(e.Messages, "; ") }

// IsScope reports whether itch.io refused a request because the key is
// limited to other scopes. The key itself is good then.
func IsScope(err error) bool {
	var e *APIError
	if !errors.As(err, &e) {
		return false
	}
	for _, m := range e.Messages {
		if strings.Contains(m, "does not permit") {
			return true
		}
	}
	return false
}

// Credentials says what a key is: "key" or "jwt", and the scopes it is
// limited to, none for a key that may do everything.
type Credentials struct {
	Type   string   `json:"type"`
	Scopes []string `json:"scopes"`
}

// Info checks the key itself. Every key may ask this, whatever its scopes.
func (c *Client) Info(ctx context.Context) (Credentials, error) {
	var out Credentials
	if err := c.get(ctx, "/credentials/info", &out); err != nil {
		return out, err
	}
	return out, nil
}

// User is the user name the key acts as.
func (c *Client) User(ctx context.Context) (string, error) {
	var out struct {
		User struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	if err := c.get(ctx, "/profile", &out); err != nil {
		return "", err
	}
	if out.User.Username == "" {
		return "", errors.New("itch.io did not say whom the key belongs to")
	}
	return out.User.Username, nil
}

// Games are the pages the key's user can edit.
func (c *Client) Games(ctx context.Context) ([]Game, error) {
	var out struct {
		Games []Game `json:"games"`
	}
	if err := c.get(ctx, "/profile/games", &out); err != nil {
		return nil, err
	}
	return out.Games, nil
}

// Find returns the game whose address is the target, case aside.
func Find(games []Game, target string) (Game, bool) {
	for _, g := range games {
		if g.Target() != "" && g.Target() == strings.ToLower(target) {
			return g, true
		}
	}
	return Game{}, false
}

// Who checks the key and says whom it acts as. A key limited to scopes
// that do not include the profile is good, but cannot say whom it acts
// as: then user is empty and err nil.
func (c *Client) Who(ctx context.Context) (user string, cred Credentials, err error) {
	if cred, err = c.Info(ctx); err != nil {
		return "", cred, err
	}
	user, err = c.User(ctx)
	if IsScope(err) {
		return "", cred, nil
	}
	return user, cred, err
}

// Describe says in words whom a key acts as, for Who's answer.
func Describe(user string, cred Credentials) string {
	if user != "" {
		return "acts as " + user
	}
	if len(cred.Scopes) > 0 {
		return "is limited to " + strings.Join(cred.Scopes, ", ")
	}
	return "is accepted"
}
