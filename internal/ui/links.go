package ui

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/chriha/lanes/internal/item"
)

// linkEnt is an item and the provider that listed it.
type linkEnt struct {
	prov string
	it   item.Item
}

// links pairs PRs with the tickets they close, across providers: a PR (an item with a closes field, a list of
// ticket ids) and a ticket (an item of another provider whose id is in it).
type links struct {
	prFor    map[linkKey]linkEnt // ticket (its provider and id) -> the highest-numbered PR of another provider closing it
	issueFor map[linkKey]linkEnt // PR -> the first ticket it closes that some provider lists
}

type linkKey struct{ prov, id string }

// buildLinks indexes the pairs among data (items per provider). A PR is paired only with a ticket of another provider.
func buildLinks(data map[string][]item.Item) links {
	l := links{prFor: map[linkKey]linkEnt{}, issueFor: map[linkKey]linkEnt{}}
	tickets := map[string][]linkEnt{} // id -> the items without closes that carry it
	var prs []linkEnt
	for _, prov := range slices.Sorted(maps.Keys(data)) { // sorted: the same pairs on every rebuild
		for _, it := range data[prov] {
			if _, ok := it.Fields["closes"]; ok {
				prs = append(prs, linkEnt{prov, it})
			} else {
				tickets[it.ID] = append(tickets[it.ID], linkEnt{prov, it})
			}
		}
	}
	for _, pr := range prs {
		first := true
		for _, id := range closesOf(pr.it) {
			for _, t := range tickets[id] {
				if t.prov == pr.prov {
					continue
				}
				if first {
					l.issueFor[linkKey{pr.prov, pr.it.ID}] = t
					first = false
				}
				k := linkKey{t.prov, id}
				if cur, ok := l.prFor[k]; !ok || idNum(pr.it.ID) > idNum(cur.it.ID) || (idNum(pr.it.ID) == idNum(cur.it.ID) && pr.prov < cur.prov) {
					l.prFor[k] = pr
				}
			}
		}
	}
	return l
}

// closesOf is the item's closes field, which is a []string when fetched and a []any when read from the cache.
func closesOf(it item.Item) []string {
	switch v := it.Fields["closes"].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, a := range v {
			if s, ok := a.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// idNum is the number in an id such as "#182" or "!7"; 0 when it has none.
func idNum(id string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(id, "#!"))
	return n
}

// with returns the item of provider prov with its pair in a copy of its fields: pr on a ticket, issue on a PR
// (see pairFields). A provider field of the same name wins, as with note; an item without a pair is returned as is.
func (l links) with(prov string, it item.Item) item.Item {
	var key string
	var e linkEnt
	var ok bool
	if _, isPR := it.Fields["closes"]; isPR {
		key = "issue"
		e, ok = l.issueFor[linkKey{prov, it.ID}]
	} else {
		key = "pr"
		e, ok = l.prFor[linkKey{prov, it.ID}]
	}
	if !ok {
		return it
	}
	if _, set := it.Fields[key]; set {
		return it
	}
	f := make(map[string]any, len(it.Fields)+1)
	maps.Copy(f, it.Fields)
	f[key] = pairFields(e.it)
	it.Fields = f
	return it
}

// pairFields is what filters and templates see of the other item of a pair: its fields, plus id, title, url, draft.
func pairFields(it item.Item) map[string]any {
	f := make(map[string]any, len(it.Fields)+4)
	maps.Copy(f, it.Fields)
	f["id"], f["title"], f["url"], f["draft"] = it.ID, it.Title, it.URL, it.Draft
	return f
}

// pairBadges are the badges a ticket row shows for its PR: the "→ !182" marker (the PR's number with a ! sigil,
// not its # id, so it doesn't read as another ticket), draft and the CI state.
func pairBadges(pr map[string]any) []item.Badge {
	id, _ := pr["id"].(string)
	out := []item.Badge{{Text: "→ !" + strings.TrimLeft(id, "#!"), Kind: "info"}}
	if d, _ := pr["draft"].(bool); d {
		out = append(out, item.Badge{Text: "draft", Kind: "dim"})
	}
	switch ci, _ := pr["ci"].(string); ci {
	case "failed":
		out = append(out, item.Badge{Text: "✗ ci", Kind: "bad"})
	case "success":
		out = append(out, item.Badge{Text: "✓ ci", Kind: "ok"})
	case "running", "pending", "created", "preparing", "waiting_for_resource":
		out = append(out, item.Badge{Text: "◌ ci", Kind: "warn"})
	}
	return out
}

// pairText is what a PR row shows after the title for the ticket it closes ("#5"), "" without one.
func pairText(it item.Item) string {
	p, ok := it.Fields["issue"].(map[string]any)
	if !ok {
		return ""
	}
	id, _ := p["id"].(string)
	return id
}

// jumpToPair (gp) switches to the first view, in tab order, that lists the cursor item's pair and puts the cursor
// on it. Without a pair, or when no view lists it, it only sets a notice.
func (m *Model) jumpToPair() {
	v := m.views[m.cur]
	if v.builtin() || m.cursor >= len(v.items) {
		m.say(lvWarn, "no pair")
		return
	}
	it := v.items[m.cursor]
	k := linkKey{v.cfg.Provider, it.ID}
	e, ok := m.links.prFor[k]
	if _, isPR := it.Fields["closes"]; isPR {
		e, ok = m.links.issueFor[k]
	}
	if !ok {
		m.say(lvWarn, "no pair")
		return
	}
	for i, w := range m.views {
		if w.builtin() || w.cfg.Provider != e.prov {
			continue
		}
		for _, c := range w.items {
			if c.ID == e.it.ID {
				m.switchView(i)
				m.restoreCursor(e.it.ID)
				return
			}
		}
	}
	m.say(lvWarn, "pair "+e.it.ID+" is not listed in any view")
}
