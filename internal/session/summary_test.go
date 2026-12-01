package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLastAssistantText(t *testing.T) {
	at := func(min int) string { return time.Date(2026, 11, 1, 10, min, 0, 0, time.UTC).Format(time.RFC3339) }
	asst := func(ts, model, content string) string {
		return `{"type":"assistant","timestamp":"` + ts + `","message":{"id":"m","model":"` + model + `","content":` + content + `}}`
	}
	text := func(s string) string { return `[{"type":"text","text":` + quote(s) + `}]` }
	tool := `[{"type":"tool_use","id":"t","name":"Bash","input":{}}]`
	since := time.Date(2026, 11, 1, 10, 5, 0, 0, time.UTC)

	tests := []struct {
		name  string
		lines []string
		since time.Time
		want  string
	}{
		{"the newest text", []string{asst(at(6), "m", text("first")), asst(at(7), "m", text("second"))}, since, "second"},
		{"text before a tool use", []string{asst(at(6), "m", text("approved, 2 nits")), asst(at(7), "m", tool)}, since, "approved, 2 nits"},
		{"newest of several text blocks", []string{asst(at(6), "m",
			`[{"type":"text","text":"one"},{"type":"tool_use","id":"t"},{"type":"text","text":"two"}]`)}, since, "two"},
		{"synthetic skipped", []string{asst(at(6), "m", text("real")), asst(at(7), "<synthetic>", text("No response requested."))}, since, "real"},
		{"before since skipped", []string{asst(at(1), "m", text("old")), asst(at(6), "m", tool)}, since, ""},
		{"no since takes all", []string{asst(at(1), "m", text("old"))}, time.Time{}, "old"},
		{"a cutoff on the message's own time counts it", []string{asst(at(5), "m", text("on time"))}, since, "on time"},
		{"multiline collapsed", []string{asst(at(6), "m", text("a\n\n  b\tc\r\nd"))}, since, "a b c d"},
		{"control sequences stripped", []string{asst(at(6), "m", text("\x1b[31mred\x1b[0m \x07ok"))}, since, "red ok"},
		{"blank text skipped", []string{asst(at(6), "m", text("kept")), asst(at(7), "m", text(" \n "))}, since, "kept"},
		{"user lines ignored", []string{`{"type":"user","timestamp":"` + at(6) + `","message":{"content":"hi"}}`}, since, ""},
		{"string content ignored", []string{asst(at(6), "m", `"plain"`)}, since, ""},
		{"garbage lines skipped", []string{asst(at(6), "m", text("fine")), `{not json`}, since, "fine"},
		{"long text truncated", []string{asst(at(6), "m", text(strings.Repeat("ä", SummaryRunes+50)))}, since,
			strings.Repeat("ä", SummaryRunes)},
		{"empty transcript", nil, since, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(tt.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := LastAssistantText(path, tt.since); got != tt.want {
				t.Errorf("LastAssistantText = %q, want %q", got, tt.want)
			}
		})
	}
}

// A transcript that is missing, unreadable or a half-written last line gives no text rather than an error.
func TestLastAssistantTextUnreadable(t *testing.T) {
	dir := t.TempDir()
	half := filepath.Join(dir, "half.jsonl")
	if err := os.WriteFile(half, []byte(`{"type":"assistant","message":{"model":"m","content":[{"type":"te`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"no path": "", "missing": filepath.Join(dir, "gone"), "a directory": dir, "half line": half} {
		t.Run(name, func(t *testing.T) {
			if got := LastAssistantText(path, time.Time{}); got != "" {
				t.Errorf("LastAssistantText = %q, want empty", got)
			}
		})
	}
}
