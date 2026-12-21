#!/usr/bin/env python3
"""Test-only OCR for Ardea's uncompressed, one-byte-per-glyph PDF fixture."""
import argparse
import json
import os
from pathlib import Path
import re
import tempfile

glyphs = {
    (15, 16, 16, 14, 1, 1, 30): "S",
    (14, 17, 16, 16, 16, 17, 14): "C",
    (14, 17, 17, 31, 17, 17, 17): "A",
    (17, 25, 25, 21, 19, 19, 17): "N",
    (31, 4, 4, 4, 4, 4, 4): "T",
    (31, 16, 16, 30, 16, 16, 31): "E",
    (0,) * 7: " ",
}

args = argparse.ArgumentParser()
args.add_argument("--request", type=Path, required=True)
path = args.parse_args().request
req = json.loads(path.read_bytes())
if req["protocol_version"] != 1 or req["format"] != "pdf":
    raise ValueError("expected file-batch v1 PDF")

pdf = (path.parent / req["source_path"]).read_bytes()
match = re.search(rb"/Subtype /Image /Width (\d+) /Height 7 [^\n]+\nstream\n", pdf)
if not match:
    raise ValueError("unsupported scan")
width = int(match[1]) // 8
pixels = pdf[match.end():match.end() + width * 7]
text = "".join(glyphs[tuple((255 - b) >> 2 for b in pixels[x::width])] for x in range(width))
result = {"protocol_version": 1, "diagnostics": {"page_count": 1},
          "blocks": [{"kind": "paragraph", "raw_text": text, "locations": [{"page_index": 1}]}]}

for output, data in [(Path(os.environ["ARDEA_PLUGIN_DATA_DIR"]) / "state.json", {"width": width}),
                     (path.parent / req["output_path"], result)]:
    with tempfile.NamedTemporaryFile("w", dir=output.parent, delete=False) as tmp:
        json.dump(data, tmp)
    os.replace(tmp.name, output)
