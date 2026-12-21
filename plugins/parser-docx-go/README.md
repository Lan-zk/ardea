# Ardea DOCX Go

独立的本地 `file-batch` v1 解析器，只依赖 Go 标准库。宿主从清单登记 `docx-go`，负责切分 Section、分配 ID 和建索引。

## 构建单平台安装包

在本目录执行以下命令。清单列出 macOS 和 Linux 的 amd64、arm64 入口。以下 ZIP 只包含构建平台的二进制，分发给其他平台时需一并打包对应入口。

```sh
target="$(go env GOOS)-$(go env GOARCH)"
stage="$(mktemp -d)"
mkdir -p "$stage/bin/$target"
cp plugin.toml "$stage/"
CGO_ENABLED=0 go build -o "$stage/bin/$target/parser" .
(cd "$stage" && zip -q docx-go.ardea-plugin plugin.toml "bin/$target/parser")
echo "$stage/docx-go.ardea-plugin"
```

## 协议与范围

宿主执行 `parser --request /path/to/request.json`。请求指定 `protocol_version = 1`、`format = "docx"` 和相对请求目录的 `source_path`、`output_path`。进度以 `ARDEA_PROGRESS` 行写入 stderr。解析成功后用同目录临时文件原子替换结果。若设置了 `ARDEA_PLUGIN_DATA_DIR`，其中的 `state.json` 只保存最近解析的块数。

按 `word/document.xml` 顺序读取 Heading1 至 Heading6、正文和普通表格。表格每张输出一个块，列用制表符分隔，行和单元格内的段落用换行分隔。空文档、损坏的主 XML 和嵌套表格会报错。未解析自定义样式继承、图片文字、页眉页脚和独立脚注文件。

运行 `CGO_ENABLED=0 go test .` 验证提取和协议。仓库根目录的 `go test ./internal/service -run TestMultilingualPluginLifecycle` 还会实际编译、打包、安装并执行插件，需要 POSIX 环境和 Python 3。
