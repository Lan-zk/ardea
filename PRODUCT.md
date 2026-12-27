# Product

<!-- impeccable:product-schema 1 -->

## Platform

adaptive

## Users

Deep readers, researchers, writers, and knowledge workers maintaining personal book collections (EPUB, PDF, Markdown, TXT) across macOS, Windows, and Linux desktops.

## Product Purpose

Ardea is an open-source, local-first personal book knowledge engine. After importing a user's books, it builds a growing knowledge graph and topic-structured LLM-Wiki, enables cross-book grounded Q&A, and produces structured outputs (Markdown syntheses, Marp PPT slides, and comparison outlines) where every claim traces back verbatim to source passages.

Success means a reader can move seamlessly from a synthesized claim or generated slide to the exact verbatim passage in the original book, compare how multiple authors stand on a topic, and preserve human-authored edits without silent overwrites.

## Positioning

- **Verbatim source provenance**: Every citation chip (`[^n]`) resolves to a tracked anchor (`active`, `needs_review`, or `missing`) in the original book and opens in the Companion Inspector or Reader.
- **Explicit stance attribution**: Multi-book synthesis keeps each author's and book's position distinct instead of flattening disagreements into vague summaries.
- **Human-sovereign knowledge**: Users can lock Wiki sections/pages, curate concept merges (`merges.yaml`), and inspect library health (`Lint`) without hidden degradation.
- **No silent fill-in**: Missing coverage is reported as an explicit library gap rather than fabricated from model priors.

## Operating Context

- Local-first library directories (`ardea.toml`, `.ardea.credentials.toml`, `meta.sqlite`, `wiki/`, `export/`).
- Keyboard-first desktop workbench paired with a pure-Go CLI (`ardea`) and local MCP server.
- Extended reading and research sessions in both daylight (light) and low-light (dark) environments.

## Capabilities and Constraints

- **Core CLI**: Pure Go (`CGO_ENABLED=0`) cross-compilable across macOS, Windows, and Linux.
- **Desktop UI**: Native GPU desktop built on `github.com/vivaui/viva` (`v0.6.0`), adapting window chrome, titlebar insets, menus, and keyboard shortcuts per OS.
- **Model contract**: Zero-vector architecture (`.ardea/` uses `SQLite + Bleve` only). Requires a real Chat/Reasoning model for production builds, deep audits, research Q&A, and optional `search --expand`; import, parsing, default lexical/concept-bridge search, reading, and offline `reindex` require zero model calls. API keys are isolated in `.ardea.credentials.toml` (`0600`).
- **Licensing**: Permissive Go dependencies only (MIT / BSD / Apache-2.0); no GPL/AGPL dependencies.

## Brand Commitments

- **Name**: Ardea (from *Ardea*, the heron genus).
- **Mark**: Existing heron vector emblem ([ardea.svg](assets/brand/ardea.svg)) with Deep Heron Slate-Teal (`#395d6d`), Sage Wing (`#6f978e`), Warm Ochre Beak (`#d4944b`), and Archival Paper (`#f6f2e9`).
- **Visual Direction**: *Heron Study (苍鹭编研室)* — Codex/Orca-grade operational workstation precision paired with warm archival paper neutrals, deep heron teal accents, and calm editorial reading columns.

## Evidence on Hand

- Brand SVG emblem: [assets/brand/ardea.svg](assets/brand/ardea.svg)
- Architecture & engineering contracts: [docs/architecture/design.md](docs/architecture/design.md), [docs/architecture/contracts.md](docs/architecture/contracts.md)
- Headless Metal UI audit suite: [ui/app_test.go](ui/app_test.go)

## Product Principles

1. **Knowledge fidelity over technical shortcuts**: Never truncate, flatten stances, or hallucinate missing evidence.
2. **One-click verbatim provenance**: Source verification is always reachable beside reading, Wiki, Q&A, and outputs.
3. **Native platform citizenship**: Window controls, titlebar insets, menus, icons, and shortcut chords feel native on macOS, Windows, and Linux.
4. **Calm editorial reading inside a crisp shell**: Chrome stays structured and scannable while reading columns stay quiet and unhurried.
