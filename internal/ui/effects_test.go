package ui

import (
	"errors"
	"strings"
	"testing"
)

// fakeEffects records what the model asked for and answers with the configured errors.
type fakeEffects struct {
	copied, opened, notified []string
	copyErr, openErr, notErr error
}

func (f *fakeEffects) Copy(text string) error {
	f.copied = append(f.copied, text)
	return f.copyErr
}

func (f *fakeEffects) Open(url string) error {
	f.opened = append(f.opened, url)
	return f.openErr
}

func (f *fakeEffects) Notify(title, body string) error {
	f.notified = append(f.notified, title+"|"+body)
	return f.notErr
}

func TestModelRoutesEffectsThroughTheSeam(t *testing.T) {
	tests := []struct {
		name       string
		fx         *fakeEffects
		do         func(m *Model)
		wantCopied []string
		wantOpened []string
		wantNote   string
	}{
		{"copy", &fakeEffects{}, func(m *Model) { _ = m.copy("hi") }, []string{"hi"}, nil, ""},
		{"copy error is the notice", &fakeEffects{copyErr: errors.New("boom")}, func(m *Model) { m.copyOut("x", "x", 1, "IDs") }, []string{"x"}, nil, "copy: boom"},
		{"open", &fakeEffects{}, func(m *Model) { m.openItemURL("https://example.com/a") }, nil, []string{"https://example.com/a"}, ""},
		{"open is checked before the seam", &fakeEffects{}, func(m *Model) { m.openItemURL("file:///etc/passwd") }, nil, nil, "not opened"},
		{"open failure", &fakeEffects{openErr: errors.New("nope")}, func(m *Model) { m.openItemURL("https://example.com") }, nil, []string{"https://example.com"}, "open failed: nope"},
		{"no browser copies the URL", &fakeEffects{openErr: errNoBrowser}, func(m *Model) { m.openItemURL("https://example.com") }, []string{"https://example.com"}, []string{"https://example.com"}, "no browser on this host: URL copied"},
		{"notify", &fakeEffects{}, func(m *Model) { m.notify("T", "B") }, nil, nil, ""},
		{"notify error is the notice", &fakeEffects{notErr: errors.New("gone")}, func(m *Model) { m.notify("T", "B") }, nil, nil, "notify: gone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := busyModel(t)
			m.notice = ""
			m.fx = tt.fx
			tt.do(m)
			if strings.Join(tt.fx.copied, ",") != strings.Join(tt.wantCopied, ",") {
				t.Errorf("copied %q, want %q", tt.fx.copied, tt.wantCopied)
			}
			if strings.Join(tt.fx.opened, ",") != strings.Join(tt.wantOpened, ",") {
				t.Errorf("opened %q, want %q", tt.fx.opened, tt.wantOpened)
			}
			if tt.wantNote == "" && m.notice != "" && tt.name != "no browser copies the URL" {
				t.Errorf("notice %q, want none", m.notice)
			}
			if !strings.Contains(m.notice, tt.wantNote) {
				t.Errorf("notice %q, want %q", m.notice, tt.wantNote)
			}
		})
	}
	t.Run("notify reaches the seam", func(t *testing.T) {
		m, _ := busyModel(t)
		f := &fakeEffects{}
		m.fx = f
		m.notify("T", "B")
		if len(f.notified) != 1 || f.notified[0] != "T|B" {
			t.Errorf("notified %q, want T|B", f.notified)
		}
	})
}
