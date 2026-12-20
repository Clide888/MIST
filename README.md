# Mist — My Incredibly shitty terminal

A Shitty fork of the [kitty terminal emulator](https://github.com/kovidgoyal/kitty)
(base version 0.51.1), focused on minimal terminal features, fluid adaptive rendering and
subtle motion design.

## Highlights

- **Fluid adaptive rendering** — while you resize the OS window the terminal
  grid is smoothly scaled to fit at all times: no jumps, no flicker
  (`fluid_resize`, `fluid_resize_smoothing`).
- **Typing animation** — freshly changed cells fade in with a subtle rise as
  output arrives; purely a rendering effect, never delays program output
  (`typing_animation`, `typing_animation_duration`,
  `typing_animation_intensity`).
- **Cursor effects** — an optional cursor trail with tunable decay, start
  threshold and color, plus a light "motion fade" ghost for cursor jumps
  (`cursor_trail*`, `cursor_motion_fade*`).
- **Process-aware effects exclusion** — suppress animated effects while
  full-screen TUIs (htop, btop, vim, …) own the foreground, per session
  (`excluded_processes`).
- **Trimmed-down window management** — the feature set is intentionally
  lean: no layouts system, no resize kitten, fewer moving parts.

## Building

```sh
cd kitty
./dev.sh build          # runs `go run bypy/devenv.go build`
# → produces kitty/launcher/mist
```

Requirements: Python ≥ 3.12, Go ≥ 1.27 (plus the usual C toolchain and
GLFW/OpenGL development files).

## Packaging

Pack the build output into a native Linux package:

```sh
cd kitty
./dev.sh package debian   # → dist/mist_<version>_<arch>.deb
./dev.sh package fedora   # → dist/mist-<version>-*.rpm
./dev.sh package arch     # → dist/mist-<version>-1-<arch>.pkg.tar.zst
```

Each subcommand stages the build output (`setup.py linux-package`) and runs
the distro's native packager, so the corresponding tool must be installed:
`dpkg-deb` (Debian/Ubuntu), `rpmbuild` (Fedora: `dnf install rpm-build`), or
`makepkg` (Arch: `pacman -S base-devel`, run as a non-root user). `--as` is
accepted as an alias (`./dev.sh --as debian`). Packages depend only on the
C library and conflict with `kitty` (both ship a `kitten` binary).

Packages ship the man pages and HTML docs. The first packaging run builds
them automatically with the bundled sphinx (not the system one, whose
interpreter would inherit `PYTHONHOME` and fail to start): if needed it
downloads the build-dependencies bundle, installs sphinx into the bundled
python, builds the C extension (`docs/conf.py` imports it) and runs
`make docs` — the manual equivalent being `./dev.sh build`,
`./dev.sh deps --for-docs` and `./dev.sh docs`.

## Configuration

Mist keeps its own configuration namespace, fully separate from kitty:

| What | Where |
|------|-------|
| Config directory | `~/.config/mist/` (override: `MIST_CONFIG_DIRECTORY`) |
| Config file | `~/.config/mist/mist.conf` |
| Main binary | `kitty/launcher/mist` (after building) |

```sh
mist              # run it
mist --help       # all options
```

Reload the config at runtime with `ctrl+shift+f5` (or set
`auto_reload_config`).

## Identity

Applications inside Mist see it as `mist`, not kitty:

- `TERM=xterm-mist` (bundled terminfo entry, also exported via `TERMINFO`)
- `TERM_PROGRAM=mist`
- Environment variables are namespaced `MIST_*` (e.g. `MIST_WINDOW_ID`,
  `MIST_LISTEN_ON`, `MIST_SHELL_INTEGRATION`, `MIST_CONFIG_DIRECTORY`, …)
- Window manager class / Wayland app-id: `mist`

## Documentation

See **[MIST.md](MIST.md)** for the full feature reference, every custom
option with defaults and examples, and known limitations.

Upstream kitty documentation lives in [`kitty/docs/`](kitty/docs/) and still
refers to kitty — it documents the inherited base functionality.

## License

GPLv3, like kitty. Mist is a fork of kitty by Kovid Goyal — see
[`kitty/LICENSE`](kitty/LICENSE) and the individual file headers.
