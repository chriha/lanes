package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/chriha/lanes/internal/history"
	"github.com/chriha/lanes/internal/item"
	"github.com/chriha/lanes/internal/session"
)

const previewH = 9

// tailH is the number of lines the lower half of an item's preview shows of its live session's output.
const tailH = previewH / 2

// preferred are the fields the preview lists, in this order; approved_by follows reviewers so the approvers of an
// MR/PR stay in view when the pane trims its field lines.
var preferred = []string{"branch", "target", "base", "stack_pos", "stack_size", "stacked_by", "ticket", "labels", "reviewers", "approved_by", "assignees", "blocked_by", "blocking", "related", "ci", "ci_jobs", "diverged", "open_threads"}

// idKeys are the identifier fields; the preview leaves them out, as its first line already shows the item's id.
var idKeys = map[string]bool{"iid": true, "number": true, "key": true}

func fmtVal(v any) string {
	switch x := v.(type) {
	case []string:
		return strings.Join(x, ", ")
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = fmt.Sprint(e)
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprint(v)
}

// labelsLine renders each label in its theme color, joined by ", " in the text color; it is empty when v is not a
// list or has no labels.
func labelsLine(v any) string {
	var labels []string
	switch x := v.(type) {
	case []string:
		labels = x
	case []any: // decoded from JSON (cache, command provider)
		for _, e := range x {
			labels = append(labels, fmt.Sprint(e))
		}
	}
	parts := make([]string, len(labels))
	for i, l := range labels {
		parts[i] = labelStyle(l).Render(l)
	}
	return strings.Join(parts, sText.Render(", "))
}

var relationKeys = map[string]bool{"blocked_by": true, "blocking": true, "related": true}

// relationLine renders a relation's open ids, then its closed ones (from closed_links, "<relation>:<id>") dimmed
// with a ✓ suffix; it is empty when there are none, or when rel is not a relation field.
func relationLine(it item.Item, rel string) string {
	if !relationKeys[rel] {
		return ""
	}
	var parts []string
	if v := fmtVal(it.Fields[rel]); v != "" {
		parts = append(parts, sText.Render(v))
	}
	var closed []string
	switch x := it.Fields["closed_links"].(type) {
	case []string:
		closed = x
	case []any: // decoded from JSON (cache, command provider)
		for _, e := range x {
			closed = append(closed, fmt.Sprint(e))
		}
	}
	for _, c := range closed {
		if id, ok := strings.CutPrefix(c, rel+":"); ok {
			parts = append(parts, sDim.Render(id+" ✓"))
		}
	}
	return strings.Join(parts, sText.Render(", "))
}

// preview renders exactly previewH lines of detail for the item under the cursor.
func (m *Model) preview() string {
	lines := make([]string, 0, previewH)
	if m.onSessionsTab() {
		lines = m.sessionPreview()
	} else if it := m.items(); m.cursor < len(it) {
		cur := it[m.cursor]
		lines = append(lines, " "+sID.Render(cur.ID)+"  "+sTitle.Render(cur.Title), " "+sDim.Render(cur.URL))
		keys := []string{}
		for _, k := range preferred {
			if _, ok := cur.Fields[k]; ok {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			for k := range cur.Fields {
				if !idKeys[k] {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
		}
		lines = append(lines, " "+sDim.Render(fmt.Sprintf("%-12s", "author"))+sText.Render(cur.Author))
		note := m.notes.Get(cur.ID)
		if note != "" {
			label := "note"
			if v, ok := cur.Fields["note"]; ok && v != any(note) {
				label = "my note" // the provider's note field is listed below under "note"
			}
			for _, l := range strings.Split(note, "\n") {
				lines = append(lines, " "+sDim.Render(fmt.Sprintf("%-12s", label))+sText.Render(l))
				label = ""
			}
		}
		jobs := -1 // index of the ci_jobs line, -1 when there is none
		for _, k := range keys {
			if k == "note" && cur.Fields[k] == any(note) {
				continue // shown above
			}
			if rel := relationLine(cur, k); rel != "" {
				lines = append(lines, " "+sDim.Render(fmt.Sprintf("%-12s", k))+rel)
				continue
			}
			if relationKeys[k] {
				continue // no open or closed ids
			}
			if k == "labels" {
				if l := labelsLine(cur.Fields[k]); l != "" {
					lines = append(lines, " "+sDim.Render(fmt.Sprintf("%-12s", k))+l)
					continue
				}
			}
			if v := fmtVal(cur.Fields[k]); v != "" && v != "[]" && v != "0" {
				if k == "ci_jobs" {
					jobs = len(lines)
				}
				lines = append(lines, " "+sDim.Render(fmt.Sprintf("%-12s", k))+sText.Render(v))
			}
		}
		// the session and last-run lines outrank the field lines: trim the fields to make room, but keep the
		// ci_jobs line (the failed jobs) as the last field line when it would be cut
		extra := m.previewSessions(cur)
		budget := previewH
		live, tailing := m.liveSession(cur)
		if tailing {
			budget = previewH - tailH
		}
		extra = extra[:min(len(extra), budget)] // many sessions must not push the tail out of the pane
		if room := budget - len(extra); len(lines) > room {
			if jobs >= room && room > 0 {
				jobsLine := lines[jobs]
				lines = append(lines[:room-1], jobsLine)
			} else {
				lines = lines[:max(room, 0)]
			}
		}
		lines = append(lines, extra...)
		if tailing {
			for len(lines) < budget {
				lines = append(lines, "")
			}
			lines = append(lines, m.tail(live.Name)...)
		}
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.width, "…")
	}
	for len(lines) < previewH {
		lines = append(lines, "")
	}
	return strings.Join(lines[:previewH], "\n") + "\n"
}

// liveSession is the newest session of it that is still running, the one enter jumps into.
func (m *Model) liveSession(it item.Item) (session.Info, bool) {
	for _, s := range m.sessionsOf(it) { // newest first
		if !s.Dead {
			return s, true
		}
	}
	return session.Info{}, false
}

// peekTarget is the name of the session the open preview shows the output of: the one under the cursor of the
// sessions view, else the cursor item's live session; empty when there is none.
func (m *Model) peekTarget() string {
	if m.onSessionsTab() {
		return m.selectedSession()
	}
	if it := m.items(); m.cursor < len(it) {
		if s, ok := m.liveSession(it[m.cursor]); ok {
			return s.Name
		}
	}
	return ""
}

// tail is the last output lines of the session called name, as the lower half of an item's preview. They come from
// the last pollPeek of that session; a peek of another one shows nothing.
func (m *Model) tail(name string) []string {
	if m.peek.name != name {
		return nil
	}
	out := m.peek.out[max(0, len(m.peek.out)-tailH):]
	lines := make([]string, 0, len(out))
	label := "output"
	for _, l := range out {
		lines = append(lines, " "+sDim.Render(fmt.Sprintf("%-12s", label))+sText.Render(ansi.Strip(l)))
		label = ""
	}
	return lines
}

// sessPeekMsg carries the working directory and last output lines of the session called name, for the preview of
// the sessions view and of an item's live session.
type sessPeekMsg struct {
	name string
	dir  string
	out  []string
	err  error
}

// pollPeek reads the working directory and last output lines of the session the preview shows (see peekTarget)
// while the preview is open; nil otherwise.
func (m *Model) pollPeek() tea.Cmd {
	if m.sess == nil || m.peeking || !m.preview_ {
		return nil
	}
	name := m.peekTarget()
	if name == "" {
		return nil
	}
	m.peeking = true
	mgr := m.sess
	return func() tea.Msg {
		dir, out, err := mgr.Peek(name, previewH)
		return sessPeekMsg{name, dir, out, err}
	}
}

// onPeek takes in a pollPeek; a failed one forgets what an earlier one read of that session.
func (m *Model) onPeek(msg sessPeekMsg) {
	m.peeking = false
	if msg.err != nil {
		msg = sessPeekMsg{name: msg.name}
	}
	m.peek = msg
}

// sessionPreview is the preview of the session under the cursor of the sessions view: its name, action, state and
// age, working directory, item (with title and url when a provider lists it), then as many of its last output lines
// as fit. The directory and output come from the last pollPeek of that session.
func (m *Model) sessionPreview() []string {
	rows := m.sessionRows()
	if m.sessCursor >= len(rows) {
		return nil
	}
	r := rows[m.sessCursor]
	kv := func(k, v string) string { return " " + sDim.Render(fmt.Sprintf("%-12s", k)) + v }
	b := m.badgeOf(r.info)
	lines := []string{
		kv("session", sText.Render(r.info.Name)),
		kv("action", sText.Render(r.info.Action)),
		kv("state", badgeStyle(b.Kind).Render(b.Text)+sDim.Render("  since "+r.info.Created.Format("15:04")+" · "+age(time.Since(r.info.Created)))),
	}
	var peek sessPeekMsg
	if m.peek.name == r.info.Name {
		peek = m.peek
	}
	if peek.dir != "" {
		lines = append(lines, kv("dir", sText.Render(peek.dir)))
	}
	itemLine := sText.Render(r.label)
	if r.orphan {
		itemLine += sDim.Render("  (not in any view)")
	}
	lines = append(lines, kv("item", itemLine))
	if it, ok := m.itemOf(r.info.ItemKey); ok && it.URL != "" {
		lines = append(lines, kv("url", sDim.Render(it.URL)))
	}
	out := peek.out[max(0, len(peek.out)-(previewH-len(lines))):]
	label := "output"
	for _, l := range out {
		lines = append(lines, kv(label, sText.Render(ansi.Strip(l))))
		label = ""
	}
	return lines
}

func (m *Model) previewSessions(it item.Item) []string {
	var out []string
	for _, s := range m.sessionsOf(it) {
		b := m.badgeOf(s)
		out = append(out, " "+sDim.Render(fmt.Sprintf("%-12s", "session"))+badgeStyle(b.Kind).Render(b.Text)+sDim.Render("  since "+s.Created.Format("15:04")))
	}
	if s := m.summaryOf(it); s != "" {
		out = append(out, " "+sDim.Render(fmt.Sprintf("%-12s", "summary"))+sText.Render(s))
	}
	evs := history.For(session.Key(it.ID))
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Event == autoEvent {
			continue // marks an on_enter start, not a run
		}
		out = append(out, " "+sDim.Render(fmt.Sprintf("%-12s", "last run"))+sText.Render(lastRun(evs[i])))
		break
	}
	return out
}

// summaryTarget is the session whose last Claude message the item preview shows: the newest of it, when it is
// waiting, asking or ended; a working or background one is mid-turn, so it has nothing to conclude yet.
func (m *Model) summaryTarget(it item.Item) (session.Info, bool) {
	ss := m.sessionsOf(it) // newest first
	if len(ss) == 0 {
		return session.Info{}, false
	}
	s := ss[0]
	if s.Dead || s.Claude == "waiting" || s.Claude == "asking" {
		return s, true
	}
	return session.Info{}, false
}

// summaryKey changes whenever the hooks move session s to another state (or it ends), which is when its last
// message may have changed.
func summaryKey(s session.Info) string {
	return fmt.Sprintf("%s|%s|%d|%t", s.Name, s.Claude, s.Since.UnixNano(), s.Dead)
}

// summaryRetries is how many times an empty read of one state is repeated.
const summaryRetries = 3

// summaryMsg carries the last Claude message read from the transcript of session name when it was in the state
// key stands for.
type summaryMsg struct{ name, key, text string }

// pollSummary reads the last Claude message of the cursor item's summary session off the UI goroutine, once per
// state change of that session; nil when the preview is closed, nothing is due or a read is in flight.
func (m *Model) pollSummary() tea.Cmd {
	if !m.preview_ || m.summing || m.onSessionsTab() {
		return nil
	}
	it := m.items()
	if m.cursor >= len(it) {
		return nil
	}
	s, ok := m.summaryTarget(it[m.cursor])
	if !ok {
		return nil
	}
	key := summaryKey(s)
	// an empty read may precede the transcript's flush: retry a few times before settling for no summary
	if got, seen := m.summaries[s.Name]; seen && got.key == key && (got.text != "" || m.summaryTries[key] >= summaryRetries) {
		return nil
	}
	m.summing = true
	return func() tea.Msg {
		text := session.LastAssistantText(session.ClaudeTranscript(s.Name), s.Created)
		return summaryMsg{s.Name, key, text}
	}
}

// onSummary takes in a pollSummary.
func (m *Model) onSummary(msg summaryMsg) {
	m.summing = false
	if m.summaries == nil {
		m.summaries = map[string]summaryMsg{}
	}
	if m.summaryTries == nil {
		m.summaryTries = map[string]int{}
	}
	m.summaryTries[msg.key]++
	m.summaries[msg.name] = msg
}

// summaryOf is the last Claude message to show for it, empty when there is none or it was read for another state.
func (m *Model) summaryOf(it item.Item) string {
	s, ok := m.summaryTarget(it)
	if !ok {
		return ""
	}
	if got := m.summaries[s.Name]; got.key == summaryKey(s) {
		return got.text
	}
	return ""
}

// lastRun is the preview's last-run text for an item's newest history event: action, duration, tokens and outcome
// joined by " · ", leaving out the parts the event lacks.
// Tokens count input, cache writes and output; cache reads are left out.
func lastRun(e history.Event) string {
	parts := []string{e.Action}
	if e.Dur > 0 {
		parts = append(parts, runDur(e.Dur))
	}
	if t := e.Tokens; t != nil {
		if n := t.Input + t.CacheWrite + t.Output; n > 0 {
			parts = append(parts, tokenCount(n)+" tok")
		}
	}
	switch {
	case e.Event == "finished":
		parts = append(parts, "✓")
	case e.Event == "failed" && e.Exit != 0:
		parts = append(parts, fmt.Sprintf("✗ %d", e.Exit))
	case e.Event == "failed":
		parts = append(parts, "✗")
	default:
		parts = append(parts, e.Event)
	}
	return strings.Join(parts, " · ")
}

// runDur is a session's or run's duration in seconds: 42s, 14m, 1h05m.
func runDur(sec int64) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%ds", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm", sec/60)
	}
	return fmt.Sprintf("%dh%02dm", sec/3600, sec%3600/60)
}

// tokenCount is a compact token count, rounded down: 850, 12k, 2.1M.
func tokenCount(n int) string {
	short := func(n, unit int, suffix string) string {
		if n < 10*unit && n%unit >= unit/10 {
			return fmt.Sprintf("%d.%d%s", n/unit, n%unit/(unit/10), suffix)
		}
		return fmt.Sprintf("%d%s", n/unit, suffix)
	}
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 1_000_000:
		return short(n, 1000, "k")
	}
	return short(n, 1_000_000, "M")
}
