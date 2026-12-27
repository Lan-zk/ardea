<div align="center">
  <img src="assets/brand/ardea.svg" alt="Ardea Logo" width="96" />
  <h1>Ardea</h1>
  <p><strong>A local-first knowledge engine for your personal book library—turn ebooks into an evolving Wiki where every claim links back to the exact passage, and your edits are never overwritten.</strong></p>

  <p>
    <img src="https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.27+" />
    <img src="https://img.shields.io/badge/CLI-Zero--CGO-395d6d?style=flat-square" alt="Zero-CGO CLI" />
    <img src="https://img.shields.io/badge/Storage-SQLite%20%2B%20Bleve-6f978e?style=flat-square" alt="SQLite + Bleve" />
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
    <img src="docs/images/hero-banner.png" alt="Ardea — Turn Books into a Verified Personal Wiki" width="880" />
  </p>
</div>

---

**Ardea** (named after the heron genus *Ardea*) is an open-source, local-first knowledge engine built for deep readers, researchers, and writers. Import your books (**EPUB, PDF, Markdown, TXT**), and Ardea organizes them into a living **topic map and structured Wiki**—while checking every citation word-for-word so any point in your Wiki or Q&A jumps straight back to the exact passage and surrounding context in the original book.

---

## Why Ardea?

Most RAG frameworks and "Chat with PDF" tools are built for one-off document lookup, not a personal library you read, cross-reference, and annotate over years:

| Area | Typical Chunk-Based RAG | Ardea |
| :--- | :--- | :--- |
| **Where Your Data Lives** | Locked inside vector databases or opaque server state | **Plain files first, rebuildable indexes**: original books, parsed files, cards, and Markdown Wiki live in ordinary local files; `.ardea/` indexes can be deleted and rebuilt anytime |
| **Citation Reliability** | Relies on prompt `[1]` tags or loose chunk IDs | **Word-for-word quote verification**: every citation is checked against exact source paragraphs and footnotes, and automatically flagged for review if a re-parse shifts the text |
| **Author Stance** | Often flattens criticism or quotations into the author's own view | **Explicit stance tracking**: distinguishes whether an author endorses, refutes, reports, or ironically mentions an idea—with context checks to catch inverted attributions |
| **Manual Edits** | Regenerating pages silently wipes out your own notes | **Your edits stay yours**: lock full pages, rewrite sections, or add manual footnotes; rebuilds and saved Q&A merge cleanly around your writing |
| **Runtime & Setup** | Heavy Python/Docker stacks or external database services | **Single Go binary, zero external services**: built-in `SQLite` and `Bleve` (no CGO needed, zero vector database or embedding dependency), optional PDF parser plugins, plus a native GPU desktop app (`viva`) |

---

## Key Features

- **Zero-Token Import & Offline Search**: Import Markdown, TXT, EPUB, and text PDFs without spending a single LLM token. Search right away with the two-engine lexical & concept-bridge index (`SQLite` + `Bleve` with `gse`, CJK Bigram, bridged `CanonicalKey`/aliases, and 1-hop human SKOS), inspect hit evidence with `--explain` (`exact_phrase`, `heading_match`, `concept_bridge`, `lexical_bm25`), optionally add bounded-weight Fast LLM expansion with `--expand`, and open any passage in full context with `ardea read`.
- **Four-Stage Wiki Builder (`S1`–`S4`)**:
  - `S1` extracts structured section cards with exact quotes and optional `CanonicalKey`/`Aliases` bridges (resumable if interrupted, zero embeddings).
  - `S2` discovers concept candidates across 4 channels (bilingual pairs, `CanonicalKey`/`Aliases` bridges, lexical morphology, and bucketed Fast LLM discovery), runs domain-split & unified LLM adjudication, and separates homonyms cleanly via `curation/merges.yaml`.
  - `S3` clusters topics (Louvain) from work-saturated co-occurrence, bounded structural affinity (secondary tags / human SKOS), and Fast LLM orphan cluster assignment, updating `wiki/index.md` from actual files on disk.
  - `S4` compiles source, concept, and topic Wiki pages from verified citations only—splitting large concepts into focused subpages (`_d1`, `_d2`, ...) via structured Fast LLM subdimension grouping (with lossless Go-side coverage fallback) instead of compressing away detail.
- **Citations That Survive Re-parsing**: Re-parse a book later with a better parser without breaking your notes. Unchanged quotes stay `active`, shifted or OCR-edited passages preserve the original quote and surface candidates as `needs_review`, and missing passages are clearly marked `orphaned`—covering both body text and footnotes.
- **Edit-Safe Wiki**: Add `locked: true` to freeze an entire page, or freely edit preambles, sections, and numbered footnotes (`[^1]`). Incremental rebuilds, single-page refreshes, and `query --save` all keep your writing untouched.
- **Book-Scoped Q&A & Library Audits**: Restrict answers to specific books with `--book`, pass full Wiki sections to the model instead of mid-paragraph cuts, and clearly flag any unverified or out-of-scope citation (`【待核实：原引用无效】`). Run `lint --deep --counterfactual` to catch dead links, stale pages, and inverted author stances.
- **Reliable Local Storage & Credential Safety**: Cross-process file locking (`.ardea.lock`) prevents concurrent write conflicts; `reindex` builds in a temporary directory before swapping cleanly and recovers automatically after crashes; book deletion is resumable. API keys live separately in `0600` `.ardea.credentials.toml` and detach automatically when you switch endpoints.
- **Open Integrations**: Built-in **HTTP/SSE local API**, **MCP server** (5 tools for external AI assistants), **Obsidian / offline HTML export**, an optional **Docling** plugin for scanned or multi-column PDFs, and a cross-platform native GPU desktop app built with [`vivaui/viva`](https://github.com/vivaui/viva).

---

## Architecture

Ardea keeps **your core files and notes** strictly separate from **local search indexes**:

<div align="center">
  <img src="docs/images/architecture.png" alt="Ardea Architecture" width="880" />
</div>

- **Core Files (Plain files, easy to back up or version with Git)**: content-addressed source books (`sources/sha256/`), parsed document structure (`build/doc-ir/`), section cards (`build/cards/`), citation records (`build/anchors/`), topic map (`build/map.json`), and Markdown Wiki pages (`wiki/**/*.md`).
- **Rebuildable Indexes (`.ardea/`, regenerated offline anytime via `ardea reindex`)**: `SQLite` (books, paragraphs, citation states, backlinks, and job progress) and `Bleve` (full-text search with `gse` + CJK Bigram, concept IDs, bridged aliases, and 1-hop human SKOS)—zero vector index, zero embedding shards.

<details>
<summary>Editable Mermaid Architecture Diagram</summary>

```mermaid
flowchart TB
    subgraph Entry["1. Entrypoints"]
        CLI["CLI (cmd/ardea)"]
        HTTP["HTTP / Unix Socket + SSE (internal/api)"]
        MCP["MCP Server (internal/mcp)"]
        UI["Desktop App (cmd/ardea-desktop)"]
        UI --> HTTP
    end

    subgraph Control["2. Core Services & Citation Grounding"]
        SVC["Service Layer (internal/service)\nAddBook / RemoveBook / Search / Read / Reindex"]
        LIB["Library & Locking (internal/library)\nFile Lock (.ardea.lock) · Source Archive · Key Isolation"]
        PARSER["Parsers (internal/parser)\nEPUB / PDF / MD / TXT / External Plugins"]
        ANCHOR["Citation Anchors (internal/anchor)\nWord-for-Word Matching / Re-parse Migration"]
        WIKI["Edit Protection (internal/wiki)\nPage Locks / Human Section Merging"]
        SVC --> LIB
    end

    subgraph Engine["3. Wiki Builder & Q&A Engine (internal/pipeline)"]
        S1["S1 Section Cards & Bridges"] --> S2["S2 4-Channel Merge & Disambiguate"] --> S3["S3 Topic Map & Index Update"] --> S4["S4 Verified-Citation Wiki Build"]
        QUERY["Scoped Q&A (query.go)\nFull Wiki Sections + Cards + Source Context"]
        LINT["Library Audit (lint.go)\nCitations / Dead Links / Stance Checks"]
        LLM["Model Client & Budgets (internal/llm)\nReal-Model Checks / Key Isolation / Response Cache"]
    end

    subgraph Storage["4. Dual-Layer Storage"]
        Truth["Core Files (Plain Files)\nsources/sha256 · build/{doc-ir,cards,anchors,map.json} · wiki/*.md"]
        Derived["Rebuildable Indexes (.ardea/)\nSQLite · Bleve Full-Text"]
        Truth -. "ardea reindex (offline)" .-> Derived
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
- **A single OpenAI-compatible Chat/Reasoning endpoint** for `build`, `query`, `lint --deep`, and optional `search --expand` (zero Embedding model required).
  *(Importing books `add`, listing `books`, reading passages `read`, exporting `export`, default `search`, and offline `reindex` use **zero LLM tokens** and work completely offline.)*

### 1. Build & Initialize a Library

```bash
# Build a single pure-Go binary (no CGO)
CGO_ENABLED=0 go build -o bin/ardea ./cmd/ardea

# Create a self-contained library folder
./bin/ardea init ./my-library
```

### 2. Import Books & Search Offline (Zero Tokens)

```bash
# Import EPUB, PDF, Markdown, or TXT files
./bin/ardea -L ./my-library add /path/to/book1.epub /path/to/book2.pdf

# List books, search offline with hit evidence, and read passages with surrounding context
./bin/ardea -L ./my-library books ls
./bin/ardea -L ./my-library search --explain "grace"
./bin/ardea -L ./my-library read <anchor_id_or_book:seq>
```

### 3. Configure Models & Build Your Wiki

Configure `[llm]` in `my-library/ardea.toml` (single Chat/Reasoning model; no `[embedding]` section needed). Keep API keys in `my-library/.ardea.credentials.toml` (`0600` permissions) or environment variables—or import endpoints directly from Magpie:

```bash
# Inspect config (keys are always hidden) and test model connectivity
./bin/ardea -L ./my-library config show
./bin/ardea -L ./my-library config test

# Estimate token usage and cost before spending
./bin/ardea -L ./my-library build --mode preview --dry-run

# Run a full build (S1–S4) with a hard USD budget cap
./bin/ardea -L ./my-library build --mode full --budget 2.0

# Browse the topic map and generated Wiki pages
./bin/ardea -L ./my-library map --depth 2
./bin/ardea -L ./my-library wiki ls
```

### 4. Ask Questions, Audit, Serve & Export

```bash
# Ask a book-scoped question and save the answer to wiki/syntheses/
./bin/ardea -L ./my-library query --book <book_id> --save "grace-and-freedom" "How does the author distinguish grace and freedom?"

# Check citations, dead links, stale pages, and possible stance inversions
./bin/ardea -L ./my-library lint
./bin/ardea -L ./my-library lint --deep --counterfactual

# Start the local HTTP/SSE API server or stdio MCP server
./bin/ardea -L ./my-library serve --addr 127.0.0.1:7331
./bin/ardea -L ./my-library mcp

# Export to an Obsidian vault or standalone offline HTML site
./bin/ardea -L ./my-library export --format obsidian --out ./vault-out
./bin/ardea -L ./my-library export --format html --out ./site-out

# Rebuild all local indexes (.ardea/) offline with zero model calls
./bin/ardea -L ./my-library reindex
```

### Optional: Native Desktop App & Complex PDF Plugin

```bash
# Launch the native GPU desktop app (built with vivaui/viva)
go run ./cmd/ardea-desktop -L ./my-library

# Package the macOS Dev app and link ~/.local/bin/ardea
bash scripts/install_dev_app.sh
```

For scanned or multi-column academic PDFs, you can enable the optional Docling plugin—see [plugins/parser-docling/README.md](plugins/parser-docling/README.md).

---

## Library Directory Layout

```text
my-library/
├── ardea.toml                # Library, model, search & build settings (no plaintext keys)
├── .ardea.credentials.toml   # Isolated API keys (0600 permissions, gitignored)
├── .ardea.lock               # Cross-process write lock (gitignored)
├── sources/sha256/           # Original book files archived by content hash
├── build/                    # Parsed & extracted data (doc-ir, cards, anchors, map.json)
├── wiki/                     # Generated Wiki pages & your own notes (index.md, concepts/, sources/, ...)
├── schema/                   # Page templates, prompts & build rules
├── curation/                 # Manual rules: aliases.yaml, merges.yaml (disambiguation), pins.yaml
└── .ardea/                   # Local search & metadata indexes (safe to delete & rebuild via reindex)
```

---

## CLI & MCP Reference

<details>
<summary>CLI Commands (cmd/ardea)</summary>

| Command | Description |
| :--- | :--- |
| `init [dir]` | Initialize a new self-contained Ardea library |
| `add <path...>` | Archive source books and index them with zero tokens (`--reparse`, `--parser`) |
| `books ls \| rm <book_id>` | List imported books or safely remove a book and its indexed data |
| `search <query>` | Run lexical & concept-bridge search with optional `--expand` (bounded Fast LLM term expansion) and `--explain` (hit evidence breakdown) (`--book`, `--genre`, `--limit`) |
| `read <ref>` | Read an `anchor_id`, `book_id:seq`, or `block_id` with surrounding paragraphs and footnotes |
| `build` | Run the four-stage Wiki build (`--mode full\|preview`, `--budget`, `--dry-run`, `--force`) |
| `map` | Print the multi-level topic and concept map |
| `wiki ls \| rebuild <slug>` | List Wiki pages or rebuild a specific page (marked so future runs keep it) |
| `query <question>` | Ask questions grounded in Wiki pages, cards, and source context (`--book`, `--save`) |
| `lint` | Audit broken citations, dead links, stale pages, and stance mismatches (`--deep`, `--counterfactual`) |
| `reindex` | Rebuild `.ardea/` (`SQLite + Bleve`) strictly offline with zero model calls |
| `serve` | Start the local HTTP / Unix-socket API server with SSE progress updates |
| `mcp` | Start the stdio MCP server for external AI clients |
| `export` | Export your Wiki to Obsidian Markdown or standalone offline HTML |
| `config show \| import-magpie \| test` | View redacted settings, import endpoints from Magpie, or test connectivity |

</details>

<details>
<summary>MCP Tools (internal/mcp)</summary>

| Tool | Purpose |
| :--- | :--- |
| `search_library` | Run lexical and concept-bridge search across your library (with optional term expansion and evidence breakdown) |
| `get_knowledge_map` | Fetch the multi-level topic and concept tree |
| `read_wiki_page` | Read a compiled Wiki page by slug |
| `read_anchor_window` | Read an exact passage with surrounding context, footnotes, and backlinks |
| `query_library` | Run verified Q&A with optional `--book` scoping |

</details>

---

## Design Principles & Local Tests

Ardea holds a few strict guarantees documented in [docs/architecture/contracts.md](docs/architecture/contracts.md):

- **Real models only**: Production builds, deep audits, research Q&A, and optional `search --expand` require a real Chat/Reasoning endpoint. Ardea has zero vector/embedding dependency, and import, parsing, default search, reading, and offline `reindex` use zero model calls.
- **No made-up citations or gap-filling**: Quotes that cannot be matched word-for-word in the book never become `active`; topics missing from your library are reported plainly instead of filled in from model memory.
- **Strict book & credential isolation**: `--book` filters constrain both what the model sees and what can be cited; changing `provider` or `base_url` automatically clears old keys and environment bindings.

Run the core test and race suite locally:

```bash
CGO_ENABLED=0 go test -count=1 ./cmd/ardea ./internal/...
go test -race -count=1 ./internal/anchor ./internal/api ./internal/export ./internal/library ./internal/llm ./internal/parser ./internal/pipeline ./internal/service ./internal/storage/... ./internal/wiki ./internal/eval
```

---

## Documentation

- **Architecture Design Spec (v1.1)**: [docs/architecture/design.md](docs/architecture/design.md)
- **Core Behavioral Contracts**: [docs/architecture/contracts.md](docs/architecture/contracts.md)
- **Templates & Edit-Protection Guide**: [docs/guides/schema-customization.md](docs/guides/schema-customization.md)
- **Implementation Roadmap**: [docs/plan/implementation-plan.md](docs/plan/implementation-plan.md)
- **Open-Source RAG Benchmarks & Notes**: [docs/research/repos/README.md](docs/research/repos/README.md)
- **External Agent Skill**: [skills/ardea/SKILL.md](skills/ardea/SKILL.md)
- **Docling PDF Plugin**: [plugins/parser-docling/README.md](plugins/parser-docling/README.md)
- **Full Docs Index**: [docs/README.md](docs/README.md)
