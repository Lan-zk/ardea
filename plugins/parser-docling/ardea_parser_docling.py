#!/usr/bin/env python3
"""Ardea stdio JSON-RPC 2.0 parser plugin backed by Docling.

The plugin speaks newline-delimited JSON-RPC 2.0 on stdin/stdout and emits
progress lines on stderr (captured by Ardea's stdio plugin host). When Docling
is unavailable it falls back to a plain UTF-8 text parser for .txt/.md inputs.
"""

from __future__ import annotations

import hashlib
import json
import os
import re
import sys
import unicodedata
from datetime import datetime, timezone

__version__ = "0.1.0"
PLUGIN_NAME = "docling"

TEXT_EXTENSIONS = {".txt", ".text", ".md", ".markdown"}
DOCLING_FORMATS = {".pdf", ".docx", ".pptx", ".xlsx", ".html", ".htm", ".odt", ".ods", ".odp"}
DOCLING_EXTENSIONS = [
    ".pdf",
    ".docx",
    ".pptx",
    ".xlsx",
    ".html",
    ".htm",
    ".txt",
    ".md",
]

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


class PluginError(Exception):
    def __init__(self, code, message):
        super().__init__(message)
        self.code = int(code)


def progress(message):
    try:
        sys.stderr.write(str(message).strip() + "\n")
        sys.stderr.flush()
    except Exception:
        pass


def _to_int(value, default):
    try:
        if value is None or value == "":
            return default
        return int(value)
    except (TypeError, ValueError):
        return default


def _file_sha256(path):
    try:
        digest = hashlib.sha256()
        with open(path, "rb") as handle:
            for chunk in iter(lambda: handle.read(65536), b""):
                digest.update(chunk)
        return digest.hexdigest()
    except OSError:
        return ""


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
        "text": text,
        "level": level,
        "page": "",
        "ref_labels": refs,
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
                footnote_defs.append({"label": label, "text": note, "page": ""})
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

    unique_notes = []
    seen = set()
    for note in footnote_defs:
        if note["label"] in seen:
            continue
        seen.add(note["label"])
        unique_notes.append(note)
    return blocks, unique_notes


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


def _item_page(item):
    prov = getattr(item, "prov", None)
    if prov:
        first = prov[0]
        page_no = getattr(first, "page_no", None)
        if page_no is None and isinstance(first, dict):
            page_no = first.get("page_no")
        if page_no is not None:
            return "p. %s" % page_no
    return ""


def load_docling_converter():
    try:
        from docling.document_converter import DocumentConverter
    except Exception:
        return None
    try:
        return DocumentConverter()
    except Exception as exc:
        raise PluginError(-32000, "failed to initialize docling: %s" % exc)


def extract_docling(source_path, converter):
    progress("converting document with docling")
    try:
        result = converter.convert(source_path)
        doc = getattr(result, "document", result)
    except Exception as exc:
        raise PluginError(-32000, "docling conversion failed: %s" % exc)

    items = []
    iterate = getattr(doc, "iterate_items", None)
    if callable(iterate):
        for entry in iterate():
            if isinstance(entry, tuple) and len(entry) == 2:
                items.append((entry[0], entry[1]))
            else:
                items.append((entry, 0))
    else:
        for item in getattr(doc, "texts", []) or []:
            items.append((item, 0))

    body_blocks = []
    footnotes = []
    preceding = {}
    markers = {}
    pending = []
    for item, _depth in items:
        label = _item_label(item)
        if label in SKIP_LABELS:
            continue
        text = _item_text(item, doc)
        if not text:
            continue
        page = _item_page(item)
        if label in FOOTNOTE_LABELS:
            footnotes.append({"label": "docling-note-%d" % (len(footnotes) + 1), "text": text, "page": page})
            if page:
                pending.append((footnotes[-1], preceding.get(page)))
            continue
        if label in HEADING_LABELS:
            level = getattr(item, "level", None)
            if not isinstance(level, int) or level <= 0:
                level = 1 if label == "title" else 2
            body_blocks.append({"kind": "heading", "text": text, "level": level, "page": page, "ref_labels": []})
            continue
        kind = KIND_BY_LABEL.get(label, "paragraph")
        body_blocks.append({"kind": kind, "text": text, "level": 0, "page": page, "ref_labels": []})
        if page:
            preceding[page] = body_blocks[-1]
            for marker in DOCLING_MARKER.finditer(text):
                markers[(page, _marker_number(marker))] = body_blocks[-1]

    # Explicit markers can follow a note in Docling's reading order.
    for note, fallback in pending:
        marker = DOCLING_MARKER.match(note["text"]) or DOCLING_NOTE_NUMBER.match(note["text"])
        target = fallback
        if marker:
            target = markers.get((note["page"], _marker_number(marker)), fallback)
        if target is not None:
            target["ref_labels"].append(note["label"])

    progress("extracted %d blocks and %d footnotes" % (len(body_blocks), len(footnotes)))
    return body_blocks, footnotes


def build_document(blocks, params, ext, footnote_defs=None):
    footnote_defs = footnote_defs or []
    options = params.get("options")
    if not isinstance(options, dict):
        options = {}

    book_id = str(params.get("book_id") or "book")
    rev_id = str(params.get("revision_id") or "rev")
    source_path = str(params.get("source_path") or "")
    original_name = str(options.get("original_name") or os.path.basename(source_path) or book_id)
    title = os.path.splitext(original_name)[0] or original_name
    fmt = ext.lstrip(".").lower() or "txt"
    sha = str(options.get("sha256") or _file_sha256(source_path))

    max_runes = _to_int(options.get("section_max_runes"), 6000)
    if max_runes <= 0:
        max_runes = 6000

    scope = (rev_id or book_id or "") + "_"

    blocks = [b for b in blocks if b and str(b.get("text") or "").strip()]
    if not blocks:
        raise PluginError(-32000, "no text extracted")

    block_seq = 0
    for b in blocks:
        block_seq += 1
        b["seq"] = block_seq
        b["block_id"] = "%sblk%06d" % (scope, block_seq)
        b["page"] = str(b.get("page") or "")
        b["level"] = _to_int(b.get("level"), 0)
        b["kind"] = str(b.get("kind") or "paragraph")

    fn_seen = {}
    footnote_objs = []
    fn_seq = 0
    for note in footnote_defs:
        label = str(note.get("label") or "").strip()
        text = str(note.get("text") or "").strip()
        if not label or not text or label in fn_seen:
            continue
        fn_seq += 1
        fid = "%sfn%06d" % (scope, fn_seq)
        fn_seen[label] = fid
        footnote_objs.append({
            "block_id": fid,
            "book_id": book_id,
            "revision_id": rev_id,
            "section_id": "",
            "seq": fn_seq,
            "kind": "footnote",
            "page_label": str(note.get("page") or ""),
            "raw_text": text,
            "ref_by_block_id": "",
        })

    for b in blocks:
        refs = []
        for label in b.get("ref_labels") or []:
            fid = fn_seen.get(str(label))
            if fid:
                refs.append({"label": str(label), "footnote_id": fid})
        b["refs"] = refs

    sections = []
    heading_path = []
    levels_stack = []
    current = None

    def start_section():
        nonlocal current
        seq = len(sections) + 1
        sid = "%ss%04d" % (scope, seq)
        title_for = heading_path[-1] if heading_path else title
        current = {
            "section_id": sid,
            "book_id": book_id,
            "revision_id": rev_id,
            "seq": seq,
            "heading_path": list(heading_path),
            "title": title_for,
            "page_start": "",
            "page_end": "",
            "rune_count": 0,
            "block_ids": [],
        }
        sections.append(current)

    for b in blocks:
        if b["kind"] == "heading":
            level = max(1, b["level"] or 1)
            while levels_stack and levels_stack[-1] >= level:
                levels_stack.pop()
                if heading_path:
                    heading_path.pop()
            levels_stack.append(level)
            heading_path.append(b["text"].strip())
            start_section()
        elif current is None:
            start_section()
        elif current["block_ids"] and current["rune_count"] + len(b["text"]) > max_runes:
            start_section()
        b["section_id"] = current["section_id"]
        current["block_ids"].append(b["block_id"])
        current["rune_count"] += len(b["text"])
        if b["page"]:
            if not current["page_start"]:
                current["page_start"] = b["page"]
            current["page_end"] = b["page"]

    ref_map = {}
    for b in blocks:
        for ref in b["refs"]:
            fid = ref["footnote_id"]
            if fid not in ref_map:
                ref_map[fid] = b
    for note in footnote_objs:
        ref_block = ref_map.get(note["block_id"])
        if ref_block is not None:
            note["ref_by_block_id"] = ref_block["block_id"]
            note["section_id"] = ref_block["section_id"]

    out_blocks = []
    for b in blocks:
        item = {
            "block_id": b["block_id"],
            "book_id": book_id,
            "revision_id": rev_id,
            "section_id": b["section_id"],
            "seq": b["seq"],
            "kind": b["kind"],
            "page_label": b["page"],
            "raw_text": b["text"],
        }
        if b["level"]:
            item["heading_level"] = b["level"]
        if b["refs"]:
            item["footnote_refs"] = b["refs"]
        out_blocks.append(item)

    char_count = sum(len(b["text"]) for b in blocks)
    now = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
    return {
        "schema_version": "1",
        "book": {
            "book_id": book_id,
            "title": title,
            "format": fmt,
            "sha256": sha,
            "source_path": source_path,
            "active_rev_id": rev_id,
            "created_at": now,
        },
        "revision": {
            "revision_id": rev_id,
            "book_id": book_id,
            "parser_name": PLUGIN_NAME,
            "parser_ver": __version__,
            "char_count": char_count,
            "created_at": now,
        },
        "sections": sections,
        "blocks": out_blocks,
        "footnotes": footnote_objs,
    }


def parse_request(params):
    source_path = str(params.get("source_path") or "")
    if not source_path:
        raise PluginError(-32602, "missing source_path")
    if not os.path.isfile(source_path):
        raise PluginError(-32602, "source file not found: %s" % source_path)

    ext = os.path.splitext(source_path)[1].lower()
    force_text = bool(os.environ.get("ARDEA_DOCLING_TEST_TEXT"))

    if force_text or ext in TEXT_EXTENSIONS:
        progress("parsing plain text input")
        blocks, notes = parse_plain_text(read_utf8(source_path))
        return build_document(blocks, params, ext or ".txt", notes)

    if ext in DOCLING_FORMATS:
        converter = load_docling_converter()
        if converter is None:
            raise PluginError(
                -32001,
                "docling is not installed; install ardea-parser-docling[docling] to parse %s files" % ext,
            )
        blocks, notes = extract_docling(source_path, converter)
        return build_document(blocks, params, ext, notes)

    # Unknown extension: prefer plain UTF-8 text; fall back to Docling if binary.
    try:
        text = read_utf8(source_path)
    except UnicodeDecodeError:
        converter = load_docling_converter()
        if converter is None:
            raise PluginError(
                -32001,
                "docling is not installed; cannot parse binary input %s" % ext,
            )
        blocks, notes = extract_docling(source_path, converter)
        return build_document(blocks, params, ext or ".bin", notes)
    progress("parsing plain text input")
    blocks, notes = parse_plain_text(text)
    return build_document(blocks, params, ext or ".txt", notes)


def _error_response(req_id, code, message):
    return {
        "jsonrpc": "2.0",
        "id": req_id,
        "error": {"code": int(code), "message": str(message)},
    }


def handle_request(req):
    if not isinstance(req, dict) or req.get("jsonrpc") != "2.0" or not isinstance(req.get("method"), str):
        req_id = req.get("id") if isinstance(req, dict) else None
        return _error_response(req_id, -32600, "invalid JSON-RPC request")
    req_id = req.get("id")
    method = req["method"]
    params = req.get("params") or {}
    if method == "plugin.describe":
        return {
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {
                "name": PLUGIN_NAME,
                "version": __version__,
                "extensions": list(DOCLING_EXTENSIONS),
                "capabilities": ["layout", "ocr", "footnotes"],
            },
        }
    if method == "plugin.parse":
        try:
            if not isinstance(params, dict):
                raise PluginError(-32602, "params must be an object")
            return {"jsonrpc": "2.0", "id": req_id, "result": parse_request(params)}
        except PluginError as exc:
            return _error_response(req_id, exc.code, str(exc))
        except Exception as exc:
            return _error_response(req_id, -32000, "plugin.parse failed: %s" % exc)
    return _error_response(req_id, -32601, "method not found: %s" % method)


def _send(payload):
    sys.stdout.write(json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n")
    sys.stdout.flush()


def main():
    for stream in (sys.stdin, sys.stdout, sys.stderr):
        try:
            stream.reconfigure(encoding="utf-8")
        except Exception:
            pass
    while True:
        line = sys.stdin.readline()
        if not line:
            break
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except json.JSONDecodeError as exc:
            _send(_error_response(None, -32700, "parse error: %s" % exc))
            continue
        if isinstance(req, dict) and "id" not in req:
            progress("notification: %s" % req.get("method"))
            continue
        _send(handle_request(req))


if __name__ == "__main__":
    main()
