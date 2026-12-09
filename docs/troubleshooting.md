# Troubleshooting

Run `lanes doctor` first. Without starting the TUI or touching any tmux server, it checks `tmux` (in `PATH`,
≥ 3.2), `glab` and `glab auth status` (only when a `gitlab` provider is configured) and likewise `gh` and
`gh auth status` for `github` and `github-issues` (an `auto` provider counts as the forge its `origin` resolves to here; without an
`origin` it warns), that the global config and the project `.lanes.toml` each parse (one line per file, with its
path), that the merged config loads, that
every view filter compiles and every action template parses, and that the state and cache directories are
writable (it warns when their mode is not `0700`; fix with `chmod 700 <dir>`). When an action's `run` uses
`{{.settings}}` it also checks that `claude` is in `PATH`, and it always checks that the running `lanes` binary
still exists and is executable, since Claude hooks call it by that path (reinstall lanes if it moved). A `trust`
line names the trusted project root and whether it is "always trust" or trusted by hash. Over SSH inside tmux it
also reports the tmux `set-clipboard` and `allow-passthrough` options (see below). It prints one
`ok` / `warn` / `fail` line per check, naming the view or action, exits 1 on any fail, and puts the fix at the end of
a failing line in parentheses.

- **`glab: …` / `gh: …` error in the list** — run `glab auth status` / `gh auth status`; `lanes` needs a
  logged-in CLI. For a project that cannot be detected from the git remote, set `project` on the provider.
- **`auto: cannot detect the forge …`** — the directory has no `origin` remote; set `type = "github"` or
  `type = "gitlab"` on the provider (in a `.lanes.toml` for that project).
- **`tmux not found in PATH`** — install tmux (≥ 3.2).
- **A key does nothing** — a longer binding may start with it (binding `g` while `gg` exists), so lanes waits
  for the next key; open `?` and look at "your keys", such bindings are flagged. Built-in keys moved behind the
  leader (`space`): see [Keys](usage.md#keys).
- **An action reports `no field "x"; this item's identifier is …`** — the template uses a field the item does
  not have; check the name against `P`. **`map has no entry for key "x"`** means `{{.vars.x}}` is not defined:
  add it to the action's `vars`.
- **The list is empty** — the filter excludes everything, or its fields don't exist for that provider. Press
  `F` to look at the filter, or `:filter reset`.
- **`lanes connect` shows `Pane is dead`** — the lanes UI on the host fails at startup, usually its config; see
  [When the UI shows "Pane is dead"](remote.md#when-the-ui-shows-pane-is-dead).
- **Start fresh** — delete `~/.local/state/lanes` and `~/.cache/lanes` (and the config if you want the
  defaults back). Running sessions: `tmux -L lanes-<project> kill-server`.

## Running lanes on a server over SSH

When `SSH_CONNECTION` or `SSH_TTY` is set, lanes assumes the clipboard, browser and notifications that matter are on
the machine you sit at, and sends them there through your terminal:

- `y` / `Y` copy with an OSC 52 escape sequence; no clipboard tool (`xclip`, `wl-copy`, ...) is tried, since a tool
  on the server has no display to talk to.
- `o` cannot open a browser on the server, so it copies the URL the same way and say
  `no browser on this host: URL copied`. Only http(s) URLs are accepted, as locally.
- Notifications are written as OSC 777 and OSC 9 sequences instead of `notify-send` / `osascript`. Control
  characters and `;` are removed from the text first.

Your terminal has to support these sequences (most modern ones do; check its OSC 52 / notification settings).
Inside tmux on the server (`tmux new -A -s main`), tmux has to forward them. Add this to `~/.tmux.conf` on the
server and run `tmux source ~/.tmux.conf`:

```tmux
set -g set-clipboard on
set -g allow-passthrough on
```

`lanes doctor` run over SSH inside tmux warns with the exact line when one of the two is not set. Without SSH
nothing changes: the system clipboard, opener and notifier are used as before.
