<div align="center">
  <img src="assets/brand/ardea.svg" alt="Ardea Logo" width="96" />
  <h1>Ardea</h1>
  <p><strong>A local-first personal book knowledge engine with verbatim provenance and human-sovereign LLM-Wiki.</strong></p>

  <p>
    <img src="https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.27+" />
    <img src="https://img.shields.io/badge/CLI-Zero--CGO-395d6d?style=flat-square" alt="Zero-CGO CLI" />
    <img src="https://img.shields.io/badge/Storage-SQLite%20%2B%20Bleve%20%2B%20HNSW-6f978e?style=flat-square" alt="SQLite + Bleve + HNSW" />
    <img src="https://img.shields.io/badge/Architecture-Local--First-d4944b?style=flat-square" alt="Local-First" />
    <img src="https://img.shields.io/badge/Protocol-HTTP%20%2F%20SSE%20%2B%20MCP-395d6d?style=flat-square" alt="HTTP/SSE + MCP" />
  </p>

  <p>
    <strong>English</strong> | <a href="README-zh.md">简体中文</a>
  </p>

  <p>
    <a href="#why-ardea">Why Ardea</a> ·
    <a href="#key-features">Features</a> ·
    <a href="#architecture">Architecture</a> ·
    <a href="#quickstart">Quickstart</a> ·
    <a href="#cli--mcp-reference">CLI &amp; MCP</a> ·
    <a href="#documentation">Documentation</a>
  </p>

  <p>
    <img src="docs/images/hero-banner.png" alt="Ardea — From Books to Verbatim-Grounded Wiki" width="880" />
  </p>
</div>

---

**Ardea** (named after the heron genus *Ardea*) is an open-source, local-first knowledge engine for deep readers, researchers, and writers. Import your personal books (**EPUB, PDF, Markdown, TXT**), and Ardea compiles a continuously evolving **knowledge map and topic-structured LLM-Wiki**—while enforcing a strict engineering guarantee: **every claim traces back verbatim to an exact passage and surrounding context in the original book.**

---

## Why Ardea?

Most RAG frameworks and "Chat with PDF" tools are built for transient document retrieval, not long-term personal book libraries:

| Dimension | Generic Chunk-Based RAG | Ardea |
| :--- | :--- | :--- |
| **Source of Truth** | Hidden inside vector DBs or opaque server state | **Plain files first**: CAS sources, Doc-IR, JSONL cards/anchors, and `wiki/*.md`; `.ardea/` indexes are 100% rebuildable |
| **Citation Grounding** | Prompt-level `[1]` tags or chunk-ID heuristics | **Programmatic verbatim back-projection**: every anchor (`active` / `needs_review` / `orphaned`) is verified against exact source blocks & footnotes |
| **Author Stance** | Often flattens disagreements or reports into generic summaries | **Explicit stance attribution** (`endorse`, `refute`, `report`, `ironic`) with attribution windows and counterfactual stance-inversion lint |
| **Human Ownership** | Regenerating overwrites manual edits | **Human-sovereign Wiki**: lock pages, edit sections, and preserve manual notes & footnotes across incremental rebuilds |
| **Runtime & Footprint** | Heavy Python/Docker stacks or external DB clusters | **Single zero-CGO Go binary** (`SQLite + Bleve + HNSW`) with optional stdio parser plugins and native GPU desktop (`viva`) |

---

## Key Features

- **Zero-Token Ingest & Hybrid Retrieval**: Import Markdown, TXT, EPUB, and native PDFs with zero LLM tokens. Search immediately with **SQLite + Bleve (`gse` + CJK Bigram) + HNSW** Reciprocal Rank Fusion (`RRF`), or inspect exact passage attribution windows (`ardea read`).
- **Four-Stage Knowledge Compiler (`S1`–`S4`)**:
  - `S1` extracts structured section cards with verbatim quotes and vector embeddings.
  - `S2` merges and disambiguates concepts (with pairwise exclusion rules for homonyms).
  - `S3` builds a hierarchical topic map (`Louvain` clustering) and disk-truth `wiki/index.md`.
  - `S4` compiles source, concept, and topic Wiki pages—automatically splitting oversized hubs into subpages (`_d1`, `_d2`, ...) instead of lossy truncation.
- **Anti-Drift Anchor Lifecycle**: Tracks anchors across book reparses via a three-tier migration pipeline (`active` only on exact verbatim match; `needs_review` on candidate drift; `orphaned` when missing) across both body blocks and footnotes.
- **Human-Sovereign Wiki**: Lock full pages (`locked: true`), annotate preambles or sections, or write manual numbered footnotes (`[^1]`); Ardea preserves human-owned sections verbatim during builds and `query --save`.
- **Scoped Grounded Q&A & Counterfactual Lint**: `query` restricts evidence to `--book` scopes, rejects ungrounded or out-of-scope citations, quarantines unsupported claims (`【待核实：原引用无效】`), and exposes complete Wiki evidence units without mid-paragraph truncation. `lint --deep --counterfactual` audits stance inversions.
- **Crash-Safe Single-Writer Core**: Coordinated by an in-process gate + cross-process OS lock (`.ardea.lock`), staging-directory atomic `reindex` swaps with startup recovery, deletion tombstones, and strict same-origin credential isolation (`.ardea.credentials.toml` `0600`).
- **Open Ecosystem**: Built-in **HTTP/SSE local API**, **MCP server** (`5` library tools), **Obsidian / offline HTML export**, optional **Docling** stdio plugin for complex PDFs, and a cross-platform native GPU desktop workbench powered by [`vivaui/viva`](https://github.com/vivaui/viva).

---

## Architecture

Ardea strictly separates **plain-file truth** from **rebuildable derived indexes**:

<div align="center">
  <img src="docs/images/architecture.png" alt="Ardea Kernel Architecture" width="880" />
</div>

- **Source of Truth (Plain Files, Git/Backup-friendly)**: Content-addressed source books (`sources/sha256/`), canonical `Doc-IR` (`build/doc-ir/`), section cards (`build/cards/`), anchor truth logs (`build/anchors/`), concept map (`build/map.json`), and human+machine Wiki pages (`wiki/**/*.md`).
- **Derived Indexes (`.ardea/`, Rebuildable anytime via `ardea reindex`)**: `SQLite` (books, blocks, 3-state anchors with triggers, `AnchorActive`-only backlinks, jobs), `Bleve` (`gse` + CJK Bigram + disambiguated concept IDs), and `HNSW` (content-digest `.manifest.json` + 5-field vector space provenance).

<details>
<summary>Editable Mermaid Architecture Diagram</summary>

```mermaid
flowchart TB
    subgraph Entry["1. Entrypoints"]
        CLI["CLI (cmd/ardea)"]
        HTTP["HTTP / Unix Socket + SSE (internal/api)"]
        MCP["MCP Server (internal/mcp)"]
        UI["Desktop UI (cmd/ardea-desktop)"]
        UI --> HTTP
    end

    subgraph Control["2. Control & Grounding"]
        SVC["Service (internal/service)\nAddBook / RemoveBook / Search / Read / Reindex"]
        LIB["Library & Lock (internal/library)\n.ardea.lock (In-proc + OS Flock/LockFileEx)\nCAS Archive / Credential Isolation"]
        PARSER["Parsers (internal/parser)\nEPUB / PDF / MD / TXT / Stdio Plugins"]
        ANCHOR["Anchors (internal/anchor)\nVerbatim Back-Projection / 3-Tier Migration"]
        WIKI["Human Ownership (internal/wiki)\nLocked Pages / Human Section Merging"]
        SVC --> LIB
    end

    subgraph Engine["3. Knowledge Engine (internal/pipeline)"]
        S1["S1 Cards & Embeddings"] --> S2["S2 Concept Merge & Disambiguate"] --> S3["S3 Topic Map & Disk-Truth Index"] --> S4["S4 Active-Only Wiki Compiler"]
        QUERY["Scoped Q&A (query.go)\nComplete Wiki Units + Cards + Windows"]
        LINT["Audit (lint.go)\nStatic / Deep / Counterfactual Stance Check"]
        LLM["LLM & Budget (internal/llm)\nReal-Model Gate / Same-Origin Auth / v2 Cache"]
    end

    subgraph Storage["4. Dual-Layer Storage"]
        Truth["Source of Truth (Plain Files)\nsources/sha256 · build/{doc-ir,cards,anchors,map.json} · wiki/*.md"]
        Derived["Derived Indexes (.ardea/, Rebuildable)\nSQLite + Triggers · Bleve (gse+Bigram) · HNSW + SHA256 Manifest"]
        Truth -. "ardea reindex" .-> Derived
    end

    Entry --> Control
    Control --> Engine
    Engine --> Storage
```

</details>

---

## Quickstart

### Prerequisites

- **Go 1.27+** (`CGO_ENABLED=0` supported for the core CLI)
- **OpenAI-compatible Chat + Embedding endpoints** for `build`, `query`, `lint --deep`, and semantic search.
  *(Book ingestion `add`, `books`, `read`, `export`, and `search --mode lexical` require **zero LLM tokens**.)*

### 1. Build & Initialize a Library

```bash
# Build pure-Go single binary (zero CGO)
CGO_ENABLED=0 go build -o bin/ardea ./cmd/ardea

# Initialize a self-contained library directory
./bin/ardea init ./my-library
```

### 2. Import Books & Search Offline (Zero Tokens)

```bash
# Import EPUB, PDF, Markdown, or TXT files
./bin/ardea -L ./my-library add /path/to/book1.epub /path/to/book2.pdf

# Inspect books, run lexical search, and read verbatim attribution windows
./bin/ardea -L ./my-library books ls
./bin/ardea -L ./my-library search --mode lexical "grace"
./bin/ardea -L ./my-library read <anchor_id_or_book:seq>
```

### 3. Configure Models & Build the LLM-Wiki

Configure `[llm]` and `[embedding]` in `my-library/ardea.toml` (keep secrets in `my-library/.ardea.credentials.toml` with `0600` permissions or environment variables, or import directly from Magpie):

```bash
# Inspect or test live connectivity (keys are always redacted in output)
./bin/ardea -L ./my-library config show
./bin/ardea -L ./my-library config test

# Estimate token & USD cost before spending
./bin/ardea -L ./my-library build --mode preview --dry-run

# Run full S1–S4 build with a hard USD budget cap
./bin/ardea -L ./my-library build --mode full --budget 2.0

# Browse the hierarchical concept map and generated Wiki pages
./bin/ardea -L ./my-library map --depth 2
./bin/ardea -L ./my-library wiki ls
```

### 4. Grounded Q&A, Audit, Serve & Export

```bash
# Book-scoped Q&A saved back into wiki/syntheses/
./bin/ardea -L ./my-library query --book <book_id> --save "grace-and-freedom" "How does the author distinguish grace and freedom?"

# Static + deep + counterfactual stance-inversion audit
./bin/ardea -L ./my-library lint
./bin/ardea -L ./my-library lint --deep --counterfactual

# Start local HTTP/SSE API server or stdio MCP server
./bin/ardea -L ./my-library serve --addr 127.0.0.1:7331
./bin/ardea -L ./my-library mcp

# Export to Obsidian vault or standalone offline HTML
./bin/ardea -L ./my-library export --format obsidian --out ./vault-out
./bin/ardea -L ./my-library export --format html --out ./site-out

# Rebuild all derived indexes (.ardea/) cleanly from plain-file truth
./bin/ardea -L ./my-library reindex
```

### Optional: Native Desktop UI & Complex PDF Plugin

```bash
# Run the native GPU desktop workbench (powered by vivaui/viva)
go run ./cmd/ardea-desktop -L ./my-library

# Package macOS Dev app & link ~/.local/bin/ardea
bash scripts/install_dev_app.sh
```

For scanned or multi-column academic PDFs, configure the optional Docling stdio plugin—see [plugins/parser-docling/README.md](plugins/parser-docling/README.md).

---

## Library Directory Layout

```text
my-library/
├── ardea.toml                # Non-secret library, LLM, embedding, search & build config
├── .ardea.credentials.toml   # Isolated API keys (0600, gitignored)
├── .ardea.lock               # Cross-process single-writer OS lock (gitignored)
├── sources/sha256/           # Content-addressed original book files
├── build/                    # Plain-file intermediate truth (Doc-IR, cards, anchors, map.json)
├── wiki/                     # Human + machine co-governed Markdown Wiki (index.md, concepts/, sources/, ...)
├── schema/                   # Page types, prompts & wiki rules
├── curation/                 # Manual aliases.yaml, merges.yaml (disambiguate), pins.yaml
└── .ardea/                   # Rebuildable derived indexes (meta.sqlite, bleve/, vectors.hnsw)
```

---

## CLI & MCP Reference

<details>
<summary>CLI Commands (cmd/ardea)</summary>

| Command | Description |
| :--- | :--- |
| `init [dir]` | Scaffold a new self-contained Ardea library |
| `add <path...>` | Archive source books in CAS and index into Doc-IR, SQLite & Bleve (`--reparse`, `--parser`) |
| `books ls \| rm <book_id>` | List indexed books or idempotently remove a book and its derived artifacts |
| `search <query>` | Search via `lexical`, `semantic`, or `hybrid` RRF (`--book`, `--genre`, `--limit`) |
| `read <ref>` | Read an `anchor_id`, `book_id:seq`, or `block_id` with surrounding window & footnotes |
| `build` | Run S1–S4 pipeline (`--mode full\|preview`, `--budget`, `--dry-run`, `--force`) |
| `map` | Display the hierarchical topic & concept map |
| `wiki ls \| rebuild <slug>` | List Wiki pages or force-rebuild a specific page (`OnDemand` preserved) |
| `query <question>` | Ask grounded questions over Wiki, cards & windows (`--book`, `--save`) |
| `lint` | Audit citations, dead links, stale pages & stance inversions (`--deep`, `--counterfactual`) |
| `reindex` | Atomically rebuild `.ardea/` (`SQLite + Bleve + HNSW`) from plain-file truth |
| `serve` | Run local HTTP/Unix-socket API server with SSE build progress |
| `mcp` | Start stdio MCP server for external AI agents |
| `export` | Export Wiki to Obsidian Markdown or standalone offline HTML |
| `config show \| import-magpie \| test` | Inspect redacted config, import endpoints from Magpie, or probe connectivity |

</details>

<details>
<summary>MCP Tools (internal/mcp)</summary>

| Tool | Purpose |
| :--- | :--- |
| `search_library` | Hybrid / lexical / semantic search across indexed books |
| `get_knowledge_map` | Retrieve the hierarchical topic & concept tree |
| `read_wiki_page` | Read a compiled Wiki page by slug |
| `read_anchor_window` | Fetch verbatim passage, surrounding context, footnotes & backlinks |
| `query_library` | Run grounded synthesis Q&A with optional `--book` scoping |

</details>

---

## Engineering Contracts & Verification

Ardea enforces strict knowledge-fidelity invariants documented in [docs/architecture/contracts.md](docs/architecture/contracts.md):

- **No silent degradation**: Production builds and semantic search require real Chat and Embedding models; local hash embeddings are restricted to offline tests or explicit `ARDEA_ALLOW_LOCAL_EMBED=1`.
- **No fabricated citations or gap-filling**: Unverified citations cannot become `active`; unindexed or omitted evidence is surfaced explicitly rather than synthesized as fact.
- **Per-book & per-origin isolation**: `--book` filters isolate both model inputs and final citation backfill; switching `provider` or `base_url` clears stored keys and env bindings.

Run the core test & race suite locally:

```bash
CGO_ENABLED=0 go test -count=1 ./cmd/ardea ./internal/...
go test -race -count=1 ./internal/anchor ./internal/api ./internal/export ./internal/library ./internal/llm ./internal/parser ./internal/pipeline ./internal/service ./internal/storage/... ./internal/wiki ./internal/eval
```

---

## Documentation

- **Architecture Design Spec (v1.1)**: [docs/architecture/design.md](docs/architecture/design.md)
- **Engineering Contracts**: [docs/architecture/contracts.md](docs/architecture/contracts.md)
- **Schema & Human Ownership Guide**: [docs/guides/schema-customization.md](docs/guides/schema-customization.md)
- **Implementation Roadmap**: [docs/plan/implementation-plan.md](docs/plan/implementation-plan.md)
- **Open-Source RAG Benchmarks & Analysis**: [docs/research/repos/README.md](docs/research/repos/README.md)
- **External Agent Skill**: [skills/ardea/SKILL.md](skills/ardea/SKILL.md)
- **Docling PDF Plugin**: [plugins/parser-docling/README.md](plugins/parser-docling/README.md)
- **Full Docs Index**: [docs/README.md](docs/README.md)
