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

## Install

```sh
cd kitty
make stage             # build everything + stage an FHS tree into dist/stage
sudo make install      # copy it to /usr/local (override: PREFIX=/usr)
```

`make stage` runs the full build (`setup.py linux-package`) and produces an
FHS tree in `dist/stage`: `bin/` (`mist`, `kitten`, `kitty-slangc`),
`lib/kitty/` (the app itself, terminfo, shaders, fonts) and `share/`
(desktop file, icons, man pages, HTML docs). `make install` copies that
tree to `$(PREFIX)` (default `/usr/local`); the launcher resolves
`../lib/kitty` relative to itself, so any prefix works. Unprivileged
installs work too: `make install PREFIX=$HOME/.local`.

The first stage also builds the docs automatically with the bundled sphinx
(the system `sphinx-build` inherits `PYTHONHOME` and fails to start when
its python version differs): if needed it downloads the build-dependencies
bundle, installs sphinx into the bundled python and builds the C extension
(`docs/conf.py` imports it) — the manual equivalents being `./dev.sh build`,
`./dev.sh deps --for-docs` and `./dev.sh docs`, which still work
standalone.

`make build` is a plain development build (= `./dev.sh build`, launcher at
`kitty/launcher/mist`).

### Runtime dependencies

The installed binaries need more than glibc at run time (these are the
libraries the app *runs* on, separate from the build toolchain):

- **Python 3.14** — the launcher links `libpython3.14.so.1.0` and runs on
  the system stdlib, so the system must provide Python 3.14 (Fedora 46
  does; other distros may not ship that version yet)
- **X11**: libX11, libXrandr, libXinerama, libXcursor, libX11-xcb,
  libxkbcommon, libxkbcommon-x11
- **Wayland**: libwayland-client, libwayland-cursor, libwayland-egl
- **OpenGL**: libGL / libEGL (Mesa)
- **Fonts**: fontconfig, freetype, harfbuzz
- **D-Bus**: libdbus-1

On any graphical desktop most of this is already installed — the Python
version is the one that usually isn't. Convenience installs:

```sh
# Fedora
sudo dnf install python3-libs libX11 libXrandr libXinerama libXcursor \
  libX11-xcb libxkbcommon libxkbcommon-x11 wayland mesa-libGL mesa-libEGL \
  fontconfig freetype harfbuzz dbus-libs

# Debian/Ubuntu (your release must ship the python3.14 packages)
sudo apt install libpython3.14 libx11-6 libxrandr2 libxinerama1 \
  libxcursor1 libx11-xcb1 libxkbcommon0 libxkbcommon-x11-0 \
  libwayland-client0 libwayland-cursor0 libwayland-egl1 libgl1 \
  libfontconfig1 libfreetype6 libharfbuzz0b libdbus-1-3

# Arch
sudo pacman -S python libx11 libxrandr libxinerama libxcursor libx11-xcb \
  libxkbcommon libxkbcommon-x11 wayland mesa fontconfig freetype harfbuzz dbus
```

`sudo make install` verifies the actual binaries with `ldd` before copying
(standalone: `make check-runtime-deps`) and refuses to install if a
required library is missing, so a package name that drifted for your
distro version still gets caught.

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

## SLOP WARNING - THIS PROJECT IS FULLY AI GENERATED

## License

GPLv3, like kitty. Mist is a fork of kitty by Kovid Goyal — see
[`kitty/LICENSE`](kitty/LICENSE) and the individual file headers.
