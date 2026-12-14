# tec-h

tec-h is a full-screen terminal client for Claude Code and Codex chats. It lists your projects and chats, and you read and answer them from the terminal. It runs on its own; if you use T3 Code, it also shows the chats of your T3 machines.

## Install

```sh
curl -fsSL https://github.com/ServiceWare20/tec-h/releases/latest/download/get-tec-h.sh | sh
```

The installer picks the build for your computer, checks it against the release's `checksums.txt`, installs `tec-h` into `~/.local/bin` (no sudo) and starts `tec-h setup`. If `~/.local/bin` is not on your PATH, it adds one line to your shell's startup file (`~/.zshrc`, `~/.bashrc`, fish's `config.fish`, or `~/.profile`).

Options: `--skip-setup` installs without starting setup, `--no-modify-path` leaves your startup files alone. With `curl ... | sh`, pass them as `sh -s -- --skip-setup`. `TEC_H_BIN_DIR=<folder>` installs somewhere else.

With Go 1.26 or newer you can build it instead:

```sh
go install github.com/ServiceWare20/tec-h@latest
tec-h setup
```

## What you need

- macOS or Linux, arm64 or x86_64.
- Claude Code or Codex, signed in with your own account. tec-h runs your own `claude` or `codex` login and never sees your password. Setup tells you how to install either one if it is missing.
- Optional: Ghostty or tmux, so chats open in splits, tabs or panes beside tec-h. T3 Code, if you want its machines and chats in tec-h too.

## Setup

`tec-h setup` checks this computer step by step and says how to fix each thing that is missing:

1. Whether T3 Code is here. Without it, tec-h runs standalone.
2. Your terminal, and whether Ghostty or tmux is there. With tmux it can add a line so `tec-h` always opens inside tmux; it asks first.
3. Claude Code and Codex: installed, and signed in. For each one that is missing or signed out, it prints the command that fixes it. It can also add a second account with its own sign-in.
4. With T3: your T3 accounts and your other machines, and which ones it cannot reach over ssh.
5. `tec-h serve`, the background process that runs chats without T3. It starts with your first chat.

`tec-h setup --check` only reports and changes nothing. Run either one again at any time, then run `tec-h` to start.

## Keys

`tec-h keys` prints every key and what it does. To change a key, edit `~/.config/tec-h/keys`.

## Update

`tec-h update` downloads the newest release, checks its checksum and replaces the binary.

## Feedback

Run `tec-h feedback` and paste its output into a GitHub issue. It holds the tec-h version, your system and terminal, and counts. It holds no machine names, paths or chat text.

## Files and uninstall

tec-h keeps its settings and keys in `~/.config/tec-h/` (or `$XDG_CONFIG_HOME/tec-h/`) and the rest in `~/.local/state/tec-h/`. If `$XDG_STATE_HOME` is set, the Guard, mode and Fallback logs, the watch list, `rules-seen/`, rule proposals and per-chat settings go to `$XDG_STATE_HOME/tec-h/` instead. The chat store, its socket and lock, and `serve.log` always stay in `~/.local/state/tec-h/`. With T3, it keeps the T3 sign-in in `~/.config/tec-h/t3-mcp.json` and may change T3's list of favorite models when you change it in tec-h's model picker.

To remove it:

```sh
tec-h signout        # only if you signed in to T3
rm ~/.local/bin/tec-h ~/.local/bin/t3c
rm -rf ~/.config/tec-h ~/.local/state/tec-h
```

If you set `$XDG_CONFIG_HOME` or `$XDG_STATE_HOME`, also remove `tec-h/` under each. Then delete the line the installer added to your shell's startup file (below `# added by get-tec-h.sh`), and the tmux line if setup added one.

## Unsigned builds

The macOS builds are not signed. The installer clears the quarantine flag for you. If macOS still says tec-h is from an unidentified developer, run `xattr -d com.apple.quarantine ~/.local/bin/tec-h`.

## License

MIT. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
