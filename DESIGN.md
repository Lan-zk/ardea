---
name: Ardea Desktop — Heron Study
description: Personal knowledge & editorial research workbench pairing Codex/Orca operational clarity with warm archival paper neutrals and deep heron slate-teal accents.
colors:
  bg-light: "#fcfbf8"
  rail-light: "#f4f1ea"
  surface-light: "#ffffff"
  card-alt-light: "#f1ede4"
  active-light: "#e4dfd4"
  border-light: "#e3ded3"
  text-light: "#1b2327"
  text-muted-light: "#5a656b"
  accent-light: "#335868"
  accent-soft-light: "#e6eff1"
  direct-fg-light: "#2f6e61"
  direct-bg-light: "#edf5f2"
  synth-fg-light: "#375b78"
  synth-bg-light: "#eef3f8"
  gap-fg-light: "#9e6319"
  gap-bg-light: "#fbf3e4"
  danger-fg-light: "#b93b3b"
  danger-bg-light: "#fceeee"
  bg-dark: "#14181b"
  rail-dark: "#1a1f23"
  surface-dark: "#1e2429"
  card-alt-dark: "#232a30"
  active-dark: "#2e3840"
  border-dark: "#2d353c"
  text-dark: "#eceae4"
  text-muted-dark: "#9ba5ac"
  accent-dark: "#6ba99f"
  accent-soft-dark: "#1d3131"
typography:
  headline:
    fontFamily: "system-ui, PingFang SC, Segoe UI, sans-serif"
    fontSize: "23px"
    fontWeight: 700
    lineHeight: 1.25
  title:
    fontFamily: "system-ui, PingFang SC, Segoe UI, sans-serif"
    fontSize: "18px"
    fontWeight: 700
    lineHeight: 1.3
  body:
    fontFamily: "system-ui, PingFang SC, Segoe UI, sans-serif"
    fontSize: "13.5px"
    fontWeight: 400
    lineHeight: 1.55
  label:
    fontFamily: "system-ui, PingFang SC, Segoe UI, sans-serif"
    fontSize: "11px"
    fontWeight: 600
    lineHeight: 1.3
  mono:
    fontFamily: "SF Mono, JetBrains Mono, Cascadia Mono, monospace"
    fontSize: "11px"
    fontWeight: 600
    lineHeight: 1.3
rounded:
  xs: "4px"
  sm: "6px"
  md: "8px"
  lg: "10px"
  xl: "12px"
  pill: "999px"
spacing:
  xs: "4px"
  sm: "8px"
  md: "12px"
  lg: "16px"
  xl: "24px"
  reading-gutter: "36px"
components:
  cite-chip:
    backgroundColor: "{colors.accent-soft-light}"
    textColor: "{colors.accent-light}"
    rounded: "5px"
    padding: "2px 7px"
  keycap:
    backgroundColor: "{colors.card-alt-light}"
    textColor: "{colors.text-muted-light}"
    rounded: "5px"
    padding: "2px 6px"
  sidebar-nav-active:
    backgroundColor: "{colors.active-light}"
    textColor: "{colors.text-light}"
    rounded: "7px"
    padding: "6px 10px"
---

# Design System: Ardea Desktop

## Overview

**Creative North Star: "Heron Study — 苍鹭编研室"**

Ardea Desktop is an **Operate + Read** knowledge workbench. Its chrome takes the spatial discipline and keyboard velocity of Codex/Orca-style desktop tools, while its colors, surfaces, and reading columns draw directly from the Ardea heron mark ([assets/brand/ardea.svg](assets/brand/ardea.svg)) and archival book craft.

The shell stays warm, structured, and unobtrusive so long reading sessions in Wiki, Reader, Q&A Thread, and Knowledge Map never fight harsh pure-white glare or saturated neon dark themes.

**Key Characteristics:**
- **Warm archival neutrals**: `#fcfbf8` ground and `#f4f1ea` navigation rail in Light mode; `#14181b` slate ink and `#1a1f23` rail in Dark mode.
- **Deep Heron Teal authority**: `#335868` (Light) and `#6ba99f` (Dark) reserved for primary actions, active focus indicators, and primary graph clusters.
- **Provenance-first semantics**: Green (`#2f6e61`), Steel Blue (`#375b78`), Warm Ochre (`#9e6319`), and Red (`#b93b3b`) distinguish direct quotes, cross-book synthesis, stance conflicts/gaps, and broken anchors consistently across every view.
- **Editorial Typography & Waitforit Bundled Fonts**: Pairs the OS sans stack for workbench chrome with bundled open-source serif typography (`ET Book` MIT + `Newsreader` SIL OFL + `Noto Serif SC` SIL OFL in [assets/fonts](file:///Users/linzhikai/Dev/Github/ardea/assets/fonts/fonts.go)) for Wiki, Reader, Thread answers, and MD Outputs, selectable in Settings.
- **Native cross-platform chrome**: Adapts titlebar insets, window controls, live border color, and keyboard shortcut labels per OS.

## Colors

The palette pairs warm parchment / slate-ink grounds with one primary brand accent and four semantic provenance tones.

### Primary
- **Deep Heron Teal** (`#335868` light / `#6ba99f` dark): Primary CTAs (`导入电子书`, `保存配置`, `发送`), active sidebar indicator bar, progress bars, and primary focus rings.
- **Heron Soft Wash** (`#e6eff1` light / `#1d3131` dark): Resting surface for `CiteChip` provenance badges, update pills, and active selection tints.

### Neutrals
- **Parchment Ground / Slate Ink** (`#fcfbf8` light / `#14181b` dark): Main reading and workspace canvas (`Bg`).
- **Warm Rail** (`#f4f1ea` light / `#1a1f23` dark): Left navigation sidebar, top tab strip, and bottom status bar (`Rail`).
- **Card & Elevated Surface** (`#ffffff` / `#1e2429` dark) and **Alt Surface** (`#f1ede4` / `#232a30` dark): Segmented controls, keycaps, inspector quote blocks, and subtle toolbars.
- **Ink Text** (`#1b2327` light / `#eceae4` dark), **Muted** (`#5a656b` / `#9ba5ac`), **Faint** (`#869096` / `#68737a`).

### Semantic Provenance
- **Direct / Verified (`Direct`)**: `#2f6e61` on `#edf5f2` (light) / `#6ec2ac` on `#182c27` (dark).
- **Cross-book Synthesis (`Synth`)**: `#375b78` on `#eef3f8` (light) / `#7cb0d6` on `#1b2734` (dark).
- **Contrast / Needs Review / Library Gap (`Gap`/`Warn`)**: `#9e6319` on `#fbf3e4` (light) / `#dfa255` on `#33281a` (dark).
- **Broken / Missing (`Danger`)**: `#b93b3b` on `#fceeee` (light) / `#e57373` on `#341e20` (dark).

## Typography

Ardea separates **Workbench Chrome** typography from **Editorial Reading** typography ([ui/views/fonts.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/fonts.go)):
- **Workbench UI Chrome**: Native UI sans by default (switchable via `app.SetInterfaceFontFamily` in Settings -> `通用与外观`), keeping sidebar, tabs, inputs, and status bar sharp at dense sizes.
- **Editorial Reading (`tok.ReadingFace`)**: Defaults to a Waitforit-inspired bundled serif stack (`ET Book` + `Noto Serif SC` fallback), switchable between `Waitforit 经典衬线`, `Newsreader + 思源宋体`, `思源宋体`, `跟随界面`, or any installed prose family, with a live Markdown preview in Settings.
- **Monospace (`tok.MonoFace`)**: Used for anchor IDs (`[^anc-…]`), keyboard shortcuts, config/schema TOML/prompt editors, Markdown source, and code blocks.

| Role | Size | Weight | Usage |
| --- | --- | --- | --- |
| Page Headline | `23–26px` | Bold (`700`) | Wiki article titles, Onboarding welcome, PPT slide titles |
| Section Title | `18–19px` | Bold (`700`) | Library name, Reader book title, Settings category title, Health header |
| Body (Reading) | `14.5–15px` | Regular (`400`) | Rendered Markdown articles in Wiki (`阅读`/`分栏`), Thread answers, MD Outputs, Reader passages (`MaxWidth(720–760)`) |
| Body (UI) | `13–13.5px` | Regular / Bold | Navigation rows, setting labels, card titles |
| Secondary / Caption | `11.5–12px` | Regular / Bold | Subtitles, filter hints, sort selectors, status bar items |
| Mono Badge | `10.5–11px` | SemiBold (`600`) | `CiteChip`, `Keycap`, config keys, anchor IDs |

## Layout

- **Minimum Window**: `1080 × 680` (default `1340 × 860`), 1px hairline borders separating structural panes (`Sidebar 232px` | `Top Tabs 40px` + `Main Workspace` | optional `Companion Inspector` via `v.Splitter` | `Status Bar 28px`).
- **Cross-Platform Titlebar Insets (`app.TitlebarInsets()`)**:
  - **macOS (`leading ≈ 70, trailing = 0`)**: Sidebar top 40px bar reserves `leading + 8` on the left for system traffic lights; when the sidebar is collapsed, `drawTopTabsBar` shifts left padding to `leading + 12`.
  - **Windows & Linux (`leading = 0, trailing ≈ 138`)**: Sidebar top bar sits flush (`12px` left pad, zero wasted gap); `drawTopTabsBar` reserves `trailing + 12` on the right so the Companion Inspector button and tabs never collide with Viva's minimize/maximize/close buttons, and `WindowControlsStyle` tracks Light/Dark theme changes dynamically.
- **Tab Overflow**: `drawTopTabsBar` displays up to 5 open tabs centered around the active tab plus a `+N` cycle pill when more tabs are open, preventing clipping at `1080px`.
- **Reading Measure**: Editorial columns (Wiki, Reader, Thread, Outputs, Settings) cap width at `720–780px` with `36px` horizontal padding.

## Elevation & Depth

Ardea uses **tonal layering and 1px hairline borders** (`tok.Border`, `tok.BorderSub`) rather than heavy drop shadows:
- Level 0 (`Rail`): `#f4f1ea` / `#1a1f23` — shell chrome (sidebar, tab strip, status bar).
- Level 1 (`Bg`): `#fcfbf8` / `#14181b` — active workspace & reading ground (visually continuous with the active top tab).
- Level 2 (`Card` / `Surface`): `#ffffff` / `#1e2429` — interactive cards, book covers, PPT stage, settings cards.
- Level 3 (`Modal` / `Popover`): Command Palette (`v.Modal`) and Knowledge Map Display/Physics drawer.

## Shapes

- `4–5px`: `CiteChip`, `Keycap`, format badges (`EPUB`, `PDF`, `MD`).
- `6–7px`: Sidebar nav items, top tab pills, segmented toggles, filter chips.
- `8–10px`: Standard cards, inputs, drawers, library book cards.
- `12px`: Thread composer, PPT slide stage, empty state panels.
- `999px`: Status dots and `Pill` badges.

## Components

- **`CiteChip`**: Signature provenance anchor (`[^anchor_id]`). Resting state uses `AccentSoft` + `AccentText`; active/inspected state switches to `WarnBg` + `WarnFg` with matching border.
- **`Keycap`**: Monospace keyboard shortcut badge formatted natively per OS via `views.FormatChord` (`⌘K`, `⇧⌘I`, `⌃Tab` on macOS vs `Ctrl+K`, `Ctrl+Shift+I`, `Ctrl+Tab` on Windows/Linux).
- **Library Shelf & Sorting**: Deterministic 5-palette publisher covers with 3px spine strip, geometric line artwork, import date metadata, and sort presets (`imported_desc` default, `imported_asc`, `title_asc`, `author_asc`, `sections_desc`, `anchors_desc`).
- **Markdown Wiki Reader & Split Editor**: Continuous `components.MarkdownView` prose rendering (`RenderMarkdownBlock`) converting `[^anchor_id]` citations, `[[wikilinks]]`, and `> [!callout]` callouts, paired with `阅读` / `分栏` / `源码` editor modes and Markdown formatting toolbar.
- **Codex-Style Q&A Thread**: Centered `760px` stream with floating rounded composer (`Model` + `Book scope` pickers, `Cmd/Ctrl+Enter` send) and a left vertical turn-rhythm bar for click-to-jump turn navigation.
- **Knowledge Map & Context Menu**: GPU `gfx.Canvas` force-directed graph (Barnes-Hut quadtree repulsion + Hooke springs + cluster centroids + node pinning) with zoom-LOD collision-free labels, hover neighborhood spotlight, bidirectional arrows, collapsible Display/Physics drawer, and right-click context menu (`v.ContextMenuAt`) for node and canvas actions.
- **Editable Schema & Prompts**: In Settings -> `Schema 与提示词`, manage `schema/page-types/*.toml`, `schema/prompts/*.md`, and `schema/wiki.toml` with default-template reset and atomic reload.
- **Companion Inspector**: Context-aware right split pane showing **原文 / 观点** (with `needs_review` old/new diff) outside Reader, and **反链 / 批注** inside Reader.

For Viva framework capability limits and workarounds discovered on `v0.7.1`, see [docs/viva-gaps.md](file:///Users/linzhikai/Dev/Github/ardea/docs/viva-gaps.md).

## Do's and Don'ts

- **Do** use `views.CiteChip`, `views.Keycap`, `views.Pill`, `views.StatusDot`, and `views.EmptyState` instead of one-off badges or empty panels.
- **Do** read `app.TitlebarInsets()` and use `views.ShortcutHint(...)` for all chrome spacing and shortcut labels — never hardcode macOS traffic-light padding or `"⌘K"`.
- **Do** keep Wiki `consensus`/`neutral` paragraphs calm directly on `tok.Bg`, reserving tinted callouts (`GapBg`) for stance conflicts and library gaps.
- **Don't** wrap every Reader paragraph in bordered cards.
- **Don't** introduce heavy shadows, gradient text, or emoji icons in place of `ui/views/icons.go` vector strokes.
