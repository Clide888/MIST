# Mist — My Incredibly shitty terminal

Mist is a streamlined fork of [kitty 0.51.1](https://github.com/kovidgoyal/kitty)
focused on three things: **fluid adaptive rendering**, **subtle motion
design** (typing and cursor animations), and a **lean, single-terminal
window model** — plus a hard separation from kitty's identity and
configuration.

This document is the feature and configuration reference for Mist.
Upstream kitty documentation (in [`kitty/docs/`](kitty/docs/)) still
describes the inherited base functionality under kitty's own names.

---

## 1. Quick start

```sh
cd kitty
./dev.sh build            # → kitty/launcher/mist
./kitty/launcher/mist     # run it
```

Install it onto the system (see README “Install”):

```sh
make stage             # build + stage an FHS tree into kitty/dist/stage
sudo make install      # → /usr/local (override: PREFIX=/usr)
```

The first stage builds the docs automatically with the bundled sphinx and,
on an unbuilt tree, downloads the dependency bundle first — the manual
equivalents (`./dev.sh build`, `./dev.sh deps --for-docs`,
`./dev.sh docs`) still work standalone.

Runtime libraries (Python 3.14, X11/Wayland, OpenGL, fonts, D-Bus) are
verified with `ldd` at install time — `make check-runtime-deps` runs the
same check alone; per-distro install commands are in README “Install →
Runtime dependencies”.

Create your config:

```sh
mkdir -p ~/.config/mist
touch ~/.config/mist/mist.conf
```

Reload at any time with `ctrl+shift+f5` (or set `auto_reload_config yes`
to pick up changes within 0.1 s).

---

## 2. Identity: how apps see Mist

| Signal | Value |
|--------|-------|
| `TERM` | `xterm-mist` (bundled terminfo entry, exported via `TERMINFO`) |
| `TERM_PROGRAM` | `mist` |
| `COLORTERM` | `truecolor` (as upstream) |
| WM class / Wayland app-id / default window title | `mist` |
| Binary name | `mist` (helper binaries keep the names `kitten`, `kitty-slangc`, `edit-in-kitty`, `clone-in-kitty`) |
| Config namespace | `~/.config/mist/mist.conf` |

All environment variables that reach child processes or coordinate
cross-process features are namespaced `MIST_*` instead of `KITTY_*`, for
example:

```
MIST_WINDOW_ID   MIST_PID        MIST_LISTEN_ON   MIST_PUBLIC_KEY
MIST_INSTALLATION_DIR            MIST_IS_CLONE_LAUNCH
MIST_SHELL_INTEGRATION           MIST_SHELL_ACTIVE_WINDOW_ID / _TAB_ID
MIST_CONFIG_DIRECTORY            MIST_CACHE_DIRECTORY
MIST_RC_PASSWORD                 MIST_DISABLE_WAYLAND
MIST_SI_RUN_COMMAND_AT_STARTUP   MIST_STDIO_FORWARDED
```

Shell-integration handshake variables (`MIST_BASH_*`, `MIST_ORIG_ZDOTDIR`,
`MIST_FISH_XDG_DATA_DIR`, …), ssh-kitten variables (`MIST_REMOTE`,
`MIST_SSH_*`, `MIST_LOGIN_*`) and launch-clone variables (`MIST_CLONE_*`)
follow the same rule. Build-system, test-internal and macOS-specific
variables keep their original names.

Internal wire protocols (the `@mist-*` DCS family, the `mist-unserialize-data=`
argv flag, the remote-control socket) are renamed consistently on both
sides.

---

## 3. Configuration

| What | Where |
|------|-------|
| Config directory | `~/.config/mist/` |
| Main config file | `~/.config/mist/mist.conf` |
| Override directory | env `MIST_CONFIG_DIRECTORY=/path` |
| Bypass config files | `mist --config NONE` |
| Reload | `ctrl+shift+f5`, `auto_reload_config`, or `load_config_file` |

There is **no fallback to kitty's config**: `~/.config/kitty/kitty.conf`
is never read. Auxiliary files that Mist loads implicitly from its config
directory (automatic color themes, `open-actions.conf`, …) live in
`~/.config/mist/` as well.

Example `mist.conf`:

```conf
[adaptive_scaling]
enabled yes
reference_width 1200
minimum_scale 0.65
maximum_scale 1.0
transition_duration 150

# Fluid adaptive rendering
fluid_resize yes
fluid_resize_smoothing 100

# Typing animation
typing_animation yes
typing_animation_duration 120
typing_animation_intensity 1

# Cursor effects
cursor_trail 80
cursor_trail_decay 0.1 0.4
cursor_trail_start_threshold 2 prompt
cursor_trail_color none
cursor_motion_fade yes
cursor_motion_fade_duration 150

# Suppress effects while these foreground processes run
excluded_processes htop btop vim nvim
```

---

## 4. Features and options

All options below are defined in the **Adaptive scaling**, **Mist
Animations** and **Mist Effects** groups; every option also appears in
`mist --help` with its full description.

### 4.1 Width-adaptive scaling

When the window is narrower than `reference_width`, the entire interface
is rendered at a uniformly reduced scale:

```
scale = clamp(window_width / reference_width, minimum_scale, maximum_scale)
```

Width is the **only** input — height never affects the scale — and the
scale never exceeds 100% unless `maximum_scale` is raised above `1.0`.
The scale is applied in the render layer as a single proportional
transform of the whole picture: terminal glyphs, cursor and its trail,
padding, borders and rounded corners, shadows, background, blur and
transparency, motion trails and every other visual element shrink
together, keeping their original proportions. Nothing is stretched and
nothing is rearranged: the logical grid keeps its column count (at the
default settings a window of any width inside the clamp range lays out
as if it were `reference_width` wide), so the PTY size only changes when
the grid genuinely changes, at the usual debounce point — never once per
animation frame. Widening the window restores the normal size smoothly
(`transition_duration` controls the smoothing time constant).

Glyphs keep their stroke weight at every scale: they are rasterized once
at the normal font size, and when the picture is drawn smaller the
renderer averages the source pixels each destination pixel covers
instead of point-sampling them, so text gets smaller without getting
thinner. Nothing is stretched and the font is not emboldened.

Mouse coordinates are inverse-transformed so cell selection, clicking,
the scrollbar and drag targets stay accurate; keyboard input is
unaffected; IME candidate windows follow the scaled cursor. With
`enabled no` the feature is off entirely and only fluid live-resize
behavior (§4.2) applies.

| Option | Type | Default | Meaning |
|--------|------|---------|---------|
| `enabled` | bool | `yes` | Master switch (`no` = interface always renders at normal size) |
| `reference_width` | int (px) | `1200` | Window width at which the scale is exactly 100% |
| `minimum_scale` | float | `0.65` | Lower clamp for the scale factor |
| `maximum_scale` | float | `1.0` | Upper clamp (raise above `1.0` to allow upscaling) |
| `transition_duration` | int (ms) | `150` | Exponential smoothing time constant for scale changes |

### 4.2 Fluid adaptive rendering

While the OS window is being resized, the terminal grid (rows × columns)
is rendered smoothly scaled to fit the window at all times — content
never jumps or flickers mid-resize. The real grid is still reflowed and
the program still gets `SIGWINCH` at the usual debounce point
(`resize_debounce_time`), so terminal correctness is unaffected.

| Option | Type | Default | Meaning |
|--------|------|---------|---------|
| `fluid_resize` | bool | `yes` | Enable fluid scaling during resize (`no` = classic stale-grid behavior) |
| `fluid_resize_smoothing` | float (ms) | `100` | Time constant of the exponential smoothing; smaller = tighter tracking, larger = heavier/smoothier |

Effects-exclusion interaction: while an excluded foreground process owns
the session, fluid smoothing snaps instantly instead of interpolating.

### 4.3 Typing animation

Freshly changed cells fade in (with a subtle rise) when new output
arrives. Purely a rendering effect — output and program state are never
delayed; cell geometry, selection and cursor rendering are unaffected.
The cell under the cursor is always drawn at full strength.

| Option | Type | Default | Meaning |
|--------|------|---------|---------|
| `typing_animation` | bool | `yes` | Master switch (`no` = zero cost) |
| `typing_animation_duration` | float (ms) | `120` | Per-cell fade-in time |
| `typing_animation_intensity` | float 0–1 | `1` | `0` = pure fade, `1` = cells start one line below and rise into place (values > 1 clamped) |

### 4.4 Cursor trail & motion fade

| Option | Type | Default | Meaning |
|--------|------|---------|---------|
| `cursor_trail` | int (ms) | `0` | `0` = off; > 0 = trail follows cursors that **stayed put** longer than this many ms (avoids trails during busy UI updates) |
| `cursor_trail_decay` | two floats (s) | `0.1 0.4` | Fastest and slowest decay times; smaller = faster fade |
| `cursor_trail_start_threshold` | `X [Y] [prompt]` | `2` | Minimum cursor movement in cells before a trail starts; append `prompt` to trail only at shell prompts (requires shell integration) |
| `cursor_trail_color` | color/`none` | `none` | `none` = cursor background color |
| `cursor_motion_fade` | bool | `yes` | Short fading ghost of the previous cursor position on jumps (trail options take precedence when the trail is enabled) |
| `cursor_motion_fade_duration` | float (ms) | `150` | Ghost decay when the trail is off |

Trail *styles* are shader presets, enabled via `custom_shaders`:

```conf
custom_shaders cursor-trail-motion-blaze   # see kitty/kitty/shaders/custom/
```

Available trail/animation presets include `cursor-trail-default`,
`cursor-trail-blaze`, `cursor-trail-lightning`,
`cursor-trail-motion-blur`, `cursor-trail-railgun`,
`cursor-trail-torpedo`, `cursor-trail-pixiedust`, plus scene effects
(`bloom`, `crt`, `fireworks`, `focus-highlight`,
`inside-the-matrix`, `northern-lights`, `pond-ripple`, `screen-shake`,
`spotlight`, `tab-change`, …).

### 4.5 Process-aware visual effects exclusion

| Option | Type | Default | Meaning |
|--------|------|---------|---------|
| `excluded_processes` | list of process names | *(empty)* | While a listed process is the **foreground process of a session**, animated effects are suppressed **in that session only** |

Suppressed effects: typing animation, cursor trail, cursor motion fade
and fluid-resize smoothing. Text rendering, resizing and program output
are never affected.

Matching rules:

- Names are `argv[0]` basenames, **case-sensitive exact matches**
  (`htop`, `vim`), or full paths (`/usr/bin/vim`).
- Separate names by spaces and/or commas; quote names containing spaces:
  `excluded_processes htop btop "my app"`.
- Empty (default) = feature off, nothing is scanned.
- Detection reuses the terminal's own PTY (foreground process group),
  is cached, refreshed on focus changes and at most once per second
  (batched). It is strictly read-only — it never affects process
  execution or terminal I/O.

Example:

```conf
excluded_processes htop btop vim nvim less
```

### 4.6 Window model (deliberately lean)

Mist is a **single terminal per application window**:

- Tabs and layouts are gone: launching "into a tab" opens a new
  application window, the tab bar is permanently hidden, and 45 default
  keybindings for removed actions were deleted.
- Removed remote-control commands: `close_tab`, `detach_tab`,
  `focus_tab`, `goto_layout`, `last_used_layout`, `new_window`,
  `resize_window`, `resize_window_edge`, `select_window`,
  `set_enabled_layouts`, `set_tab_color`, `set_tab_title`,
  `detach_window`.
- The `resize_window` kitten was removed.

Everything else (splits-free single view, overlays, quick access,
remote control, shell integration, clipboard, hints, ssh kitten, …)
works as in upstream kitty, under Mist's names.

---

## 5. Shell integration & remote control

- Shell integration (bash/zsh/fish) auto-activates using the `MIST_*`
  handshake variables; scripts ship in `kitty/shell-integration/`.
  The zsh completion file is registered as `_mist` for the `mist`
  command (plus the unchanged `clone-in-kitty` / `kitten` commands).
- Remote control: `mist @ …`, configured with `listen_on` /
  `allow_remote_control` / `remote_control_password` (env:
  `MIST_LISTEN_ON`, `MIST_RC_PASSWORD`). The internal DCS protocol uses
  the `@mist-cmd` / `@mist-*` family.

---

## 6. Known limitations / intentional leftovers

- **Source layout**: the Python package and source directory are still
  named `kitty/` (import architecture); only user-facing identity is
  Mist. Likewise `kitten`, `kitty-slangc`, `edit-in-kitty`,
  `clone-in-kitty` and the `kitty+doc://` help protocol keep their names.
- **Bundled docs** (`kitty/docs/*.rst`) remain kitty's documentation.
- **`ssh` kitten bootstrap** (`kitty/shell-integration/ssh/kitty`)
  downloads pre-built *kitty* binaries for the remote host (the fork has
  no release artifacts of its own yet). TERM/`TERMINFO` on the remote
  still identify as `xterm-mist`.
- **`kitty+doc://` links in `--help`** open the bundled kitty docs.
- Phase-4/5 items from the roadmap (full visual-customization audit,
  performance pass) are not part of this document.
- Only static verification was performed for the rebrand (parse/tree-
  sitter checks and greps); runtime testing is done from a user build.

---

## 7. Runtime test checklist

```sh
./kitty/launcher/mist --version        # mist 0.51.1 (My Incredibly shitty terminal)
echo $TERM $TERM_PROGRAM $MIST_WINDOW_ID   # xterm-mist mist <id>
echo $KITTY_WINDOW_ID                      # must be empty
xprop -id <winid> WM_CLASS                 # → "mist", "mist"
ls ~/.config/mist/mist.conf                # fresh config dir
# in vim/htop: effects pause (excluded_processes)
# resize window: grid scales smoothly (fluid_resize)
# narrow the window: whole UI shrinks proportionally (adaptive_scaling)
# type at shell: cells fade in (typing_animation)
```
