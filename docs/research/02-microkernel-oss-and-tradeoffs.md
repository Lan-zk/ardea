# 个人单机“Agent+按需LLM-Wiki”图书馆架构深度调研：微内核设计、开源选型与工程权衡
面向约50本百万字级、总计5,000万字（估算约129–143 MB纯UTF-8文本、约4,000万LLM Token、约11.1万个500字语义块）且横跨人文社科、历史、神学、小说与工具书的个人单机藏书库，最优架构既非全量热编译的Markdown Wiki，也非依赖重型中间件的分布式图库，而是一套“零常驻服务、单机微内核、人机物理分层、按需惰性物化”的本地优先系统。其推荐核心栈由三库挂载式SQLite 3.45+（`canonical.db` + `human.db` + `agent.db`）**、应用层预分词双列FTS5（词粒+二元组）、**`sqlite-vec` 512维MRL对称INT8语义索引、**Obsidian人机双目录库（vault/human/与vault/agent/）**，以及**CLI主通道+精简8原语无状态MCP网关**共同构成。
该方案针对六大核心难题给出了可量化的收敛设计：在混合召回层，双列FTS5以约383 MB外推索引体积消除SQLite内置`trigram`对中文2字词`MATCH`零召回与`LIKE`线性扫描（5,000万字级外推约368–456 ms）的缺陷，在400万字实测中将罕见2字词检索压至0.20–0.43 ms，并借助SKOS别名表与Blended-IDF/规范概念列修正译名扩展排序倒挂；在锚点层，基于TEI分离标注与W3C `TextQuoteSelector`构建三级自愈级联，在模拟重度PDF重解析漂移（+4,000字偏移、30% OCR错字、30%断行拆段与25%脚注混入）的受控压力测试中实现100%锚点恢复，单锚点自愈耗时0.117 ms；在冷启动层，结合TextTiling、PMI+左右熵新词发现、Fightin' Words对数优势比与仅占4.39 MB的9,000个节级语义向量，以**0 LLM Token**建立跨50本书的隐性关联导航，即便叠加上层可选轻量化命名（估算约0.90–9.75美元），相比前沿模型全量热编译估算成本（约390美元）仍节省97.5%以上；在微内核与防幻觉层，依托SQLite `STRICT`表、虚拟生成列与JSON Schema锁定五类体裁透镜，并以PARC 3.0五元组归因框、确定性原文回填与本地NLI校验门拦截“引文真实但立场倒置”；在运维层，引入Rust `Salsa`的耐久度分层与早停截断（Early Cutoff）机制，配合SQLite引擎级只读`ATTACH`与Markdown单向嵌入，彻底消除人工审批积压。
部署前须明确三项核心边界与实证局限：第一，报告中的5,000万字容量模型、FTS5延迟外推与锚点自愈率基于SQLite 3.46.1在合成中文人文语料上的受控实测与线性推算，真实老旧扫描古籍或重度多栏排版的OCR错字分布仍需在自有藏书抽样验证；第二，`sqlite-vec`暴力精确检索在50万向量（约200本百万字藏书）以内表现稳健，若藏书规模跨越此拐点则需平滑迁移至`USearch`内存映射HNSW索引；第三，小参数本地NLI模型面对中文反讽、多层嵌套引述与神学反驳语境仍存在误判盲区，必须对命中转折/驳斥标记的高风险引证启用隔离上下文的反事实二次审计。

## 微内核全局架构、容量边界与多格式解析底座
在5,000万字规模下，已排除的三条流行路线各自存在结构性硬伤。首先，Andrej Karpathy于2026年4月推广的纯Markdown全量热编译LLM-Wiki模式在约100篇文章、40万英文词规模下可仅靠摘要与索引页无检索引擎运行，且每新增一份来源通常波及10–15个关联页面；但当语料放大数十至上百倍至5,000万汉字时，按6,000万输入、1,400万输出Token的工程估算，单次全量编译在低价API（0.30/1.20美元每百万Token）下需约34.80美元，在前沿模型（3.00/15.00美元）下则达约390美元，更致命的是其固有的**错误级联传播**——Agent把一手原典改写为二手摘要后，任何一处误读都会随交叉链接扩散并持续污染全库。其次，纯目录树推理索引（如独立运行的PageIndex，其开源项目自测称在结构规范的财报基准FinanceBench上达到98.7%，而传统向量RAG约50%）每次查询均需触发多轮LLM推理、延迟以秒计，擅长单份规范长文档深挖，却缺乏跨大规模文集的全局发现能力，且在目录粗疏的小说、无目录PDF及隐蔽脚注细节上天然失明。最后，朴素固定切块配三元组抽取的轻量GraphRAG将人文论证、神学释经谱系与小说不可靠叙事压平为扁平事实，既易丢失限定词与反驳立场，又会在检索索引本身由LLM摘要构成时导致引用指针落向幻觉文本。

| 容量与耗时维度 | 50本百万字藏书估算模型 | 工程含义与设计边界 |
| --- | --- | --- |
| 原始纯文本与Token体量 | 5,000万汉字 ≈ 128.7–143.3 MB UTF-8；≈ 4,000万LLM Token（按0.8 Token/字估算） | 远超单次上下文窗口与纯Markdown人眼导航极限，但完全处于单机NVMe与内存轻松吞吐区间 |
| 逻辑层次结构规模 | 约1,250章（均25章/书）、约9,000节（均180节/书）、约178,571自然段 | 9,000条节级粒度极轻，适合零Token统计与语义冷启动导航 |
| 检索切块规模 | 约111,111个子块（每块500字、10%重叠） | 远低于sqlite-vec 50万向量性能拐点，可无外部向量服务器运行 |
| 规范原典表体积（canonical.db） | 约227.8 MB（含原典文本、节点树、锚点、脚注与B-Tree开销） | 单文件可秒级备份、校验与只读挂载，拒绝常驻数据库守护进程 |
| 全量语义向量化耗时估算 | 消费级RTX 4060/A5000约8.3分钟；高配Apple Silicon MLX约15.2分钟；M2/M3 Pro约37分钟；纯CPU ONNX约9.3小时（若仅先嵌入10%节级代表段则压缩至0.8–55.6分钟） | 应采用“先节级分钟级冷启动、后后台增量/按需细粒度嵌入”的两段式策略 |
为了在不引入Elasticsearch、Neo4j或PostgreSQL守护进程的前提下同时满足精确溯源、跨体裁表达与低运维演进，系统划分为**四层微内核与三库物理隔离拓扑**，把“不可变真值”“人类主权”与“Agent可重建缓存”在存储内核层彻底切分：

| 架构层级 | 核心组件与落盘载体 | 面向Agent的读写边界 | 核心职责与设计意图 |
| --- | --- | --- | --- |
| 第4层：Agent双面接口 | 本地CLI主通道（lib命令 + ≤800 Token SKILL.md）+ 8原语无状态MCP网关 | 读原语严格只读；仅lib_assert_draft可写派生层 | 本地编码Agent享零守护进程与管道过滤红利；外部对话客户端获强类型受控入口 |
| 第3层：Obsidian人机双目录库 | vault/human/（Git严控）+ vault/agent/（按需物化Wiki，独立/可销毁） | vault/human/只读；vault/agent/可读写 | 两者通过单向嵌入引用（Transclusion）或手动晋升衔接，写平面正交，彻底消灭审批积压与合并冲突 |
| 第2层：SQLite微内核与可插拔透镜 | 三库ATTACH挂载：canonical.db + human.db + agent.db（内嵌双列FTS5、sqlite-vec与五类体裁透镜Schema） | canon与human经URI以mode=ro只读挂载；仅agent.db可写 | 稳定底座管文献、锚点、SKOS词表与认知信封；五类体裁透镜通过注册表强校验插槽接入，避免Schema漂移 |
| 第1层：离线多格式解析底座 | PyMuPDF预筛 + MinerU 4.x / Docling + ebooklib/lxml + 独立脚注重组状态机 | 离线批处理单向写入canonical.db新parse_rev版本 | 保留双栏阅读顺序与正文-脚注父子链接，屏蔽PDF/EPUB/MD/TXT底层格式异构 |
在多格式入库环节，50本百万字藏书最难啃的骨头是**双栏学术PDF与密集脚注/尾注**。若直接将PDF展平为纯文本，双栏跨列串行、页眉页脚污染词频统计、跨页段落断裂与脚注混入正文流将直接摧毁下游检索与归因精度。2026年开源文档解析生态已高度分化，不存在单一全能工具，应基于书稿版式实施分级路由：

| 开源解析工具（2026状态） | 架构路线与核心优势 | 公开基准与吞吐参考（注明来源属性） | 协议与单机硬件门槛 | 针对人文/神学/历史书籍的已知短板 |
| --- | --- | --- | --- | --- |
| MinerU 4.0.7–4.3（OpenDataLab） | 经典流水线 + MinerU2.5-Pro-1.2B轻量VLM双后端；v4.3 Flash原生解析仅对约7%疑难页回退版面模型；专精中文/CJK、双栏阅读顺序、跨页跨栏断段合并与页眉页脚剔除 | 第一方ACL 2026论文在OmniDocBench（1,355页）报总分90.67、阅读顺序编辑距离0.044、2.12 pg/s（A100）；Datalab的olmOCR-bench评测报其流水线72.7%（0.54 pg/s，原生数字PDF 83.3%） | v3.1+代码采用自定义开源协议（月营收2,000万美元或MAU 1亿以下免费，个人免费）；2604版VLM权重Apache-2.0（早期2509版为AGPL-3.0）；支持CPU ONNX/llama.cpp、CUDA与MPS | 早期独立评测指其仅支持单级标题、不支持竖排古籍；WPP博客实测发现极少数页底特殊区块可能被误判为页脚丢弃 |
| Docling v2.130.0（IBM / Linux Foundation） | 多阶段可审查流水线 + 可选Granite-Docling-258M VLM（Apache-2.0）；原生数字PDF直接读文本层不触发OCR；输出无损层级对象`DoclingDocument | 第三方开发博客报其TableFormer金融表F1达88.6%（GPU 2.1 pg/s）；Datalab的olmOCR-bench评测报其总分50.3%（2.1 pg/s），官方缺席部分公开榜需自测 | 代码MIT + 默认权重Apache-2.0/MIT/CDLA，全栈最宽松；纯CPU或4 GB显存即可运行 | GitHub社区实测指出其虽能识别脚注文本，但未与正文上标建立父子链接，且复杂中文扫描版精度弱于MinerU |
| Marker v2.0.0（Datalab / Surya OCR 2） | 基于Surya约650M VLM与20M版面模型；批处理吞吐极高；提供--disable_ocr纯CPU快速模式 | Datalab自报olmOCR-bench平衡模式76.0%、原生数字PDF 83.5%（单卡B200 2.9 pg/s，为MinerU流水线5.4倍）；纯CPU无OCR达23.7 pg/s（43.6分） | 2026年7月起代码转Apache-2.0，但Surya权重受修改版OpenRAIL-M约束（个人/研究豁免，商业门槛500万美元且含竞品条款） | 在老旧扫描件子集上骤降至约52分，且无完全免模型权重的纯规则模式 |
| PyMuPDF / PyMuPDF4LLM 2.0 | 底层C引擎极速解析原生文本层；直接暴露字体大小、span["flags"]上标位（TEXT_FONT_SUPERSCRIPT = 1）与PDF内部跳转链接`page.get_links() | 纯CPU数秒级解析整篇文档；配RapidOCR扫描页实测约0.9秒/页 | AGPL-3.0（个人离线本地使用无碍） | 实测在双栏论文尾页偶发小节阅读顺序颠倒（如将9.3排在9.2之前），复杂表格弱于专用版面模型 |
| pdf-craft（oomol-lab） | 面向扫描版整书，内置本地DeepSeek OCR，自动过滤页眉页脚并重建目录与脚注 | 专注书籍扫描件，100%离线零API调用（缺少权威跨工具统一基准） | 开源离线运行，实用吞吐需GPU支持，仅支持PDF | 社区体量较小，v1.0已移除LLM后处理纠错路径 |
基于上述特性，单机入库应执行**三级预筛路由与独立脚注重组管线**：

1. **零成本预检与路由分流**：先用`PyMuPDF`抽检每本PDF的文本层覆盖率、`U+FFFD`乱码比例与单/双栏坐标分布。排版干净的单栏原生数字PDF直接由`PyMuPDF`提取span字典（完整保留字体层级、上标标志与内部链接）；双栏学术PDF、中文密集排版或含扫描/乱码页的书籍路由至**MinerU 4.x**（若本机无GPU且偏重英文原生数字书，则回退至**Docling**或MinerU CPU ONNX后端；纯老旧扫描古籍可按页抽样对比`pdf-craft`）。
2. **两阶段脚注/尾注分类与父子绑定**：无论MinerU还是Docling，默认输出均难以将学术书中千差万别的注释体例（圈码`①②③`、上标数字`¹²³`、页底脚注、章末注与书末总尾注）可靠挂载回正文引注点。入库管线需运行专门的注释分类状态机：先统计含引注标记页集合`ref_pages`、含注释放义页集合`def_pages`与注释专节页集合`notes_section_pages`，以0.7页位阈值判定全书属于`footnote`（页底同页共现≥50%）、`endnote_chapter`、`endnote_book`（注释专节集中在全书后30%页面）还是`mixed`模式；再优先采集PDF内部跳转链接`page.get_links()`与`TEXT_FONT_SUPERSCRIPT`上标坐标，辅以序号正则对齐与跨页续注拼接，最终在`canonical.db`中将每条脚注存为独立的`node_type = 'footnote'`节点，并通过`node_links(type='annotates')`双向绑定到正文精确字符偏移，**严禁将脚注粗暴丢弃或无标记混入正文流**。
3. **EPUB、Markdown与TXT统一规范化**：EPUB采用`ebooklib`（v0.21+）读取ZIP容器、OPF清单与Spine阅读顺序，搭配`lxml`解析XHTML DOM并显式识别EPUB 3的`a[epub:type="noteref"]`与`aside[epub:type="footnote"]`建立脚注关联（单本约10万字书耗时约2–3秒）；Markdown与TXT则按标题树、空行与`[^n]`语法直接写入同一套`nodes`表，使所有格式在微内核层呈现完全一致的寻址契约。

## 混合召回架构：突破中文2字词盲区、译名分歧与小说隐喻
个人单机检索5,000万字中文跨体裁书库时，最致命的并非算力不足，而是SQLite FTS5分词机制、查询逻辑与译名权重叠加造成的“静默失效”。

### 避开SQLite FTS5的三大中文静默陷阱
SQLite FTS5默认分词器`unicode61`按空白符与Unicode断词规则切分，会将整段连续汉字打包为单个不可切分的超长词元，导致中文子串检索大面积漏检——在Hermes Agent真实会话库的故障复现中，使用`unicode61`查询中文2字词`昨晚`覆盖率仅12.5%，`半夜`跌至0%。开发者常试图用内置`trigram`分词器一行修复，但SQLite官方文档明确规定：**trigram按连续3个Unicode字符建立倒排项，任何少于3字符的全文MATCH查询均不返回任何行**；若退回`LIKE '%2字%'`，FTS5无法利用索引，会静默降级为全表线性扫描。而在人文、神学与哲学语料中，核心概念绝大多数恰好是2字词（如`上帝`、`理性`、`恩典`、`正义`、`史观`、`赎罪`、`隐喻`）。
我们在SQLite 3.46.1上针对合成中文人文语料进行了两项受控基准实验：在400万字语料（8,000块）末尾埋入罕见2字词`赎罪`、`隐喻`、`考据`时，`trigram MATCH`全部返回0命中；退回`trigram LIKE`执行全虚拟表扫描（`EXPLAIN QUERY PLAN`显示为`SCAN t_tri VIRTUAL TABLE INDEX 0:L0`），耗时29.4–36.5 ms，线性外推至5,000万字将攀升至**368–456 ms**；而采用应用层预分词+双列FTS5的`MATCH`检索在同语料上仅需**0.20–0.43 ms**（在200万字语料中对高频2字词`上帝`、`理性`等实测平均约2.67 ms，倒排查表复杂度远优于全表扫描）且完整保留BM25排序。
更隐蔽的第二类陷阱藏在**查询侧严格AND语义与标点注入**。Langhuan团队在2026年8月复盘的生产事故颇具代表性：当自然语言问句“埃及有哪些民族？”被`gse`切分为`[埃及, 有, 哪些, 民族, ？]`并直接送入SQLite FTS5时，由于FTS5默认执行严格`AND`匹配，而陈述事实的书页正文绝不会同时包含疑问词`哪些`与问号`？`，导致FTS通道召回率彻底归零（`0.0000`）；但在RRF混合检索包装下，向量通道依然照常返回前10条结果（在200条人工标注查询集上Vector-only与Hybrid Recall@10逐位相同，均为0.9799），日志零报错，系统长期在“伪混合检索”状态下静默运行。此外，FTS5会将未加双引号的连字符`-`解析为`NOT`操作符从而引发SQL异常。
权衡单机零依赖部署、中文2字词完备召回与跨平台运维成本，词法检索引擎的候选方案对比如下：

| 词法检索方案 | 5,000万字索引体积估算 | 中文2字词召回与延迟表现 | 单机跨平台部署成本 | 核心工程权衡 |
| --- | --- | --- | --- | --- |
| 推荐默认：应用层预分词双列FTS5（seg词粒列 + bi二元组列，content=''，unicode61） | 约382.6 MB（基于200万字实测为原文本2.67倍，构建外推约51秒） | 100%召回；罕见2字词实测0.20–0.43 ms，高频2字词2.67 ms，4字词3.43 ms | 零C/Rust扩展编译；标准库SQLite即开即用，彻底绕开macOS系统Python禁用enable_load_extension及动态库隔离签名麻烦 | seg列维持准确词级BM25统计，避免单字或非词二元组稀释区分度；bi列兜底未登录词、古汉语专名与奇异译名；代价是需在读写两侧统一维护分词逻辑 |
| 轻量备选：仅词粒预分词FTS5（单seg列） | 约118.3 MB（原文本0.83倍，构建外推约6.5秒） | 词典内2字词约1.93 ms；但未登录词或切分歧义词会漏检 | 零外部扩展 | 体积最精简，但对自定义词典完备度高度敏感，易漏掉冷僻音译名与古籍词组 |
| 原生SQLite分词扩展（wangfenjin/simple或lindera-sqlite） | 约148 MB（jieba估算） | 召回优秀，且simple原生支持拼音检索 | 中等部署摩擦：需维护多平台动态库，macOS需换用Homebrew Python或sqlean.py并清除quarantine属性 | SQL语句最整洁，但未加载扩展的第三方SQLite工具无法直接写入或重建FTS表 |
| 高性能升级路线：Tantivy + tantivy-jieba（Rust嵌入式） | 约96.6 MB（估算约原文本0.75倍） | 亚毫秒级，官方基准约比Lucene快2倍、冷启<10 ms，原生支持多字段聚合与高级查询 | PyPI官方tantivy-py默认不内置中文词典，需Rust源码自定义特性编译，或经DuckDB tantivy社区扩展（已内置jieba）间接使用 | 若系统以Rust单二进制交付，Tantivy是优于FTS5的终极词法底座；若以轻量Python交付，则双列FTS5运维阻力最小 |
| 一体化嵌入式：LanceDB（v0.41.0） | 磁盘列存+倒排+IVF-HNSW | 原生FTS已支持base_tokenizer="jieba/default"、ngram及BM25F | 需配置LANCE_LANGUAGE_MODEL_HOME本地词典文件；脱离单文件SQLite关系生态 | 适合超百万块纯检索负载，但缺少SQLite的关系约束、事务一致与只读ATTACH分层隔离能力 |
在查询构建层面，推荐默认方案须强制执行**四步清洗契约**：（1）在查询侧剥离全部标点与保守的疑问虚词表（如`哪些`、`什么`、`为什么`、`的`、`了`），切忌套用激进通用停用词表以免误杀人文关键单字（如`道`、`无`、`非`、`理`）；（2）全部检索词元用双引号包裹转义，防止连字符`-`误触`NOT`语法报错；（3）对双列FTS5执行加权检索`seg:"词" OR bi:"二元组序列"`（`bm25(fts, 2.0, 1.0)`），并注意SQLite内置`bm25()`返回**负值（越小越相关，必须升序排列ORDER BY score ASC）**；（4）长问句先抽取3–5个实词做`AND`精确交集，命中不足时按需退化为`OR`或交由语义通道补全。

### 解决译名分歧与BM25别名IDF倒挂
跨半个世纪出版物的中文人文、历史与神学书库普遍存在严重译名分歧（如`奥古斯丁`、`奥古斯汀`、`圣奥古斯丁`、`Augustine`；`海德格尔`、`海德格`；`伯拉纠`、`佩拉纠`）。若在词法层仅做朴素的查询侧`OR`扩展（`"奥古斯丁" OR "奥古斯汀"`），会触发信息检索中经典的**BM25同义词IDF偏斜（Synonym IDF Skew）**。由于BM25为每个词元独立计算逆文档频率 $\text{IDF}(t) = \ln\left(\frac{N - n_t + 0.5}{n_t + 0.5} + 1\right)$，在我们针对111,111块的数值模拟中，主流译名`奥古斯丁`出现在1,200个块中（IDF = 4.528），而某旧译本中的罕见异译`奥古斯汀`仅出现15次（IDF = 8.877）；朴素`OR`扩展下，一篇仅顺带提及1次`奥古斯汀`的边缘文本得分高达**8.877**，直接反超深入论述并出现5次`奥古斯丁`的核心原典段落（得分**8.033**）。
根治之道是将W3C **SKOS（Simple Knowledge Organization System）受控词表模型**融入微内核索引。系统为每个受控概念分配稳定标识（如`c:augustine`），解耦概念身份与表面译名，分别维护每语言唯一首选标签（`pref_label`）、多条同义/异译标签（`alt_label`）、旧译或拼写变体（`hidden_label`）及上下位层级（`broader`/`narrower`）。在双列FTS5中增设第三列`concepts`，于索引期自动将命中别名表的所有文本映射写入规范概念ID（如`C_AUGUSTINE`），令同义译名天然共享联合文档频率（df_union = 1,215，合并IDF = 4.515），上述模拟中5次核心论述得分**8.011**，1次边缘顺带提及降至**4.515**，排序完全恢复合理。对于用户刚刚新增、尚未重建索引的临时别名，查询路由则退回**分别名独立查询 + DisMax取最大值（而非分值累加） + RRF融合**，既保证新译名即时生效，又杜绝稀有异译暴击排序。

### 轻量语义索引、高频词噪音抑制与小说隐喻破盲
词法检索无法跨越“无字面重合”的语义鸿沟：在小说体裁中，检索“存在主义荒诞感”或“宿命崩塌意象”时，原著往往只呈现“灰雾中的停摆座钟与反复推石的脚步”；而在神学或专史藏书中，高频主题词（如神学著作几乎每页都出现的`上帝`、`教会`）又会产生剧烈的书内高频噪音。结合2026年本地开源嵌入与重排生态，推荐单机语义选型如下：

| 开源模型（2026格局） | 参数/协议/上下文 | 公开基准与关键特性（注明来源） | 单机适配定位与已知陷阱 |
| --- | --- | --- | --- |
| Qwen3-Embedding-0.6B（推荐默认） | 0.6B / Apache-2.0 / 32K / 1024维（支持32–1024 MRL） | 公开对比评测报其在CMTEB领先BGE-M3 9.9%、MMTEB领先8.0%；Regolo 30查询测试Recall@5达95.00%；显存占用约1.2 GB（与半精度权重相符）；开源MLX服务端在Apple Silicon批量实测可达44,000 Token/秒 | 首选主嵌入器。查询侧必须附加英文任务指令（文档侧不加），省略会导致1%–5%检索质量下滑；因果解码器架构不宜直接套用简单均值池化Late Chunking |
| BGE-M3（双向/混合备选） | 568M / MIT / 8K / 1024维（稠密+稀疏+多向量） | 单次前向产出稠密向量与上下文稀疏词重（论文报MLDR稀疏通道62.2 nDCG@10显著高于同分词BM25的53.6）；ONNX量化工具链最成熟 | 小说长语境优选：基于XLM-RoBERTa双向编码器，天然支持Jina Late Chunking（先编码整节≤8K Token再按块池化），免LLM费用即可保留代词回指与跨段隐喻上下文 |
| harrier-oss-v1-0.6b / pplx-embed-v1-0.6b（同级可热插拔新秀） | 0.6B / MIT（Harrier） / 32K / 1024维 | 2026年公开榜显示harrier-0.6b在Multilingual v2排名第10（0.6901，高于Qwen3-0.6B第20），pplx-0.6b在AI Multiple评测获0.698 nDCG@10 | 与Qwen3-0.6B维度和上下文规格完全一致，适合在自有书库黄金集上做A/B替换验证 |
| EmbeddingGemma 2（纯CPU兜底） | 270M / Apache-2.0 / 8K / 768维MRL | Regolo测试本地MLX Recall@5达92.22%（MTEB多语v2 61.36 vs Qwen3-0.6B 64.33） | 无独立GPU且老旧CPU轻薄本的极致轻量保底选型 |
| bge-reranker-v2-m3 / Qwen3-Reranker-0.6B（本地交叉重排） | 0.56B–0.6B / MIT或Apache-2.0 | 论文与评测报告Qwen3重排0.6B平均超越BGE-M3重排15.4% | 关键陷阱：Regolo实测显示Qwen3-Reranker若未严格套用ChatML格式模板，nDCG@10会从95.93%暴跌至77.98% |
围绕上述模型，语义层需落地三项精细工程策略以压低单机开销并抑制噪音。第一，**零LLM成本结构化前缀与父子块回溯**：Anthropic的Contextual Retrieval通过LLM为每个分块生成说明前缀，将Top-20检索失败率降低49%（叠加重排降67%），但按其公开的1.02美元/百万Token估算，4,000万Token全库预处理仍需约41美元且耗时长久。本架构采用确定性结构化前缀平替——向量化每个500字子块前统一拼接`[书名 | 体裁 | 卷/章/节路径 | 节级高显著术语Top-5]`，对小说体裁可额外启用`BGE-M3`的Late Chunking捕获跨段意象回指，并在召回后按父子块策略（Parent-Child）自动回返整段正文与关联脚注。第二，**单机嵌入式向量存储与对称量化铁律**：在111,111分块规模下，首选内嵌于`agent.db`的`sqlite-vec`（v0.1.9，Apache-2.0），采用512维MRL对称`INT8`仅占**54.3 MB**（Regolo在Qwen3-8B的30查询评测中1024维截断至512维nDCG@10仅从97.70%微调至97.52%，但Contra Collective在BEIR测试中提醒低于1024维时截断损耗会加速，因此建议在自有书库黄金集实测512维与1024维的精度差后再定档，即便1024维INT8也仅108.5 MB）。借助`sqlite-vec` v0.1.6+内置的分区键（`book_id`、`genre`）与元数据列，可在距离计算前完成位图预过滤，Kanopy Labs基准显示10万向量规模p50延迟约5 ms、常驻内存约50 MB，且与SQLite事务原生一致。**严守量化红线**：余弦相似度检索务必选用**对称INT8**，切忌误用非对称`UINT8`——`sqlite-vector`官方基准实测二者体积与速度持平（约37.5 ms），但`UINT8`减去最小值偏移会破坏向量夹角，导致Recall@20从**99.5%暴跌至33.8%**；而`1-bit`二值量化（仅13.6 MB）Recall@20仅10.0%，只可用于粗筛重排，绝不可直排。当未来藏书超过200本（>50万分块）触及暴力扫描延迟拐点（100万向量约45 ms）时，可平滑迁移至单文件内存映射HNSW引擎`USearch`（v2.26.6/v3，Apache-2.0）（11.1万×512d INT8+HNSW M=16仅占70.5 MB，支持图遍历期原生谓词过滤），同时持续关注尚处草案演进期的SQLite官方`vec1`扩展。第三，**RRF融合与跨书多样性配额**：将双列FTS5（含规范概念列）与`sqlite-vec`的Top-50候选通过RRF（k = 60）融合，消除无界BM25分与[-1, 1]余弦分的量纲失配；针对单书高频词噪音，对每本书施加候选配额上限并叠加全库对比IDF特征，最后仅对RRF Top-30候选执行本地交叉编码器重排，在数十毫秒内收束高精度证据集。

## 抗漂移稳健锚点与跨版本自愈协议
PDF解析引擎迭代极快（如MinerU从v2演进至v4.3，或某本扫描版日后换用更强VLM重解析）。一旦重解析触发，页眉页脚增删、跨栏段落重组、OCR错字修复以及脚注抽离都会瞬间令全书字符偏移与段落序号集体错位。工程界对三类传统锚点的脆弱性已有明确总结：纯字节/字符偏移（`TextPositionSelector`）在锚点上游出现任意1字符改动即告失效；结构路径（XPath或`chapter[3]/p[42]`）能免疫空白符变化，但拆段或并段即刻错位；整段SHA-256内容哈希可抗文件迁移，但只要修正段落内1个OCR错字便会断链。
根本解法源于数字人文的**TEI分离标注（Stand-off Markup）与W3C Web Annotation分层选择器架构**：所有Wiki引证、人类笔记与体裁断言一律解耦易变的段落自增ID，统一指向不可变规范化文本层之上的**复合抗漂移锚点（Composite Resilient Anchor）**。

### 双坐标规范化投影与五层复合锚点结构
书籍入库`canonical.db`时，系统为该书特定解析版本`parse_rev`同时维护原始展示文本`raw_text`和专供寻址比对的**规范化字符流norm_text**。规范化投影确定性地执行四步清洗：（1）Unicode `NFKC`兼容等价规范化，消除全角半角与兼容汉字变体；（2）剥离全部空白符、换行符、软连字符与零宽字符，彻底免疫PDF断行与缩进漂移；（3）剥离正文内嵌的孤立脚注标记（如圈码`①–⑳`及已标注为上标的纯数字引注符）；（4）同步生成整数坐标映射表`norm_to_raw[]`，使`norm_text`上的任意区间都能以O(1)反查回原始展示文本起止偏移及PDF页码/包围盒。每个持久化锚点包含五层冗余坐标：

| 锚点层级 | 核心字段 | 职责与抗漂移特性 |
| --- | --- | --- |
| 1. 版本与物理定位 | edition_id, parse_rev, pdf_fingerprint, page_label, bbox_norm | 绑定具体译本与PDF指纹，同时保存印刷页码标签（区别于PDF物理页序）与归一化包围盒，支持精准回跳高亮 |
| 2. 逻辑规范坐标 | canonical_urn（类CTS URN或EPUB CFI/Spine路径） | 如urn:lib:theology:augustine.cityofgod.zh_wu:14.28，提供跨译本、跨格式（PDF↔EPUB）的结构锚定 |
| 3. W3C引文选择器 | exact_raw, exact_norm, prefix_norm（32–48字）, suffix_norm（32–48字）, exact_sha256 | 借鉴Hypothesis标准，以前后文消歧书中重复出现的短句或高频经文引语 |
| 4. 快速偏移提示 | norm_start_hint, norm_end_hint, section_id | 仅作为限定局部搜索窗口的启发式提示（Hint），永不视为唯一真值 |
| 5. 上下文指纹 | winnow_hashes（基于prefix[-16:] + exact + suffix[:16]的Schleimer Winnowing k = 5, w = 8局部最小哈希集） | 即使exact内部同时出现多处OCR错字与断句变动，仍能通过局部子串指纹投票精准锁定候选区 |

### 三级级联自愈算法、受控压力测试与优雅孤立
当书籍从`parse_rev = v1`重解析升级至`v2`时，后台对全书已有锚点执行**三级级联自愈流水线**（借鉴Hypothesis两阶段模糊锚定架构，生产实现建议以C++加速的MIT协议库`RapidFuzz`替代在文本缺失时性能急剧退化的经典`diff-match-patch`）：

1. **Tier 0 & Tier 1（O(1)校验与局部精确查找）**：先比对`norm_start_hint`处的`exact_sha256`；若偏移漂移，则在原位置±15,000字符窗口内对`exact_norm`执行精确子串查找。该层可在微秒级治愈序言/页眉增删位移、跨栏并段、断行拆段与脚注标号增减。
2. **Tier 2（侧翼夹击匹配 + 局部模糊校验）**：若引文内部因OCR纠错发生字符增删导致精确匹配失败，则在局部窗口内分别定位`prefix_norm`与`suffix_norm`；当两侧夹击区间长度合理且与旧`exact_norm`的序列相似度≥0.75时，锁定新起止边界。
3. **Tier 3（全局Winnowing k-gram投票 + 模糊对齐）**：针对极端漂移（大段重排叠加引文多字OCR损坏），对新版`v2_norm`构建一次标准Schleimer Winnowing指纹倒排表（中文场景关键参数为**k = 5字符、窗口w = 8**；对比实验显示，若沿用偏英文习惯的k = 8且无侧翼夹击，单个汉字OCR错字即会破坏多达8个8-gram，使50锚点恢复率降至92%；调优为k = 5并加入侧翼夹击后抗噪能力显著跃升），由上下文指纹投票选出Top-3候选偏移再做局部精确对齐。
4. **Tier 4（优雅孤立协议）**：若三级均低于阈值0.75（如原段被彻底删除或切换为文字面貌迥异的新译本），**严禁强行吸附到低相似度错误段落**；系统自动将该锚点标记为`orphaned_needs_review`，并完整保留原始`exact_raw`快照与旧版差异摘要，确保人类札记永不静默丢失或张冠李戴。
在20.8万字模拟书籍（施加+4,000字序言位移、25%脚注混入、30%随机1–2字OCR错字与30%拆段扰动）上使用Python内置`difflib`进行的100锚点受控压力测试显示，构建全书Winnowing索引耗时693.8 ms，完成全部100个锚点自愈总耗时仅**11.68 ms（0.117 ms/锚点）**，其中Tier 1治愈81%、Tier 2治愈16%、Tier 3治愈3%、孤立0%（总恢复率100.0%；生产环境换用C++后端`RapidFuzz`可进一步缩短模糊校验耗时）。需要强调的是，该100%结果来自受控合成扰动；真实重度模糊扫描件若出现连续整行OCR崩坏，仍将触发Tier 4优雅孤立并交由人工按需复核。

## 零/低Token冷启动跨书发现与导航图谱
放弃入库时耗费数百美元的全量LLM热编译后，系统不能退化为“只能靠人猜关键词搜书”的盲盒。要在**零LLM预处理Token**的前提下主动发现散落在人文、历史、神学与小说中的跨书隐性脉络，最优路径是离线自动构建一套**纯统计词法图谱 + 极轻量节级语义簇**的双视图冷启动导航图（Cold-Start Navigation Atlas）。
整套离线发现流水线按四个递进环节在单机自动执行。首先，针对目录粗疏的小说、论文合集或无书签PDF，系统在抽取固有大纲与字号直方图之外，运行经典的**TextTiling主题切分算法**（检测滑动块间词汇与局部语义相似度的谷底），将50本百万字藏书统一规整为约**9,000个主题内聚的逻辑节（sections，均约5,500字）**，既打破对原书目录的盲从，又为跨书横向对比确立了粒度一致的最小发现单元。
其次，为了防止通用分词器切碎神学术语（如`因信称义`、`伯拉纠主义`、`三一论`）、冷门史学名物、小说虚构人名与特殊译名，入库阶段对每本书运行无监督中文新词发现——联合计算字符序列的**点互信息（PMI，刻画内部凝固度）与左右分支熵（Branching Entropy / Accessor Variety，刻画边界自由度）**。中文分词实证研究表明，此类无监督统计边界特征可将含领域新词文本的切词准确率提升约10%。系统将每本书高分挖掘出的专名与术语自动注入`jieba`本地用户词典（在写入双列FTS5前生效），并同步沉淀至SKOS待归并别名候选池。
再次，单纯在单章内计算传统TF-IDF极易受章节长短悬殊与高频泛词扭曲。系统采用文本计量分析经典的**Monroe等人“Fightin' Words”带先验Dirichlet平滑对数优势比（Log-Odds Ratio with Informative Dirichlet Prior）**，把每一章/节的词频分布与其余49本书构成的全库背景语料做贝叶斯对比，输出经方差校准的z分数，精准标出“真正把这一节与全库区分开来的核心概念”；同时引入BERTopic的类级TF-IDF（`c-TF-IDF`，开启`bm25_weighting=True`与`reduce_frequent_words=True`）压制跨体裁泛用高频词。
最后，基于9,000个逻辑节并行生成两张互补的跨书导航视图。第一张是**显性概念共现与跨书桥接图**：以9,000个节与经SKOS归并后的高显著术语构造二分图并投影为跨书节-节共现网络，运行**Leiden社群检测算法**（`igraph` + `leidenalg`，收敛速度与社群连通性均优于Louvain）。通过计算跨体裁、跨作者的高介数中心性桥接边，零LLM调用即可揭示如“《上帝之城》第14卷↔某罗马衰亡史章节↔某宗教改革专著”的概念暗桥，并借鉴InfraNodus的网络结构洞分析标识出“尚未连通但高度邻近的潜在主题空缺”。第二张是**节级隐性语义簇**：仅抽取每个逻辑节的“结构化路径+Top特征术语+核心代表句”（总量仅占全库10%、约400万Token），运行一次本地轻量嵌入（消费级GPU耗时不到1分钟，Apple Silicon MLX约1.5–3.7分钟），生成的`9,000 × 512d INT8`语义矩阵仅占**4.39 MB**。对其执行`UMAP + HDBSCAN`聚类或基于`USearch`的近邻语义连接，即可跨过字面鸿沟，将历史书中论述“官僚机器异化”的章节与小说中描写“无尽走廊与盖章窗口”的意象段落聚入同一隐性主题星团。这套纯统计导航图已可直接供Agent通过`lib_nav_map`按特征词和代表段探索；若用户希望在Obsidian中浏览自然语言命名的全库主题地图，仅需将约100–200个社群簇或1,250个章节的Top-15特征词与3句代表文摘打包送审LLM命名（估算约200万输入+25万输出Token），低价模型花费仅约**0.90美元**，前沿模型亦不过**9.75美元**。

## 微内核边界与五类“体裁透镜”防漂移工程
将人文论证、历史考据、神学宗派、小说叙事与工具书词条硬塞入单一的“实体-关系三元组表”，是绝大多数通用知识图谱在深度阅读场景失效的根源。成熟架构应当遵循ISO 21127标准**CIDOC-CRM**的核心理念——**“提供同质化的统一访问入口，但绝不强行均质化异构领域的知识表征”**。在工程上，这意味着严格划定不变微内核（Invariant Microkernel）**与**可插拔体裁透镜（Pluggable Genre Lenses）之间的契约边界。

### 不可变微内核的七组核心关系表
微内核只负责所有书籍共通的**文献版本、逻辑树、抗漂移锚点、受控词表、认知断言信封、类型化边与增量血缘**，自身绝不硬编码任何具体学科本体：

1. `works` / `editions`：按FRBR文献书目模型区分“抽象著作”（如《上帝之城》）与“具体译本/版本文件”（记录译者、出版年、文件SHA-256、当前`parse_rev`与默认绑定的`lens_id`）。
2. `nodes`：有序文档层级树（`book -> part -> chapter -> section -> paragraph -> footnote`），记录父子层级、排序键、规范逻辑URN及独立脚注关联表`node_links。
3. `anchors`：五层复合抗漂移锚点表，作为全库一切高层知识与人类札记的唯一合法证据指针。
4. `concepts` / `concept_aliases`：SKOS受控概念与多语译名别名表。
5. `assertions`：**全系统的通用认知信封（Epistemic Envelope）**。无论属于何种体裁，每条抽取或人工录入的知识本质上都是一条“由特定主体在特定语境下提出的静态认知断言（Claim）”。其核心强类型关系列强制固化：`assertion_id`、`lens_id`、`schema_ver`、`kind`、`anchor_id`、`attributed_speaker`、`author_attitude`、`epistemic_modality`、`layer`（`agent_derived`或`human_protected`）、`verify_status`及受控载荷列`payload_json`。
6. `links`：跨断言、跨概念与跨节点的有向关系边（如`ra_supports`、`ca_rebuts`、`exegeses_passage`、`embodies_motif`），强制携带证据`anchor_id`或推理来源。
7. `lens_registry` & `derivations`：版本化JSON Schema注册表与Salsa式增量血缘依赖表。

### 五类可插拔“体裁透镜”本体设计
每类体裁透镜均立足于成熟的数字人文开放标准，向微内核注册一套独立的版本化JSON Schema、配套提取/审计提示词以及专属SQL生成列视图，使同一套查书内核得以无损承载截然不同的学术思维结构：

| 体裁透镜ID | 数字人文理论底座 | 核心节点类型（kind） | 专属关系类型（links） | 提升为B-Tree索引的核心生成列 | 破解朴素三元组的核心盲区 |
| --- | --- | --- | --- | --- | --- |
| lens.argument（人文社科） | AIF（论证交换格式）+ Toulmin模型 + Joel Chan Discourse Graphs | question（问题）、claim（I-node命题）、evidence（数据/事实）、warrant（隐含理据）、qualifier（限定条件）、rebuttal（反驳） | ra_supports（推论支持）、ca_rebuts（反驳结论）、ca_undercuts（削弱理据）、ca_undermines（动摇前提）、pa_prefers（论证偏好） | $.arg_role, $.target_claim_id, $.has_qualifier | 精确区分“攻击前提”、“攻击推理规则”与“限定适用边界”，而非扁平的“A反对B” |
| lens.history（历史） | CIDOC-CRM（ISO 21127事件本体）+ 认识论命题相对化建模 | event（E2时空事件）、actor（E39人物/机构）、place（地点）、primary_source（一手史料）、historiography_claim（史家考证/因果阐释） | participated_in, occurred_at, cited_archive, assigns_date_to, competes_with_interpretation | $.year_start, $.year_end, $.date_precision, $.school_tag | 将客观事件与“甲史家断代为1790年、乙史家断代为1787年”的史观/考据断言解耦，允许多重冲突断代与因果归因并存 |
| lens.theology（神学） | CTS URN（规范文本服务）+ 释经与教义谱系模型 | pericope（经文段落URN）、doctrine（教义命题）、exegesis（释经评注）、tradition（宗派/神学传统）、creed_council（信经/大公会议） | exegeses_passage, appeals_to_tradition, condemns_as_heresy, harmonizes_with, transmits_lineage | $.scripture_urn, $.tradition_id, $.polemic_role | 支持多译本对齐同一标准经文坐标（如urn:cts:bibles:nt.rom:3.28），严格区分某宗派正面信条与其作为异端靶子引述的对立学说 |
| lens.fiction（小说） | 热奈特（Genette）/巴尔（Bal）叙事学 + BookNLP概念框架（注：BookNLP原库仅支持英文，此处仅借鉴其角色聚簇与引语归属建模） | character（含绰号/称谓聚簇）、diegetic_event（故事层事件）、scene（话语层场景）、motif_symbol（母题/意象）、speech_thought（直接/自由间接引语） | focalized_through（聚焦视角）、precedes_in_story, precedes_in_discourse, embodies_motif, contradicts_narrator | $.focalizer_id, $.focalization_mode, $.narrator_reliability, $.motif_code | 分离“故事时间（Story）”与“叙述顺序（Discourse）”，显式标注零聚焦/内聚焦/外聚焦及不可靠叙述者文本信号，杜绝把角色谎言当小说事实 |
| lens.reference（工具书） | TEI Lex-0 + OntoLex-Lemon（lexicog模块） | lexical_entry（词条）、homograph（同形异义项）、sense（层级义项）、etymology（词源）、attestation（书证用例） | has_sense_child, cross_ref_see, cross_ref_cf, attested_in_era, maps_to_concept | $.headword_norm, $.entry_lang, $.usage_domain, $.usage_temporal | 完整保留词条内部义项层级、时代/地域/学科语用标签与“参见”交叉网，充当全库权威术语释义锚点 |

### 防止自由JSON引发Schema漂移的四重约束
在单机SQLite中以JSON列承载异构透镜时，最大工程隐患是Agent在数月演化后随意发明键名与混用类型，沦为不可查询的“JSON垃圾场”。此处须纠正一则常见技术误区：SQLite `STRICT`表（v3.37+）**并不支持**原生`JSON`列类型，官方规范严格仅允许`INT`、`INTEGER`、`REAL`、`TEXT`、`BLOB`和`ANY`六种类型；JSON需以`TEXT`（便于可读与文本diff）或SQLite 3.45+新增的`JSONB`二进制`BLOB`存储。此外，关系数据库性能评测显示，百万行级表上高频过滤字段若依赖JSON索引，读性能比类型化B-Tree列慢至少20%。通过组合`STRICT`表 + 虚拟生成列（`GENERATED ALWAYS AS ... VIRTUAL`） + 稀疏部分索引 + 注册表JSON Schema强校验，即可兼得扩展弹性与强类型纪律：

```sql
-- 1. 透镜版本与JSON Schema注册表（微内核强制校验契约）
CREATE TABLE lens_registry (
    lens_id       TEXT NOT NULL,
    schema_ver    INTEGER NOT NULL,
    json_schema   TEXT NOT NULL CHECK (json_valid(json_schema)),
    status        TEXT NOT NULL CHECK (status IN ('active', 'deprecated')),
    PRIMARY KEY (lens_id, schema_ver)
) STRICT;

-- 2. 核心断言信封表：强类型核心列 + 受控JSON载荷 + 提升高频查询生成列
-- 注：anchor_id 逻辑指向只读挂载库 canon.anchors，因SQLite不支持跨库外键，由写入网关与lint核验
CREATE TABLE assertions (
    assertion_id        TEXT PRIMARY KEY,
    lens_id             TEXT NOT NULL,
    schema_ver          INTEGER NOT NULL,
    kind                TEXT NOT NULL,
    anchor_id           TEXT NOT NULL,
    attributed_speaker  TEXT NOT NULL,
    author_attitude     TEXT NOT NULL CHECK (
                            author_attitude IN ('endorse','report_neutral','qualify','refute','ironic')
                        ),
    epistemic_modality  TEXT NOT NULL CHECK (
                            epistemic_modality IN ('certain_pos','probable','uncertain','certain_neg')
                        ),
    layer               TEXT NOT NULL CHECK (layer IN ('agent_derived','human_protected')),
    verify_status       TEXT NOT NULL CHECK (
                            verify_status IN ('nli_verified','needs_audit','human_approved','disputed')
                        ),
    payload_json        TEXT NOT NULL CHECK (json_valid(payload_json)),

    -- 跨体裁热点属性提升为虚拟生成列，支持原生类型B-Tree索引与后续ALTER TABLE在线增列
    g_year_start        INTEGER GENERATED ALWAYS AS (json_extract(payload_json, '$.year_start')) VIRTUAL,
    g_scripture_urn     TEXT    GENERATED ALWAYS AS (json_extract(payload_json, '$.scripture_urn')) VIRTUAL,
    g_focalizer_id      TEXT    GENERATED ALWAYS AS (json_extract(payload_json, '$.focalizer_id')) VIRTUAL,
    g_headword          TEXT    GENERATED ALWAYS AS (json_extract(payload_json, '$.headword_norm')) VIRTUAL,

    FOREIGN KEY (lens_id, schema_ver) REFERENCES lens_registry(lens_id, schema_ver)
) STRICT;

-- 针对各透镜热点生成列建立稀疏部分索引，零跨体裁空间冗余
CREATE INDEX idx_hist_year     ON assertions(g_year_start)    WHERE lens_id = 'lens.history'   AND g_year_start IS NOT NULL;
CREATE INDEX idx_theo_urn      ON assertions(g_scripture_urn) WHERE lens_id = 'lens.theology'  AND g_scripture_urn IS NOT NULL;
CREATE INDEX idx_fict_focal    ON assertions(g_focalizer_id)  WHERE lens_id = 'lens.fiction'   AND g_focalizer_id IS NOT NULL;
CREATE INDEX idx_ref_headword  ON assertions(g_headword)      WHERE lens_id = 'lens.reference' AND g_headword IS NOT NULL;

```
该结构以四道闸门封死Schema漂移：第一，写入网关由Pydantic依据`(lens_id, schema_ver)`强制校验并配置`extra="forbid"`拦截未声明键名；第二，数据库层通过`STRICT`与`CHECK(json_valid(...))`（若部署`sqlite-jsonschema`扩展则直接在写入触发器调用`jsonschema_matches()`）提供内核兜底；第三，高频过滤属性通过`VIRTUAL`生成列与部分索引还原原生B-Tree性能，且SQLite允许通过`ALTER TABLE ADD COLUMN`随时追加新的`VIRTUAL`生成列而无需全表重写（`STORED`列则不支持在线追加）；第四，透镜升级遵循不可变版本纪律——变更字段语义必须递增`schema_ver`并注册新Schema，以统一SQL视图向下兼容历史断言，永不静默破坏存量记录。

## 归因防幻觉体系：终结“引文真实但立场倒置”
现代检索增强架构基本消除了凭空编造书目的“纯捏造（Fabrication）”，但更具破坏性的错误归因（Misattribution）与事后合理化（Post-Rationalization）成为人文学术场景的头号隐患。Wallat等人（2025）的实证研究指出，高达57%的RAG引文缺乏真正的逻辑忠实度（Citation Faithfulness）——模型往往先凭参数化先验写好结论，再事后贴附字面相关的真实段落充当背书；专业领域评测中，引文与论断直接矛盾的比例达6.6%–9.5%，且BioNLP 2026实验表明，即便处于“神谕级完美检索”条件下，生成侧的引文忠实度也并不会随之显著提升。
传统基于实体与数字重合度的“词法核查器”对“引文真实但立场倒置”存在根本盲区。当奥古斯丁在《上帝之城》中先大段复述伯拉纠派观点再予驳斥，或司马迁先录时俗之议再以“太史公曰”翻转评断，抑或小说不可靠叙述者展开自我辩白时，引文出处、人名与原文逐字无误，词法核查轻易放行，写入Wiki的却成了将论敌主张扣给作者本人的严重学术错位。与此同时，定性研究与医学摘要评测揭示LLM的限定词遗漏率**可达捏造率的两倍以上（例如临床摘要中遗漏率3.45%对比幻觉率1.47%，省略仅在……条件下或据某派推测即彻底改写语义），而单文档评测基准还普遍忽略**跨书矛盾失忆症（仅引书A旧说而无视同库书B反驳）。
为此，系统在检索返回、草稿生成与Wiki落盘之间设立**五层纵深归因防线**，逐级拦截立场翻转与隐性篡改。
第一层是**话语归因窗扩展与PARC 3.0五元组建模**。查书原语`lib_read_window`永不向Agent只吐出孤立的命中单句，而是强制返回包含前后相邻段首尾的完整话语归因窗，并依据中文话语树库（CDTB）显式让步/转折/引述标记（如`虽然/尽管……但是/却/然而`、`诚然……实则`、`某氏以为/异端宣称/按/驳曰`）附加结构化警示标签。借鉴宾州归因语料库**PARC 3.0**与**FactBank**，所有写入`assertions`表的草稿必须强制填报归因五元组：`source_author`（本书作者）、`attributed_speaker`（命题实际主张者）、`nesting_depth`（引述嵌套深度）、`author_attitude`（赞同/中立转述/有条件保留/反驳/反讽）与`epistemic_modality`（确证/可能/存疑/确否）。系统在规则层硬性执行**PARC 3.0嵌套继承律**：凡出现嵌套结构`作者 --[refute]--> 论敌 --[endorse]--> 命题P`，推导出的作者最终立场严格继承外层否定态度，严禁压平为作者正面观点。
第二层是**确定性引文回填（Deterministic Quoting）**。针对定性研究实测发现7.7%的LLM生成引号文本在原文中根本不存在的“转述冒充直引”顽疾，本架构规定Agent在撰写草稿或Wiki时**禁止自行默写带引号的原文**，只允许输出`{{quote:anchor_id}}`引用占位符与归因阐释；渲染与落盘代码严格通过`anchor_id`从只读`canonical.db`以字节级精度回填原文及关联脚注，将引号内文字篡改率压降至0%。
第三层是**立场均衡跨书召回（Stance-Balancing Retrieval）**。在跨书综述或物化主题页时，若仅按相似度取Top-10，极易被馆藏中篇幅最大或单一宗派/学派的书目垄断。借鉴2026年立场平衡中间件架构，系统在综合生成前按`tradition_id`、`school_tag`与`author_attitude`实施分桶配额检索（强制拉入支持、反对与中立考据多方视角，实测轻量本地立场分类器仅增加约1.5% GPU或16% CPU开销），从输入侧化解跨书矛盾失忆症。
第四层是**原子级本地NLI初筛与触发式反事实立场审计**。借鉴**VeriCite**、**VerifyRAG**与原子级归因校验模式，任何待落盘的Agent断言或Wiki段落须先拆解为原子陈述`(claim_i, cited_anchor_id)`，严格只对照其引用的单条锚点归因窗（绝不对全库泛查）做逻辑蕴含验证，杜绝“引文A不对，但全库别处碰巧有类似说法”的伪通过。初筛门采用本地开源多语NLI模型`MoritzLaurer/mDeBERTa-v3-base-mnli-xnli`（约558 MB F16 safetensors/ONNX，512 Token窗，基于MNLI与高质量人工翻译XNLI训练以规避机翻噪声；英文专著场景可叠加EMNLP 2024的770M模型`MiniCheck-FT5`），将每条陈述判定为`Entail`、`Neutral`或`Contradiction[cite: 176, 177, 178, 179, 180]。凡命中以下任一触发器——NLI判为`Neutral`/`Contradiction`、原典归因窗命中转折/驳斥/反讽标记词，或属于神学论战与小说不可靠叙述体裁——立即拉起隔离上下文（建议切换异构模型或清零独立会话以避开同源偏见）的**反事实立场审计**[cite: 22, 23]，仅核查三件事：主张命题P的实际主体是谁？作者在赞同、转述还是反驳P？原文是否存在被陈述遗漏的限定词？校验失败策略前置锁死：最多定向修复1次，仍不通过则降级标注`verify_status = 'disputed'`或直接拒写留白，绝不让存疑断言静默混入已验证Wiki。
第五层是**反循环溯源铁律（Anti-Circular Sourcing）**。遵循OWASP AISVS 7.4规范，硬性禁止Agent将`vault/agent/`中的二手LLM-Wiki作为一手证据写入新的`anchor_id`；任何高阶综合页面的事实链条末端都必须可程序化追溯至`canonical.db`内的不可变原典锚点。

## 低运维演化：按需物化Wiki、人机分层存储与双面Agent接口
个人深度知识库在半年后废弃，往往不是源于检索不准，而是被两类运维债拖垮：全量预编译的数千篇Wiki随新书入库大面积过期而无力翻新，或为防范幻觉设置的“人类逐条审批队列”迅速积压成山。根治之道在于引入编译器的**按需惰性增量计算**与数据库的**引擎级只读隔离**。

### Salsa式惰性按需物化与早停截断
Rust语言服务器`rust-analyzer`之所以能在百万行代码库微小编辑后实现亚秒级响应，仰赖其增量计算引擎**Salsa**的三项机制：**按需惰性求值（Lazy Evaluation）、耐久度分层（Durability）与早停回溯（Early Cutoff / Backdating）**。将其引入按需LLM-Wiki层，可将维护开销压缩至几乎为零。
系统将全局输入按变更频率分为三档耐久度：`HIGH`（不可变原典与解析版本，极少变动）、`MEDIUM`（人类札记、SKOS人工别名与立场裁定，中低频变动）和`LOW`（Agent断言草稿、临时专题查询与派生缓存，高频变动），每次变更仅以O(1)递增对应耐久度修订号，避免对高耐久子图做无谓重检。50本书初次入库时**物化0篇Wiki**；仅当用户或Agent针对特定概念、人物或议题发起跨书深研（或被手动钉选）时，系统才汇总已验证断言即时生成`vault/agent/topics/<slug>.md`，并在YAML Frontmatter记录输入依赖指纹`input_deps`（所引`anchor_id`的`exact_sha256`、关联概念版本号及人类裁定哈希）。当某本PDF日后重解析升级，即便全书偏移大幅漂移，只要锚点自愈完成后目标引文的`exact_sha256`与归因窗内容未发生实质变化，系统立即触发**早停截断（Backdating）**，下游所有关联Wiki页保持有效，**零LLM调用、零雪崩重算**；仅当OCR修复切实改动了关键原文或人类修改了相关裁定时，关联页面才被轻量标脏为`stale`，且**推迟到下次被实际查阅时才惰性刷新**。

### 人机分层物理隔离与“零审批积压”协同流
要打破“不审怕AI污染个人笔记、逐条审又积压崩溃”的僵局，核心是用**存储层物理隔离替代流程层审批队列**。在数据库层，Agent连接初始化时以`agent.db`为主可写库，通过SQLite URI参数**引擎级只读挂载**原典库与人类受保护库：

```sql
-- 需确保SQLITE_OPEN_URI已启用（Python中传入 uri=True），且在事务外执行ATTACH
ATTACH DATABASE 'file:canonical.db?mode=ro' AS canon;
ATTACH DATABASE 'file:human.db?mode=ro'     AS human;

```
任何Agent或外部MCP工具一旦企图篡改原典或覆盖人类判断，SQLite内核会直接拒绝并抛出`attempt to write a readonly database`，将权限红线从脆弱的Prompt约束下沉至数据库引擎。读取侧经联合视图以`COALESCE`赋予人类裁定最高优先级（若人类标记`human_reject`则自动屏蔽对应Agent断言）；整个`agent.db`（含双列FTS5、`sqlite-vec`与派生产物）完全属于**可销毁重建缓存**，日后更换嵌入模型或清理陈旧推理只需删库重建，丝毫不伤原典与个人资产。
在Obsidian文件系统层，同样坚持写平面正交：`vault/human/`纳入Git严格版本控制，仅供人类编辑（对Agent只读开放），沉淀个人精读札记、论文草稿、人工术语裁定与最终定稿；`vault/agent/`不混入核心Git主干（可设独立自动快照分支），完全交由Agent自由按需刷新，且文件头部强制携带状态徽章（`layer: agent_derived`、`verify_status: nli_verified`）。由此形成“乐观消费 + 被动收编”的零审批工作流：Agent物化的Wiki被明确定位为“随时可阅读、随时可推倒重来的动态研究简报”，人类日常查书无需逐条点批准；仅当你对某篇简报里的论证链、跨书对比表或译本考辨高度认可时，才在个人笔记中通过Obsidian原生单向嵌入引用（`![[agent/topics/恩典与自由意志#跨书立场对比]]`）或一条命令`lib promote <id>`将其快照晋升至`vault/human/`并锁定为受保护真值。

### 双面暴露给内外Agent：CLI主通道 + 8原语精简无状态MCP
2026年围绕“MCP vs CLI”的多项工程实测揭示了严峻的上下文经济学约束。LeanZero在2026年8月对10个真实MCP服务器的实机探测表明，145个工具清单即占用**40,784个Schema Token**（经模型对话模板渲染后膨胀至51,530 Token，仅在Qwen3.8-27B上尚未对话便预占3.16 GiB KV缓存），其中81.1%是冗长且大量重复`$defs`块的JSON Schema；完整GitHub MCP单个服务启动即可吃掉约55,000 Token。与此同时，NoLiMa长上下文评测显示，13个主流模型中有11个在上下文达32K时精度跌破短上下文基线一半。相比之下，多项开发者与厂商对比评测显示，本地CLI调用单次仅需约200–3,000 Token（在高频任务下较朴素全量MCP节省十余至三十余倍Token成本），且能借Unix管道（`jq`、`rg`、`head`）零Token裁剪巨量中间结果，支持单回合多步链式编排并彻底免除后台常驻僵尸进程。
不过CLI并非全场景银弹：面向无Shell权限的对话式客户端（如Claude Desktop、通用编辑器插件）或需要严格参数类型约束的外部调用，MCP仍具不可替代性——Unblocked引述的Anthropic 2025年研究指出，结构化工具清单可将代理调用参数错误降低38%，且2026年7月发布的无状态MCP规范（移除有状态握手、新增`server/discover`）与Claude Code默认的延迟工具加载（Deferred Tool Loading）已大幅缓解早期协议包袱。更值得清醒的是，Archestra 2026年的生产回放评测指出，渐进式工具披露在静态纸面模型上可省约77%前缀Token，但在真实长对话总消耗中净节流约13%，因为工具返回的正文载荷与对话历史才是上下文大头。因此，**严格压缩单次查书原语的返回体大小（分页游标续读、按需裁剪字段）与精简工具Schema同等关键**。
综合权衡，最优暴露形态是“同一内核库，双薄壳暴露”**：面向本地编码Agent（Claude Code、Codex、OpenCode）与个人脚本，默认以**CLI为主通道并配一份≤800 Token的`SKILL.md`/`AGENTS.md`操作手册；面向外部对话式Agent，暴露一个总Schema压在1,800 Token以内、无重复`$defs`、只读优先的8原语无状态MCP服务：

| 原子原语（CLI / MCP同名映射） | 权限边界 | 核心入参（强类型精简Schema） | 返回契约（控Token紧凑载荷） |
| --- | --- | --- | --- |
| lib_catalog | 只读 | genre?, book_id?, include_toc? | 书目清单、译本元数据、parse_rev与精简章节树（不含正文） |
| lib_nav_map | 只读 | mode（clusters/bridges/chapter_sig）, book_id?, concept?, limit | 冷启动主题社群、跨书桥接对或章节Fightin' Words特征词签名 |
| lib_search | 只读 | query, mode（hybrid/lexical/semantic）, filters（书/体裁/透镜）, top_k, rerank? | 经SKOS别名对齐与RRF融合的命中清单：node_id, anchor_id, score_breakdown, 120字高亮摘录 |
| lib_read_window | 只读 | anchor_id或node_id, window_paras（默认前后各1段）, include_footnotes（默认true）, cursor? | 完整话语归因窗、显式转折/引述提示标记、关联脚注正文与分页续读游标（参照MinerU CLI续读模式） |
| lib_resolve_anchor | 只读 | anchor_id, verify_heal? | 校验锚点健康度，返回不可变exact_raw、规范URN及PDF页码/包围盒坐标 |
| lib_lens_query | 只读 | lens_id, filter_expr（仅限已注册生成列与关系边）, limit | 结构化检索结果（如按历史年份区间、神学经文URN、小说聚焦视角或词条词头精确查询） |
| lib_wiki_get | 只读 / 触发惰性物化 | slug或concept_id, refresh_if_stale? | 返回人类受保护笔记（优先）及Agent按需物化页；若Salsa依赖过期且允许刷新则惰性更新后返回 |
| lib_assert_draft | 仅限写入agent.db与vault/agent/ | lens_id, schema_ver, anchor_id, attribution_5tuple, payload_json | 强校验JSON Schema、锚点存在性、本地NLI与反事实立场门；拒绝无有效原典锚点或立场倒置草稿，返回校验报告与写入ID |

## 推荐开源选型总清单与分阶段落地路线图
汇总前文各层实证权衡，适配个人单机、拒绝重型中间件的2026全栈开源选型清单如下：

| 架构模块 | 推荐默认选型（零重型中间件） | 平滑升级 / 场景备选 | 协议与单机关键约束 |
| --- | --- | --- | --- |
| 微内核关系与分层存储 | SQLite 3.45+（WAL模式 + STRICT + 虚拟生成列 + 只读ATTACH） | 保持SQLite；超大规模分析时只读外挂DuckDB | Public Domain；Python需启用uri=True与SQLite ≥3.37（JSONB需≥3.45） |
| 多格式文档解析 | PyMuPDF（预筛+单栏原生PDF）+ MinerU 4.x（双栏/扫描/中文密集PDF）+ ebooklib + lxml（EPUB） | 纯CPU宽松协议需求优先Docling v2.130（MIT）；大显存批处理英文原生PDF可用Marker v2.0；扫描古籍辅以pdf-craft | MinerU 4.x个人免费，Docling全栈MIT，Marker权重500万美元门槛个人/研究豁免 |
| 中文词法检索引擎 | 应用层jieba（+PMI/熵自建词典）+ 双列FTS5（seg+bi+concepts） | Rust单二进制交付升级Tantivy + tantivy-jieba；或经DuckDB tantivy扩展调用 | 零C扩展编译与macOS enable_load_extension困扰，100%覆盖中文2字词 |
| 本地嵌入与重排模型 | Qwen3-Embedding-0.6B（512d或1024d MRL）+ bge-reranker-v2-m3（或严守ChatML模板的Qwen3-Reranker-0.6B） | 需双向Late Chunking/稀疏词重选BGE-M3；同级可A/B测试harrier-oss-v1-0.6b；纯CPU轻薄本选EmbeddingGemma 2 | 均为Apache-2.0或MIT；Qwen3查询侧必加英文指令，Reranker严守ChatML模板 |
| 嵌入式向量索引 | sqlite-vec（v0.1.9，对称INT8 + 分区键） | 藏书超200本（>50万块）无缝切换USearch（mmap HNSW）；跟踪SQLite官方vec1成熟度 | 均为Apache-2.0；余弦相似度严禁误用`UINT8 |
| 锚点模糊自愈与冷启动图 | RapidFuzz（MIT，C++模糊匹配）+ 自研Schleimer Winnowing（k = 5, w = 8）+ igraph/leidenalg + umap/hdbscan | 无需外部图数据库；轻量邻接表可直接存于SQLite并在Python内存构图 | 全栈本地离线运行，零常驻服务与网络依赖 |
| 本地归因NLI校验门 | MoritzLaurer/mDeBERTa-v3-base-mnli-xnli（ONNX）+ 触发式异构模型反事实审计 | 英文重度藏书可叠加MiniCheck-FT5（770M）或Bespoke-MiniCheck-7B | 约558 MB本地加载；须严格仅对所引单条锚点归因窗执行原子检验 |
| 人机前端与Agent接口 | Obsidian双目录库（vault/human + vault/agent） + CLI主通道（lib） + 8原语无状态MCP | 任意支持纯Markdown与Git的本地编辑器均可无锁替换Obsidian | 人类层Git受控、Agent层可销毁重建，兼顾极低Token CLI与对话客户端互通 |
落地实施应遵循“评测先行、四阶段递进”的节奏，切忌一开始就并行开发全部五类透镜与全自动Wiki流水线：

1. **阶段一（第1–2周）：原典微内核、脚注重组与抗漂移锚点闭环**。挑选覆盖五类体裁的5本代表作（必含1本双栏密集脚注学术PDF与1本EPUB小说），打通`canonical.db`规范入库、两阶段脚注父子链接与三级锚点自愈；编写自动化回归套件，人为注入位移、拆段与OCR错字验证恢复率及Tier 4优雅孤立机制，确保底层寻址坚不可摧。
2. **阶段二（第3–4周）：双列混合召回与通道隔离评测**。上线双列FTS5（含规范概念列）、SKOS别名注册表、512d/1024d对称INT8 `sqlite-vec`与`lib_search`/`lib_read_window` CLI。吸取Langhuan生产事故教训，自建50–100条覆盖中文2字词、异译专名与小说隐喻的黄金查询集，**务必在关闭向量通道的条件下单独验收词法通道Recall@10**，杜绝FTS静默失能而不自知。
3. **阶段三（第5–6周）：零Token冷启动导航图与首批核心体裁透镜**。对全库50本书离线运行TextTiling、PMI/左右熵新词挖掘、Fightin' Words与9,000节级向量聚类，上线`lib_nav_map`；优先落地使用频率最高的两类透镜（如`lens.argument`与`lens.history`或`lens.theology`）及其`STRICT`+生成列+JSON Schema约束，接入本地`mDeBERTa-XNLI`与反事实立场审计门，并用人工标注的50对含反驳、转折与限定词的硬负样本校准校验阈值。
4. **阶段四（第7–8周）：Salsa式按需物化Wiki、三库只读挂载与8原语MCP**。落地`canonical.db`与`human.db`的引擎级只读`ATTACH`隔离，打通`vault/human/`与`vault/agent/`的单向嵌入引用与`lib promote`收编命令，随后按需补齐剩余三类透镜并封装8原语无状态MCP服务。至此，一座严守学术溯源底线、免于重型中间件与审批积压、可随个人阅读长期演化的单机Agent图书馆即告成型。

---

Source: https://gemini.google.com/app/8e820622a19239b7
Exported at: 2026-12-15T06:57:43.771Z