import unittest
from types import SimpleNamespace

from ardea_parser_docling import extract_docling


class ExtractionTests(unittest.TestCase):
    def test_explicit_markers_only(self):
        def item(label, text, *pages):
            return SimpleNamespace(label=label, text=text, prov=[{"page_no": p} for p in pages])

        doc = SimpleNamespace(pages={1: None, 2: None}, texts=[
            item("footnote", "① Explicit", 2),
            item("text", "First page and continuation[1]", 1, 2),
            item("text", "Nearest paragraph", 2),
            item("footnote", "2. Unrelated", 2),
            item("footnote", "Without marker", 2),
        ])
        converter = SimpleNamespace(convert=lambda _: doc)
        blocks, notes, pages = extract_docling("sample.pdf", converter)
        self.assertEqual(pages, 2)
        self.assertEqual(blocks[0]["locations"], [{"page_index": 1}, {"page_index": 2}])
        self.assertEqual(blocks[0]["footnote_refs"], [notes[0]["key"]])
        self.assertNotIn("footnote_refs", blocks[1])
        self.assertEqual(len(notes), 3)
