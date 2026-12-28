// Package ui is the Bubble Tea front end: views, list navigation, search, command line.
package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/chriha/lanes/internal/app"
	"github.com/chriha/lanes/internal/cache"
	"github.com/chriha/lanes/internal/config"
	"github.com/chriha/lanes/internal/filter"
	"github.com/chriha/lanes/internal/item"
	"github.com/chriha/lanes/internal/keys"
	"github.com/chriha/lanes/internal/notes"
	"github.com/chriha/lanes/internal/provider"
	"github.com/chriha/lanes/internal/seen"
	"github.com/chriha/lanes/internal/session"
	"github.com/chriha/lanes/internal/snooze"
	"github.com/chriha/lanes/internal/termbg"
	"github.com/chriha/lanes/internal/update"
)

type mode int

const (
	modeNormal mode = iota
	modeSearch
	modeCommand
	modeHelp
	modeConfirm
	modeHistory
	modeAgents
	modeChangelog
)

type view struct {
	cfg    config.View
	filter *filter.Filter
	err    error
	items  []item.Item
	sort   []item.SortKey
	edited bool             // filter overridden from inside the TUI
	groups []*filter.Filter // compiled cfg.Groups, same order
	heads  []head           // non-empty groups, in items order; nil without groups
	// snoozed counts the snoozed items the filter matches (hidden unless showSnoozed)
	snoozed int
	// members are the items the filter matches, snoozed or not and whatever the search: the items on_enter sees
	members []item.Item
	queue   bool // the built-in queue view: its items are the auto queue's entries
	// sessions marks the built-in sessions view: it lists m.sessions, not items
	sessions bool
}

// head is a group header in the list: items[at:at+n] belong to the group name.
type head struct {
	at, n int
	name  string
}

type fetchedMsg struct {
	name    string
	gen     int // fetchState.gen when the fetch started
	items   []item.Item
	err     error
	partial bool // quick result; a full one follows
}
type tickMsg time.Time

// spinTickMsg advances the fetch animation; its loop runs only while a provider fetches.
type spinTickMsg time.Time
type usageMsg struct {
	text string
	at   time.Time
}

// usage5hMsg carries the account's 5h usage in percent for the agent view; ok is false when unknown or stale.
type usage5hMsg struct {
	pct int
	ok  bool
}

// usageStale is the age after which the Claude usage shows how old it is.
const usageStale = 10 * time.Minute

type Model struct {
	cfg       *config.Config
	markers   []markerRule // cfg.Marker with lowercased label sets, rebuilt on every config apply
	cfgMod    time.Time
	providers map[string]provider.Provider
	data      map[string][]item.Item
	fetchedAt map[string]time.Time
	// fullFetched marks providers with a full result in this run; their polls skip the Quick pass.
	fullFetched map[string]bool
	fetches     map[string]*fetchState // by provider; created on first fetch
	spinning    bool                   // a spinTickMsg loop is running
	provErr     map[string]error
	fails       map[string]int       // consecutive failed fetches per provider
	retryAt     map[string]time.Time // no refetch before this
	// blurred is set while the terminal reports it lost focus; providers then poll at poll_interval_blurred
	blurred bool
	// refetchAfter marks providers whose in-flight fetch started before a refresh run ended: when it lands, fetch again
	refetchAfter map[string]bool
	busy         map[string]busyState // by session.Key of the item
	auto         autoState            // the views' on_enter actions

	views  []*view
	cur    int
	cursor int
	offset int
	tabOff int // first view tab shown when the header is too narrow for all
	marks  map[string]bool

	mode     mode
	search   textinput.Model
	query    string
	cmdline  textinput.Model
	pending  []string  // keys typed of a sequence that is not complete yet (<leader>…, g…)
	km       *keys.Map // resolved bindings of kmCfg
	kmCfg    *config.Config
	links    links // the pairs among m.data, rebuilt with the views
	notice   string
	level    level                               // how the footer draws notice
	clip     func(string) error                  // nil: the system clipboard (tests fake it)
	bgOut    io.Writer                           // where the background query goes; nil: stdout if a terminal (tests fake it)
	getenv   func(string) string                 // reads TERM and TMUX for the background query; nil: os.Getenv (tests fake it)
	syncOut  *SyncOut                            // the program's output, whose lock the background query is written under; nil: no lock
	bg       bgCapture                           // the focus-time background query and its reply
	open     func(string) error                  // nil: the system opener (tests fake it)
	sockPath string                              // laptop effects socket (WithRemoteEffects); used while the file exists
	link     link                                // the connection to the laptop, when connected
	localFx  effects                             // test hook: stands in for this machine's effects under the remote ones
	fx       effects                             // nil: this machine's clipboard, browser and notifications
	notifyTo io.Writer                           // where SSH notifications go; nil: stdout (tests fake it)
	sampler  func() func(pid int) []session.Proc // nil: a ps sampler per agent view (tests fake it)

	sess         *session.Manager
	settings     string
	sessions     []session.Info
	sessByItem   map[string][]session.Info
	polling      bool
	lastPoll     time.Time             // when the last session poll started, for the idle interval
	lastSlow     time.Time             // when the usage reads and the config stat last ran, for the blurred interval
	peek         sessPeekMsg           // working directory and last output lines of a session, for the sessions view details pane
	peeking      bool                  // a pollPeek is in flight
	summaries    map[string]summaryMsg // the last Claude message read per session name, see pollSummary
	summaryTries map[string]int        // reads per summaryKey, to bound the retries of an empty one
	summing      bool                  // a pollSummary is in flight
	confirm      *confirmState
	histTitle    string
	hist         []string
	helpOff      int    // scroll offset of the help screens
	sessCursor   int    // cursor of the sessions view, into its visible rows
	lastAttn     string // session the n key jumped to last
	// sessMarks holds the marked sessions of the sessions view by name, with their creation time so a mark never
	// moves to a session restarted under the same name
	sessMarks map[string]time.Time
	// interrupted holds the sessions X interrupted in this run; X on one of them again sends SIGKILL
	interrupted map[string]bool
	agents      *agentView // the open agent view, nil when closed
	agentGen    int        // counts the agent views opened, to drop the polls of closed ones
	ov          *config.Overrides
	notes       notes.Store
	snoozes     snooze.Store
	seen        seen.Store
	// seenBase holds, on the first run with seen.json, the providers whose first full result is still to be
	// recorded as seen; their items count as read until then
	seenBase map[string]bool
	// unread holds the IDs of the listed items that changed since the user last saw them (set by rebuild)
	unread map[string]bool
	// dwellID is the unread cursor item a dwell tick is armed for, "" for none
	dwellID string
	// dwellGen counts the dwell ticks armed, to drop the ticks of a cursor that moved on
	dwellGen int
	// showSnoozed lists snoozed items too (:snoozed)
	showSnoozed bool
	detailsOpen bool
	detailsOff  int        // first row of the details pane's field grid shown (see scrollDetails)
	usage       usageMsg   // Claude usage from [settings] claude_dir, shown at the left of the footer
	usage5h     usage5hMsg // the account's 5h usage from the same file, for the agent view
	// originForge detects the forge for a new .lanes.toml (:edit project); nil = provider.OriginForge
	originForge func() (typ, repo string, err error)
	// updates checks for a newer release at start; nil = no check (see WithUpdateCheck)
	updates *update.Checker
	upgrade string // the upgrade command the update notice shows
	newer   string // the newer release tag the header badge shows; "" = none

	// notesFetch, version and lastPath drive the "What's new" screen (see WithChangelog)
	notesFetch  func(context.Context) ([]update.Release, error)
	version     string
	lastPath    string
	clog        *changelogDoc // the notes the changelog screen shows
	clogPending bool          // clog is a start-up screen that is not shown yet

	// reloadGen counts the started config reloads; a reloadedMsg of an older one is dropped
	reloadGen int

	width, height int

	// title is the header's top-left label (the project directory), resolved once in New
	title string
}

func New(cfg *config.Config, opts ...Option) *Model {
	m := &Model{
		data:         map[string][]item.Item{},
		fetchedAt:    map[string]time.Time{},
		provErr:      map[string]error{},
		fails:        map[string]int{},
		retryAt:      map[string]time.Time{},
		busy:         map[string]busyState{},
		refetchAfter: map[string]bool{},
		marks:        map[string]bool{},
		sessMarks:    map[string]time.Time{},
		search:       textinput.New(),
		cmdline:      textinput.New(),
		detailsOpen:  cfg.Settings.Details,
		title:        projectLabel(os.Getwd),
	}
	m.search.Prompt, m.cmdline.Prompt = "/", ":"
	m.search.PromptStyle, m.cmdline.PromptStyle = sKey, sKey
	var err error
	if m.ov, err = config.LoadOverrides(); err != nil {
		m.say(lvErr, err.Error())
	}
	if m.sess, err = session.NewManager(); err != nil {
		m.say(lvErr, strings.TrimSpace(m.notice+" "+err.Error()))
	}
	if m.notes, err = notes.Load(); err != nil {
		m.say(lvErr, strings.TrimSpace(m.notice+" notes: "+err.Error()))
	}
	if m.snoozes, err = snooze.Load(); err != nil {
		m.say(lvErr, strings.TrimSpace(m.notice+" snoozes: "+err.Error()))
	}
	var first bool
	if m.seen, first, err = seen.Load(); err != nil {
		m.say(lvErr, strings.TrimSpace(m.notice+" seen: "+err.Error()))
	}
	if first {
		m.seenBase = map[string]bool{}
		for name := range cfg.Provider {
			m.seenBase[name] = true
		}
	}
	m.settings, _ = session.SettingsFile()
	m.sessByItem = map[string][]session.Info{}
	m.applyConfig(cfg)
	for _, o := range opts {
		o(m)
	}
	return m
}

// projectLabel names the project for the header: the directory holding the nearest project config,
// else the working directory, else the app name.
func projectLabel(getwd func() (string, error)) string {
	if pp := config.ProjectPath(); pp != "" {
		return filepath.Base(filepath.Dir(pp))
	}
	if wd, err := getwd(); err == nil {
		return filepath.Base(wd)
	}
	return app.Name
}

// buildProviders builds the providers of cfg; it returns the build error of each one that failed.
func buildProviders(cfg *config.Config) (map[string]provider.Provider, map[string]error) {
	provs, errs := map[string]provider.Provider{}, map[string]error{}
	for name, pc := range cfg.Provider {
		p, err := provider.New(pc)
		if err != nil {
			errs[name] = err
			continue
		}
		provs[name] = p
	}
	return provs, errs
}

func (m *Model) applyConfig(cfg *config.Config) {
	provs, errs := buildProviders(cfg)
	m.applyBuilt(cfg, provs, errs)
	m.cfgMod = config.Mtime()
}

// applyBuilt applies cfg with its providers already built (errs: the providers whose build failed). It leaves
// cfgMod alone: a reload set it when it started, so a change made while it ran is reloaded again.
func (m *Model) applyBuilt(cfg *config.Config, provs map[string]provider.Provider, errs map[string]error) {
	m.cfg = cfg
	m.markers = compileMarkers(cfg.Marker)
	applyTheme(cfg.Theme)
	m.restyleAgents()
	m.providers = map[string]provider.Provider{}
	for name, err := range errs {
		m.provErr[name] = err
	}
	for name, p := range provs {
		m.providers[name] = p
		delete(m.fullFetched, name) // a rebuilt provider has no snapshot: show the partial result first again
		delete(m.provErr, name)     // built again: drop the stale build error until the next fetch
		if _, ok := m.data[name]; !ok {
			m.data[name] = item.Sanitize(cache.Load(name))
		}
	}
	for k, b := range m.busy {
		for name := range b.refetch {
			if _, known := m.providers[name]; !known {
				delete(b.refetch, name) // a provider gone from the config never lands a fetch
			}
		}
		if b.refetch != nil && len(b.refetch) == 0 {
			delete(m.busy, k)
		}
	}
	prev, prevQueue, prevSessions := "", m.onQueue(), m.onSessionsTab()
	if m.cur < len(m.views) {
		prev = m.views[m.cur].cfg.Name
	}
	m.views = m.views[:0]
	m.cur = 0
	m.auto.seen, m.auto.left = nil, nil // the next full fetch of each view seeds them again
	all := append([]config.View{}, cfg.View...)
	seen := map[string]bool{}
	for _, vc := range all {
		seen[vc.Name] = true
	}
	for _, vc := range m.ov.Views {
		if _, known := cfg.Provider[vc.Provider]; known && !seen[vc.Name] {
			all = append(all, vc)
		}
	}
	for i, vc := range all {
		edited := false
		if f, ok := m.ov.Filters[vc.Name]; ok && i < len(cfg.View) {
			vc.Filter, edited = f, true
		}
		f, err := filter.Compile(vc.Filter)
		keys, serr := item.ParseSort(vc.Sort)
		if err == nil {
			err = serr
		}
		var groups []*filter.Filter
		for _, g := range vc.Groups {
			gf, gerr := filter.Compile(g.Filter)
			if gerr != nil && err == nil {
				err = fmt.Errorf("group %q: %w", g.Name, gerr)
			}
			groups = append(groups, gf)
		}
		m.views = append(m.views, &view{cfg: vc, filter: f, err: err, sort: keys, edited: edited, groups: groups})
		if vc.Name == prev && !prevQueue && !prevSessions {
			m.cur = i
		}
	}
	m.views = append(m.views, newQueueView(), newSessionsView()) // always last: the queue, then the sessions
	switch {
	case prevQueue:
		m.cur = len(m.views) - 2
	case prevSessions:
		m.cur = len(m.views) - 1
	}
	m.rebuild()
}

// rebuild re-filters and re-sorts every view; the cursor sticks to the same item ID when it survives.
func (m *Model) rebuild() {
	selected := m.selectedID()
	q := strings.ToLower(m.query)
	m.unread = map[string]bool{}
	lk := buildLinks(m.data)
	m.links = lk
	stacks := map[string][]item.StackInfo{} // per provider, over its whole list: a base the view hides still counts
	for i, v := range m.views {
		if v.builtin() {
			continue // syncQueue fills the queue view; the sessions view lists m.sessions
		}
		v.items, v.heads, v.snoozed, v.members = v.items[:0], nil, 0, nil
		if v.err != nil {
			continue
		}
		its := m.data[v.cfg.Provider]
		stack, ok := stacks[v.cfg.Provider]
		if !ok {
			stack = item.Stack(its)
			stacks[v.cfg.Provider] = stack
		}
		for j, it := range its {
			it = lk.with(v.cfg.Provider, m.withSnooze(m.withNote(it)))
			unread := m.isUnread(v.cfg.Provider, it)
			it = withStack(withUnread(it, unread), stack[j])
			ok, err := v.filter.Match(it.Env())
			if err != nil {
				v.err = err
				break
			}
			if !ok {
				continue
			}
			v.members = append(v.members, it)
			if _, snoozed := m.snoozes[it.ID]; snoozed {
				v.snoozed++
				if !m.showSnoozed {
					continue
				}
			}
			if i == m.cur && q != "" && !matches(it, q) {
				continue
			}
			v.items = append(v.items, it)
			if unread {
				m.unread[it.ID] = true
			}
		}
		item.Sort(v.items, v.sort)
		if v.err == nil && len(v.groups) > 0 {
			if err := v.group(); err != nil {
				v.err, v.items = err, v.items[:0]
			}
		}
	}
	m.syncQueue()
	m.restoreCursor(selected)
}

// group reorders the sorted items by their first matching group, ungrouped ones last, and records the headers.
func (v *view) group() error {
	buckets := make([][]item.Item, len(v.groups)+1) // last: ungrouped
	for _, it := range v.items {
		b, env := len(v.groups), it.Env()
		for i, f := range v.groups {
			ok, err := f.Match(env)
			if err != nil {
				return fmt.Errorf("group %q: %w", v.cfg.Groups[i].Name, err)
			}
			if ok {
				b = i
				break
			}
		}
		buckets[b] = append(buckets[b], it)
	}
	v.items = v.items[:0]
	for i, b := range buckets {
		if i < len(v.groups) && len(b) > 0 {
			v.heads = append(v.heads, head{at: len(v.items), n: len(b), name: v.cfg.Groups[i].Name})
		}
		v.items = append(v.items, b...)
	}
	return nil
}

// lines maps list lines to items: an item index, or -1-k for header k. Without groups line i is item i.
func (v *view) lines() []int {
	out := make([]int, 0, len(v.items)+len(v.heads))
	k := 0
	for i := range v.items {
		if k < len(v.heads) && v.heads[k].at == i {
			out = append(out, -1-k)
			k++
		}
		out = append(out, i)
	}
	return out
}

// listName is the name shown in a row's name column: the assignees for tickets, the author otherwise.
func listName(it item.Item) string {
	if it.Fields["kind"] != "ticket" {
		return it.Author
	}
	var names []string
	switch v := it.Fields["assignees"].(type) {
	case []string:
		names = v
	case []any: // decoded from the cache or a command provider's JSON
		for _, a := range v {
			if s, ok := a.(string); ok {
				names = append(names, s)
			}
		}
	}
	return strings.Join(names, ", ")
}

// markerRule is a configured [[marker]] with its labels lowercased for the per-row lookup.
type markerRule struct {
	text   string
	labels map[string]bool
	color  string // optional #RGB / #RRGGBB; empty = the current text style, resolved when the row renders
}

func compileMarkers(ms []config.Marker) []markerRule {
	out := make([]markerRule, len(ms))
	for i, mk := range ms {
		r := markerRule{text: mk.Text, labels: make(map[string]bool, len(mk.Labels)), color: mk.Color}
		for _, l := range mk.Labels {
			r.labels[strings.ToLower(l)] = true
		}
		out[i] = r
	}
	return out
}

// markersOf returns the markers whose labels match one of the item's labels, in config order.
func (m *Model) markersOf(it item.Item) []markerRule {
	if len(m.markers) == 0 {
		return nil
	}
	var labels []string
	switch v := it.Fields["labels"].(type) {
	case []string:
		labels = v
	case []any: // decoded from the cache or a command provider's JSON
		for _, a := range v {
			if s, ok := a.(string); ok {
				labels = append(labels, s)
			}
		}
	}
	var out []markerRule
	for _, r := range m.markers {
		for _, l := range labels {
			if r.labels[strings.ToLower(l)] {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// prioStrip is the ▰▱ strip of a ticket's priority (1 urgent .. 4 low) and its style; empty for 0 or other kinds.
func prioStrip(it item.Item) (string, lipgloss.Style) {
	if it.Fields["kind"] != "ticket" {
		return "", sDim
	}
	p := 0
	switch v := it.Fields["priority"].(type) {
	case int:
		p = v
	case float64: // decoded from the cache or a command provider's JSON
		p = int(v)
	}
	fg := lipgloss.NewStyle().Foreground
	switch p {
	case 1:
		return "▰▰▰", fg(cBad)
	case 2:
		return "▰▰▱", fg(cOrange)
	case 3:
		return "▰▱▱", fg(cWarn)
	case 4:
		return "▱▱▱", sDim
	}
	return "", sDim
}

func matches(it item.Item, q string) bool {
	hay := strings.ToLower(it.ID + " " + it.Title + " " + it.Author + " " + listName(it))
	if t, ok := it.Fields["ticket"].(string); ok {
		hay += " " + strings.ToLower(t)
	}
	return strings.Contains(hay, q)
}

func (m *Model) items() []item.Item { return m.views[m.cur].items }

func (m *Model) selectedID() string {
	if len(m.views) == 0 || m.cur >= len(m.views) {
		return ""
	}
	if it := m.items(); m.cursor < len(it) {
		return it[m.cursor].ID
	}
	return ""
}

func (m *Model) restoreCursor(id string) {
	for i, it := range m.items() {
		if it.ID == id {
			m.cursor = i
			return
		}
	}
	m.clamp()
}

func (m *Model) clamp() {
	n := len(m.items())
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick(), m.pollSessions(), m.updateCheck(), m.changelogStart()}
	for name := range m.providers {
		cmds = append(cmds, m.fetch(name))
	}
	return tea.Batch(append(cmds, m.armSpin())...)
}

// sessPollFast is the session poll interval while session state is on screen (the sessions tab or the agent view);
// sessPollIdle is the one otherwise. Ticks come every second, so a poll is due a little early rather than a tick late.
const (
	sessPollFast = time.Second
	sessPollIdle = 3 * time.Second
)

// blurredPoll is the interval of the session poll, the usage reads and the config stat while the terminal is
// unfocused; session ends still show up within it.
const blurredPoll = 10 * time.Second

// sessPollDue says whether the tick at now should poll the tmux sessions.
func (m *Model) sessPollDue(now time.Time) bool {
	every := sessPollIdle
	switch {
	case m.blurred:
		every = blurredPoll
	case m.onSessionsTab() || m.agents != nil:
		every = sessPollFast
	}
	return now.Sub(m.lastPoll) >= every-sessPollFast/2
}

// slowPollDue says whether the tick at now should read the usage and stat the config files: every tick while the
// terminal is focused, every blurredPoll otherwise.
func (m *Model) slowPollDue(now time.Time) bool {
	return !m.blurred || now.Sub(m.lastSlow) >= blurredPoll-sessPollFast/2
}

// peekDue says whether the tick should poll the session details pane: nobody sees it while the terminal is unfocused.
func (m *Model) peekDue() bool { return !m.blurred }

// tickSessions is the tick's session poll, skipped while the idle interval has not elapsed.
func (m *Model) tickSessions(now time.Time) tea.Cmd {
	if !m.sessPollDue(now) {
		return nil
	}
	return m.pollSessions()
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// fetch starts a fetch of provider name unless one is in flight. Its context is cancelled by cancelFetches.
func (m *Model) fetch(name string) tea.Cmd {
	st := m.fetchStateOf(name)
	if st.running {
		return nil
	}
	parent, cancel := context.WithCancel(context.Background())
	st.running, st.started, st.cancel = true, time.Now(), cancel
	gen := st.gen
	p := m.providers[name]
	full := func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 60*time.Second)
		defer cancel()
		items, err := p.Fetch(ctx)
		return fetchedMsg{name: name, gen: gen, items: item.Sanitize(items), err: err}
	}
	q, ok := p.(provider.Quicker)
	if !ok || m.fullFetched[name] {
		return full
	}
	quick := func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		items, err := q.Quick(ctx)
		return fetchedMsg{name: name, gen: gen, items: item.Sanitize(items), err: err, partial: true}
	}
	return tea.Sequence(quick, full)
}

// retryDelay is the wait after the nth consecutive failure: poll, doubling, capped at 5 minutes.
func retryDelay(poll time.Duration, fails int) time.Duration {
	d := poll
	for i := 1; i < fails && d < 5*time.Minute; i++ {
		d *= 2
	}
	return min(d, 5*time.Minute)
}

func (m *Model) refreshAll() tea.Cmd {
	var cmds []tea.Cmd
	for name := range m.providers {
		delete(m.fails, name)
		delete(m.retryAt, name)
		cmds = append(cmds, m.fetch(name))
	}
	return tea.Batch(cmds...)
}

// Update handles msg, then starts the fetch animation's tick loop if a fetch is running and no loop is.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	m.openPendingChangelog()
	if spin := m.armSpin(); spin != nil {
		cmd = tea.Batch(cmd, spin)
	}
	if d := m.armDwell(); d != nil {
		cmd = tea.Batch(cmd, d)
	}
	return model, cmd
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.agents != nil {
			m.agents.fv.SetSize(msg.Width, msg.Height)
		}
	case fetchedMsg:
		st := m.fetchStateOf(msg.name)
		if msg.gen != st.gen {
			return m, nil // a cancelled fetch: the fetch that replaced it delivers newer data
		}
		var again tea.Cmd
		if !msg.partial {
			st.finish()
			again = m.fetchLanded(msg.name)
		}
		if msg.err != nil {
			if !msg.partial {
				m.provErr[msg.name] = msg.err
				m.fails[msg.name]++
				m.retryAt[msg.name] = time.Now().Add(retryDelay(m.cfg.Poll(), m.fails[msg.name]))
			}
			return m, again
		}
		delete(m.provErr, msg.name)
		if !msg.partial {
			if m.fullFetched == nil {
				m.fullFetched = map[string]bool{}
			}
			m.fullFetched[msg.name] = true
			delete(m.fails, msg.name)
			delete(m.retryAt, msg.name)
		}
		items := inherit(m.data[msg.name], msg.items)
		m.data[msg.name] = items
		if !msg.partial {
			m.fetchedAt[msg.name] = time.Now()
			m.wake(time.Now(), items) // a partial result lacks pending fields: only a full one can tell a change
			if m.seenBase[msg.name] {
				m.markRead(items...)
				delete(m.seenBase, msg.name)
			}
		}
		// landed items are never mutated afterwards (the next landing builds a new slice), so the command may read them
		save := func() tea.Msg { cache.Save(msg.name, items); return nil }
		for _, v := range m.views {
			v.err = nil // filter errors may have been transient (stale data shape)
		}
		m.rebuild()
		var auto tea.Cmd
		if !msg.partial {
			auto = m.autoFetched(msg.name) // a partial result may lack items: only a full one tells who arrived or left
		}
		return m, tea.Batch(save, again, auto)
	case tea.BlurMsg:
		m.blurred = true
	case tea.FocusMsg:
		m.blurred = false
		now := time.Now()
		m.lastSlow = now
		return m, tea.Batch(m.fetchStale(m.cfg.Poll()), m.queryBackground(), m.reloadIfChanged(), m.pollSessions(), m.pollPeek(), m.pollUsage(), m.pollUsage5h())
	case bgSentMsg:
		return m.onBgSent(msg)
	case bgTimeoutMsg:
		if msg.gen == m.bg.gen && m.bg.active {
			return m.endCapture()
		}
	case dwellMsg:
		m.dwelled(msg)
		return m, nil
	case spinTickMsg:
		m.spinning = false // this loop ends; Update re-arms it while a provider fetches
		return m, nil
	case tickMsg:
		if m.wake(time.Time(msg), nil) {
			m.rebuild()
		}
		return m, tea.Batch(tick(), m.onTickPolls(time.Time(msg)))
	case pingMsg:
		m.onPing(msg)
	case usageMsg:
		m.usage = msg
	case usage5hMsg:
		m.usage5h = msg
		m.syncUsage5h()
	case updateMsg:
		m.onUpdate(msg)
	case changelogMsg:
		m.onChangelog(msg)
	case sessPeekMsg:
		m.onPeek(msg)
	case summaryMsg:
		m.onSummary(msg)
	case sessionsMsg:
		chains := m.onSessions(msg)
		if msg.err == nil {
			m.syncAgents()
		}
		return m, tea.Batch(chains, m.drainAuto()) // a session that ended frees room for a queued on_enter start
	case effectDone:
		m.onEffectDone(msg)
	case agentPollMsg:
		return m, m.onAgentPoll(msg)
	case agentSnapMsg:
		return m, m.onAgentSnap(msg)
	case agentProcPollMsg:
		return m, m.onAgentProcPoll(msg)
	case agentProcsMsg:
		return m, m.onAgentProcs(msg)
	case interruptedMsg:
		if m.interrupted == nil {
			m.interrupted = map[string]bool{}
		}
		for _, n := range msg.names {
			m.interrupted[n] = true
		}
		return m.Update(doneMsg{notice: msg.notice, level: msg.level})
	case doneMsg:
		m.say(msg.level, msg.notice)
		if msg.refresh {
			m.holdUntilRefetched(msg.keys, msg.ok)
		} else {
			m.unlock(msg.keys)
		}
		var chains []tea.Cmd
		for i, exit := range msg.exits {
			if next, _ := followUp(m.cfg.Action[msg.action], exit); next != "" {
				delete(m.busy, msg.keys[i]) // the follow-up starts now, not after a refresh run's refetch
				chains = append(chains, m.chain(msg.action, msg.keys[i], exit))
			}
		}
		if msg.refresh {
			return m, tea.Batch(append(chains, m.pollSessions(), m.refreshAll())...)
		}
		if msg.jump != "" {
			return m, tea.Batch(m.pollSessions(), m.jumpTo(msg.jump))
		}
		return m, tea.Batch(append(chains, m.pollSessions())...)
	case editorDone:
		// :edit project: the user wrote it through lanes, so the reload trusts its new content first
		return m, m.startReload(msg.project)
	case reloadedMsg:
		return m, m.onReloaded(msg)
	case noteEdited:
		if msg.err != nil {
			m.say(lvErr, "note: "+msg.err.Error())
			return m, nil
		}
		m.setNote(msg.id, msg.text)
	case jumpChecked:
		return m, m.onJumpChecked(msg)
	case pollNow:
		if msg.err != nil {
			m.say(lvErr, "attach: "+msg.err.Error())
		}
		return m, m.pollSessions()
	case tea.KeyMsg:
		return m.keyIn(msg)
	default:
		if m.agents != nil { // the agent view's own tick
			var cmd tea.Cmd
			m.agents.fv, cmd = m.agents.fv.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

// queryBackground writes the terminal background query in system mode and arms the capture of its reply; nil in a
// forced mode, while a query is unanswered, or when the terminal must not be asked.
func (m *Model) queryBackground() tea.Cmd {
	if forcedMode(m.cfg.Theme.Mode) || m.bg.active {
		return nil
	}
	getenv := m.getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	q, ok := termbg.Query(getenv("TERM"), getenv("TMUX"))
	if !ok {
		return nil
	}
	out := m.bgOut
	if out == nil {
		if fi, err := os.Stdout.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
			return nil // no terminal to ask
		}
		out = os.Stdout
	}
	m.bg = bgCapture{gen: m.bg.gen + 1, active: true}
	gen := m.bg.gen
	lock := m.syncOut
	return func() tea.Msg {
		var err error
		write := func() { _, err = io.WriteString(out, q) }
		if lock != nil {
			lock.With(write)
		} else {
			write()
		}
		return bgSentMsg{gen: gen, err: err}
	}
}

// onBgSent starts the wait for the reply of a written query; a query that could not be written ends its capture,
// which keeps the palette as for a terminal that never answers.
func (m *Model) onBgSent(msg bgSentMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.bg.gen || !m.bg.active {
		return m, nil
	}
	if msg.err != nil {
		return m.endCapture()
	}
	return m, tea.Tick(bgReplyWait, func(time.Time) tea.Msg { return bgTimeoutMsg{gen: msg.gen} })
}

// keyIn hands k to the key handling unless it is part of the reply to a background query.
func (m *Model) keyIn(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if !m.bg.active {
		return m.key(k)
	}
	switch m.bg.feed(k) {
	case bgPass:
		return m.key(k)
	case bgHold:
		m.bg.keys = append(m.bg.keys, k)
		return m, nil
	case bgDone:
		dark, ok := termbg.ParseDark("\x1b]" + m.bg.body + "\a")
		m.bg = bgCapture{gen: m.bg.gen}
		if ok {
			redetected(m.cfg.Theme.Mode, dark)
			m.restyleAgents()
		}
		return m, nil
	}
	return m.endCapture(k)
}

// endCapture ends the background capture and replays the keys it swallowed, then extra, in order.
func (m *Model) endCapture(extra ...tea.KeyMsg) (tea.Model, tea.Cmd) {
	keys := append(m.bg.keys, extra...)
	m.bg = bgCapture{gen: m.bg.gen}
	cmds := make([]tea.Cmd, 0, len(keys))
	for _, k := range keys {
		_, cmd := m.key(k)
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

func (m *Model) unlock(keys []string) {
	for _, k := range keys {
		delete(m.busy, k)
	}
}

// holdUntilRefetched keeps the items of a successful refresh run locked until every provider has landed a
// fetch that started after the run; a failed run unlocks them at once. Call it before refreshAll.
func (m *Model) holdUntilRefetched(keys []string, ok bool) {
	if !ok || len(m.providers) == 0 {
		m.unlock(keys)
		return
	}
	for name := range m.providers {
		if m.fetching(name) {
			m.refetchAfter[name] = true // its result predates the run
		}
	}
	for _, k := range keys {
		b, held := m.busy[k]
		if !held {
			continue
		}
		b.refetch = map[string]bool{}
		for name := range m.providers {
			b.refetch[name] = true
		}
		m.busy[k] = b
	}
}

// fetchLanded runs when provider name delivered a full result or an error. A fetch that started before a
// refresh run ended is followed by a fresh one; any other releases the items that waited on it.
func (m *Model) fetchLanded(name string) tea.Cmd {
	if m.refetchAfter[name] {
		delete(m.refetchAfter, name)
		if _, known := m.providers[name]; known {
			return m.fetch(name)
		}
	}
	for k, b := range m.busy {
		if !b.refetch[name] {
			continue
		}
		delete(b.refetch, name)
		if len(b.refetch) == 0 {
			delete(m.busy, k)
		}
	}
	return nil
}

// inherit fills fields a partial result marks as pending from the previous snapshot of the same item.
func inherit(old, fresh []item.Item) []item.Item {
	byID := make(map[string]item.Item, len(old))
	for _, o := range old {
		byID[o.ID] = o
	}
	for i, it := range fresh {
		o, ok := byID[it.ID]
		if !ok {
			continue
		}
		for _, f := range it.Pending {
			if v, has := o.Fields[f]; has {
				fresh[i].Fields[f] = v
			}
		}
	}
	return fresh
}

// onTickPolls starts the periodic polls a tick is due for; see slowPollDue and peekDue.
func (m *Model) onTickPolls(now time.Time) tea.Cmd {
	cmds := []tea.Cmd{m.tickSessions(now)}
	if m.pingDue(now) {
		cmds = append(cmds, m.pollPing(now))
	}
	slow := m.slowPollDue(now)
	if slow {
		m.lastSlow = now
		cmds = append(cmds, m.pollUsage(), m.pollUsage5h())
	}
	if m.peekDue() {
		cmds = append(cmds, m.pollPeek(), m.pollSummary())
	}
	if slow {
		cmds = append(cmds, m.reloadIfChanged())
	}
	return tea.Batch(append(cmds, m.fetchDue())...)
}

// reloadIfChanged reloads the config when its files changed since the last load.
func (m *Model) reloadIfChanged() tea.Cmd {
	if config.Mtime().After(m.cfgMod) {
		return m.reload()
	}
	return nil
}

// onTick reloads a changed config and fetches the stale providers.
func (m *Model) onTick() tea.Cmd {
	return tea.Batch(m.reloadIfChanged(), m.fetchDue())
}

// fetchDue fetches the providers stale for the current poll interval.
func (m *Model) fetchDue() tea.Cmd {
	interval := m.cfg.Poll()
	if m.blurred {
		interval = m.cfg.PollBlurred()
	}
	return m.fetchStale(interval)
}

// fetchStale fetches every provider whose data is older than interval and that is not waiting out a failure.
func (m *Model) fetchStale(interval time.Duration) tea.Cmd {
	var cmds []tea.Cmd
	for name := range m.providers {
		if time.Since(m.fetchedAt[name]) >= interval && time.Now().After(m.retryAt[name]) {
			cmds = append(cmds, m.fetch(name))
		}
	}
	return tea.Batch(cmds...)
}

// level is how severe a footer notice is: it picks the notice's colour.
type level int

const (
	lvInfo level = iota // plain text
	lvWarn              // the request was not fully carried out: theme warn
	lvErr               // something failed: theme bad
)

func (l level) style() lipgloss.Style {
	switch l {
	case lvErr:
		return sErr
	case lvWarn:
		return sWarn
	}
	return sText
}

// say sets the footer notice. Set it only through say, so every notice has an explicit level.
func (m *Model) say(l level, text string) { m.notice, m.level = text, l }

// reloadedMsg is the result of a config reload run off the UI goroutine. Without cfg the reload was not applied
// and notice says why.
type reloadedMsg struct {
	gen       int
	cfg       *config.Config
	providers map[string]provider.Provider
	buildErr  map[string]error
	notice    string
	level     level
}

// reload re-reads the config (also triggered by saving the file) and refetches, so edits apply live.
func (m *Model) reload() tea.Cmd { return m.startReload(false) }

// startReload runs the trust check, config.Load and the provider build in a command; the old config stays active
// until its reloadedMsg lands. trustFirst records the project's current .lanes.toml as trusted before the check.
func (m *Model) startReload(trustFirst bool) tea.Cmd {
	m.reloadGen++
	gen := m.reloadGen
	m.cfgMod = config.Mtime() // the tick starts no second reload of the same change while this one runs
	return func() tea.Msg { return loadReload(gen, trustFirst) }
}

// loadReload does the blocking part of a reload. It runs in a Bubble Tea command and touches no model state.
func loadReload(gen int, trustFirst bool) reloadedMsg {
	fail := func(l level, notice string) reloadedMsg { return reloadedMsg{gen: gen, level: l, notice: notice} }
	if trustFirst {
		if err := trustProject(); err != nil {
			return fail(lvErr, "trust: "+err.Error())
		}
	}
	if ok, err := projectTrusted(); !ok {
		if err != nil {
			return fail(lvErr, "trust: "+err.Error())
		}
		return fail(lvWarn, ".lanes.toml changed — restart lanes to trust it")
	}
	cfg, err := config.Load()
	if err != nil {
		return fail(lvErr, "config: "+err.Error())
	}
	provs, errs := buildProviders(cfg)
	return reloadedMsg{gen: gen, cfg: cfg, providers: provs, buildErr: errs}
}

// onReloaded applies a landed reload unless a newer one started since.
func (m *Model) onReloaded(msg reloadedMsg) tea.Cmd {
	if msg.gen != m.reloadGen {
		return nil // a newer reload replaces it
	}
	if msg.cfg == nil {
		m.say(msg.level, msg.notice)
		return nil
	}
	m.cancelFetches() // their results belong to the old config; refreshAll below fetches at once
	m.applyBuilt(msg.cfg, msg.providers, msg.buildErr)
	m.say(lvInfo, fmt.Sprintf("config reloaded: %d views, %d actions", m.configured(), len(msg.cfg.Action)))
	km := m.keymap()
	for _, b := range km.Bindings() {
		if b.User && km.Unreachable(b) {
			m.say(lvWarn, m.notice+fmt.Sprintf(" · key %q never fires: longer bindings start with it", b.Raw))
		}
	}
	return m.refreshAll()
}

func (m *Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.mode {
	case modeSearch:
		return m.keySearch(k)
	case modeCommand:
		return m.keyCommand(k)
	case modeConfirm:
		return m.keyConfirm(k)
	case modeHelp, modeChangelog:
		return m.keyHelp(k)
	case modeHistory:
		m.mode = modeNormal
		return m, nil
	case modeAgents:
		return m.keyAgents(k)
	}
	m.notice = ""
	s := k.String()
	if s == "ctrl+c" {
		return m, tea.Quit
	}
	if len(m.pending) == 0 && m.onQueue() { // in the queue view s starts entries now and x drops them, over any binding
		switch s {
		case "s":
			return m, m.runQueued()
		case "x":
			m.dropQueued()
			return m, nil
		}
	}
	seq := append(slices.Clone(m.pending), s)
	b, more := m.keymap().Lookup(seq)
	if more {
		m.pending = seq
		return m, nil
	}
	if b == nil && len(m.pending) > 0 { // the sequence leads nowhere: drop it and take the key on its own
		m.pending = nil
		if s == "esc" {
			return m, nil
		}
		return m.key(k)
	}
	m.pending = nil
	switch {
	case b == nil:
		if len(seq) == 1 && len(s) == 1 && s[0] >= '1' && s[0] <= '9' && int(s[0]-'1') < m.configured() { // not Q or S
			m.switchView(int(s[0] - '1'))
		}
	case m.onSessionsTab():
		if b.Action {
			return m, nil // item keys and actions never run from the sessions view
		}
		if cmd, ok := m.keySessions(b.Target); ok {
			return m, cmd
		}
		if sessionsPass(b.Target) {
			return m.command(b.Target)
		}
	case b.Action:
		return m, m.runAction(b.Target, m.cfg.Action[b.Target])
	default:
		return m.command(b.Target)
	}
	m.clamp()
	return m, nil
}

// keymap is the resolved key bindings of the current config; a config whose [keymap] does not resolve (only in tests:
// Load rejects it) gets the built-in defaults.
func (m *Model) keymap() *keys.Map {
	if m.km == nil || m.kmCfg != m.cfg {
		km, err := m.cfg.Keys()
		if err != nil {
			km, _ = keys.Build(nil, keys.DefaultLeader, func(string) bool { return false })
		}
		m.km, m.kmCfg = km, m.cfg
	}
	return m.km
}

// command runs the built-in command name ([keys.Builtins]) on the list views.
func (m *Model) command(name string) (tea.Model, tea.Cmd) {
	n := len(m.items())
	switch name {
	case "quit":
		running := 0
		for _, si := range m.sessions {
			if !si.Dead {
				running++
			}
		}
		keep := "sessions keep"
		if running == 1 {
			keep = "session keeps"
		}
		m.ask(fmt.Sprintf("quit lanes? (%d %s running) [y/N]", running, keep), func() tea.Cmd { return tea.Quit })
	case "down":
		m.cursor++
	case "up":
		m.cursor--
	case "top":
		m.cursor = 0
	case "bottom":
		m.cursor = n - 1
	case "half_down":
		m.cursor += m.listHeight() / 2
	case "half_up":
		m.cursor -= m.listHeight() / 2
	case "next_view":
		m.switchView(m.cur + 1)
	case "prev_view":
		m.switchView(m.cur - 1)
	case "mark":
		if n > 0 {
			id := m.items()[m.cursor].ID
			if m.marks[id] {
				delete(m.marks, id)
			} else {
				m.marks[id] = true
			}
			m.cursor++
		}
	case "mark_all":
		all := true
		for _, it := range m.items() {
			all = all && m.marks[it.ID]
		}
		for _, it := range m.items() {
			if all {
				delete(m.marks, it.ID)
			} else {
				m.marks[it.ID] = true
			}
		}
	case "clear":
		m.marks = map[string]bool{}
		if m.query != "" {
			m.query = ""
			m.search.SetValue("")
			m.rebuild()
		}
	case "search":
		m.mode = modeSearch
		m.search.SetValue(m.query)
		m.search.CursorEnd()
		return m, m.search.Focus()
	case "command_line":
		m.mode = modeCommand
		m.cmdline.SetValue("")
		return m, m.cmdline.Focus()
	case "help":
		m.mode, m.helpOff = modeHelp, 0
	case "refresh":
		m.say(lvInfo, "refreshing…")
		return m, m.refreshAll()
	case "open_url":
		if n > 0 {
			return m, m.openItemURL(m.items()[m.cursor].URL)
		}
	case "copy_id":
		return m, m.copyIDs()
	case "copy_url":
		return m, m.copyURLs()
	case "jump":
		if n > 0 && m.sess != nil {
			return m, m.jump(m.items()[m.cursor])
		}
	case "queue_view":
		m.switchView(m.viewIndex(func(v *view) bool { return v.queue }))
	case "close_sessions":
		if m.onQueue() {
			m.dropQueued()
		} else if m.sess != nil || len(m.auto.queue) > 0 {
			return m, m.killTargets()
		}
	case "interrupt_sessions":
		if m.sess != nil {
			return m, m.interruptTargets()
		}
	case "item_shell":
		if n > 0 {
			return m, m.shell(m.items()[m.cursor])
		}
	case "jump_pair":
		m.jumpToPair()
	case "resume_claude":
		if n > 0 {
			return m, m.resume(m.items()[m.cursor])
		}
	case "item_history":
		m.showHistory()
	case "snooze":
		if m.toggleSnooze() {
			m.mode = modeCommand
			m.cmdline.SetValue("snooze ")
			m.cmdline.CursorEnd()
			return m, m.cmdline.Focus()
		}
	case "toggle_unread":
		m.toggleRead()
	case "item_note":
		if n > 0 {
			return m, m.editNote(m.items()[m.cursor].ID)
		}
	case "sessions_view":
		m.openSessions()
	case "agent_view":
		if n > 0 {
			return m, m.agentsOfItem(m.items()[m.cursor])
		}
	case "next_asking":
		if m.sess == nil {
			break
		}
		name, ok := nextAttention(m.sessions, m.lastAttn)
		if !ok {
			m.say(lvWarn, "nothing needs you")
			break
		}
		m.lastAttn = name
		return m, m.jumpTo(name)
	case "toggle_details":
		m.detailsOpen = !m.detailsOpen
	case "details_down":
		m.scrollDetails(1)
	case "details_up":
		m.scrollDetails(-1)
	case "edit_filter":
		m.mode = modeCommand
		m.cmdline.SetValue("filter " + m.views[m.cur].cfg.Filter)
		m.cmdline.CursorEnd()
		return m, m.cmdline.Focus()
	case "reload_config":
		return m, m.reload()
	}
	m.clamp()
	return m, nil
}

func (m *Model) switchView(i int) {
	if i < 0 || i >= len(m.views) || i == m.cur {
		return
	}
	m.cur, m.cursor, m.offset, m.sessCursor = i, 0, 0, 0
	m.rebuild()
}

func (m *Model) keySearch(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	sel := m.selectedSession()
	var cmd tea.Cmd
	switch k.String() {
	case "enter":
		m.mode = modeNormal
		m.search.Blur()
		return m, nil
	case "esc":
		m.mode, m.query = modeNormal, ""
		m.search.Blur()
	default:
		m.search, cmd = m.search.Update(k)
		m.query = m.search.Value()
	}
	m.rebuild()
	if m.onSessionsTab() { // rebuild keeps the item cursors; the sessions cursor follows its session the same way
		m.restoreSessCursor(sel)
	}
	return m, cmd
}

func (m *Model) keyCommand(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.mode = modeNormal
		m.cmdline.Blur()
		return m, nil
	case "enter":
		line := strings.TrimSpace(m.cmdline.Value())
		m.mode = modeNormal
		m.cmdline.Blur()
		return m.runCommand(line)
	}
	var cmd tea.Cmd
	m.cmdline, cmd = m.cmdline.Update(k)
	return m, cmd
}

func (m *Model) listHeight() int {
	h := m.height - 3 - len(m.footerLines()) // header, rule, rule, footer
	if m.detailsOpen {
		h -= detailsH + 1
	}
	if h < 1 {
		return 1
	}
	return h
}

func (m *Model) View() string {
	if m.width == 0 {
		return ""
	}
	switch m.mode {
	case modeHelp:
		return m.scrollView(m.helpLines)
	case modeChangelog:
		return m.scrollView(m.changelogLines)
	case modeHistory:
		return m.historyView()
	case modeAgents:
		if m.agents != nil {
			return m.agents.fv.View()
		}
	}
	var b strings.Builder
	b.WriteString(m.header() + "\n")
	b.WriteString(sRule.Render(strings.Repeat("─", m.width)) + "\n")
	if m.onSessionsTab() {
		b.WriteString(m.sessionsList())
	} else {
		b.WriteString(m.list())
	}
	b.WriteString(sRule.Render(strings.Repeat("─", m.width)) + "\n")
	if m.detailsOpen {
		b.WriteString(m.detailsPane())
		b.WriteString(sRule.Render(strings.Repeat("─", m.width)) + "\n")
	}
	b.WriteString(m.footer())
	return b.String()
}

// attention counts the items with a live session that is asking or waiting for input.
func (m *Model) attention(items []item.Item) (n int) {
	for _, it := range items {
		for _, ss := range m.sessionsOf(it) {
			if !ss.Dead && (ss.Claude == "asking" || ss.Claude == "waiting") {
				n++
				break
			}
		}
	}
	return n
}

func (m *Model) header() string {
	var tabs []tab
	views := 0 // the tabs before the built-in ones
	for i, v := range m.views {
		if !v.builtin() {
			views = i + 1
		}
		// the built-in tabs are set apart from the views as one group: no divider between two of them
		divider := i > 0 && (v.cfg.Divider || v.builtin() && !m.views[i-1].builtin())
		name := v.cfg.Name
		if v.edited {
			name += "*"
		}
		label := fmt.Sprintf("%s %d", name, len(v.items))
		var n int // asking or waiting
		switch {
		case v.sessions:
			label, n = fmt.Sprintf("%s %d", name, len(m.sessions)), m.sessionsAttention()
		case v.queue:
			label = name // muted, with a count only when entries wait
			if len(m.auto.queue) > 0 {
				label = fmt.Sprintf("%s %d", name, len(m.auto.queue))
			}
			n = m.attention(v.items)
		default:
			n = m.attention(v.items)
		}
		st := sTab
		if i == m.cur {
			st = sTabOn
		}
		if n > 0 {
			// the count carries its own style; the active tab's background must reach it
			cs := badgeStyle("warn")
			if i == m.cur {
				cs = selectStyle(cs, false)
			}
			text := st.PaddingRight(0).Render(label+" ") + cs.Render(fmt.Sprint(n)) + st.PaddingLeft(0).Render("")
			tabs = append(tabs, tab{text, divider, true})
			continue
		}
		tabs = append(tabs, tab{st.Render(label), divider, false})
	}
	title := sTitle.Render(" "+m.title) + "  "
	left := title + joinTabs(tabs)
	now := time.Now()
	right := m.remoteBadge() + m.sessionSummary() + m.updateBadge() + strings.Join(m.providerStatuses(now), sDim.Render("  "))
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 1 {
		// too narrow for every provider: only the one of the current view
		right = m.remoteBadge() + m.sessionSummary() + m.updateBadge()
		if !m.views[m.cur].builtin() {
			right += m.styledStatus(m.views[m.cur].cfg.Provider, now)
		}
		gap = m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	}
	if gap < 1 && views > 0 {
		// still too narrow: the view tabs scroll between the title and the built-in tabs. Where those would take over a
		// third of the width (a phone), all tabs scroll and the right side makes room for them.
		cur, scroll, fixed := m.cur, tabs[:views], ""
		if views < len(tabs) {
			fixed = sDim.Render("¦") + joinTabs(tabs[views:])
		}
		narrow := lipgloss.Width(fixed) > m.width/3
		if narrow {
			scroll, fixed = tabs, ""
		} else if cur >= views {
			cur = -1
		}
		room := m.width - lipgloss.Width(title) - lipgloss.Width(fixed)
		off := m.tabOff // a try that is dropped must not move the tabs
		mid, ok := scrollTabs(scroll, cur, room-lipgloss.Width(right)-2, &off)
		if narrow || !ok {
			off = m.tabOff
			mid, _ = scrollTabs(scroll, cur, room, &off)
		}
		m.tabOff = off
		if narrow && mid != joinTabs(tabs) {
			right = ""
		}
		left = title + mid + fixed
		gap = m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	}
	return left + strings.Repeat(" ", max(gap, 1)) + right
}

func (m *Model) pollUsage() tea.Cmd {
	dir := m.cfg.Settings.ClaudeDir
	return func() tea.Msg {
		text, at := session.Usage(dir)
		return usageMsg{text, at}
	}
}

func (m *Model) pollUsage5h() tea.Cmd {
	dir := m.cfg.Settings.ClaudeDir
	return func() tea.Msg {
		pct, ok := session.Usage5h(dir, time.Now())
		return usage5hMsg{pct, ok}
	}
}

// usageText is the Claude usage for the footer; once stale it carries its age.
func (m *Model) usageText(now time.Time) string {
	if m.usage.text == "" {
		return ""
	}
	text := "claude usage: " + m.usage.text
	if d := now.Sub(m.usage.at); d > usageStale {
		text += " (" + age(d) + " ago)"
	}
	return text
}

const (
	idMinW = 7
	idMaxW = 20
)

func (m *Model) list() string {
	h := m.listHeight()
	items := m.items()
	v := m.views[m.cur]
	lines := v.lines()
	if len(lines) > h { // the scrollbar takes the last column
		m.width--
		defer func() { m.width++ }()
	}
	// offset counts lines; the cursor's line is the cursor plus the headers above it
	cl := m.cursor
	for _, hd := range v.heads {
		if hd.at <= m.cursor {
			cl++
		}
	}
	top := cl
	if cl > 0 && cl-1 < len(lines) && lines[cl-1] < 0 {
		top = cl - 1 // on a group's first item, keep its header in view
	}
	if top < m.offset {
		m.offset = top
	}
	if cl >= m.offset+h {
		m.offset = cl - h + 1
	}
	var rows []string
	if len(items) == 0 {
		msg := "nothing here"
		if v.queue {
			msg = "queue empty: starts held back by max_claude_sessions wait here"
		}
		switch {
		case v.err != nil:
			msg = "filter error: " + v.err.Error()
			rows = append(rows, "", "  "+sErr.Render(msg))
		case m.provErr[v.cfg.Provider] != nil:
			e := m.provErr[v.cfg.Provider].Error()
			if t := m.retryAt[v.cfg.Provider]; !t.IsZero() {
				e += " · retry in " + time.Until(t).Round(time.Second).String()
			}
			rows = append(rows, "", "  "+sErr.Render(e))
		case m.fetching(v.cfg.Provider):
			rows = append(rows, "")
			for _, st := range m.providerStatuses(time.Now()) {
				rows = append(rows, "  "+st)
			}
		default:
			rows = append(rows, "", "  "+sDim.Render(msg))
		}
	}
	idW := idColWidth(items)
	for l := m.offset; l < len(lines) && len(rows) < h; l++ {
		if i := lines[l]; i >= 0 {
			rows = append(rows, m.row(items[i], i == m.cursor, idW))
		} else {
			hd := v.heads[-1-i]
			rows = append(rows, "  "+sDim.Render(fmt.Sprintf("── %s (%d) ──", hd.name, hd.n)))
		}
	}
	for len(rows) < h {
		rows = append(rows, "")
	}
	return m.withScrollbar(rows, m.offset, len(lines))
}

// idColWidth is the width of the ID column for items: the longest ID, within [idMinW, idMaxW].
func idColWidth(items []item.Item) int {
	w := idMinW
	for _, it := range items {
		if iw := lipgloss.Width(it.ID); iw > w {
			w = iw
		}
	}
	return min(w, idMaxW)
}

func (m *Model) row(it item.Item, selected bool, idW int) string {
	// every segment carries its own background: a nested style's reset would otherwise end the highlight
	st := func(s lipgloss.Style) lipgloss.Style {
		if selected {
			return selectStyle(s, false)
		}
		return s
	}
	plain := st(lipgloss.NewStyle())
	mark := plain.Render(" ")
	if m.marks[it.ID] {
		mark = st(sMark).Render("▌")
	}
	var badges []string
	var all []item.Badge
	all = append(all, it.Badges...)
	for i, ss := range m.sessionsOf(it) {
		if i < 3 {
			all = append(all, m.badgeOf(ss))
		}
	}
	b, busy := m.busy[session.Key(it.ID)]
	if busy {
		all = append(all, item.Badge{Text: "⋯ " + b.action, Kind: "info"})
	}
	if a := m.queued(it.ID); a != "" {
		all = append(all, item.Badge{Text: "queued " + a, Kind: "warn"})
	}
	if pr, ok := it.Fields["pr"].(map[string]any); ok {
		all = append(all, pairBadges(pr)...)
	}
	rightW := 0
	for _, b := range all {
		badges = append(badges, st(badgeStyle(b.Kind)).Render(b.Text))
		rightW += lipgloss.Width(b.Text)
	}
	if len(all) > 1 {
		rightW += 2 * (len(all) - 1)
	}
	right := strings.Join(badges, plain.Render("  "))
	const authW = 16
	id := st(sID).Render(fmt.Sprintf("%-*s", idW, ansi.Truncate(it.ID, idW, "…")))
	fixed := 1 + 1 + idW + 1 + 1 + rightW + 1
	cellW := m.width - fixed // title, author and padding share this cell
	strip, stripSt := prioStrip(it)
	nameW := authW
	if strip != "" {
		nameW -= 4 // the strip and a space stay inside the budget; only the names truncate
	}
	authText := ansi.Truncate(listName(it), nameW, "…")
	authCellW := 0
	if authText != "" {
		authCellW = 2 + ansi.StringWidth(authText) // two spaces, then the author
	}
	marks := m.markersOf(it)
	if len(marks) > 0 {
		if authText == "" {
			authCellW = 2
		} else {
			authCellW++ // a space between the names and the markers
		}
		for i, mk := range marks {
			if i > 0 {
				authCellW++
			}
			authCellW += ansi.StringWidth(mk.text)
		}
	}
	if strip != "" {
		if authText == "" && len(marks) == 0 {
			authCellW = 2
		} else {
			authCellW++ // a space between the names or markers and the strip
		}
		authCellW += 3
	}
	noteW := 0
	if m.notes.Get(it.ID) != "" {
		noteW = 2 // a space, then the note marker
	}
	_, snoozed := m.snoozes[it.ID]
	snoozeW := 0
	if snoozed {
		snoozeW = 2 // a space, then the snooze marker
	}
	base := stackBase(it)
	baseText := ""
	if base != "" {
		baseText = ansi.Truncate("↑ "+base, idW+2, "…")
	}
	baseW := 0
	if baseText != "" {
		baseW = 1 + ansi.StringWidth(baseText) // a space, then the stack marker
	}
	issueText := pairText(it)
	issueW := 0
	if issueText != "" {
		issueW = 1 + ansi.StringWidth(issueText) // a space, then the ticket it closes
	}
	titleW := cellW - authCellW - noteW - snoozeW - baseW - issueW
	if titleW < 10 {
		titleW = 10
	}
	ts := sText
	if m.unread[it.ID] {
		ts = ts.Bold(true)
	}
	if it.Draft || len(b.refetch) > 0 || snoozed || base != "" {
		// drafts, snoozed items (:snoozed), items whose base is not merged yet, and items whose refresh run's
		// result is not fetched yet
		ts = sDim
	}
	titleText := ansi.Truncate(it.Title, titleW, "…")
	used := ansi.StringWidth(titleText)
	title := st(ts).Render(titleText)
	if baseText != "" {
		title += plain.Render(" ") + st(sDim).Render(baseText)
		used += baseW
	}
	if issueText != "" {
		title += plain.Render(" ") + st(sDim).Render(issueText)
		used += issueW
	}
	if authText != "" {
		title += plain.Render("  ") + st(sDim).Render(authText)
	}
	for i, mk := range marks {
		if i > 0 || authText != "" {
			title += plain.Render(" ")
		} else {
			title += plain.Render("  ")
		}
		ms := sText
		if mk.color != "" {
			ms = lipgloss.NewStyle().Foreground(lipgloss.Color(mk.color))
		}
		title += st(ms).Render(mk.text)
	}
	if strip != "" {
		if authText == "" && len(marks) == 0 {
			title += plain.Render("  ")
		} else {
			title += plain.Render(" ")
		}
		title += st(stripSt).Render(strip)
	}
	if authCellW > 0 {
		used += authCellW
	}
	if noteW > 0 {
		title += plain.Render(" ") + st(badgeStyle("info")).Render("✎")
		used += noteW
	}
	if snoozed {
		title += plain.Render(" ") + st(sDim).Render("z")
		used += snoozeW
	}
	if pad := cellW - used; pad > 0 {
		title += plain.Render(strings.Repeat(" ", pad))
	}
	sp := plain.Render(" ")
	line := mark + sp + id + sp + title + sp + right
	if selected {
		return plain.Width(m.width).Render(line)
	}
	return line
}

// footer is the bottom of the list screen: one line, or more when its key hints do not fit the width.
func (m *Model) footer() string { return strings.Join(m.footerLines(), "\n") }

// footerLines are the footer's lines, top to bottom; the list shrinks by the lines past the first.
func (m *Model) footerLines() []string {
	switch m.mode {
	case modeSearch:
		return []string{m.search.View()}
	case modeCommand:
		return []string{m.cmdline.View()}
	case modeConfirm:
		return []string{" " + sWarn.Render(m.confirm.prompt) + sDim.Render("  y/enter yes · n/esc no")}
	}
	if len(m.pending) > 0 {
		return m.whichKey()
	}
	left := ""
	switch {
	case m.notice != "":
		left = m.level.style().Render(" " + strings.SplitN(m.notice, "\n", 2)[0])
	case m.onSessionsTab() && len(m.sessMarks) > 0:
		left = sMark.Render(fmt.Sprintf(" %d marked", len(m.sessMarks)))
	case !m.onSessionsTab() && len(m.marks) > 0:
		left = sMark.Render(fmt.Sprintf(" %d marked", len(m.marks)))
	case m.query != "":
		left = sDim.Render(" filter: ") + sText.Render(m.query)
	case m.usage.text != "":
		left = sDim.Render(" " + m.usageText(time.Now()))
	}
	for _, seg := range []struct {
		n      int
		format string
	}{{m.views[m.cur].snoozed, "%d snoozed"}, {len(m.auto.queue), "queued %d"}} {
		if seg.n == 0 {
			continue
		}
		sep := " · "
		if left == "" {
			sep = " "
		}
		left += sDim.Render(sep + fmt.Sprintf(seg.format, seg.n))
	}
	hint := m.hint("down", "move", "next_view", "view", "mark", "mark", "jump", "jump", "close_sessions", "close", "toggle_details", "details", "help", "help")
	if m.onQueue() {
		hint = m.hint("down", "move", "mark", "mark", "", "s start now", "", "x drop", "help", "help")
	}
	if m.onSessionsTab() {
		hint = m.hint("down", "move", "next_view", "view", "mark", "mark", "search", "search", "jump", "jump", "agent_view", "agents", "close_sessions", "close", "interrupt_sessions", "interrupt", "help", "help")
	}
	return m.layoutFooter(left, hint)
}

// layoutFooter puts left at the left of the footer and the hint parts right-aligned after it. When they do not fit
// one line the hint wraps onto lines of its own, below left when left does not fit beside the hint's first line.
func (m *Model) layoutFooter(left string, hint []string) []string {
	right := func(s string, used int) string {
		gap := m.width - used - lipgloss.Width(s) - 1
		return strings.Repeat(" ", max(gap, 1)) + sDim.Render(s)
	}
	rows := wrapJoin(hint, " · ", max(m.width-2, 1))
	if len(rows) == 0 {
		return []string{left}
	}
	lw := lipgloss.Width(left)
	var lines []string
	if lw+1+lipgloss.Width(rows[0])+1 <= m.width {
		lines = append(lines, left+right(rows[0], lw))
	} else {
		lines = append(lines, left, right(rows[0], 0))
	}
	for _, r := range rows[1:] {
		lines = append(lines, right(r, 0))
	}
	return lines
}

// wrapJoin joins parts with sep into lines at most width cells wide, breaking only between parts; a part wider than
// width is truncated.
func wrapJoin(parts []string, sep string, width int) []string {
	var lines []string
	cur := ""
	for _, p := range parts {
		p = ansi.Truncate(p, width, "…")
		switch {
		case cur == "":
			cur = p
		case lipgloss.Width(cur)+lipgloss.Width(sep)+lipgloss.Width(p) <= width:
			cur += sep + p
		default:
			lines = append(lines, cur)
			cur = p
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// hint lists the footer's key hints from pairs of built-in command and label ("down", "move" → "j move"), skipping
// unbound commands; an empty command keeps an empty slot.
func (m *Model) hint(pairs ...string) []string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i] == "" {
			parts = append(parts, pairs[i+1])
			continue
		}
		if k := m.keymap().Key(pairs[i]); k != "" {
			parts = append(parts, k+" "+pairs[i+1])
		}
	}
	return parts
}

// whichKey is the footer while a key sequence is pending: a line with the keys typed so far, then what may follow
// them in as many columns as fit the width, as many lines as it takes.
func (m *Model) whichKey() []string {
	km := m.keymap()
	next := km.Continuations(m.pending)
	head := " " + sKey.Render(km.Display(m.pending)) + sDim.Render(" →")
	if hw, cw := lipgloss.Width(head), len("esc cancel")+1; hw+cw+2 <= m.width {
		head += strings.Repeat(" ", m.width-hw-cw) + sDim.Render("esc cancel")
	}
	kw, cell := 0, 0
	for _, n := range next {
		kw = max(kw, lipgloss.Width(n.Key))
	}
	for _, n := range next {
		cell = max(cell, kw+1+lipgloss.Width(n.Label))
	}
	const indent, gutter = 3, 3
	cell = min(cell, max(m.width-indent-1, 1))
	cols := max((m.width-indent+gutter)/(cell+gutter), 1)
	rows := (len(next) + cols - 1) / cols
	lines := []string{head}
	for r := 0; r < rows; r++ {
		var b strings.Builder
		b.WriteString(strings.Repeat(" ", indent))
		for c := 0; c < cols; c++ { // column-major, so the sorted keys read down each column
			i := c*rows + r
			if i >= len(next) {
				break
			}
			n := next[i]
			if c > 0 {
				b.WriteString(strings.Repeat(" ", gutter))
			}
			label := ansi.Truncate(n.Label, cell-kw-1, "…")
			b.WriteString(sKey.Render(n.Key) + strings.Repeat(" ", kw-lipgloss.Width(n.Key)+1) + sText.Render(label))
			if c < cols-1 && i+rows < len(next) {
				b.WriteString(strings.Repeat(" ", cell-kw-1-lipgloss.Width(label)))
			}
		}
		lines = append(lines, b.String())
	}
	return lines
}

// helpRow renders a help row, the key padded to kw cells, wrapping a text longer than the screen onto continuation
// lines indented under the text.
func (m *Model) helpRow(key, text string, kw int) string {
	indent := 2 + kw
	lines := strings.Split(ansi.Wrap(text, max(m.width-indent, 10), ""), "\n")
	var b strings.Builder
	b.WriteString("  " + sKey.Render(fmt.Sprintf("%-*s", kw, key)) + sText.Render(lines[0]) + "\n")
	for _, l := range lines[1:] {
		b.WriteString(strings.Repeat(" ", indent) + sText.Render(l) + "\n")
	}
	return b.String()
}

// dimRow renders a dim label / text help row, wrapping the text under itself when it is longer than the screen.
func (m *Model) dimRow(label, text string) string {
	const indent = 18
	lines := strings.Split(ansi.Wrap(text, max(m.width-indent, 10), ""), "\n")
	var b strings.Builder
	b.WriteString(sDim.Render(fmt.Sprintf("  %-*s", indent-2, label)+lines[0]) + "\n")
	for _, l := range lines[1:] {
		b.WriteString(sDim.Render(strings.Repeat(" ", indent)+l) + "\n")
	}
	return b.String()
}

// helpKeys renders the keys bound to the built-in commands names, " / " between commands and ", " between the keys
// of one command; "-" for an unbound command.
func (m *Model) helpKeys(names ...string) string {
	km := m.keymap()
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = strings.Join(km.Keys(n), ", ")
		if parts[i] == "" {
			parts[i] = "-"
		}
	}
	return strings.Join(parts, " / ")
}

func (m *Model) helpLines() []string {
	km := m.keymap()
	rows := []struct {
		cmds []string // built-in commands whose keys the row shows; none: key holds them
		key  string
		text string
	}{
		{cmds: []string{"down", "up"}, text: "move down / up"},
		{cmds: []string{"top", "bottom"}, text: "top / bottom"},
		{cmds: []string{"half_down", "half_up"}, text: "half page down / up"},
		{cmds: []string{"prev_view", "next_view"}, text: "previous / next view"},
		{key: "1-9", text: "jump to a configured view (queue_view / sessions_view reach the queue and sessions tabs)"},
		{cmds: []string{"queue_view"}, text: "queue tab: starts waiting for a free session"},
		{key: "s", text: "in the queue tab: start the entry (marked ones) now, past the limit"},
		{key: "x", text: "in the queue tab: drop the entry (marked ones) without starting it"},
		{cmds: []string{"mark"}, text: "mark item (and move down)"},
		{cmds: []string{"mark_all"}, text: "mark / unmark all"},
		{cmds: []string{"clear"}, text: "clear marks and filter"},
		{cmds: []string{"search"}, text: "search items in view (enter keeps, esc clears)"},
		{cmds: []string{"edit_filter"}, text: "edit this view's filter expression (saved outside the config)"},
		{cmds: []string{"jump"}, text: "jump into the item's newest session"},
		{cmds: []string{"close_sessions"}, text: "close sessions of marked items / cursor item (after confirming); also drops their queued starts. In the queue tab: drop the entry only"},
		{cmds: []string{"interrupt_sessions"}, text: "interrupt the running commands of marked items / cursor item; keeps output (again: SIGKILL)"},
		{cmds: []string{"item_shell"}, text: "shell for the cursor item: jump into it (started, or restarted if finished)"},
		{cmds: []string{"jump_pair"}, text: "jump to the cursor item's pair: a ticket's PR, a PR's ticket"},
		{cmds: []string{"resume_claude"}, text: "resume the cursor item's newest finished Claude session (actions with resume)"},
		{cmds: []string{"item_history"}, text: "item history"},
		{cmds: []string{"item_note"}, text: "edit the item's note in $EDITOR (save empty to delete)"},
		{cmds: []string{"toggle_unread"}, text: "mark item(s) unread; when all of them are unread: read"},
		{cmds: []string{"snooze"}, text: "snooze item(s): 2h, 3d, mon, 2026-11-03, empty = until it changes; on a snoozed one: unsnooze"},
		{cmds: []string{"next_asking"}, text: "jump into the next session that is asking or waiting"},
		{cmds: []string{"agent_view"}, text: "agent view of the item's newest Claude session: agents, tools, context (esc / q / A back)"},
		{cmds: []string{"sessions_view"}, text: "sessions tab (last): every session, also of items no longer listed (jump, agent view, close / interrupt marked or cursor, mark, search, details pane; item keys do nothing)"},
		{cmds: []string{"toggle_details"}, text: "toggle the details pane"},
		{cmds: []string{"details_down", "details_up"}, text: "scroll the details pane's fields a page down / up (the scroll stays as the cursor moves)"},
		{cmds: []string{"open_url"}, text: "open item in browser"},
		{cmds: []string{"copy_id"}, text: "copy the ID of the cursor item / marked items to the clipboard"},
		{cmds: []string{"copy_url"}, text: "copy the URL of the cursor item / marked items to the clipboard"},
		{cmds: []string{"refresh", "reload_config"}, text: "refresh data / reload config"},
		{cmds: []string{"help"}, text: "this help"},
		{cmds: []string{"quit"}, text: "quit after confirming (sessions keep running)"},
	}
	var b strings.Builder
	b.WriteString(sTitle.Render(" "+app.Name+" — keys") + sDim.Render(fmt.Sprintf("  (leader: %s)", keys.Display([]string{km.Leader}, ""))) + "\n\n")
	for _, r := range rows {
		key := r.key
		if len(r.cmds) > 0 {
			key = m.helpKeys(r.cmds...)
		}
		b.WriteString(m.helpRow(key, r.text, 18))
	}
	// user bindings: actions whose when matches the cursor item (all of them when the list is empty), and built-ins
	// bound to other keys
	var user []*keys.Binding
	for _, kb := range km.Bindings() {
		if !kb.User {
			continue
		}
		if its := m.items(); kb.Action && m.cursor < len(its) {
			if match, _, _ := matchWhen(m.cfg.Action[kb.Target], its[m.cursor:m.cursor+1]); len(match) == 0 {
				continue
			}
		}
		user = append(user, kb)
	}
	if len(user) > 0 {
		b.WriteString("\n" + sTitle.Render(" your keys") + sDim.Render("  (actions run on marked items, or the cursor item)") + "\n\n")
		for _, kb := range user {
			note := sDim.Render("[built-in]")
			if kb.Action {
				act := m.cfg.Action[kb.Target]
				kind := "session"
				if act.Type == "run" {
					kind = "run"
				}
				note = sDim.Render(fmt.Sprintf("[%s] ", kind)) + sDim.Render(ansi.Truncate(act.Run, m.width-40, "…"))
			}
			if km.Unreachable(kb) {
				note = sErr.Render("never fires: longer bindings start with these keys")
			}
			b.WriteString("  " + sKey.Render(fmt.Sprintf("%-18s", km.Display(kb.Seq))) + sText.Render(fmt.Sprintf("%-18s", kb.Target)) + note + "\n")
		}
	}
	b.WriteString("\n" + sTitle.Render(" commands") + "\n\n")
	for _, c := range [][2]string{
		{":view <name>", "switch view"},
		{":filter [expr|reset|save]", "set / reset this view's filter / save it into the config"},
		{":newview <name> <expr>", "create a view (same provider as the current one)"},
		{":delview <name>", "delete a view created with :newview"},
		{":note [text]", "set the item's note to a line of text / clear it"},
		{":snooze [when]", "snooze marked items / cursor item until when (empty: until it changes)"},
		{":snoozed", "show / hide snoozed items (dimmed, marked z)"},
		{":run <action>", "run an action by name"},
		{":auto [on|off]", "pause / resume the views' on_enter actions (show their state)"},
		{":resume", "resume the cursor item's newest finished Claude session (same as gr)"},
		{":sessions", "switch to the sessions tab (same as S)"},
		{":prune [failed]", "kill every finished session (only failed ones)"},
		{":changelog", "release notes of the newest versions (shown once after an upgrade)"},
		{":refresh  :reload  :edit  :config  :quit", ""},
	} {
		b.WriteString(m.helpRow(c[0], c[1], 26))
	}
	names := make([]string, len(keys.Builtins))
	for i, bi := range keys.Builtins {
		names[i] = bi.Name
	}
	b.WriteString("\n" + m.dimRow("built-in names", "[keymap] binds keys to these, \"<leader>d\" = \"item_note\": "+strings.Join(names, " ")))
	b.WriteString(m.dimRow("global config", config.Path()))
	if pp := config.ProjectPath(); pp != "" {
		b.WriteString(m.dimRow("project config", pp))
	} else {
		b.WriteString(m.dimRow("project config", "none (create "+config.ProjectFile+" in the project, :edit project)"))
	}
	b.WriteString(m.dimRow("state", app.StateDir()+"  (history, views, notes, snoozes, sessions)"))
	b.WriteString(m.fieldsHelp())
	return strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
}

// scrollH is the height of the scrolling part of the help screens: all but the footer line.
func (m *Model) scrollH() int { return max(m.height-1, 3) }

// scrollLines are the lines of the help screen, built for the width left of the scrollbar when they
// overflow the screen (bar reports it) and for the full width when they fit.
func (m *Model) scrollLines(gen func() []string) (lines []string, bar bool) {
	lines = gen()
	if len(lines) <= m.scrollH() {
		return lines, false
	}
	m.width--
	defer func() { m.width++ }()
	return gen(), true
}

// scrollView renders the lines gen builds as a full screen scrolled by helpOff (the help screens), with
// a scrollbar in the last column while they overflow.
func (m *Model) scrollView(gen func() []string) string {
	lines, bar := m.scrollLines(gen)
	h := m.scrollH()
	if max := len(lines) - h; m.helpOff > max {
		m.helpOff = max
	}
	if m.helpOff < 0 {
		m.helpOff = 0
	}
	end := m.helpOff + h
	if end > len(lines) {
		end = len(lines)
	}
	out := lines[m.helpOff:end]
	for len(out) < h {
		out = append(out, "")
	}
	pos := ""
	body := strings.Join(out, "\n") + "\n"
	if bar {
		pos = fmt.Sprintf("  %d–%d of %d", m.helpOff+1, end, len(lines))
		m.width--
		body = m.withScrollbar(out, m.helpOff, len(lines))
		m.width++
	}
	return body + sDim.Render(" j/k scroll · ctrl-d/u page · g/G top/bottom · q close"+pos)
}

func (m *Model) keyHelp(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := m.height / 2
	switch k.String() {
	case "q", "esc", "?", "ctrl+c":
		m.mode = modeNormal
	case "j", "down", "enter":
		m.helpOff++
	case "k", "up":
		m.helpOff--
	case "ctrl+d", "pgdown", " ":
		m.helpOff += page
	case "ctrl+u", "pgup":
		m.helpOff -= page
	case "g", "home":
		m.helpOff = 0
	case "G", "end":
		m.helpOff = 1 << 20 // clamped in scrollView
	}
	return m, nil
}
