# Driving a server's lanes from your laptop

`lanes connect <host> [dir]` attaches your terminal to a lanes running on a server. The sessions, the providers and the
queue live on the server and keep running when you disconnect; the screen, the clipboard, the browser and the
notifications are yours. Plain `lanes` is unchanged: this is an opt-in mode.

You need lanes installed on both machines, with the same major and minor release, and `ssh <host>` working without a
password prompt. See [Setting up the host](#setting-up-the-host).

## Setting up the host

On the server:

1. **Install lanes and tmux** (≥ 3.2), as in [Install](../README.md#install). Use the same major and minor release
   as on the laptop.
2. **Put lanes on the `PATH` of a non-interactive ssh command.** `connect` runs `ssh <host> 'lanes version'` without
   an interactive shell, so a `PATH` set only for interactive shells (for example after the
   `case $- in *i*) ;; *) return;; esac` early return in `.bashrc`) does not count. That is common for
   `~/.local/bin`, `~/go/bin` and `/home/linuxbrew/.linuxbrew/bin`. Check from the laptop:

   ```sh
   ssh devbox 'lanes version'
   ```

   If it reports `command not found`, add the directory to `PATH` before that early return in `.bashrc`, or in
   `~/.zshenv` for zsh.
3. **Allow unix-socket forwarding in sshd.** `connect` forwards a socket with `-R` (and
   `StreamLocalBindUnlink=yes`). The sshd default, `AllowStreamLocalForwarding yes`, allows it. A hardened
   `sshd_config` with `AllowStreamLocalForwarding no` or `DisableForwarding yes` does not: the UI still runs, but
   copy, open and notifications fall back to the [OSC sequences](troubleshooting.md#running-lanes-on-a-server-over-ssh)
   and the header shows `⇄ <host> ✗`.
4. **Configure lanes and the providers there.** The UI is the host's lanes, so it reads the host's config
   (`~/.config/lanes/config.toml`, the project's `.lanes.toml`) and uses the host's logins: `glab` / `gh`, `claude` and whatever
   your actions run.

On the laptop, set up key-based ssh to the host with no password or passphrase prompt (an ssh agent is fine).

Then check both ends: `lanes doctor <host>` on the laptop checks ssh and the remote version, and `lanes doctor` on
the host checks tmux and the rest.

## Connecting

```sh
lanes connect devbox            # the host's login directory
lanes connect devbox ~/work/app # a project directory on the host
```

`<host>` is anything `ssh` takes: `[user@]host` or a name from your ssh config. `connect` then:

1. runs `lanes version` on the host and stops unless it is the same major.minor release as the local one
   (`lanes update` on the host fixes that);
2. starts a listener for the effects (below) on a private local unix socket;
3. runs `ssh -t` with the host's effects socket forwarded to that listener, and creates or reattaches the tmux session
   `ui-<hash of dir>` on the host, in the private tmux server lanes keeps for the project (`tmux -L lanes-<project>`),
   running the normal lanes UI.

Detach (`ctrl-b d`) or quit lanes and you are back in your laptop shell.

## Disconnecting and resuming

The UI lives in that tmux session on the host, so closing the terminal, a dropped connection or a sleeping laptop
leaves lanes and all its sessions running: the queue and `on_enter` actions carry on. Run `lanes connect <host> [dir]`
again to resume the same UI. The forwarded socket is replaced on every connect, so a stale one from an ungraceful
disconnect does not get in the way.

Jumping into a session (`enter`, `<leader>is`, `<leader>sn`) opens it in a popup, as plain lanes does inside tmux. `ctrl-b d` closes
only the popup and returns you to the lanes UI; the connection stays up. Detaching from the lanes UI itself
disconnects.

## What happens on the laptop

The remote lanes sends these requests back through the forwarded socket and your laptop carries them out:

| Effect | Where it happens |
|--------|------------------|
| `y` / `Y` copy | the laptop clipboard |
| `o` / `u` open | the laptop browser; only http(s) URLs, checked on the host and again on the laptop |
| notifications | the laptop's notifier |
| ping | answered at once; the round trip is shown in the header |

The messages are JSON lines of the four kinds `copy`, `open`, `notify` and `ping`; the laptop accepts nothing else.
The socket directory is private to your user (0700). Every request has a short timeout, so a dead connection never
blocks the UI.

When the socket is missing or does not answer (plain `lanes` on the host, or the laptop gone), each effect falls
back to what lanes does without `connect`, including the OSC sequences described in
[Running lanes on a server over SSH](troubleshooting.md#running-lanes-on-a-server-over-ssh).

## Latency in the header

A connected lanes pings the laptop every 5 seconds (every 10 while the terminal is unfocused) and shows the round trip
in the header:

```
⇄ devbox 38ms
```

The reading is coloured: normal below 150 ms, warning from 150 ms, bad from 400 ms. `⇄ devbox ✗` means the socket
stopped answering. Plain `lanes` shows nothing.

## Colours

`connect` detects the background of your laptop terminal and `COLORTERM` and passes them to the remote lanes, which
uses them instead of querying the terminal through two layers of tmux.

## Checking the setup

```sh
lanes doctor devbox
```

adds checks for the host to the usual ones: that `ssh` reaches it without a prompt, and the lanes version it runs.

## When the UI shows "Pane is dead"

The UI on the host started and exited at once, most often because of a config it cannot load (a broken global
config or `.lanes.toml`, or a provider that fails at startup). The host's tmux server keeps finished panes, so you
see `Pane is dead` instead of the error, and deleting the session does not help: the next `connect` creates it again
and it dies the same way.

See the error by starting the UI on the host without tmux, or by checking the config there:

```sh
ssh -t devbox 'cd ~/work/proj && LANES_REMOTE_HOST=devbox lanes'
ssh devbox 'cd ~/work/proj && lanes doctor'
```

Fix the cause, then kill the dead session, since `connect` reattaches to it rather than starting a new UI:

```sh
ssh devbox 'tmux -L lanes-<project> kill-session -t ui-<hash>'   # names: tmux -L lanes-<project> ls
```

## Limits

- One host per `connect`.
- Only the effects and the header latency are carried back; the rest of the UI is the host's normal lanes, so its
  config and provider logins are the host's.
