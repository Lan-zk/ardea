# ardea-parser-docling

Install with `python3 -m pip install '.[docling]'` in this directory. Plain text and Markdown work without the Docling extra.

Register the executable in the machine-local `~/.config/ardea/plugins.toml`. Use absolute paths for scripts and project directories because each invocation has a private working directory.

```toml
[parsers.docling]
command = "ardea-parser-docling"
extensions = [".pdf", ".docx", ".md", ".txt"]
capabilities = ["layout", "ocr", "footnotes"]
allow_auto = false
timeout_sec = 1800
```

Run `ardea add <path> --parser docling`. The library can select this ID with `[parsers]` and `ocr_parser = "docling"`. Automatic OCR requires both local permission and library policy.

## File-batch v1

Invoke `ardea-parser-docling --request /absolute/job/request.json`. Paths in the request are relative to its directory.

```json
{"protocol_version":1,"source_path":"input.pdf","output_path":"result.json","format":"pdf"}
```

The plugin atomically writes extracted blocks, locations, notes and diagnostics to the output file. The host assigns IDs, normalizes text and builds sections. Progress lines start with `ARDEA_PROGRESS ` on stderr. For a local smoke test, set `ARDEA_DOCLING_TEST_TEXT=1` and use UTF-8 input.
