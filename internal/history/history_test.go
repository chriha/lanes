package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chriha/lanes/internal/app"
)

func setup(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	app.Init(t.TempDir())
}

func TestForMissingFile(t *testing.T) {
	setup(t)
	if got := For("a"); len(got) != 0 {
		t.Fatalf("want no events, got %v", got)
	}
}

func TestAppendFor(t *testing.T) {
	setup(t)
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	Append(Event{Time: t0, Item: "a", Action: "review", Event: "started"})
	Append(Event{Time: t0, Item: "b", Action: "review", Event: "started"})
	Append(Event{Time: t0.Add(time.Minute), Item: "a", Action: "review", Event: "failed", Exit: 2})

	tests := []struct {
		item   string
		events []string
	}{
		{"a", []string{"started", "failed"}},
		{"b", []string{"started"}},
		{"c", nil},
	}
	for _, tt := range tests {
		got := For(tt.item)
		if len(got) != len(tt.events) {
			t.Fatalf("For(%q): got %d events, want %d", tt.item, len(got), len(tt.events))
		}
		for i, e := range got {
			if e.Event != tt.events[i] || e.Item != tt.item {
				t.Errorf("For(%q)[%d] = %+v, want event %s", tt.item, i, e, tt.events[i])
			}
		}
	}
	if got := For("a")[1]; got.Exit != 2 || !got.Time.Equal(t0.Add(time.Minute)) {
		t.Errorf("round trip lost fields: %+v", got)
	}
}

func TestAppendSetsTime(t *testing.T) {
	setup(t)
	Append(Event{Item: "a", Event: "started"})
	if got := For("a"); len(got) != 1 || got[0].Time.IsZero() {
		t.Fatalf("want one event with a time, got %+v", got)
	}
}

func TestForSkipsCorruptLines(t *testing.T) {
	setup(t)
	Append(Event{Item: "a", Event: "started"})
	f, err := os.OpenFile(path(), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("not json\n{\"item\":\n\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	Append(Event{Item: "a", Event: "finished"})

	got := For("a")
	if len(got) != 2 || got[0].Event != "started" || got[1].Event != "finished" {
		t.Fatalf("want started,finished around corrupt lines, got %+v", got)
	}
}

func TestPathUnderTempState(t *testing.T) {
	setup(t)
	if rel, err := filepath.Rel(os.Getenv("XDG_STATE_HOME"), path()); err != nil || rel[0] == '.' {
		t.Fatalf("history path %s escapes state dir", path())
	}
}

func TestAppendIsPrivate(t *testing.T) {
	setup(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	Append(Event{Item: "a"})
	if fi, err := os.Stat(path()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("existing file = %v, %v; want 0600", fi, err)
	}
	setup(t)
	Append(Event{Item: "a"})
	fi, err := os.Stat(path())
	di, derr := os.Stat(filepath.Dir(path()))
	if err != nil || derr != nil || fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
		t.Errorf("new file/dir = %v %v, %v %v; want 0600/0700", fi, err, di, derr)
	}
}

func TestClaudeSessionField(t *testing.T) {
	setup(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"time":"2026-01-02T03:04:05Z","item":"a","action":"work","event":"finished"}` + "\n"
	if err := os.WriteFile(path(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	Append(Event{Item: "a", Action: "work", Event: "killed", ClaudeSession: "abc"})
	Append(Event{Item: "a", Action: "work", Event: "started"})

	got := For("a")
	if len(got) != 3 {
		t.Fatalf("want 3 events, got %+v", got)
	}
	want := []string{"", "abc", ""}
	for i, e := range got {
		if e.ClaudeSession != want[i] {
			t.Errorf("event %d (%s) claude_session = %q, want %q", i, e.Event, e.ClaudeSession, want[i])
		}
	}
	raw, _ := os.ReadFile(path())
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if !strings.Contains(lines[1], `"claude_session":"abc"`) || strings.Contains(lines[2], "claude_session") {
		t.Errorf("lines = %q, want claude_session only where set", lines)
	}
}

// Dur round-trips, is written only when set, and old lines without it still decode.
func TestDurField(t *testing.T) {
	setup(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"time":"2026-01-02T03:04:05Z","item":"a","action":"work","event":"finished"}` + "\n"
	if err := os.WriteFile(path(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	Append(Event{Item: "a", Action: "work", Event: "killed", Dur: 840})
	Append(Event{Item: "a", Action: "work", Event: "started"})

	got := For("a")
	if len(got) != 3 {
		t.Fatalf("want 3 events, got %+v", got)
	}
	for i, want := range []int64{0, 840, 0} {
		if got[i].Dur != want {
			t.Errorf("event %d (%s) dur = %d, want %d", i, got[i].Event, got[i].Dur, want)
		}
	}
	raw, _ := os.ReadFile(path())
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if !strings.Contains(lines[1], `"dur":840`) || strings.Contains(lines[2], "dur") {
		t.Errorf("lines = %q, want dur only where set", lines)
	}
}

// Tokens round-trip with every count on its own, are written only when set, and old lines without them still decode.
func TestTokensField(t *testing.T) {
	setup(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"time":"2026-01-02T03:04:05Z","item":"a","action":"work","event":"finished","dur":60}` + "\n"
	if err := os.WriteFile(path(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	tok := Tokens{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4}
	Append(Event{Item: "a", Action: "work", Event: "finished", Tokens: &tok})
	Append(Event{Item: "a", Action: "work", Event: "started"})

	got := For("a")
	if len(got) != 3 {
		t.Fatalf("want 3 events, got %+v", got)
	}
	if got[0].Tokens != nil || got[2].Tokens != nil {
		t.Errorf("events without tokens decoded with %+v, %+v", got[0].Tokens, got[2].Tokens)
	}
	if got[1].Tokens == nil || *got[1].Tokens != tok {
		t.Errorf("tokens = %+v, want %+v", got[1].Tokens, tok)
	}
	raw, _ := os.ReadFile(path())
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := `"tokens":{"input":1,"cache_write":2,"cache_read":3,"output":4}`
	if !strings.Contains(lines[1], want) || strings.Contains(lines[2], "tokens") {
		t.Errorf("lines = %q, want %s only where set", lines, want)
	}
}

func TestLastOf(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	for i, e := range []Event{
		{Item: "a", Action: "review", Event: "auto"},
		{Item: "a", Action: "review", Event: "auto"},
		{Item: "a", Action: "review", Event: "started"},
		{Item: "a", Action: "fix", Event: "auto"},
		{Item: "b", Action: "review", Event: "auto"},
	} {
		e.Time = at.Add(time.Duration(i) * time.Hour)
		Append(e)
	}
	want := map[Key]time.Time{
		{"a", "review"}: at.Add(time.Hour),
		{"a", "fix"}:    at.Add(3 * time.Hour),
		{"b", "review"}: at.Add(4 * time.Hour),
	}
	got := LastOf("auto")
	if len(got) != len(want) {
		t.Fatalf("LastOf = %v, want %v", got, want)
	}
	for k, w := range want {
		if !got[k].Equal(w) {
			t.Errorf("LastOf[%v] = %v, want %v", k, got[k], w)
		}
	}
	if got := LastOf("none"); len(got) != 0 {
		t.Errorf("LastOf of an unknown event = %v, want empty", got)
	}
}

// The summary is stored on the event and read back; a line without one (an older file) loads with none.
func TestSummaryRoundTrip(t *testing.T) {
	setup(t)
	Append(Event{Item: "a", Action: "review", Event: "finished", Summary: "approved, 2 nits posted"})
	Append(Event{Item: "a", Action: "review", Event: "started"})
	got := For("a")
	if len(got) != 2 || got[0].Summary != "approved, 2 nits posted" || got[1].Summary != "" {
		t.Fatalf("history = %+v, want the summary on the first event only", got)
	}
	raw, err := os.ReadFile(path())
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(raw)), "\n"); strings.Contains(lines[1], "summary") {
		t.Errorf("an empty summary is written: %s", lines[1])
	}
}

func TestSummaryOldLine(t *testing.T) {
	setup(t)
	if err := os.MkdirAll(filepath.Dir(path()), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"time":"2026-11-01T10:00:00Z","item":"a","action":"review","event":"finished","dur":5}` + "\n"
	if err := os.WriteFile(path(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	got := For("a")
	if len(got) != 1 || got[0].Event != "finished" || got[0].Summary != "" {
		t.Errorf("history = %+v, want the old line loaded without summary", got)
	}
}
