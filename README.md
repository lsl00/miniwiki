# MiniWiki

一个极简的个人 Wiki：**Local First、File First**。所有知识都是磁盘上的普通 Markdown 文件，
不依赖数据库，不需要 Node 或构建工具，编译后就是一个可执行文件。

设计上刻意保持克制：只有 `net/http`、`html/template`、`embed` 三个标准库组件，
加一个 Markdown 渲染库 [goldmark](https://github.com/yuin/goldmark)；前端是原生 HTML/CSS/JS，
编辑器预览使用随二进制嵌入的 [marked](https://github.com/markedjs/marked)（MIT），没有前端框架。

## 特性

- Markdown 页面的新建、阅读、编辑、删除、重命名（移动）
- 侧边栏目录根据文件系统自动生成，支持多级目录
- `[[WikiLink]]` 与普通 Markdown 链接，自动计算反向链接
- 重命名/移动页面时自动更新指向它的链接
- 新建或修改一级标题时，文件名自动跟随标题
- 标题 + 正文全文搜索，结果带上下文与高亮
- 图片粘贴、拖拽/选择附件上传
- 支持内嵌 HTML（完全放开，见下方安全提示）
- Markdown 编辑 + 前端实时预览（零请求），格式工具栏、快捷键、列表续行、表格工具
- 浏览页自动生成文章目录（TOC），滚动时高亮当前小节
- 深色 / 浅色模式，跟随系统并可手动切换
- 响应式布局，手机浏览器可用
- 单个二进制、可离线构建（已提交 `vendor/`）

> ⚠️ **原始 HTML 已完全放开**：页面中的 `<script>`、事件处理器（如 `onclick`）、`javascript:` 链接和内联样式都会原样执行，CSP 也放开了内联脚本、内联样式与外部资源。请只打开和导入你完全信任的内容；如果远程部署且多人可写，任何能编辑页面的人都能在你的浏览器里执行任意 JS。

## 快速开始

```bash
# 需要 Go 1.22+
go run .

# 浏览器打开 http://127.0.0.1:8787
```

首次启动时，如果数据目录为空，会写入一个示例首页 `data/index.md`。
默认只监听 `127.0.0.1:8787`，数据保存在 `./data`。

## 构建

```bash
# 单文件构建（纯 Go，无 CGO）
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w" -o miniwiki .

./miniwiki -data ~/wiki
```

交叉编译示例：

```bash
GOOS=linux   GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/miniwiki-linux-arm64 .
GOOS=darwin  GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/miniwiki-darwin-arm64 .
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/miniwiki-windows-amd64.exe .
```

或直接使用 Makefile：

```bash
make build   # 当前平台
make dist    # 常见平台交叉编译到 dist/
make run     # go run .
make test    # go test ./...
make race    # go test -race ./...
```

> 仓库内已包含 `vendor/`，离线环境也能直接构建；Go 会自动使用 vendor 目录。

## 命令行参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-addr` | `127.0.0.1:8787` | 监听地址。非本机地址必须同时设置 `-auth`，否则拒绝启动 |
| `-data` | `./data` | 数据目录，Markdown 与附件都保存在这里 |
| `-auth` | 空 | HTTP Basic 认证，格式 `user:password` |
| `-seed` | `true` | 数据目录为空时写入示例首页 |

## 使用

### 页面与目录

- 页面 ID 就是相对路径（不含 `.md`），例如 `notes/go-tips` 对应 `data/notes/go-tips.md`。
- 页面标题取第一个 `# 一级标题`，没有标题时使用文件名。
- 目录树来自磁盘扫描，新建子目录后自动出现；空目录不会显示。
- 以 `.` 或 `_` 开头的文件/目录被视为隐藏，不会出现在目录和搜索中
  （`_files/` 是保留的附件目录）。

### 标题与文件名

- 新建页面保存后，文件名会改为第一个 `# 一级标题`，并保留所在目录：
  `notes/draft` + `# 草稿` → `notes/草稿.md`。
- 编辑已有页面时，修改一级标题会同步重命名文件，并更新指向它的链接。
- 只在标题变化时改名；手动「重命名」不会被下一次保存覆盖。
- 标题中的 `/ \ : * ? " < > | # % [ ]` 会替换为 `-`，并去掉首尾空白、点、短横线、下划线，最长 120 字符。
- 根目录的 `index` / `home` / `readme` 保持文件名不变，避免首页路由失效。
- 目标文件名已存在时不会覆盖：正文照常保存，页面顶部会提示保留原文件名。

### 链接

| 写法 | 行为 |
| --- | --- |
| `[[页面名]]` | WikiLink，依次按“根相对路径 → 当前目录相对路径 → 唯一文件名 → 唯一标题”解析 |
| `[[页面|显示文字]]` | 带别名的 WikiLink |
| `[[页面#小节]]` | 跳转到页面内的标题锚点（标题 ID 保留中文，重复时自动加 `-1`） |
| `[文字](notes/foo.md)` | 普通 Markdown 链接，相对当前页面解析 |
| `[文字](/view/notes/foo)` | 直接使用站内路由也可以 |

- 链接大小写不敏感（页面 ID 仍以磁盘上的真实大小写为准）。
- `[[页面#小节]]` 与 `[文字](page.md#小节)` 都会跳到对应的标题；标题 ID 由标题文本生成。
- 目标页面不存在时，链接显示为红色虚线，点击直接进入创建页面。
- 所有指向已存在页面的链接都会自动出现在目标页底部的“反向链接”中。

### 重命名 / 移动

页面右上角的「重命名」可以修改路径，修改目录即等于移动页面：

- 磁盘上的文件被移动到新位置，旧空目录自动清理。
- 所有指向该页面的 `[[WikiLink]]`（含别名、`#锚点`）与 Markdown 链接
  （相对路径、`/view/...`、引用式链接定义）都会自动更新。
- 被移动页面自身的相对 Markdown 链接会按新位置重算，避免移动后失效。
- 目标已存在、路径非法或试图经由符号链接逃逸时拒绝操作。
- 代码块与行内代码中的文字不会被改写。
- 重命名只改路径，不修改标题；之后若修改标题，文件名会再次跟随标题。

### 附件

- 编辑器内可粘贴剪贴板图片、拖拽文件，或点击“上传附件”选择文件。
- 附件扁平存放在 `data/_files/`，通过 `/files/<文件名>` 访问，Markdown 中写成
  `![说明](/files/xxx.png)`。
- 允许的类型：`png`、`jpg/jpeg`、`gif`、`webp`、`pdf`、`txt`、`md`、`csv`、`json`、`zip`。
  单文件上限 16 MiB；图片会校验文件头，伪装成图片的文件会被拒绝。
- 刻意不支持 `svg`、`html`、`js` 等可执行类型。

### 搜索、主题与快捷键

- 顶栏搜索框同时匹配标题与正文，不区分大小写。
- 侧栏「页面动态」列出最近修改的 20 页，并按引用来源数排列待写页面。点待写路径可直接创建，点引用来源可回到原文。
- 鼠标悬停或键盘聚焦正文中的站内链接时会显示文字摘要。链接带章节锚点时，会预览该节。
- 浏览页右侧（窄屏为正文上方）显示文章目录；正文有至少两个 `h2`–`h4` 标题时出现。
- 右上角按钮切换深色/浅色；首次访问跟随系统设置，选择会记录在 `localStorage`。
- 编辑器中：`Tab` 插入两个空格（表格内为切换单元格），`Ctrl/⌘+S` 保存，离开页面前会提示未保存内容。

### 编辑器

- 工具栏：标题、加粗、斜体、删除线、行内代码、代码块、链接、图片、列表、任务列表、引用、表格、分隔线。
- 快捷键：`Ctrl/⌘+B` 加粗、`Ctrl/⌘+I` 斜体、`Ctrl/⌘+K` 链接、`Ctrl/⌘+S` 保存。
- 输入 `[[` 可按标题或路径补全链接。选中页面后可继续输入 `#` 选择小节。方向键切换建议，`Enter` 或 `Tab` 确认，`Esc` 关闭。
- 未提交的编辑会留在当前浏览器。重新打开同一页面时可恢复或丢弃草稿。如果磁盘版本已变化，可以先对照两份正文。
- `Enter` 自动续写 `- `、`1. `、`- [ ] `、`> `；空列表项再按一次则退出列表。
- `Tab` / `Shift+Tab` 对选中行缩进 / 反缩进。
- 光标在表格内时出现表格工具条：`+行`、`+列`、`−行`、`−列`、对齐。
  `Tab` 在单元格间移动，最后一个单元格按 `Tab` 自动追加一行；`Enter` 在当前行下方插入一行。

## 数据布局

```
data/
├── index.md          # 首页（首个存在的 index/home/readme 会被当作首页）
├── notes/
│   └── go-tips.md
└── _files/
    └── pasted.png
```

外部编辑器可以随时修改这些文件，刷新页面即可看到变化；索引会按 `mtime + size`
增量复用解析结果。

## 安全设计

| 风险 | 措施 |
| --- | --- |
| 路径遍历 | 页面 ID 逐段校验（拒绝 `..`、绝对路径、隐藏段、控制字符），并用 `filepath.Rel` + `EvalSymlinks` 确认最终路径在数据目录内 |
| 符号链接逃逸 | 读写删前解析真实路径并重新校验；写入时对最近的已存在祖先目录做同样校验；扫描时跳过符号链接 |
| 数据损坏 | 原子写入：同目录临时文件 → `fsync` → `rename`，并 fsync 目录；任何时刻磁盘上都是完整文件 |
| XSS | ⚠️ 原始 HTML、`javascript:`/`vbscript:` 链接与内联脚本**完全放开**（`html.WithUnsafe`）；这是有意为之，风险由内容作者承担。非 Markdown 输出仍由 `html/template` 自动转义 |
| 点击劫持 / 注入 | `frame-ancestors 'none'`、`X-Frame-Options: DENY`、`nosniff`；CSP 的脚本/样式/连接等指令已放开 |
| CSRF | 双提交 Cookie（`SameSite=Strict`）+ 表单 `_csrf` 字段或 `X-CSRF-Token` 头，所有非 GET 请求强制校验 |
| 未授权访问 | `-auth` 启用 Basic 认证，恒定时间比较；未配置认证时拒绝监听非本机地址 |
| 恶意上传 | 扩展名白名单 + 16 MiB 限制 + 图片文件头校验；响应使用固定 Content-Type、`nosniff`、`CSP: sandbox`，非图片强制 `attachment` |
| 危险重命名 | 源/目标都经过页面 ID 与符号链接校验，拒绝覆盖已有页面；文件移动后链接改写仍走原子写 |
| 资源耗尽 | 请求体上限 20 MiB，单页上限 4 MiB，头部大小与超时均有上限 |

## 远程部署

MiniWiki 不内置 TLS。对外提供访问时，请放在反向代理之后，并且务必启用 `-auth`：

```bash
miniwiki -addr 127.0.0.1:8787 -data /srv/wiki-data -auth "alice:$(cat /etc/miniwiki.pass)"
```

Caddy：

```
wiki.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

Nginx：

```nginx
location / {
    proxy_pass http://127.0.0.1:8787;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;  # 用于给 Cookie 加 Secure
}
```

说明：

- 只监听本机端口，公网流量经代理的 HTTPS。
- 代理设置 `X-Forwarded-Proto: https` 时，CSRF Cookie 会自动加上 `Secure`。
- 没有内置限流；如需公开访问，建议在代理层增加速率限制。
- Basic 认证凭据在代理到本机的这一段是明文 HTTP，但该段不离开本机。

## 开发与测试

```bash
gofmt -l .        # 格式检查（忽略 vendor）
go vet ./...
go test ./...     # 核心测试
go test -race ./...
```

测试覆盖：

| 文件 | 覆盖内容 |
| --- | --- |
| `store_test.go` | 页面 ID 校验、路径遍历、符号链接逃逸、原子写、目录/标题、搜索、反向链接、附件校验、换行归一化 |
| `render_test.go` | WikiLink 解析与别名、链接改写、缺失页面、代码块豁免、原始 HTML 透传、GFM 表格/任务列表 |
| `server_test.go` | 创建/读取/删除、CSRF、Basic 认证、HTTP 层路径遍历、上传流程、CSP/安全头、404、首页回退、监听保护 |
| `rename_test.go` | 相对路径计算、WikiLink/相对/路由/引用式链接改写、代码块豁免、移动后自身链接重算、存储层移动与冲突、HTTP 重命名流程 |
| `title_test.go` | 一级标题提取、文件名 slug、保存时标题驱动重命名、冲突保留、首页豁免 |

## 项目结构

```
.
├── main.go              # 启动、参数、监听保护、示例首页
├── handlers.go          # 路由、认证/CSRF/安全头中间件、各页面处理器
├── store.go             # 文件存储、路径安全、原子写、快照索引、搜索、附件
├── render.go            # goldmark 配置、WikiLink 解析器、链接改写
├── rename.go            # 页面移动与全站链接更新
├── templates/*.html     # 页面模板（layout + 各视图）
├── static/style.css     # 样式（CSS 变量，深浅色）
├── static/app.js        # 主题、移动端目录、前端预览、文章目录、上传
├── static/marked.min.js # 前端 Markdown 预览（MIT，随二进制嵌入）
├── *_test.go            # 测试
├── go.mod / go.sum
├── vendor/              # 依赖（goldmark）源码，保证离线构建
├── Makefile
└── README.md
```

核心代码（后端 + 模板 + 前端）约 4500 行，测试约 1300 行；后端依赖 goldmark，前端预览依赖 marked，均为 MIT。

## 已知限制

- 没有版本历史、回收站；删除即从磁盘移除。
- 链接改写覆盖 WikiLink、行内链接与引用式链接定义；图片链接不改写，代码块中的内容按设计保持不变。
- 没有实时协同编辑；同一页面被外部编辑器同时写入时，最后一次保存获胜（原子写保证不会写出半个文件）。
- 搜索是简单的大小写不敏感子串匹配，没有分词和索引。
- 单进程、单实例；内存中保留全部页面文本用于搜索与反向链接。
- 索引按 `mtime + size` 判断是否需要重新解析；极端情况下（同一秒内、大小不变的外部修改）可能延迟一次刷新。
- 前端预览使用 marked，与保存后的 goldmark 在标题锚点、极少数 GFM 细节上可能有差异；最终页面始终以 goldmark 为准。
- 预览在浏览器主线程渲染，超大文档（数 MB）可能出现短暂卡顿。
- 文章目录由前端根据 `h2`–`h4` 生成；禁用 JavaScript 时不显示。
- 编辑器仍是原生 textarea：表格工具识别常见 GFM 表格；多行单元格、HTML 内嵌管道、格式异常的表可能需要手动修改。
