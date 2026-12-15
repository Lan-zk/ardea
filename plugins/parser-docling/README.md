# ardea-parser-docling

Optional external parser plugin for Ardea. It speaks newline-delimited JSON-RPC 2.0 over stdin/stdout (`plugin.describe`, `plugin.parse`) and converts layout-aware documents (including two-column PDFs, page labels, and footnotes) into Ardea Canonical Document IR JSON.

Without the `docling` extra installed, `.txt`/`.md`/UTF-8 inputs still parse through the bundled plain-text fallback, so the stdio integration works with plain `python3`.

## Install

Using [uv](https://docs.astral.sh/uv/) from the repository root:

```bash
cd plugins/parser-docling
uv sync --extra docling
```

Or with pip:

```bash
pip install -e 'plugins/parser-docling[docling]'
```

The `docling` extra is optional; omit `--extra docling` for text-only fallback mode.

## Configure `ardea.toml`

Add the plugin under `[plugins]`:

```toml
[plugins.docling]
command = "uv"
args = ["run", "--project", "plugins/parser-docling", "ardea-parser-docling"]
extensions = [".pdf", ".docx"]
timeout_sec = 300
```

Then parse a book with `ardea add <path> --parser docling` (or list `.pdf` in the plugin's extensions and use `--parser auto`).

## Protocol

- `plugin.describe` returns `{name, version, extensions, capabilities}`.
- `plugin.parse` receives `{source_path, book_id, revision_id, options}` and returns inline Canonical Document IR JSON.
- Progress lines are written to `stderr`; stdout is reserved for JSON-RPC responses.

## Testing without Docling

Set `ARDEA_DOCLING_TEST_TEXT=1` to force the plain-text fallback for any file (useful for fixtures with a `.pdf` extension in CI). Binary PDF/DOCX inputs without Docling installed return a structured JSON-RPC error (`-32001`) instead of guessing.

## Notes

- Docling extraction maps layout items in reading order: titles/section headers become `heading` blocks, body items become `paragraph`/`entry`/`table`/`quote` blocks with `p. <page>` labels, and `footnote` items are emitted in the IR `footnotes` array.
- Footnotes extracted by Docling are separated from the body; automatic body-to-footnote reference linking is left to the source document's inline markup (plain-text fallback supports Markdown `[^label]` references and definitions).
- Section IDs and block IDs are deterministic per revision (`<revision>_s0001`, `<revision>_blk000001`, `<revision>_fn000001`).
