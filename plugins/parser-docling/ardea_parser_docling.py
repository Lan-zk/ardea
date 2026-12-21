#!/usr/bin/env python3
"""Ardea file-batch parser backed by Docling."""

import argparse
import tempfile
from pathlib import Path
import json
import os
import re
import sys
import unicodedata


__version__ = "0.2.0"
PLUGIN_NAME = "docling"

TEXT_EXTENSIONS = {".txt", ".text", ".md", ".markdown"}
MD_HEADING_RE = re.compile(r"^(#{1,6})\s+(.*?)\s*#*\s*$")
CHAPTER_RE = re.compile(r"^(第[零〇一二三四五六七八九十百千万两0-9０-９ ]+章|chapter\s+\S+)", re.IGNORECASE)
FOOTNOTE_DEF_RE = re.compile(r"^\[\^([^\]\s]+)\]:\s*(.*)$")
FOOTNOTE_REF_RE = re.compile(r"\[\^([^\]\s]+)\]")

DOCLING_MARKER = re.compile(r"\[\d+\]|\^\d+|[①-⑳]|[⁰¹²³⁴⁵⁶⁷⁸⁹]+")
DOCLING_NOTE_NUMBER = re.compile(r"\d+")


def _marker_number(match):
    # NFKC turns circled and superscript numbers into ordinary digits.
    return unicodedata.normalize("NFKC", match[0].strip("[]^"))


HEADING_LABELS = {"title", "section_header"}
FOOTNOTE_LABELS = {"footnote"}
SKIP_LABELS = {"page_header", "page_footer", "picture", "figure"}
KIND_BY_LABEL = {
    "text": "paragraph",
    "paragraph": "paragraph",
    "list_item": "entry",
    "checkbox_selected": "entry",
    "checkbox_unselected": "entry",
    "code": "paragraph",
    "formula": "paragraph",
    "caption": "paragraph",
    "reference": "paragraph",
    "key_value_region": "table",
    "table": "table",
    "quote": "quote",
}


def progress(percent, message):
    print("ARDEA_PROGRESS", json.dumps({"percent": percent, "message": message}),
          file=sys.stderr, flush=True)


def read_utf8(path):
    with open(path, "r", encoding="utf-8-sig") as handle:
        return handle.read()


def _make_text_block(raw, kind, level, known_labels):
    refs = []
    if known_labels:
        def repl(match):
            label = match.group(1)
            if label in known_labels:
                refs.append(label)
                return ""
            return match.group(0)
        raw = FOOTNOTE_REF_RE.sub(repl, raw)
    text = raw.strip()
    if not text:
        return None
    return {
        "kind": kind,
        "raw_text": text,
        "heading_level": level,
        "footnote_refs": list(dict.fromkeys(refs)),
    }


def parse_plain_text(text):
    footnote_defs = []
    one_pass = []

    for raw_line in text.lstrip("﻿").splitlines():
        line = raw_line.rstrip("\r")
        match = FOOTNOTE_DEF_RE.match(line.strip())
        if match:
            label, note = match.group(1), match.group(2).strip()
            if note:
                footnote_defs.append({"key": label, "label": label, "raw_text": note})
            continue
        one_pass.append(line)

    known_labels = {note["label"] for note in footnote_defs}
    blocks = []
    para_lines = []
    quote_lines = []

    def add_block(raw, kind, level):
        block = _make_text_block(raw, kind, level, known_labels)
        if block is not None:
            blocks.append(block)

    def flush_para():
        if para_lines:
            raw = "\n".join(para_lines)
            para_lines.clear()
            add_block(raw, "paragraph", 0)

    def flush_quote():
        if quote_lines:
            raw = "\n".join(quote_lines)
            quote_lines.clear()
            add_block(raw, "quote", 0)

    for line in one_pass:
        trimmed = line.strip()
        if not trimmed:
            flush_para()
            flush_quote()
            continue
        heading = MD_HEADING_RE.match(trimmed)
        if heading:
            flush_para()
            flush_quote()
            add_block(heading.group(2), "heading", len(heading.group(1)))
            continue
        if CHAPTER_RE.match(trimmed):
            flush_para()
            flush_quote()
            add_block(trimmed, "heading", 1)
            continue
        if trimmed.startswith(">"):
            flush_para()
            quote_lines.append(re.sub(r"^>\s?", "", trimmed))
            continue
        flush_quote()
        para_lines.append(line.rstrip())

    flush_para()
    flush_quote()

    if len(known_labels) != len(footnote_defs):
        raise ValueError("duplicate markdown footnote label")
    return blocks, footnote_defs


def _item_label(item):
    label = getattr(item, "label", "")
    label = getattr(label, "value", label)
    return str(label).strip().lower()


def _item_text(item, doc):
    text = getattr(item, "text", None)
    if isinstance(text, str) and text.strip():
        return text.strip()
    export = getattr(item, "export_to_markdown", None)
    if callable(export):
        for kwargs in ({"doc": doc}, {}):
            try:
                out = export(**kwargs)
            except TypeError:
                continue
            except Exception:
                break
            if isinstance(out, str) and out.strip():
                return out.strip()
    return ""


def _locations(item):
    locations = []
    for prov in getattr(item, "prov", None) or []:
        page = prov.get("page_no") if isinstance(prov, dict) else getattr(prov, "page_no", None)
        if isinstance(page, int) and page > 0:
            locations.append({"page_index": page})
    return locations


def extract_docling(source_path, converter):
    result = converter.convert(str(source_path))
    doc = getattr(result, "document", result)
    blocks, notes = [], []
    markers, definitions = {}, {}
    items = doc.iterate_items() if hasattr(doc, "iterate_items") else doc.texts
    for entry in items:
        item = entry[0] if isinstance(entry, tuple) else entry
        label = _item_label(item)
        if label in SKIP_LABELS:
            continue
        text = _item_text(item, doc)
        if not text:
            continue
        locations = _locations(item)
        pages = {loc["page_index"] for loc in locations}
        data = {"raw_text": text, "locations": locations}
        if pages:
            data["page_label"] = "p. " + ", ".join(map(str, sorted(pages)))
        if label in FOOTNOTE_LABELS:
            key = f"n{len(notes) + 1}"
            match = DOCLING_MARKER.match(text) or DOCLING_NOTE_NUMBER.match(text)
            data.update(key=key, label=match[0] if match else "")
            notes.append(data)
            if match:
                for page in pages:
                    definitions.setdefault((page, _marker_number(match)), set()).add(key)
            continue
        data["kind"] = KIND_BY_LABEL.get(label, "paragraph")
        if label in HEADING_LABELS:
            level = getattr(item, "level", None)
            data["kind"] = "heading"
            data["heading_level"] = level if isinstance(level, int) and level > 0 else (1 if label == "title" else 2)
        for match in DOCLING_MARKER.finditer(text):
            for page in pages:
                markers.setdefault((page, _marker_number(match)), set()).add(len(blocks))
        blocks.append(data)

    # Accept only unambiguous number matches, independent of reading order.
    for marker, keys in definitions.items():
        targets = markers.get(marker, set())
        if len(keys) == len(targets) == 1:
            refs = blocks[next(iter(targets))].setdefault("footnote_refs", [])
            key = next(iter(keys))
            if key not in refs:
                refs.append(key)
    return blocks, notes, len(getattr(doc, "pages", None) or {})


def parse_request(request, directory):
    if request.get("protocol_version") != 1:
        raise ValueError("expected protocol_version 1")
    source = directory / request["source_path"]
    progress(5, "Reading input")
    if source.suffix.lower() in TEXT_EXTENSIONS or os.getenv("ARDEA_DOCLING_TEST_TEXT") == "1":
        blocks, notes = parse_plain_text(read_utf8(source))
        pages = 0
    else:
        from docling.document_converter import DocumentConverter
        progress(15, "Converting with Docling")
        blocks, notes, pages = extract_docling(source, DocumentConverter())
    if not blocks:
        raise ValueError("no text extracted")
    linked = {ref for block in blocks for ref in block.get("footnote_refs", [])}
    warnings = [f"unmatched footnote {note['key']} retained independently"
                for note in notes if note["key"] not in linked]
    return {"protocol_version": 1, "parser_name": PLUGIN_NAME, "parser_version": __version__,
            "diagnostics": {"page_count": pages}, "blocks": blocks,
            "footnotes": notes, "warnings": warnings}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--request", required=True, type=Path)
    path = parser.parse_args().request.resolve()
    os.dup2(sys.stderr.fileno(), sys.stdout.fileno())
    request = json.loads(path.read_text(encoding="utf-8"))
    output = path.parent / request["output_path"]
    data_dir = os.getenv("ARDEA_PLUGIN_DATA_DIR")
    if data_dir:
        cache = Path(data_dir) / "cache"
        cache.mkdir(parents=True, exist_ok=True)
        os.environ.setdefault("XDG_CACHE_HOME", str(cache))
    result = parse_request(request, path.parent)
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=output.parent, delete=False) as tmp:
        try:
            json.dump(result, tmp, ensure_ascii=False)
            tmp.close()
            os.replace(tmp.name, output)
        finally:
            Path(tmp.name).unlink(missing_ok=True)
    progress(100, "Extraction complete")


if __name__ == "__main__":
    main()
