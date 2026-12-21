# Aera Terminal — Technical Implementation Plan

A heavily streamlined fork of Kitty 0.51.1 focused on minimalism, visual polish,
smooth animations, and fluid adaptive rendering.

Source tree: `kitty/` (extracted from `kitty-master.zip`). Build and debug from
inside `kitty/` as with upstream (`make` / `make debug`).

---

## 1. Architecture survey (findings)

### 1.1 Subsystem map

| Subsystem | Location | Verdict |
|---|---|---|
| Terminal core (VT parser, screen buffers, rewrap, history, cursor) | `kitty/kitty/vt-parser.c`, `screen.c`, `line-buf.c`, `history.c`, `resize.c`, `cursor.c`, `char-props.c`, `bidi.c` | **Keep untouched** |
| PTY I/O + render scheduling + live-resize debounce | `kitty/kitty/child-monitor.c`, `child.c` | **Keep** (small fluid-resize hooks) |
| Window/OS state (OSWindow → Tab → Window) | `kitty/kitty/state.c`, `state.h` | **Keep structure, enforce single-window invariant** |
| GPU rendering | `kitty/kitty/shaders.c` (4.6k lines), `kitty/kitty/shaders/*.slang` | **Keep + extend** (animations, fluid scale) |
| Animation easings (CSS-like) | `kitty/kitty/animation.c/.h` | **Reuse** |
| Cursor trail renderer | `kitty/kitty/cursor_trail.c` | **Reuse/extend** for cursor motion ghosts |
| Custom shader pipelines (CRT, bloom, shake, grain…) | `kitty/kitty/shaders/custom/*`, `custom_shaders` option | **Keep** (built-in visual effects) |
| Tab management (Python) | `tabs.py` (3353), `tab_bar.py` (1435), `window_list.py` (1212), `borders.py` (234), `layout/*` package | **Remove user-facing surface; prune dead code** |
| Window management (Python) | `boss.py` (4977), `window.py`, `launch.py`, `session.py` | **Simplify to one window per OS window** |
| Remote-control commands for tabs/splits/layouts | `kitty/kitty/rc/{close_tab,detach_tab,focus_tab,goto_layout,new_window,resize_window*,set_enabled_layouts,set_tab_*}.py` | **Remove** |
| Configuration | `kitty/kitty/options/definition.py` (options), build regenerates `options/to-c-generated.h` via `gen-config.py` | **Prune + extend** |
| Title bar / floating / docks | `window_title_bar.py`, floating & dock code in `tabs.py` | **Remove floating/docks; title bar decided below** |

### 1.2 Data flow (rendering)

```
PTY bytes → vt-parser.c → Screen (line buffers, dirty flags)
   → [render tick] cell_prepare_to_render() (shaders.c)
       → screen_update_cell_data() writes CellGPUData (8 B/cell: sprite_idx + style_and_mark)
         into a mapped instanced-VAO buffer (only when screen dirty/resized/scrolled)
   → draw_cells(): per window: save_viewport(geometry rect) → CELL_PROGRAM
       vertex_main (cell.slang) ← compute_background (background.slang):
         cell position = f(instance_id, crd.columns, crd.lines) spanning current viewport
       → cells composited into shared layers texture (or direct to backbuffer)
   → border/padding/frame passes, blit or custom end-shader pipeline → swap
```

Key facts:
- Cells are **GPU instances**; positions derive purely from `crd.columns/lines`
  and the current viewport ⇒ visual scaling = viewport/transform change, no
  screen-buffer involvement.
- Cell GPU data is rebuilt **only when dirty** ⇒ per-cell animation timestamps
  must live in a parallel buffer stamped during that rebuild (diff vs shadow
  copy), and time must be a uniform evaluated per frame in the shader.
- `CellRenderData` uniform block is mirrored by a hand-written C struct
  (`GPUCellRenderData` in `cell_update_uniform_block`) with a size assert —
  any new uniform field must be added to **both** sides (and std140 layout respected).

### 1.3 Data flow (resize)

```
GLFW framebuffer_size_callback (glfw.c)
   → OSWindow.live_resize {width,height,last_resize_event_at,...}, has_pending_resizes
   → process_pending_resizes (child-monitor.c): debounce resize_debounce_time ("0.1 0.5")
   → update_os_window_viewport → call_boss(on_window_resize)
   → Boss.on_window_resize (boss.py) → TabManager.resize() → Tab.relayout()
       → layout computes WindowGeometry → Window.set_geometry()
           → screen.resize(lines, cols)   [grid rewrap, resize.c]
           → resize_pty() → SIGWINCH to child (accurate notifications)
   → render: during live_resize viewport = new framebuffer size while geometry
     rect is still old; "N by M cells" overlay drawn after 1 s (draw_resizing_text)
```

Current visual behavior during resize: stale grid anchored in old geometry,
empty region beyond, then an **abrupt snap** when the debounce applies the new
grid. This is what fluid adaptive rendering replaces.

### 1.4 Existing visual features (already in 0.51.1 — reuse, don't rebuild)

background_opacity, dynamic_background_opacity, background_blur (Wayland/macOS),
window_border_width/radius, border colors, window_padding, background images
(window logos + bg image), custom shader pipelines (CRT, bloom, cursor trails,
screen shake, dim-inactive…), cursor_trail options, text contrast/gamma,
inactive_text_alpha, dim_opacity, animation.c easings.

---

## 2. Strategy decisions

- **D1 — Terminal core stays byte-identical.** All removals target the
  management/UI layer; PTY, VT parsing, scrollback, selection, clipboard,
  graphics protocol, shell integration are preserved.
- **D2 — Single-window invariant instead of surgical de-Tab-ing.** The C state
  model (OSWindow→Tab→Window) is referenced by state.c, child-monitor.c,
  shaders.c and Python in hundreds of places. Phase 1 enforces *exactly one tab,
  one window, no tab bar, no borders, no layouts* per OS window and removes the
  entire user-facing surface (actions, keybindings, RC commands, options,
  session multi-window). Internal `Tab` becomes a thin container (documented);
  dead Python modules (`tab_bar.py`, `layout/*` …) are deleted once unreferenced.
  This achieves "one terminal session per application window" with minimal
  breakage risk. Full structural rename is a later, optional cleanup.
- **D3 — Fluid scaling is a render-layer transform.** The committed grid
  (rows/cols) remains the single source of truth for the PTY. During live
  resize the grid is rendered scaled (uniform factor, centered) with smoothing;
  the grid reflows only at the debounce point — where SIGWINCH fires exactly as
  today. Visual continuity across the reflow: before it the scaled grid covers
  ≈ the window; after it the new grid at scale≈1 covers ≈ the window, so only
  text re-wrap jumps (inherent). Compatibility mode keeps today's behavior.
- **D4 — Animations never touch the output pipeline.** Cell content is written
  to the screen buffer immediately; only the draw layer consults timestamps.
  All animation state is GPU-side (uniform `now` + per-cell birth buffer),
  uploaded only when content changes, and fully disableable via options (shader
  branch eliminated by specialization constant ⇒ zero cost when off).
- **D5 — Phased, compile-safe delivery.** Each phase leaves a coherent tree.
  Python is compiled at runtime (user debugs), C/shader changes are kept small
  and mechanically verifiable. The user compiles; we do not.

---

## 3. Phases

### Phase 0 — Repository & plan ✅ (this document)
Extract source, map subsystems, record decisions.

### Phase 1 — Single terminal per application window (remove window management)

Enforcement core:
1. `boss.py`: `add_os_window` / `startup_first_child` always create exactly one
   `Tab` with one `Window`; all multi-window entry points (`new_tab`,
   `new_window`, `goto_layout`, drag/drop tab detach, etc.) removed or made
   unreachable.
2. `tabs.py`: `TabManager` short-circuited — single tab, tab bar permanently
   hidden, layout = single-window geometry (full content area minus padding /
   title bar), borders never drawn.
3. `window_list.py` / `borders.py` / floating & docks: remove usage; delete
   floating-window & dock features.

Surface removal (user-facing):
4. Actions & keybindings: remove `goto_tab`, `new_tab`, `next_tab`,
   `previous_tab`, `select_tab`, `close_tab`, `new_window` (splits),
   `goto_layout`, `toggle_layout`, `neighboring_window`, `resize_window*`,
   `move_window*`, `merge_windows*`, `detach_window`, tab-bar toggles … from
   `@ac`-decorated methods, `options/definition.py` (`map` action
   documentation + `action` choices) and default keybindings.
5. RC commands: delete `rc/close_tab.py`, `detach_tab.py`, `focus_tab.py`,
   `goto_layout.py`, `last_used_layout.py`, `new_window.py`, `resize_window.py`,
   `resize_window_edge.py`, `set_enabled_layouts.py`, `set_tab_color.py`,
   `set_tab_title.py`, `select_window.py` (split-oriented) and their registry
   entries.
6. Options: remove all `tab_bar_*`, `tab_title_*`, layout, split, border-of-
   sibling-window, `enabled_layouts`, `window_margin_width` (multi-window
   margin) options **and every C reference** to them (state.c/shaders.c draw
   paths for tab bar become unreferenced — keep C code compiling by removing
   option reads, not by deleting render infrastructure yet).
7. Sessions (`session.py`) & `launch.py`: single-window startup only.
8. Delete dead Python modules once unreferenced: `tab_bar.py`,
   `layout/` package, `borders.py`; strip `window_list.py` to what focus
   bookkeeping still needs.

Compatibility risks: RC protocol clients (`kitty @ ls` schema), kittens that
launch windows (`resize_window` kitten), `allow_remote_control` prompts keyed
to tab actions, config files referencing removed actions must produce clear
parse errors (they will — unknown action names are rejected at config load).

### Phase 2 — Fluid adaptive rendering

Options (new):
- `fluid_resize` (bool, default: yes) — master switch; `no` = compatibility mode.
- `fluid_resize_settle_time` (float s, default ≈ debounce) — reuse
  `resize_debounce_time` for grid commit; no new option unless needed.
- `fluid_resize_smoothing` (float ms, default ≈ 80–120) — exponential smoothing
  time constant for the visual scale.

C changes:
1. `state.h` `OSWindow`: add `fluid_scale` (current) + `fluid_scale_target`
   (float), and flags for animation ticking.
2. Scale computation (per frame, render layer only):
   `s_target = min(viewport_w / grid_px_w, viewport_h / grid_px_h)` where
   `grid_px = columns·cell_w × lines·cell_h`; smooth:
   `s += (s_target − s)·(1 − exp(−dt/τ))`.
3. Apply the scale in the render path:
   - `draw_cells()` sets the cell viewport to the **scaled, centered rect**
     within the content area (GPU viewport = `save_viewport(...)` — no shader
     change needed for the basic version), and
   - the region between the scaled grid and the content edge is painted like
     compensatory padding (padding shader already paints strips with the
     background color/image/blur; generalize `size_mismatch_padding` to
     arbitrary px during fluid mode).
   - Fallback for exact correctness: if viewport-only scaling proves awkward
     with layers/blit, inject `crd.render_scale/offset` into
     `CellRenderData` + `compute_background()` (both sides of the mirrored
     struct!) and scale in NDC instead.
4. Grid commit stays exactly where it is today
   (`process_pending_resizes` → `update_os_window_viewport` → `set_geometry` →
   `screen.resize` + SIGWINCH) ⇒ accurate terminal resize notifications in both
   modes.
5. Idle cost: scale is a viewport constant; no extra draws. When scale is
   exactly 1.0 (steady state) all fluid code paths are no-ops.
6. During live resize also drop the "N by M cells" overlay in fluid mode
   (content itself shows the scale) — keep in compatibility mode.

Edge cases: DPI change, font-size change (cell size changes ⇒ grid commit
immediately, scale animates to 1), window smaller than one cell (min size),
Wayland/Mac live-resize begin/end notifications, maximized/tiling WMs
(instant size jumps are smoothed by τ), title bar (scales the content rect
only), background image/blur/margins cover the full window as today.

### Phase 3 — Smooth typing animations (render layer only)

Options (new):
- `typing_animation` (bool, default: yes — or no? default **yes** per project
  goals; disable anytime), `typing_animation_duration` (ms, default ~120),
  `typing_animation_intensity` (0–1: rise offset & fade curve), optional
  `typing_animation_style` (fade / fade+rise).
- `cursor_motion_fade` (bool + duration): ghost of the previous cursor
  position fading out on movement (reuses `cursor_trail.c` machinery, which
  already draws arbitrary-position quads); existing `cursor_trail_*` options
  remain for longer trails.

C/shader changes:
1. Parallel **birth buffer** per window VAO (u32 ms-since-start, one per cell +
   strip cells), allocated with the cell buffer; during
   `screen_update_cell_data` wrap: after writing new `CellGPUData`, diff
   against a RAM shadow copy; stamp `birth[i] = now` on change. On scroll,
   shift the birth buffer in lockstep with the content so only genuine edits
   re-stamp. (Allocated once per size change — no per-frame allocations.)
2. New instanced attribute `cell_birth` (GPU_ATTRIB_U32), uploaded in the same
   mapped-buffer pass as cell data; VAO attribute configured next to
   `cell_input`.
3. `cell.slang` vertex stage: `age = now − birth` (u32 modular); while
   `age < duration`: multiply foreground/decoration alpha by ease-out curve,
   optionally offset vertex y by `intensity·cell_h·(1−t)` (clamped, NDC).
   Background stays solid ⇒ no backdrop flicker; cursor cell excluded from fade
   so input position is always crisp. Guarded by specialization constant
   `TYPING_ANIM` ⇒ compiled out when option is off.
4. `CellRenderData` gets `float anim_now; uint anim_duration; …` — mirrored in
   the C struct with the existing size assert (std140 padding!).
5. Ticking: while any birth stamp is within `duration`, request frames (kitty
   already ticks for animations; hook the same path). Idle ⇒ zero redraws.

Cursor smooth movement (v1): previous-position ghost via trail machinery +
existing cursor blink/shape animation. True position lerping (cursor quad
interpolated between cells) deferred to v2 — it needs a dedicated overlay pass
because instanced cell quads clip at cell boundaries.

### Phase 4 — Visual customization surface

- Audit every requested item against §1.4; expose only the useful subset with
  Aera-branded, documented options: transparency, blur, border radius/colors
  (gradients: border.slang supports per-side colors — add gradient option only
  if cheap), cursor appearance (shape/blink/trail — exists), font
  family/weight/size, line spacing (`modify_font cell_height` exists),
  letter-spacing (investigate `modify_font`; stretch goal), color schemes
  (`color_themes` kitten exists — keep `colors.py`/theme loading), background
  images (exists), custom shaders (exists) + ship Aera presets: `film-grain`,
  `crt` (exists), subtle vignette.
- New options live in one docs section `Aera`; deprecated/removed options
  produce friendly config-load errors.

### Phase 5 — Performance pass & dead-code sweep

- Verify: no per-frame heap allocations on the render path (birth/shadow
  buffers realloc only on resize); glyph/sprite caches untouched; animations
  tick only while active; fluid paths no-op at steady state; idle CPU ≈ 0.
- Delete unreferenced C paths exposed by Phase 1 (tab-bar draw data,
  border_rects) **only after** Python surface removal has been debugged —
  keep each deletion in its own commit for bisectability.
- Docs: README, options docs, screenshots.

---

## 4. Compatibility risk register

| Risk | Mitigation |
|---|---|
| Removed `OPT(x)` still read in C ⇒ compile error after regen | Grep every removed option in `*.c/*.h`; remove reads in the same change |
| RC clients expect tab fields in `kitty @ ls` | Keep response schema shape (single tab/window) rather than redesigning protocol |
| Configs/kittens calling removed actions fail at load | Intended: clear "unknown action" error; document migration in README |
| `CellRenderData` C-mirror mismatch silently corrupts colors | Extend both sides together; keep static size assert; std140 float/uint packing rules |
| Fluid mode distorts cell aspect / misplaces borders | Uniform scale only; borders/margins/title bar stay in framebuffer px; grid rect recomputed from same geometry path |
| SIGWINCH timing changes break full-screen TUIs | Grid commit point unchanged (debounce); fluid mode only alters pixels, never the commit schedule |
| Animation diff misfires on scrollback/selection/graphics | Shift birth buffer on scroll; selections mark cells (acceptable fade); graphics layers untouched (no fade for images) |
| Shader (`slang`) build errors | Keep shader edits minimal & mechanical; `make` compiles shaders early — user reports errors, we fix |

## 5. Testing protocol (per phase)

We cannot compile here; the user builds (`make debug` recommended). Per phase:
1. Build → fix reported errors.
2. Smoke checklist: startup, echo/typing, `htop`, `vim`, resize drag (both
   modes), fullscreen, multi-window (two OS windows), shell integration,
   scrollback, selection, OSC 52, image protocol (`icat`), remote control
   (`kitty @ ls`), config reload.
3. FPS/idle checks with `kitty --debug-rendering`.

## 6. Phase 1 status (window-management removal) — 2026-12-19

Completed this phase (all edits verified: tree-sitter 0 errors on every
changed file; full-tree diff vs pristine zip shows changes ONLY in the
files below; C/H/shaders byte-identical):

- **Deleted** 13 RC command files (`kitty/kitty/rc/`): close_tab,
  detach_tab, focus_tab, goto_layout, last_used_layout, new_window,
  resize_window, resize_window_edge, select_window, set_enabled_layouts,
  set_tab_color, set_tab_title, detach_window — `all_command_names()`
  scans the directory, so they auto-unregister.
- **Deleted** `kittens/resize_window/` (directory scan auto-unregisters;
  `cli_stub.py` generate_stub import block removed).
- **boss.py**: 23 methods + 2 `@ac` stripped; `pipe()` and `kitty_shell`
  'tab'/'window' destinations now open a new OS window; overlay kept.
- **tabs.py**: 29 methods stripped (last `@ac` on `reset_window_sizes`
  removed — no default binding exists); tab bar force-hidden
  (`tab_bar_hidden = True` in `__init__` and `apply_options`);
  `TabManager.new_tab` returns the existing tab (one tab per OS window);
  `add_tabs_from_session` truncates to 1 tab / 1 window;
  **new `Tab.new_window` guard**: a plain terminal launch into an occupied
  tab opens a new OS window (overlays/docks/floats bypass it).
- **launch.py**: `tab_for_window` — `type='tab'` → new tab (new OS
  window); plain `type='window'` into an occupied tab → new OS window.
- **options/definition.py**: 45 default keybindings for removed actions
  deleted (pure −225 lines, AST-validated).
- **options/utils.py**: 6 shlex parsers, 6 layout/window parsers, 5
  simple parsers dropped; `resize_window` parser function KEPT
  undecorated (session.py imports it); `single_integer_arg` reduced to
  nth_os_window + visual_window_select_action_trigger.
- **options/types.py REGENERATED** from definition.py (the generator
  `gen/config.py` needs Python ≥3.12 + built C module; ran offline via a
  temporary stubbed `fast_data_types` in /tmp — output verified: parse.py
  byte-identical, to-c-generated.h identical except one blank line,
  types.py = pure 74-line deletion of the removed defaults). Re-run
  `./gen-config`-equivalent after any future definition.py change.
- **kittens/panel/main.py**: `run_in_existing_panel` now creates a new
  panel OS window for the requested command (one terminal per window).
- **kittens/hints/main.py**: window/tab targets redirect to
  `new_os_window_with_cwd`.
- Deferred (test-only): command_palette Go tests reference removed
  action names; tab-bar mouse handlers dead; dnd cross-tab edge case.

## 7. Phase 2 status (fluid adaptive rendering) — 2026-12-19

Implemented per §3 Phase 2 (viewport-only approach; the NDC/`render_scale`
fallback was not needed). Verified: tree-sitter C parse of every edited file
shows **zero new errors vs pristine**; Python AST OK; full-tree diff limited
to the files below; `fluid_resize=no` reproduces today's behavior exactly.

**New options** (definition.py → regenerated types.py / parse.py /
to-c-generated.h, plus hand-written fields in the state.h `Options` struct):
- `fluid_resize` (bool, default yes) — master switch, `no` = compatibility mode.
- `fluid_resize_smoothing` (ms, default 100) — exponential smoothing time
  constant; C clamps it to ≥1 ms.

**state.h**
- `Options`: `bool fluid_resize; float fluid_resize_smoothing;`
- `OSWindow`: `struct { float scale; monotonic_t at; bool active; } fluid;`

**glfw.c** — `change_live_resize_state()` resets the fluid session on every
live-resize start/end (scale restarts from 1.0 on the first fluid draw).

**shaders.c** (all gated on `fluid_live_resize()` = option on + live resize in
progress + valid sizes; zero cost otherwise):
- `fluid_live_resize()` helper.
- `draw_cells()`: computes `s_target = min(target/old viewport)` per frame,
  smooths `s` exponentially (once per frame via the shared `now`), maps every
  draw rect (main window, title bar, tab bar, overlays) through a uniform
  affine transform about the old center into the new window, and sets the cell
  viewport to the transformed rect. The leftover margin is passed to
  `draw_window_padding()` as fluid compensatory strips (main window strips
  only when drawn single-window, so overlays are never painted over).
  Grid/geometry/SIGWINCH untouched — commit stays at the debounce point.
- `start_os_window_rendering()`: layers texture grown to
  max(old viewport, resize target); layers FBO cleared + background color
  blanked + bg image drawn at the target size, so the fluid margin shows the
  background instead of cleared transparency.
- `stop_os_window_rendering()`: blit src/dest cover the full target size
  during fluid resize; the "N by M cells" overlay is skipped in fluid mode
  (kept in compatibility mode).
- `draw_bg_image()` / `run_custom_end_shader()`: use the target size during
  fluid resize (layout math + UV space of the blit).

**Known v1 limitations** (acceptable, render-layer only): border rects
(`draw_borders`) are not transformed — irrelevant under Aera defaults (borders
off for single windows); cursor trail and mouse hit-testing keep stale
geometry during the drag; instant programmatic resizes (no live-resize events)
still snap (grid commits immediately, as today); custom-shader persist texture
keeps old-viewport sizing.

**Build note**: `options/to-c-generated.h` regenerated with the two
`convert_from_*` pairs — if the user runs upstream's gen-config after further
definition.py edits, re-run the offline harness (see §6) the same way.

## 8. Phase 3 status (typing/cursor animations) — 2026-12-19

Implementation written and statically verified; awaits user build + smoke.

### What shipped
- Five options in `definition.py` group `aera_animations`: `typing_animation`
  (yes), `typing_animation_duration` (120 ms, `positive_float`, C clamps ≥1ms),
  `typing_animation_intensity` (1.0, C clamps 0–1), `cursor_motion_fade` (yes),
  `cursor_motion_fade_duration` (150 ms). Regenerated `types.py`/`parse.py`/
  `to-c-generated.h` offline (same recipe as §6: direct `write_output('kitty',
  definition, extra)` in the genwork harness; diff vs previous output = only
  the 5 new options).
- **Cell typing animation** (rendering layer only; output/state never delayed):
  per-cell birth timestamp stamped by `update_cell_data` when cell content
  changes; the cell shader fades alpha (ease-out) and rises the glyph for
  `duration` after the stamp. Cursor cell excluded (`has_cursor`) so the input
  position stays crisp; background stays solid (alpha-only in the
  background pass).
- **Cursor motion fade v1** = previous-position ghost through the existing
  cursor-trail machinery: with `cursor_trail = 0`, `update_cursor_trail` still
  runs (gated `cursor_trail || cursor_motion_fade`), keeps a single previous
  cell, and the trail line's decay comes from `cursor_motion_fade_duration`
  instead of `cursor_trail_decay_slow` (`cursor_trail_slow_decay()` in
  cursor_trail.c). Trail start threshold (2 cells) still applies, so typing
  does not spam ghosts. Continuous lerp (plan §3 v2) deferred.

### Implementation map
- `state.h`: Options fields; `send_cell_data_to_gpu(..., monotonic_t now)`.
- `screen.h/.c`: `Screen.ta {shadow, staging, births, bytes, anim_until}`;
  freed in screen dealloc. Births array covers FULL VAO slots (strips
  inclusive); diff/stamps only over `screen_slots` (strip cells stay birth 0).
- `shaders.c`: VAO slot `cell_birth_buffer = REGION_UNIFORM_BUFFER_BASE +
  MAX_SMOOTH_SCROLL_REGIONS` (+static_assert; `gpu.c` VAO capacity 10→12);
  `update_cell_data` macro rewritten (CPU shadow copy, scroll `k`-search,
  stamps, `anim_until`, full GPU memcpys — WRITE_DISCARD safe); `+now` through
  `cell_prepare_to_render`/`send_cell_data_to_gpu`/`cell_update_uniform_block`
  (uniform tail `anim_now, anim_duration, anim_intensity, anim_pad`); birth
  attribute in both cell and padding configure paths; two draw gates extended
  to `(cursor_trail || cursor_motion_fade)` (custom end-shader uniforms and
  `draw_cursor_trail_if_needed`).
- `child-monitor.c`: three `send_cell_data_to_gpu` call sites pass `now` and
  run an anim-tick block (`needs_render` + `ANIMATION_SAMPLE_WAIT` +
  `request_animation_frame`) only while `anim_until > now` → idle = zero
  redraws; needs_layers/trail gates extended.
- `shaders/cell.slang`: `[[vk::location(1)]] uint cell_birth` + fade/rise
  block guarded `anim_duration > 0 && has_cursor < 0.5`.
  `shaders/background.slang`: 4 matching `CellRenderData` tail fields —
  must stay byte-identical to the C struct (runtime `fatal` if C > block).

### Design decisions worth knowing
- Scroll continuity: `k`-search over `screen_slots` (first `k` with ≥80%
  row match `staging[r]` vs `shadow[r+k]`, else 0); shifts shadow+births so
  scrolled-in lines do not re-animate; tail shadow = unstamped staging.
- Stamps only on real `memcmp` changes; never on size change / paused /
  reload_all_gpu_data / styles remapped (content consistent, no fade storm
  after resize; first frame after resize is unstamped).
- Accepted artifact: combined `CELL_PROGRAM` pass momentarily shifts the whole
  cell quad (glyph + its background) during a fade — invisible on blank→text,
  a transient ghost on overwrite (background-only pass stays put because the
  fade block runs only for non-only-background modes).

### Verification done (no compiler needed)
- Options regen diff = only the 5 new options; parse smoke OK
  (defaults: True / 120.0 / 1.0 / True / 150.0); Python AST OK ×3.
- tree-sitter vs pristine: all edited C files 0 new errors except
  `shaders.c` +2, both at the `update_cell_data` macro boundary — confirmed
  tree-sitter preprocessor artifacts (same class as the `UNUSED` false
  positives): `gcc -Wall -fsyntax-only` on (a) the extracted macro and
  (b) the full extracted `cell_prepare_to_render` function → both PASS.

### Known limitations / deferred
- Cursor continuous lerp (§3 v2) deferred to a later phase.
- Slang compilation not verifiable locally (no slangc); uniform layout guarded
  by the runtime assert in `cell_update_uniform_block`.
- Combined-pass quad-shift artifact (above).

### Phase 3 smoke additions (on top of §5 protocol)
- Output latency unchanged (echo/htop/vim); typing animation off via config
  (+ reload) disables everything; cursor cell always crisp.
- Scrollback: scrolled-in lines must not re-animate (key regression watch);
  resize/fullscreen: no fade storm after the size change.
- `cursor_motion_fade` ghost follows the cursor while typing; `cursor_trail`
  unchanged when enabled; both off → zero trail work.
- Idle with animations on ≈ 0 CPU; `kitty --debug-rendering` steady fps with
  fades active.

## 9. Process-aware visual effects exclusion status — 2026-12-19

Implementation written and statically verified; awaits user build + runtime
smoke (spec scenarios 1–8).

### What shipped
- New config group **Aera Effects** with one option:
  `excluded_processes` (default empty). Parsed by `to_process_names()`
  (shlex + comma splitting: `htop, btop vim` or `"Google Chrome"`). Empty
  default ⇒ zero behavior change and zero extra work. No ctype ⇒ no C
  Options field, no to-c conversion (verified: to-c-generated.h unchanged).
- **Detection (Python, event-driven)**: `Window.refresh_effects_exclusion()`
  reuses the existing PTY infrastructure — `Child.get_pid_for_cwd()` does
  `tcgetpgrp()` on the session's own PTY master fd and resolves the
  foreground process group through the shared `process_data_cache`
  (the same cache the window-title template uses), picking the newest pid in
  the group (kitty's own heuristic for scripts that run an app from a shell).
  `Child.cmdline_of_pid()` then reads only that one process's `/proc` entry;
  the basename of argv[0] (or the full argv[0]) is matched against the list.
  Strictly read-only: no signals, no ptrace, no writes.
- **Refresh triggers**: (a) `Window.focus_changed(True)` — immediate on any
  focus/activation path; (b) a Boss main-loop timer every 0.5 s that walks
  all windows inside one `process_data_cache.start_caching()` batch, so at
  most one full process-group scan happens per second, shared across
  windows. With an empty list the timer is a pure attribute-check no-op.
- **State**: a single `Screen.effects_excluded` bool (C), set via the new
  `Screen.set_effects_excluded()` method. The setter zeroes `ta.anim_until`
  on activation so typing-animation ticks stop immediately; the uniform gate
  drops `anim_duration` to 0 on the next frame so mid-fade cells snap back to
  full opacity. Renderer code only ever reads the flag — no syscalls on the
  render path.
- **Suppression gates** (state-driven, each an extra `&&` on an existing
  condition):
  - typing animation: birth-stamp condition in `update_cell_data` +
    `anim_duration`/`anim_intensity` in `cell_update_uniform_block`;
  - cursor trail + cursor motion fade: needs_layers gate, per-window update
    gate (child-monitor.c), custom end-shader uniform feed and
    `draw_cursor_trail_if_needed` (shaders.c);
  - fluid resize smoothing: exponential-smoothing step snaps the scale to
    the target instead of interpolating (`effects_excluded_for_os_window()`).
  - Not suppressed (by design): text/glyph rendering, output pipeline, input,
    grid resize notifications, scrollback, selection, cursor blink,
    app-defined smooth-scroll regions (program state, private escape
    protocol — not an output-driven animation).

### Files modified (11)
`options/definition.py` (group+option), `options/utils.py`
(to_process_names), `options/types.py` + `options/parse.py` (regenerated:
diff vs previous output = only the new option; types.py field lines applied
by hand because the offline generator's stubbed SingleKey produces different
reprs in unrelated keybinding defaults — parse.py/to-c copied from
generator output directly), `screen.h` (flag), `screen.c` (setter + MND),
`fast_data_types.pyi` (stub), `window.py` (detection + focus hook),
`boss.py` (0.5 s timer), `shaders.c` (helper + 5 gates),
`child-monitor.c` (2 gates).

### Verification performed (no compilation, per directive)
- tree-sitter-c vs HEAD (353ea4a) on all 4 edited C files: **0 new errors**
  (shaders.c baseline=20 edited=20 — the 2 known macro-boundary artifacts
  unchanged).
- Python AST: OK on definition/utils/types/parse/window/pyi; boss.py cannot
  be parsed by the sandbox's 3.11 (pre-existing PEP695) — my added method
  extracted and parsed standalone: OK; git diff reviewed line by line.
- Options regeneration: offline harness (rebuilt /tmp/genwork with Python
  3.11 patches + fast_data_types stub) — parse.py diff = only
  `to_process_names` import + `excluded_processes` parser; to-c diff empty;
  types.py diff = only the two new lines (applied by hand).
- Config parse smoke (in the sandbox): `htop, btop vim` →
  `('htop', 'btop', 'vim')`; empty → `()`; quoted names work; defaults `()`.
- NOT tested: anything at runtime — requires the user's build (see §5).

### User smoke list (spec scenarios 1–8)
1. `excluded_processes = htop` + launch htop → typing fade/trail off there.
2. Launch a non-excluded app → all animations still work.
3. Launch an excluded app via a shell (`vim` typed at the prompt) → detected
   (not the shell's name) → suppressed.
4. Exit it back to the shell → within ≤0.5 s effects return.
5. Switch between excluded/non-excluded windows → immediate on focus.
6. Two OS windows with different foreground apps → independent flags.
7. Rapidly updating TUI (htop/btop) → no fade storm, steady FPS
   (`kitty --debug-rendering`), idle CPU with an excluded app ≈ unchanged.
8. Input/output latency unchanged everywhere (echo, vim editing, resize).

### Known limitations
- Detection latency up to 0.5 s for changes without a focus event or output
  (focus changes are immediate).
- Matching is exact, case-sensitive, against basename(argv[0]) (or a full
  path as given): `python -m htop` matches `python`, not `htop`.
- Foreground group heuristic = newest pid in the foreground process group
  (kitty's existing `get_pid_for_cwd()` choice) — exotic shell-script setups
  may resolve to a helper process.
- Cursor blink, app-defined smooth-scroll regions, and (future) non-motion
  effects (blur/grain) are not suppressed by this flag yet; the flag is the
  designated hook for per-effect exclusion lists later (spec §5).
- Offline options regeneration requires the /tmp/genwork harness (Python
  3.11 sandbox); its stubbed SingleKey makes the generated types.py
  keybinding-default section unusable — take parse.py/to-c from the
  generator and hand-apply only new option lines to types.py.

## 10. Mist rebrand — "Mist - My Incredibly shitty terminal"

Goal: rename the project identity to **Mist**, give it its own config
namespace, make apps see it as `mist`, and ship user documentation —
without touching the `kitty/` source-package layout (import architecture
is fixed; renaming the package would break every absolute import for zero
user benefit).

### 10.1 Decisions

1. **Config namespace** — `~/.config/mist/mist.conf` (override env
   `MIST_CONFIG_DIRECTORY`, was `KITTY_CONFIG_DIRECTORY`). Launcher
   `is_dir_ok_for_config()` probes `<dir>/mist/mist.conf` and creates
   `<XDG>/mist`; `constants.defconf` joins `mist.conf`; temp-config
   fallback prefix `mist-conf-`. No fallback to kitty's config dir.
   `--config` flag unchanged. Auxiliary config-file names
   (`open-actions.conf`, theme files, …) unchanged.
2. **Binary name** — build output `kitty/launcher/mist`
   (`setup.py` derives `appname` from `constants.appname` by regex, so
   the output name follows automatically); `kitty_exe()` searches for
   `mist`; launcher C self-lookup `"%s/mist"` + error strings; dev build
   message `kitty/launcher/mist`. Helper binaries `kitten` and
   `kitty-slangc` keep their names (internal mechanics, not identity).
3. **App identity** — `appname = 'mist'` (feeds WM_CLASS /
   Wayland `app_id` via `boss.py` defaults, window titles, layer-shell
   panels, CLI help, version lines). Version output:
   `mist 0.51.1 (My Incredibly shitty terminal)` in both `cli.version()`
   and `launcher/main.c`.
4. **Terminal identity** — `term` option default `xterm-mist`; new
   terminfo entry compiled from `kitty/terminfo/kitty.terminfo` (name
   line → `xterm-mist|KovIdTTY`) into `terminfo/x/xterm-mist` +
   regenerated `kitty/terminfo.h` blob + `kitty.termcap`; `build-terminfo`
   updated to glob/emit `xterm-mist`. `x/xterm-kitty` removed. Child env
   gains `TERM_PROGRAM=mist` alongside `TERM`/`COLORTERM`.
5. **Env namespace** — every **runtime** `KITTY_*` env var that reaches
   children or coordinates cross-process features is renamed `KITTY_*` →
   `MIST_*`, always on both sides in the same pass (Python setters /
   readers, C `getenv`, Go `Getenv/Setenv`, shell-integration scripts,
   ssh bootstrap, tests): `WINDOW_ID, PID, PUBLIC_KEY, LISTEN_ON,
   INSTALLATION_DIR, IS_CLONE_LAUNCH, SI_RUN_COMMAND_AT_STARTUP,
   STDIO_FORWARDED, SHELL_INTEGRATION, SHELL_ACTIVE_{TAB,WINDOW}_ID,
   BASIC_COLORS, CHILD_CMDLINE, CHILD_PID, CONFIG_DIRECTORY,
   CACHE_DIRECTORY, RUNTIME_DIRECTORY, PATH_TO_KITTY_EXE, CLONE_*,
   BASH_* (8), SH_{INJECT,POSIX_ENV}, ORIG_ZDOTDIR,
   FISH_XDG_DATA_DIR, SI_DATA, DATA_{START,END}, EXEC_FOR_DETACH,
   REMOTE, LOGIN_{SHELL,CWD}, SSH_* (4), HOLD, THEME`.
   **Kept** (not app identity): build/test/C-internal/macOS-internal
   tokens — `SIMD*`, `NO_*`, `DEBUG_BUILD`, `CODEQL`, `SANITIZE`,
   `GPU_*`, font/EGL/systemd/startup-notification libs, `VCS_REV`,
   `VERSION*`, `WEBSITE`, `LIB_*`, `OBJECT_PATH`, `KITTEN_RUN_MODULE`,
   `PAGER_*`, `HANDLED_SIGNALS` (C #define), `MOD`, `WINDOWS_PER_ROW`,
   `WAYLAND_DETECT_MODIFIERS`, `LAUNCHED_BY_LAUNCH_SERVICES`,
   `RESTORE_LOGOUT_SNAPSHOT`, `*_TEST` / `TEST_*` / benchmark tokens.
6. **Config filename strings** — `kitty.conf` → `mist.conf` in all
   functional Python (help text, `cli.file()` role, loader comments,
   error messages, tests). Upstream `docs/*.rst` stay untouched (kitty's
   own docs).
7. **Misc strings** — `kitty-unserialize-data=` → `mist-unserialize-data=`
   (argv-visible flag, both writer and reader); `devenv.go` build
   message; launcher version printf; `debug_config` env-dump list.
8. **Docs** — root `README.md` rewritten as the Mist landing page; new
   `MIST.md` = the feature + configuration reference (fluid resize,
   cursor trail / typing animation, process-aware exclusion, identity,
   config location & reload); `PLAN.md` records the phase.
   `docs/*.rst`, `kitty.desktop`-style files (none exist) out of scope.

### 10.2 Work breakdown

- **Identity core**: `constants.py` (appname/defconf/kitty_exe/unserialize
  flag/temp prefix), `definition.py` `term` default + hand-edit
  `options/types.py` default, `child.py` `TERM_PROGRAM`, `cli.py`
  version + `file()` role, `launcher/utils.h` config-dir probes,
  `launcher/main.c` version/PATH strings, `bypy/devenv.go` message.
- **Terminfo**: edit `kitty.terminfo` name line + `build-terminfo`
  glob; recompile via `tic` (available in sandbox, ncurses 6.4) →
  `terminfo/x/xterm-mist`, `kitty/terminfo.h`, `kitty.termcap`;
  delete `x/xterm-kitty`.
- **Env sweep**: per-token `sed` over `*.py *.c *.h *.go *.sh *.bash
  *.zsh *.fish *.js` for the RENAME list (skip `docs/`, skip binaries).
- **`xterm-kitty` → `xterm-mist`** in functional code/tests/scripts
  (Go shell-integration API check, ssh bootstraps, bash sudo-fallback
  probe, fish integration, `kitty_tests`).
- **`kitty.conf` → `mist.conf`** across `kitty/kitty/*.py` + tests.
- **Docs**: `README.md`, `MIST.md`.

### 10.3 Verification (static only — user builds & runtime-tests)

- tree-sitter (C/Go) diffs vs `dd8d90a`: only intended edits; AST /
  tree-sitter parse of every touched Python file; `bash -n` on touched
  scripts; `tic` compile of the new terminfo source.
- Residue audits: functional-path greps for `KITTY_` (residual must be
  on the KEEP list), `xterm-kitty` (docs only), `kitty.conf` (docs
  only), `'kitty'` in identity positions (appname/binary/WM class).
- `options/types.py`: hand-apply `term` default only (no full regen —
  `opt()` signature unchanged by this phase).
- User runtime checks: build → `kitty/launcher/mist`; `mist --version`;
  fresh `~/.config/mist/mist.conf`; `echo $TERM $TERM_PROGRAM
  $MIST_WINDOW_ID`; WM class via `xprop`; shell integration reload;
  apps that probed kitty (e.g. `echo $KITTY_WINDOW_ID` must be empty).

## 11. Width-adaptive (proportional) UI downscaling — 2026-12-19

Feature spec: directions.txt (`scale = min(1, available_width /
reference_width)`, width-only input, uniform factor, everything visual
scales, no reflow/column changes, no per-frame PTY resizes).

**Design (Option B, render-layer transform — no quantized cell size):**

- *Logical space*: `Layout._set_dimensions` (layout/base.py) now divides
  the physical viewport by the scale target via
  `logical_viewport_for_window()` (also used by tab_bar layout and all
  DnD/mouse viewport hit-tests in boss/tabs). The grid is laid out in
  logical pixels = physical / s_target, so at defaults the logical width
  equals `reference_width` inside the clamp range: **columns are
  invariant**, rows grow as the scale shrinks, and `resize_pty`/SIGWINCH
  fire only when the logical grid really changes (existing debounce —
  never per animation frame). Cell size stays the base font cell.
- *Scale state*: one `OSWindow.vscale {scale, at, active}` (renamed from
  `fluid`). `update_visual_scale()` (shaders.c) advances it once per
  frame (idempotent; called from `render_prepared_os_window` before any
  border/cell drawing): target = `s_target` normally,
  `min(s_target, fluid_fit)` during a live resize with adaptive on, and
  the historical fluid fit alone with adaptive off (byte-compatible).
  Exponential smoothing with `transition_duration` (adaptive) or
  `fluid_resize_smoothing` (fluid only); snaps when effects are excluded
  (§9) or on first use (seed = s_target).
- *Render*: `draw_cells` maps the whole logical picture about the center
  of the logical window (viewport / 2·s_target) onto the physical center
  with the smoothed scale — the same affine the historical fluid path
  used, so s_target=1 is unchanged. `UIRenderData.scale` carries the
  factor; every cell-derived pixel offset added to the mapped rect
  (title bar, window number, scrollbar/progress bars, smooth-scroll
  strips, padding tiles, logo, hyperlink bar) is multiplied by it.
  Borders transform at GPU-upload time (NDC ×S + offset; re-upload on
  scale change via `BorderRects.uploaded_scale/s_t`), rounded borders
  and floating frames map their CPU rects per draw. Cursor trail stays
  simulated in logical NDC and is mapped at draw.
- *Input*: `set_os_window_mouse_position` inverse-maps physical → logical
  when adaptive is on (all cell/padding/scrollbar/title/drag consumers
  then agree); scrollbar thumb fractions are compared after mapping the
  mouse back to physical. IME anchor rect is mapped logical → physical.
  Keyboard path untouched.
- *Config*: `[adaptive_scaling]` section (accepted as a no-op header —
  format is flat) with `enabled/reference_width/minimum_scale/
  maximum_scale/transition_duration`; `scale_factor()` validator
  (0.1–4.0); C mirror `adaptive_scale_target()` must stay in sync with
  Python `_adaptive_scale()`.
- *Tests*: `kitty_tests/options.py::test_adaptive_scaling` (defaults,
  section header, validation, pure scale math) — run post-build.
  User docs: MIST.md §4.1; option help strings in definition.py.

### 11.1 Glyph sampling under downscale (stroke thinning) — 2026-12-19

- *Symptom*: at 80/70/50% the grid text lost apparent stroke weight
  (thin, sometimes broken stems) — not blur and not jaggedness.
- *Cause*: glyphs are rasterized once at the base font size into the
  sprite atlas (slots `fcm.cell_width × cell_height+1`;
  `realloc_sprite_texture` in shaders.c uses `GPU_FILTER_NEAREST` with
  no mipmaps and `fragment_main` samples explicit LOD 0 — nearest was
  chosen so 1:1 never bleeds between atlas slots). Cell quads are
  positioned by NDC fractions, so at scale S<1 each quad shrinks by S
  and the full-resolution sprite is minified into it. One NEAREST tap
  per destination pixel then point-samples the larger source: 1–2 px
  stroke texels fall between sample positions and are dropped. No
  averaging happens anywhere, so ink coverage — and perceived weight —
  is lost, and the fractional cell pitch makes the drop phase-dependent.
- *Fix*: `sample_sprite()` in cell.slang performs an exact box (area)
  resample over the texel footprint `m = 1/S` with sub-texel phase
  weights, clamped to the sprite's atlas slot (preserving nearest's
  no-bleed property). The push constant `sprite_minification` (Params)
  is set in `call_cell_program` from `UIRenderData.scale` via a guarded
  `try_program_param` lookup — the background-only cell variant has no
  text parameters. `m <= 1.0001` collapses to the original single tap,
  so 100% rendering stays bit-identical; the kernel is capped at 4x4
  taps (exact down to 25% scale). Unused decoration sprites are marked
  `z < 0` in the vertex shader so empty strike/underline/cursor slots
  cost no taps. All five atlas sample sites (glyph alpha/rgb, fg-mix
  weight, underline, strikethrough, cursor) go through the helper; the
  underline-exclusion `texel_fetch` keeps its integer semantics.
- *Solutions evaluated* (per task, in the listed order):
  1. **Scale-aware glyph rasterization** — ideal long-term (hinting at
     the target ppem), but the font group feeds *both* layout metrics
     and the atlas; a second render-only group would require splitting
     logical/physical metrics across ~20 `os_window->fonts_data`
     consumers plus dirty-all invalidation on every scale change
     (clean lines only re-render when dirty, `screen_update_cell_data`).
     Deferred as a follow-up. Note `render_bar_text` already rasterizes
     title-bar text at `font_sz × scale`.
  2. **Grayscale antialiasing** — already in use
     (`FT_RENDER_MODE_NORMAL`); not the missing ingredient.
  3. **Fractional pixel alignment** — cell pitch = cell×S is
     non-integer by construction, so alignment cannot recover dropped
     ink; the box filter absorbs the sub-texel phase exactly instead.
  4. **Hinting at the target pixel size** — folded into (1); with the
     usual light hinting, re-rasterizing at 7.7/5.5 pt yields grayscale
     AA close to the area-resampled result anyway.
  5. **Coverage adjustment to preserve perceived weight** — area
     resampling already preserves ink coverage exactly; an extra gamma
     boost would embolden, which the constraints forbid, so none is
     applied. Revisit only if testing at 50% still reads light.
- *Verification (no build, per directive)*: slang.py `parse_slang_text`
  plus delimiter-balance on cell.slang; tree-sitter C on shaders.c
  (20 = 20 pre-existing error nodes, none in the touched region);
  manual review of all sample sites. User tests at 100/80/70/50%:
  100% must be unchanged; stems, underlines and the block cursor keep
  their weight at 80/70/50%.
