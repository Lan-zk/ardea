---
name: ardea
description: Query the user's local Ardea personal book library for source passages, citations, Wiki pages, knowledge maps, and grounded cross-book answers. Use when the user asks what their books say, wants quotes or page references, explores themes across their library, or works with an Ardea library.
---

# Ardea Personal Library

Use the user's local Ardea library as the source of truth for questions about their books. Prefer the read-only MCP tools or CLI; never invent quotes, anchors, or citations.

## Connect

- **MCP (stdio):** configure `ardea -L <library-dir> mcp` as an MCP server (command `ardea`, args `["-L", "/path/to/library", "mcp"]`). Works with Claude Code, Codex, and Antigravity.
- **CLI fallback:** `ardea -L <library-dir> <command>`; add `--json` for structured output.

## Tools and CLI equivalents

| Task | MCP tool | CLI |
| --- | --- | --- |
| Search library | `search_library` (`query`, `mode`: `lexical`/`semantic`/`hybrid`, `limit`) | `ardea -L <dir> search "..." --mode hybrid --limit 10` |
| Browse knowledge map | `get_knowledge_map` (`depth` 1–3) | `ardea -L <dir> map --depth 2` |
| Read a Wiki page | `read_wiki_page` (`slug`) | `ardea -L <dir> wiki ls` / `ardea -L <dir> wiki show <slug>` |
| Read source passage | `read_anchor_window` (`ref`, `window`) | `ardea -L <dir> read <anchor_id\|book_id:seq\|block_id> --window 1` |
| Grounded Q&A | `query_library` (`question`, `save`, `slug`) | `ardea -L <dir> query "..." [--save --slug <slug>]` |
| Verify Wiki integrity | — | `ardea -L <dir> lint` (`--deep` adds LLM stance audit) |

List books with `ardea -L <dir> books ls`. Run `ardea <command> --help` for all flags.

## Workflow

1. **Orient:** call `search_library` for keywords, or `get_knowledge_map` to see themes and concepts.
2. **Read:** call `read_wiki_page` for compiled synthesis. Use `read_anchor_window` with the cited `a_xxxxxxxx` anchor ID (or `book_id:seq` / `block_id`) to verify the exact source text, context, footnotes, and backlinks.
3. **Synthesize:** call `query_library` only for cross-book questions needing a grounded answer; it spends LLM tokens. Pass `save: true` or `slug` only when the user asks to persist the answer.
4. **Cite:** include the anchor ID (`[^a_xxxxxxxx]`) or `book_id:seq` for every factual claim, and distinguish 原文明示 (explicit), 跨书归纳 (cross-book synthesis), and 库中空白 (absent from library).
5. **Respect ownership:** do not edit source books or truth files directly. Use `ardea lint` to find broken anchors, quotes, or missing citations.

If a tool errors or returns no results, report that instead of answering from outside the library.
