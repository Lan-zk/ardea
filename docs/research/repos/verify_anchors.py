#!/usr/bin/env python3
"""Verify evidence anchors in repository-analysis documents.

Anchor format (inside inline code spans, e.g. `abc1234 path/to/file.py:12`):

    `<short-hash> <path>:<line>`            single line
    `<short-hash> <path>:<start>-<end>`     line range
    `<short-hash> <path>`                   file existence only
    `<short-hash>`                          commit existence only

Paths are repo-relative to the analyzed repository snapshot.  Every anchor is
checked against the local git clone: the commit must resolve, the path must
exist in that commit's tree (or working tree when it is untracked at that
commit — flagged), and any line range must be inside the file.

Usage:
    python verify_anchors.py --repos-dir ../.. docs/ragflow.md [docs.md ...]
    python verify_anchors.py --repos-dir ../.. --json report.json docs/*.md
    python verify_anchors.py --repos-dir ../.. --verbose docs/lightrag.md
"""
from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

CODE_SPAN_RE = re.compile(r"`([^`\n]+)`")
ANCHOR_RE = re.compile(
    r"^(?P<commit>[0-9a-f]{7,40})\s+(?P<rest>.+)$"
)
COMMIT_ONLY_RE = re.compile(r"^[0-9a-f]{7,40}$")
PATH_LINE_RE = re.compile(
    r"^(?P<path>[A-Za-z0-9_@.+/\-]+?)(?::(?P<start>\d+)(?:-(?P<end>\d+))?)?"
    r"(?:#(?P<frag>[^`\s]+))?$"
)

REPO_ALIASES = {
    "ragflow": "ragflow",
    "lightrag": "LightRAG",
    "rag-anything": "RAG-Anything",
    "graphrag": "graphrag",
    "open-notebook": "open-notebook",
}


def git(repo: Path, *args: str) -> subprocess.CompletedProcess:
    return subprocess.run(
        ["git", "-C", str(repo), *args],
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )


_COMMIT_CACHE: dict[tuple[str, str], str | None] = {}
_KIND_CACHE: dict[tuple[str, str, str], str | None] = {}
_BLOB_CACHE: dict[tuple[str, str, str], list[str] | None] = {}


def resolve_commit(repo: Path, short: str) -> str | None:
    key = (str(repo), short)
    if key not in _COMMIT_CACHE:
        p = git(repo, "rev-parse", "--verify", "--quiet", f"{short}^{{commit}}")
        _COMMIT_CACHE[key] = p.stdout.strip() if p.returncode == 0 else None
    return _COMMIT_CACHE[key]


def path_kind(repo: Path, commit: str, path: str) -> str | None:
    key = (str(repo), commit, path)
    if key not in _KIND_CACHE:
        p = git(repo, "cat-file", "-t", f"{commit}:{path}")
        _KIND_CACHE[key] = p.stdout.strip() if p.returncode == 0 else None
    return _KIND_CACHE[key]


def file_lines(repo: Path, commit: str, path: str) -> list[str] | None:
    key = (str(repo), commit, path)
    if key not in _BLOB_CACHE:
        p = git(repo, "show", f"{commit}:{path}")
        _BLOB_CACHE[key] = p.stdout.splitlines() if p.returncode == 0 else None
    return _BLOB_CACHE[key]


def detect_repo(doc: Path, override: str | None) -> str | None:
    if override:
        return override
    stem = doc.stem.lower()
    for alias, dirname in REPO_ALIASES.items():
        if alias in stem:
            return dirname
    return None


def verify_doc(doc: Path, repo: Path, verbose: bool) -> dict:
    text = doc.read_text(encoding="utf-8")
    anchors = []
    for lineno, line in enumerate(text.splitlines(), 1):
        for span in CODE_SPAN_RE.findall(line):
            span = span.strip()
            if COMMIT_ONLY_RE.match(span):
                anchors.append((lineno, span, None, None, None))
                continue
            m = ANCHOR_RE.match(span)
            if not m:
                continue
            rest = m.group("rest").strip()
            pm = PATH_LINE_RE.match(rest)
            if not pm:
                continue
            # Guard against prose in backticks such as git commands.
            if " " in pm.group("path") or pm.group("path").startswith("-"):
                continue
            anchors.append(
                (
                    lineno,
                    m.group("commit"),
                    pm.group("path"),
                    pm.group("start"),
                    pm.group("end"),
                )
            )

    results = []
    ok = fail = 0
    seen = set()
    for lineno, commit, path, start, end in anchors:
        key = (commit, path, start, end)
        if key in seen:
            continue
        seen.add(key)
        rec = {
            "doc_line": lineno,
            "anchor": " ".join(
                x
                for x in [
                    commit,
                    path if path else None,
                    f"{start}-{end}" if start and end and start != end else start,
                ]
                if x
            ),
            "ok": False,
            "error": None,
        }
        full = resolve_commit(repo, commit)
        if full is None:
            rec["error"] = "commit not found"
            results.append(rec)
            fail += 1
            continue
        rec["full_commit"] = full
        if path is None:
            rec["ok"] = True
            ok += 1
            results.append(rec)
            continue
        kind = path_kind(repo, full, path)
        if kind is None:
            rec["error"] = f"path not found at {commit}"
            results.append(rec)
            fail += 1
            continue
        rec["kind"] = kind
        if start is not None:
            if kind != "blob":
                rec["error"] = f"line anchor on non-file ({kind})"
                results.append(rec)
                fail += 1
                continue
            lines = file_lines(repo, full, path)
            if lines is None:
                rec["error"] = "cannot read blob"
                results.append(rec)
                fail += 1
                continue
            s = int(start)
            e = int(end) if end else s
            rec["file_lines"] = len(lines)
            if not (1 <= s <= len(lines)) or not (1 <= e <= len(lines)) or s > e:
                rec["error"] = (
                    f"line {start}-{end} out of range (file has {len(lines)} lines)"
                )
                results.append(rec)
                fail += 1
                continue
            rec["line_text"] = lines[s - 1].strip()[:160]
            if e != s:
                rec["line_end_text"] = lines[e - 1].strip()[:160]
        rec["ok"] = True
        ok += 1
        results.append(rec)

    if verbose:
        for r in results:
            status = "OK  " if r["ok"] else "FAIL"
            print(f"  [{status}] L{r['doc_line']} {r['anchor']}")
            if r["error"]:
                print(f"         error: {r['error']}")
            elif r.get("line_text") is not None:
                print(f"         => {r['line_text']}")
            elif r.get("kind"):
                print(f"         ({r['kind']})")

    return {
        "doc": str(doc),
        "repo": str(repo),
        "total_unique_anchors": len(results),
        "ok": ok,
        "fail": fail,
        "results": results,
    }


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--repos-dir", required=True)
    ap.add_argument("--repo", default=None, help="repo directory name override")
    ap.add_argument("--json", default=None)
    ap.add_argument("--verbose", action="store_true")
    ap.add_argument("docs", nargs="+")
    args = ap.parse_args()

    repos_dir = Path(args.repos_dir).resolve()
    reports = []
    total_ok = total_fail = 0
    for d in args.docs:
        doc = Path(d)
        repo_name = detect_repo(doc, args.repo)
        if repo_name is None:
            print(
                f"skip {doc}: cannot infer repo (pass --repo, one of: {', '.join(REPO_ALIASES)})"
            )
            continue
        repo = repos_dir / repo_name
        if not repo.exists():
            print(f"!! repo not found: {repo}")
            return 2
        rep = verify_doc(doc, repo, args.verbose)
        reports.append(rep)
        total_ok += rep["ok"]
        total_fail += rep["fail"]
        print(
            f"{doc}: anchors={rep['total_unique_anchors']} ok={rep['ok']} fail={rep['fail']}"
        )
        for r in rep["results"]:
            if not r["ok"]:
                print(f"  FAIL L{r['doc_line']} {r['anchor']}: {r['error']}")
    print(f"TOTAL: ok={total_ok} fail={total_fail}")
    if args.json:
        Path(args.json).write_text(
            json.dumps(reports, ensure_ascii=False, indent=2), encoding="utf-8"
        )
    return 1 if total_fail else 0


if __name__ == "__main__":
    raise SystemExit(main())
