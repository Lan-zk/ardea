#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
EBOOKS_DIR="/Users/linzhikai/Library/Mobile Documents/com~apple~CloudDocs/电子书"
WORK_DIR="/tmp/ardea-real-smoke"
BIN_PATH="$WORK_DIR/ardea"

rm -rf "$WORK_DIR"
mkdir -p "$WORK_DIR"

echo "==> Building ardea (CGO_ENABLED=0)"
(cd "$ROOT_DIR" && CGO_ENABLED=0 go build -o "$BIN_PATH" ./cmd/ardea)

echo "==> Initializing library at $WORK_DIR/lib"
"$BIN_PATH" init "$WORK_DIR/lib" >/dev/null

BOOKS=(
  "$EBOOKS_DIR/教会/传福音与神的主权 (巴刻 [巴刻]) (Z-Library).epub"
  "$EBOOKS_DIR/教会/诸神的面具 (提姆-凯乐) (Z-Library).epub"
  "$EBOOKS_DIR/杂文/小说面面观 (E.M.福斯特文集) (E.M.福斯特(E.M.Forster)) (z-library.sk, 1lib.sk, z-lib.sk).epub"
  "$EBOOKS_DIR/教育/Recovering the Lost Tools of Learning An Approach to Distinctively Christian Education (Douglas Wilson [Wilson, Douglas]) (z-library.sk, 1lib.sk, z-lib.sk).epub"
  "$EBOOKS_DIR/哲思/弗里德里希·哈耶克：通往奴役之路 (台湾版 殷海光译).pdf"
)

EXISTING_BOOKS=()
for b in "${BOOKS[@]}"; do
  if [[ -f "$b" ]]; then
    EXISTING_BOOKS+=("$b")
  fi
done

if [[ ${#EXISTING_BOOKS[@]} -eq 0 ]]; then
  echo "No real ebooks found under $EBOOKS_DIR; skipping real-book import."
  exit 0
fi

echo "==> Importing ${#EXISTING_BOOKS[@]} real ebooks (0 LLM tokens)"
"$BIN_PATH" -L "$WORK_DIR/lib" add "${EXISTING_BOOKS[@]}"

echo "==> Verifying lexical search (2-char CJK + English)"
"$BIN_PATH" -L "$WORK_DIR/lib" search --mode lexical --limit 3 "恩典"
"$BIN_PATH" -L "$WORK_DIR/lib" search --mode lexical --limit 3 "奴役"

echo "==> Verifying .ardea/ destruction + ardea reindex"
rm -rf "$WORK_DIR/lib/.ardea"
"$BIN_PATH" -L "$WORK_DIR/lib" reindex

echo "==> Starting local mock OpenAI-compatible server for full build/query/lint/serve check"
cat > "$WORK_DIR/mock_llm.py" <<'PY'
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args): pass
    def do_POST(self):
        length = int(self.headers.get("Content-Length", 0))
        body = json.loads(self.rfile.read(length) or b"{}")
        if self.path.endswith("/embeddings"):
            inputs = body.get("input", [])
            data = [{"index": i, "embedding": [0.8, 0.2, 0.1, 0.0]} for i in range(len(inputs))]
            resp = {"data": data}
        else:
            msgs = body.get("messages", [])
            sys_msg = (msgs[0].get("content", "") if msgs else "")
            user_msg = (msgs[-1].get("content", "") if msgs else "")
            if "S1" in sys_msg or "节卡片" in sys_msg:
                # Pick first non-empty line >= 12 chars from user_msg as verbatim quote
                quote = ""
                for line in user_msg.splitlines():
                    s = line.strip()
                    if len(s) >= 12 and not s.startswith("[") and not s.startswith("#"):
                        quote = s[:24]
                        break
                content = json.dumps({
                    "summary": "本节围绕核心主题展开论述。",
                    "mentions": [{"surface": "恩典", "kind": "concept"}, {"surface": "自由", "kind": "concept"}],
                    "claims": ([{"claim": "作者论述了核心主张。", "speaker": "作者", "author_stance": "endorse", "modality": "certain", "evidence_quote": quote}] if quote else [])
                }, ensure_ascii=False)
            elif "S2" in sys_msg or "概念归并" in sys_msg:
                content = json.dumps({"merges": []}, ensure_ascii=False)
            elif "S3" in sys_msg or "知识地图" in sys_msg:
                content = json.dumps({"title": "核心神学与思想主题", "intro": "涵盖恩典、主权与自由等跨书核心议题。"}, ensure_ascii=False)
            else:
                content = "## 概念界定（原文明示）\n\n本页基于书库原典编译。\n\n## 跨书归纳\n\n跨书证据显示核心概念具有一致性。\n\n## 库中空白\n\n部分历史背景尚待补充。\n"
            resp = {
                "choices": [{"message": {"content": content}}],
                "usage": {"prompt_tokens": 50, "completion_tokens": 30}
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

python3 "$WORK_DIR/mock_llm.py" 18931 &
MOCK_PID=$!
trap 'kill $MOCK_PID >/dev/null 2>&1 || true' EXIT

# Point library config at local mock server
python3 - <<PY
p = "$WORK_DIR/lib/ardea.toml"
s = open(p).read().replace("https://api.openai.com/v1", "http://127.0.0.1:18931/v1")
open(p, "w").write(s)
PY

echo "==> Running ardea build --dry-run and --mode preview"
"$BIN_PATH" -L "$WORK_DIR/lib" build --mode preview --dry-run
"$BIN_PATH" -L "$WORK_DIR/lib" build --mode preview
"$BIN_PATH" -L "$WORK_DIR/lib" map --depth 2
"$BIN_PATH" -L "$WORK_DIR/lib" query --save "smoke-synthesis" "恩典与自由的关系是什么？"
"$BIN_PATH" -L "$WORK_DIR/lib" lint

echo "==> Verifying ardea serve REST API"
"$BIN_PATH" -L "$WORK_DIR/lib" serve --addr 127.0.0.1:18932 &
SERVE_PID=$!
trap 'kill $SERVE_PID $MOCK_PID >/dev/null 2>&1 || true' EXIT
sleep 1
curl -fsS http://127.0.0.1:18932/api/v1/health | grep -q '"status":"ok"'
curl -fsS http://127.0.0.1:18932/api/v1/books | grep -q '"book_id"'
curl -fsS "http://127.0.0.1:18932/api/v1/search?q=%E6%81%A9%E5%85%B8&mode=lexical" | grep -q '"doc_id"'

echo "==> Real-book E2E smoke test PASSED!"
