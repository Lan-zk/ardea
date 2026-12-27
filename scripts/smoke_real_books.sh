#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK_DIR="/tmp/ardea-smoke-test"
BIN_PATH="$WORK_DIR/ardea"
MOCK_PORT=18931
SERVE_PORT=18932

rm -rf "$WORK_DIR"
mkdir -p "$WORK_DIR/sample-books"

echo "==> Building ardea (CGO_ENABLED=0)"
(cd "$ROOT_DIR" && CGO_ENABLED=0 go build -o "$BIN_PATH" ./cmd/ardea)

echo "==> Verifying ardea --version"
"$BIN_PATH" --version

echo "==> Initializing library at $WORK_DIR/lib"
"$BIN_PATH" init "$WORK_DIR/lib" >/dev/null

# Collect books from CLI args, ARDEA_SMOKE_BOOKS_DIR, or generate 2 clean temporary Markdown books.
BOOKS=()
if [[ $# -gt 0 ]]; then
  for arg in "$@"; do
    if [[ -f "$arg" ]]; then
      BOOKS+=("$arg")
    else
      echo "ERROR: book file not found: $arg" >&2
      exit 1
    fi
  done
elif [[ -n "${ARDEA_SMOKE_BOOKS_DIR:-}" && -d "${ARDEA_SMOKE_BOOKS_DIR}" ]]; then
  while IFS= read -r -d '' f; do
    BOOKS+=("$f")
  done < <(find "$ARDEA_SMOKE_BOOKS_DIR" -maxdepth 2 -type f \( -name '*.epub' -o -name '*.pdf' -o -name '*.md' -o -name '*.txt' \) -print0 | sort -z)
fi

if [[ ${#BOOKS[@]} -eq 0 ]]; then
  echo "==> Generating 2 hermetic sample Markdown books in $WORK_DIR/sample-books"
  cat > "$WORK_DIR/sample-books/intersubjectivity-intro.md" <<'MD'
# 主体间性与现代社会

## 第一章 概念起源

主体间性指的是多个认知主体在共同语言与生活世界中所形成的相互理解结构。它既反对孤立的唯我论，也要求我们在公共讨论中保留他者的独立视角。

当讨论制度信任时，学者常强调交互主体性（Intersubjectivity）是社会契约得以长期维持的重要前提。

## 第二章 制度与自由

自由并非脱离规则的任意行动，而是在可预期的公共规则下保留反思与纠错的空间。如果组织只追求自我延续，就会偏离原本服务的公共目标。
MD

  cat > "$WORK_DIR/sample-books/bureaucracy-and-order.md" <<'MD'
# 组织秩序与目标置换

## 第一章 科层制与规则

科层制通过明确分工与书面档案提升行政效率，但也容易将手段误认为目的。这种目标置换现象在大型组织中尤为常见。

## 第二章 信任与对话

跨部门协作依赖于对规则意图的共同理解，也就是交互主体性所提供的最低共识基础。只有保留透明的证据核验与异议通道，自由讨论才能真正纠偏。
MD

  BOOKS=(
    "$WORK_DIR/sample-books/intersubjectivity-intro.md"
    "$WORK_DIR/sample-books/bureaucracy-and-order.md"
  )
fi

echo "==> Importing ${#BOOKS[@]} book(s) (0 LLM tokens)"
"$BIN_PATH" -L "$WORK_DIR/lib" add "${BOOKS[@]}"

echo "==> Verifying lexical search with --explain"
SEARCH_OUT="$("$BIN_PATH" -L "$WORK_DIR/lib" search --explain --limit 3 "主体间性")"
echo "$SEARCH_OUT"
echo "$SEARCH_OUT" | grep -q "evidence:"

echo "==> Verifying .ardea/ destruction + offline ardea reindex"
rm -rf "$WORK_DIR/lib/.ardea"
"$BIN_PATH" -L "$WORK_DIR/lib" reindex

echo "==> Starting local mock OpenAI-compatible Chat server (no embeddings endpoint)"
cat > "$WORK_DIR/mock_llm.py" <<'PY'
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass

    def do_POST(self):
        if "/embeddings" in self.path:
            self.send_response(404)
            self.end_headers()
            self.wfile.write(b'{"error":"embeddings removed in zero-vector ardea"}')
            return

        length = int(self.headers.get("Content-Length", 0))
        body = json.loads(self.rfile.read(length) or b"{}")
        msgs = body.get("messages", [])
        sys_msg = msgs[0].get("content", "") if msgs else ""
        user_msg = msgs[-1].get("content", "") if msgs else ""

        if "merges" in sys_msg or "等价" in sys_msg:
            content = json.dumps({"merges": []}, ensure_ascii=False)
        elif "domains" in sys_msg or "splits" in sys_msg or "领域" in sys_msg:
            content = json.dumps({"splits": []}, ensure_ascii=False)
        elif "groups" in sys_msg and "card_ids" in sys_msg:
            content = json.dumps({"groups": []}, ensure_ascii=False)
        elif "assignments" in sys_msg or "target_cluster_idx" in sys_msg:
            content = json.dumps({"assignments": []}, ensure_ascii=False)
        elif "pairs" in sys_msg and "candidate" in sys_msg:
            content = json.dumps({"pairs": []}, ensure_ascii=False)
        elif '"terms"' in sys_msg or "检索词" in sys_msg or "扩展词" in sys_msg:
            content = json.dumps({"terms": ["交互主体性", "intersubjectivity", "目标置换"]}, ensure_ascii=False)
        elif "title" in sys_msg and "intro" in sys_msg:
            content = json.dumps({
                "title": "主体间性与组织秩序",
                "intro": "涵盖主体间性、自由规则与组织目标置换等核心议题。",
                "subtopics": []
            }, ensure_ascii=False)
        elif "evidence_quote" in sys_msg or "proposition" in sys_msg or "节卡片" in sys_msg:
            quote = ""
            for line in user_msg.splitlines():
                s = line.strip()
                if len(s) >= 12 and not s.startswith("[") and not s.startswith("#"):
                    quote = s[:24]
                    break
            claims = []
            if quote:
                claims.append({
                    "proposition": "作者讨论了共同理解结构与公共规则。",
                    "proposer": "作者",
                    "author_stance": "endorse",
                    "modality": "certain",
                    "evidence_quote": quote,
                })
            content = json.dumps({
                "summary": "本节围绕主体间性与组织规则展开论述。",
                "mentions": [
                    {
                        "surface": "主体间性",
                        "kind": "concept",
                        "canonical_key": "intersubjectivity",
                        "aliases": ["交互主体性"],
                    },
                    {
                        "surface": "目标置换",
                        "kind": "concept",
                        "canonical_key": "goal displacement",
                        "aliases": [],
                    },
                ],
                "claims": claims,
            }, ensure_ascii=False)
        elif "suggested_primary_lens" in sys_msg or "reading_xray" in sys_msg.lower() or "检视" in sys_msg:
            content = json.dumps({
                "suggested_primary_lens": "expository",
                "suggested_secondary_lenses": [],
                "outline": ["第一章 概念起源", "第二章 制度与自由"],
                "questions": ["主体间性如何支撑制度信任？"],
                "hypotheses": ["公共规则需要共享理解基础。"],
            }, ensure_ascii=False)
        else:
            content = (
                "## 概念界定（原文明示）\n\n"
                "本页基于书库原典编译。\n\n"
                "## 跨书归纳\n\n"
                "跨书证据显示核心概念具有一致性。\n\n"
                "## 库中空白\n\n"
                "部分历史背景尚待补充。\n"
            )

        resp = {
            "choices": [{"message": {"content": content}}],
            "usage": {"prompt_tokens": 50, "completion_tokens": 30},
        }
        raw = json.dumps(resp).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

srv = HTTPServer(("127.0.0.1", int(sys.argv[1])), Handler)
srv.serve_forever()
PY

MOCK_PID=""
SERVE_PID=""
cleanup() {
  if [[ -n "$SERVE_PID" ]]; then kill "$SERVE_PID" >/dev/null 2>&1 || true; fi
  if [[ -n "$MOCK_PID" ]]; then kill "$MOCK_PID" >/dev/null 2>&1 || true; fi
}
trap cleanup EXIT

python3 "$WORK_DIR/mock_llm.py" "$MOCK_PORT" &
MOCK_PID=$!

# Configure library to point at the local mock OpenAI-compatible Chat endpoint.
python3 - <<PY
p = "$WORK_DIR/lib/ardea.toml"
s = open(p, encoding="utf-8").read().replace("https://api.openai.com/v1", "http://127.0.0.1:$MOCK_PORT/v1")
open(p, "w", encoding="utf-8").write(s)
PY

echo "==> Running ardea build --mode inspect --dry-run and --mode inspect"
"$BIN_PATH" -L "$WORK_DIR/lib" build --mode inspect --dry-run
"$BIN_PATH" -L "$WORK_DIR/lib" build --mode inspect
"$BIN_PATH" -L "$WORK_DIR/lib" map --depth 2
"$BIN_PATH" -L "$WORK_DIR/lib" query --save "smoke-synthesis" "主体间性与目标置换的关系是什么？"
"$BIN_PATH" -L "$WORK_DIR/lib" lint

echo "==> Verifying ardea serve REST API (no legacy mode param, explain=true)"
"$BIN_PATH" -L "$WORK_DIR/lib" serve --addr "127.0.0.1:$SERVE_PORT" &
SERVE_PID=$!
sleep 1
curl -fsS "http://127.0.0.1:$SERVE_PORT/api/v1/health" | grep -q '"status":"ok"'
curl -fsS "http://127.0.0.1:$SERVE_PORT/api/v1/books" | grep -q '"book_id"'
curl -fsS "http://127.0.0.1:$SERVE_PORT/api/v1/search?q=%E4%B8%BB%E4%BD%93%E9%97%B4%E6%80%A7&explain=true" | grep -q '"doc_id"'

echo "==> Smoke test PASSED!"
