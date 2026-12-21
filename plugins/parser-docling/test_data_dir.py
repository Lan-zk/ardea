import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class PluginDataDirTests(unittest.TestCase):
    def test_text_entry_uses_isolated_cache(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            data = root / "data"
            job = root / "job"
            job.mkdir()
            (job / "input.txt").write_text("Sample paragraph.", encoding="utf-8")
            request = job / "request.json"
            request.write_text(json.dumps({
                "protocol_version": 1, "format": "txt",
                "source_path": "input.txt", "output_path": "result.json",
            }), encoding="utf-8")
            entry = Path(__file__).resolve().with_name("ardea_parser_docling.py")
            subprocess.run(
                [sys.executable, entry, "--request", request], cwd=job,
                env=dict(os.environ, ARDEA_PLUGIN_DATA_DIR=str(data),
                         ARDEA_PLUGINS_CONFIG=str(root / "plugins.toml")),
                check=True, capture_output=True,
            )
            result = json.loads((job / "result.json").read_bytes())
            self.assertEqual(result["blocks"][0]["raw_text"], "Sample paragraph.")
            self.assertTrue((data / "cache").is_dir())
            self.assertFalse((job / "cache").exists())
