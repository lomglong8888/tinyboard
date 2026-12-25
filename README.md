# TinyBoard

TinyBoard 是一个用 Go 编写的极简匿名留言板，也是一个适合人类与程序共同使用的公共信息发布终端。它不需要注册、登录、Cookie、Redis、MySQL 或 Node.js，只依赖一个静态编译的二进制文件和一个 SQLite 数据文件；页面仅加载内嵌的本地 KaTeX 脚本渲染数学公式。

- 单文件部署，`CGO_ENABLED=0`，不依赖系统预装 SQLite
- 默认匿名留言，也可选填自定义发帖人名称（仅作显示名，不做身份认证）
- 极简纯文本风格页面，支持 Markdown（GFM）、代码语法高亮与 KaTeX 数学公式，支持系统深色模式，主页面 HTML + CSS 合计约 9.9 KB
- 内置 Skill 页面：`/skill` 展示嵌入二进制的 API Skill，`/skill.md` 提供原始 Markdown
- 核心操作无需 JavaScript，包括在网页输入管理 Token 删帖；数学公式由本地 KaTeX（无 CDN）渐进增强渲染
- 提供 `/raw`、`/latest`、`/api/messages` 等适合 `curl`、脚本和嵌入式设备使用的接口
- SQLite WAL、`synchronous=FULL`、写入串行化、在线备份、优雅关闭
- 内存限流、跨站表单防护、网页/API 管理员删除、只读模式

## 快速开始

要求：**Go 1.27.5 或更新版本**（当前稳定版）。

```sh
# 编译：生成静态链接的 tinyboard
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=1.0.0" -o tinyboard .

# 直接启动，默认监听 127.0.0.1:8080，数据写入 ./data/board.db
./tinyboard

# 或使用 Makefile
make build
./tinyboard

./tinyboard --version    # tinyboard 1.0.0
./tinyboard --help
```

启动后访问 <http://127.0.0.1:8080/>。首次启动会自动创建数据目录、数据库和表结构；初始化失败会明确报错并以非零状态退出，不会删除或覆盖已有数据库文件。

## 配置

全部通过环境变量配置，未设置时使用默认值。配置值非法时会给出明确错误并退出，不会静默回退。

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `BOARD_ADDR` | `127.0.0.1:8080` | 监听地址。使用反向代理时保持回环地址；容器内需为 `0.0.0.0:8080` |
| `BOARD_DB` | `./data/board.db` | SQLite 文件路径，父目录自动创建；不允许 `:memory:` 或 `file:` URI |
| `BOARD_TITLE` | `TinyBoard` | 页面标题，最长 200 字符，模板自动转义 |
| `BOARD_MAX_LENGTH` | `2000` | 每条留言最大 Unicode 字符（码点）数，范围 1–100000 |
| `BOARD_PAGE_SIZE` | `50` | 浏览器页面每页留言数，范围 1–500 |
| `BOARD_RATE_LIMIT` | `10s` | 每个 IP 的提交间隔，默认每 10 秒 1 条；`0` 关闭写入限流 |
| `BOARD_READ_RATE_LIMIT` | `20/s` | 每个 IP 的读取速率，格式 `<数量>/s` 或 `<数量>/m`，突发约为 2 秒的量；`0` 或 `off` 关闭 |
| `BOARD_ADMIN_TOKEN` | 空 | 管理 Token，同时用于网页 `/admin` 删帖与 `DELETE /api/messages/{id}`；留空时两者都彻底禁用（管理页返回 404）。不允许包含空白或控制字符 |
| `BOARD_TRUSTED_PROXIES` | 空 | 可信反向代理 IP 或 CIDR，逗号分隔，支持 IPv4/IPv6。只有直连对端在列表中时才解析 `X-Forwarded-For` |
| `BOARD_LOG_LEVEL` | `info` | `debug`、`info`、`warn`、`error` |
| `BOARD_READ_ONLY` | `false` | `true` 时允许查看，禁止所有留言提交以及网页/API 管理员删除 |
| `BOARD_CSRF_PROTECTION` | `true` | 是否启用跨站来源校验（`Origin` / `Referer` / `Sec-Fetch-Site`）。仅特殊代理、内嵌页面或自动化客户端需要时设为 `false`；关闭后只读模式、限流与管理员 Token 校验仍然生效 |

示例文件见 [.env.example](.env.example)。管理 Token 建议用 `openssl rand -hex 32` 生成。

> 只读模式是应用层逻辑：SQLite 以 WAL 模式运行，数据目录与数据库文件仍需对进程可写。
>
> 跨站防护默认开启；只有明确需要时才设置 `BOARD_CSRF_PROTECTION=false`，关闭后跨站防护不再拦截来源不匹配的网页/API 提交。

## 页面

- `GET /`：留言板首页，按时间从新到旧排列，每页默认 50 条
- `GET /?page=2`：翻页；非法页码返回 `400`
- 提交表单 `POST /messages`：提交字段 `content` 与可选的 `author`；成功后返回 `303 See Other` 到 `/?page=1#m-<id>`（Post/Redirect/Get）
- 主页面只包含标题、可选发帖人输入框、多行输入框、提交按钮、留言列表、分页以及 Raw / JSON / Skill 入口；配置管理 Token 后右上角额外显示 `Admin` 入口
- `GET /skill`：以 HTML 页面展示嵌入二进制的 TinyBoard API Skill 原文（内容自动 HTML 转义）；`GET /skill.md` 返回原始 Markdown，Content-Type 为 `text/markdown; charset=utf-8`
- `GET /admin`：网页管理页，仅在配置 `BOARD_ADMIN_TOKEN` 后可访问；显示 `Admin token` 输入框和每条留言的 `Delete` 按钮，未配置 Token 时返回 `404`
- 网页提交删除 `POST /admin/delete`：表单字段 `token`、`id`、`page`；校验 Token 与跨站来源后删除，成功以 `303` 返回 `/admin`（保留页码），只读模式下隐藏删除控件并拒绝提交
- 发帖人留空即为匿名留言；填写后显示为 `Author: 名称`，留空显示 `Anonymous`
- 留言正文在服务端以 goldmark 渲染为安全的 Markdown HTML（GFM 表格、删除线、自动链接、任务列表）：原始 HTML 一律丢弃，危险协议链接被过滤，`html/template` 仍负责页面其余部分的转义；段内软换行保留为换行，段落/列表/表格单元格使用 `white-space: pre-wrap` 保留连续空格与缩进，行首普通缩进转为不换行空格以保护纯文本 ASCII 图示
- 代码块使用 Chroma 做类名模式的语法高亮（`/static/highlight.css` 随系统深色模式切换主题），行内代码与围栏代码块样式独立，长代码可横向滚动；围栏代码块之间的公式不会被误解析
- 数学公式支持 `$...$`、`$$...$$`、`\(...\)`、`\[...\]`：服务端先把公式抽离为占位元素，避免下划线、星号等被 Markdown 解析，并输出转义后的 TeX 原文；浏览器加载内嵌的 KaTeX 后再排版，禁用 JavaScript 时仍可阅读 TeX 原文。围栏代码块与行内代码中的 `$` 不会被当作公式，`$5 和 $10` 这类金额不会被误判
- 静态资源全部嵌入二进制：`/static/style.css`、`/static/highlight.css`、`/static/math.js`、`/static/katex/*`（KaTeX JS、CSS 与 WOFF2 字体），以及 `/static/favicon.svg` 与 `/favicon.ico`；页面引用带 `?v={{.AssetVersion}}` 版本参数避免升级后读到旧缓存，不访问任何外部 CDN
- 界面语言为英文（`lang="en"`），无第三方字体、CDN、统计脚本、动画或渐变；`/raw` 会把 Markdown 转换为可读纯文本，`/latest` 与 JSON API 仍返回未经 Markdown 处理的原始文本

## 纯文本接口

### `GET /raw`

按 ID 升序返回留言，每条格式为：

```text
[1] 2026-12-21T10:00:00Z
第一条留言

[2] 2026-12-21T10:05:00Z Author: 小明
服务器维护通知
```

- `Content-Type: text/plain; charset=utf-8`
- 不输出 HTML、ANSI 颜色、广告或无关信息
- 正文先按 Markdown 结构转换为可读纯文本：去掉标题、粗体、链接、列表、引用、代码围栏与表格等语法标记，常见 LaTeX 公式转换为 Unicode 文本（如 `\frac{1}{3}` → `1/3`、`^2` → `²`、`\alpha` → `α`），原始 HTML 标签直接丢弃；`/latest` 与 JSON API 仍返回原始 Markdown
- 默认不截断历史，保留留言换行；Markdown 块之间以空行分隔
- 匿名留言头行保持 `[id] 时间` 格式不变；带发帖人时头行追加 ` Author: <name>`，解析 `/raw` 的程序应允许头行时间后出现这段可选后缀
- 使用 keyset 分批查询并流式输出（每批 128 条），每批查询结束后立即释放数据库读快照，不会把全部数据一次性读入内存；客户端断开或请求取消后停止后续批次
- 终端安全处理：换行与制表符保留，其他 C0/C1 控制字符及双向文本控制符替换为 `U+FFFD`；JSON 接口仍保留原始文本
- `GET /raw?format=content` 只输出正文，不包含编号、时间或发帖人；每条正文后跟一个空行（`\n\n`）作为分隔

查询参数：

| 参数 | 说明 |
| --- | --- |
| `limit=N` | 正整数。未指定 `after` 且未指定 `order` 时，表示“最新 N 条”，结果仍按 ID 升序 |
| `after=X` | 仅返回 ID 大于 `X` 的留言；`X` 为非负整数 |
| `order=asc\|desc` | 排序方向。`desc` 按 ID 从大到小；显式 `asc` 从头返回前 `limit` 条 |
| `format=content` | 仅 `/raw` 支持，只输出正文 |

组合语义（`/raw` 与 `/api/messages` 一致）：

```sh
curl -fsS http://127.0.0.1:8080/raw                      # 全部，ID 升序
curl -fsS 'http://127.0.0.1:8080/raw?limit=10'            # 最新 10 条，输出为 ID 升序
curl -fsS 'http://127.0.0.1:8080/raw?after=100'           # ID > 100 的全部留言，升序
curl -fsS 'http://127.0.0.1:8080/raw?after=100&limit=10'  # ID > 100 的前 10 条，升序，适合增量同步
curl -fsS 'http://127.0.0.1:8080/raw?order=desc'          # 全部，ID 降序
curl -fsS 'http://127.0.0.1:8080/raw?format=content&limit=10'
curl -fsS 'http://127.0.0.1:8080/raw?order=desc&after=100&limit=10'  # 先过滤 ID > 100，再降序取 10 条
```

注意：`order=asc&limit=10`（显式 asc）返回最旧的 10 条；不带 `order` 的 `limit=10` 返回最新的 10 条（升序输出）。非法参数返回 `400`。

### `GET /latest`

直接返回最新一条留言的原始正文（不做 Markdown 转换，保留原始 Markdown 源码），不附加 HTML、JSON、时间戳、编号、发帖人或额外换行；只做终端控制字符净化。数据库为空时返回 `204 No Content`。

```sh
curl -fsS http://127.0.0.1:8080/latest
```

## JSON API

所有 `/api` 响应均为 `Content-Type: application/json; charset=utf-8`，包括错误响应（`{"error":"..."}`）；未知 `/api` 路径返回 JSON 404，方法不匹配返回 JSON 405 并带 `Allow` 头。

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/messages` | 留言数组，默认 ID 升序；支持 `limit`、`after`、`order`，语义同 `/raw` |
| `GET /api/messages/latest` | 最新一条留言；数据库为空返回 `204` |
| `GET /api/messages/{id}` | 指定 ID 的留言；不存在返回 `404`，ID 非法返回 `400` |
| `GET /api/count` | 返回 `{"count":123}` |
| `POST /api/messages` | 发布留言，成功返回 `201` 与完整留言 JSON，并带 `Location: /api/messages/{id}` |
| `DELETE /api/messages/{id}` | 管理员删除；成功 `204` |

单条留言结构：

```json
{
  "id": 1,
  "content": "Hello World",
  "author": "小明",
  "created_at": "2026-12-21T10:00:00Z"
}
```

- `created_at` 为 UTC RFC3339，由服务器在写事务开始后生成
- `author` 为可选字段：匿名留言不输出该字段（`omitempty`），以保持原匿名留言 JSON 格式兼容
- 列表接口使用流式 JSON 编码，大批量数据不会整体载入内存
- 默认不启用 CORS

### 发布留言

三种请求格式共用同一套校验、只读检查、跨站检查和写入限流。JSON 与 urlencoded 表单支持可选的 `author` 字段；`text/plain` 只表示正文，始终为匿名留言：

```sh
# 纯文本（匿名）
curl -fsS -X POST http://127.0.0.1:8080/api/messages \
  -H 'Content-Type: text/plain' \
  --data-binary 'Hello World'

# JSON（可带自定义发帖人；省略 author 或留空即匿名）
curl -fsS -X POST http://127.0.0.1:8080/api/messages \
  -H 'Content-Type: application/json' \
  -d '{"content":"Hello World","author":"小明"}'

# urlencoded 表单（curl 默认格式；author 可省略）
curl -fsS -X POST http://127.0.0.1:8080/api/messages \
  --data-urlencode 'content=Hello World' \
  --data-urlencode 'author=小明'
```

校验规则：

- 必须是有效 UTF-8，拒绝非法 UTF-8 与 NUL 字符
- 拒绝空字符串或仅包含 Unicode 空白的留言
- 留言长度按 Unicode 码点计数，默认最多 2000 个字符（Emoji 计为 1 个字符）
- 发帖人会去除首尾空白，留空表示匿名；最多 50 个 Unicode 字符；拒绝换行、控制字符、双向控制符和非法 UTF-8（固定上限，不提供单独环境变量）
- `\r\n` 与单独的 `\r` 统一规范化为 `\n`，其余内容不做裁剪
- 请求体大小限制为 `max(64 KiB, BOARD_MAX_LENGTH × 16 + 1024)` 字节；超限返回 `413`
- 不支持的 `Content-Type` 返回 `415`；JSON 必须是单个对象且不接受未知字段
- 纯文本与 JSON 中的控制字符（如 ESC）可以保存，但不会在 `/raw`、`/latest` 中裸输出
- 任何失败都不会写入留言；只有 SQLite 事务提交成功后才返回 `201`

### 管理员删除（网页与 API）

设置 `BOARD_ADMIN_TOKEN` 后同时启用网页管理页和 API 删除，留空时两者都彻底禁用（始终返回 `404`）。

#### 网页端删帖

1. 设置环境变量 `BOARD_ADMIN_TOKEN` 并重启服务，例如 `BOARD_ADMIN_TOKEN="$(openssl rand -hex 32)" ./tinyboard`
2. 打开 <http://127.0.0.1:8080/admin>，或点击主页面右上角的 `Admin` 入口
3. 在 `Admin token` 输入框中填入 Token，然后点击对应留言右侧的 `Delete` 按钮

说明：

- 纯 HTML 表单实现，不需要 JavaScript，也不使用 Cookie 或会话
- Token 通过 `POST /admin/delete` 的请求体提交，不进入 URL、页面 HTML、Cookie 或日志；每次删除都要重新输入 Token
- 管理页不提供读取或显示 Token 的能力，也不显示已配置的 Token；配置了 Token 后主页面会显示 `Admin` 入口（隐藏 URL 不构成安全边界，安全性来自 Token）
- 网页删除与 API 删除共用同一管理 Token，并同样执行跨站来源检查、SHA-256 + `subtle.ConstantTimeCompare` 校验和只读模式限制
- 删除成功返回 `303 See Other` 回到 `/admin`（保留当前页码）；Token 错误返回 `403`，留言不存在返回 `404`，编号非法返回 `400`，只读模式返回 `403` 且不删除
- 管理员删除不受公开提交限流影响

#### API 删除

```sh
curl -i -X DELETE http://127.0.0.1:8080/api/messages/1 \
  -H 'Authorization: Bearer <token>'
```

- `BOARD_ADMIN_TOKEN` 为空时接口彻底禁用，始终返回 `404`
- 缺少或错误的 Bearer Token 返回 `401`，并带 `WWW-Authenticate: Bearer realm="tinyboard"`
- Token 比较先做 SHA-256 再使用 `subtle.ConstantTimeCompare`，避免长度与内容时序泄漏
- 只读模式下有效管理员删除返回 `403`
- 删除成功返回 `204`；不存在返回 `404`
- 使用 `INTEGER PRIMARY KEY AUTOINCREMENT`，被删除的 ID 永不复用
- 管理员删除不受公开提交限流影响

## 安全与稳定性设计

- **SQLite**：每个连接通过 DSN 应用 `busy_timeout=5000`、`journal_mode=WAL`、`synchronous=FULL`、`foreign_keys=ON`；连接池上限 8；`_txlock=immediate`；写入由容量为 1 的信号量串行化（等待可被请求 context 取消），读取可并发
- **迁移**：使用 `PRAGMA user_version`，在写事务中原子应用；当前 schema 为 v2（v1 旧库自动增加 `author` 列并保留原有留言，旧留言视为匿名）；发现更高版本数据库时拒绝启动，不修改原文件；损坏数据库不会被自动删除或覆盖
- **流式读取**：keyset 分页、逐批短查询，避免长时间持有读事务阻塞 WAL checkpoint，也避免大结果集占用内存
- **HTTP 服务**：`ReadHeaderTimeout=5s`、`ReadTimeout=15s`、`IdleTimeout=60s`、最大请求头 16 KiB；不使用全局 `WriteTimeout`，普通请求由中间件设置 30 秒写超时，流式接口每批写出前重置为 60 秒，兼顾慢客户端与正常大文件下载
- **优雅关闭**：监听 `SIGINT` / `SIGTERM`，最多等待 15 秒让在途请求结束，随后强制关闭并正确关闭数据库连接
- **错误处理**：SQLITE_BUSY/LOCKED/READONLY/IOERR/FULL/CANTOPEN 映射为 `503 Service Unavailable` 并带 `Retry-After: 1`；其余存储错误返回通用 `500`。客户端不会看到 SQL、路径或内部错误文本
- **请求限制**：`http.MaxBytesReader` 限制请求体；所有入口拒绝超大、非法或空白内容
- **安全响应头**：`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: same-origin`（跨站不发送 Referer，同时避免浏览器对同源表单提交发送 `Origin: null`）、`Cross-Origin-Resource-Policy: same-origin`、`Permissions-Policy`、严格的 `Content-Security-Policy`（`default-src 'none'; img-src 'self'; style-src 'self'; style-src-attr 'unsafe-inline'; script-src 'self'; font-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`）；脚本与字体仅允许同源本地资源，`style-src-attr` 仅为 KaTeX 生成的行内样式放行，KaTeX 以 `trust: false` 渲染用户提供的 TeX
- **跨站表单防护**：提交入口检查 `Sec-Fetch-Site`、`Origin`（无 `Origin` 时回退 `Referer`），来源主机与 `Host` 不一致返回 `403`；`curl` 等不带这些头的客户端可正常使用
- **限流**：写入与读取使用两个独立的内存令牌桶。写入默认每 IP 每 10 秒 1 条（突发 1），读取默认每 IP 20 次/秒（突发约 2 秒）。超限返回 `429` 和 `Retry-After`；过期桶按需定期清理，条目总数上限 100000，防止内存无限增长
- **客户端 IP**：默认不信任 `X-Forwarded-For`。仅当直连对端属于 `BOARD_TRUSTED_PROXIES` 时，从右向左跳过可信代理取第一个非可信地址，客户端伪造的左侧条目不会被采信；支持 IPv4、IPv6 与 IPv4-mapped IPv6
- **网页管理删帖**：`/admin` 仅在配置管理 Token 后开放；Token 输入框为 `type="password"`，表单只通过 POST 请求体提交 Token，页面、Cookie、URL 与日志均不保存 Token。删除提交执行跨站检查、恒定时间 Token 比较和只读检查；未配置 Token 时管理页与删除表单接口返回 `404`
- **隐私与日志**：不使用 Cookie，不保存 IP、User-Agent。访问日志仅记录方法、路径、状态码、字节数和耗时，不记录查询串、留言正文、完整客户端 IP 或管理 Token。panic 会被恢复并记录堆栈，客户端只收到通用 500
- **防资源耗尽**：流式响应支持 context 取消与写失败中止（`http.ErrAbortHandler`），避免把截断内容当作完整响应；`/healthz`、`/readyz` 与静态资源不占用读取限流额度

## 命令行

```sh
./tinyboard                         # 启动服务
./tinyboard --version               # 显示版本
./tinyboard --help                  # 显示帮助与环境变量说明
./tinyboard backup --output backup.db   # 在线备份 BOARD_DB 指向的数据库
```

- 未知参数或子命令退出码为 `2`，配置错误退出码为 `2`，运行时/备份失败退出码为 `1`
- 正常收到 `SIGINT`/`SIGTERM` 后退出码为 `0`
- 日志以 `log/slog` 文本格式输出到标准错误，包含时间、级别、消息和错误字段

## 部署

### Linux 二进制 + systemd

```sh
# 编译（任选其一）
make build
# make release   # 同时生成 dist/tinyboard-linux-amd64 与 dist/tinyboard-linux-arm64

# 创建专用用户与目录
sudo useradd --system --home-dir /var/lib/tinyboard --shell /usr/sbin/nologin tinyboard
sudo install -d -o tinyboard -g tinyboard -m 0750 /var/lib/tinyboard
sudo install -m 0755 tinyboard /usr/local/bin/tinyboard

# 安装 systemd 单元（默认使用 127.0.0.1:8080 与 /var/lib/tinyboard/board.db）
sudo install -m 0644 deploy/systemd/tinyboard.service /etc/systemd/system/tinyboard.service

# 可选：额外环境变量；文件内设置会覆盖单元中的默认值
sudo install -m 0600 .env.example /etc/tinyboard.env
sudo editor /etc/tinyboard.env
# 注意：若沿用 .env.example 中的 BOARD_DB=./data/board.db，相对路径会基于
# WorkingDirectory=/var/lib/tinyboard 解析为 /var/lib/tinyboard/data/board.db；
# 想使用单元默认的 /var/lib/tinyboard/board.db，请改成绝对路径或删除该行。

sudo systemctl daemon-reload
sudo systemctl enable --now tinyboard
systemctl status tinyboard
journalctl -u tinyboard -f
```

单元包含 `NoNewPrivileges`、`ProtectSystem=strict`、`ProtectHome`、`PrivateTmp`、空 `CapabilityBoundingSet` 与 `ReadWritePaths=/var/lib/tinyboard`。如果修改 `BOARD_DB` 到其他目录，需要同步调整 `ReadWritePaths`。

### Alpine Linux + OpenRC

```sh
# 编译静态二进制（见 Makefile 或 CGO_ENABLED=0 go build）
addgroup -S tinyboard
adduser -S -D -H -G tinyboard -s /sbin/nologin tinyboard
install -d -o tinyboard -g tinyboard -m 0750 /var/lib/tinyboard
install -m 0755 tinyboard /usr/bin/tinyboard
install -m 0755 deploy/openrc/tinyboard /etc/init.d/tinyboard
install -m 0640 deploy/openrc/tinyboard.conf /etc/conf.d/tinyboard
touch /var/log/tinyboard.log && chown tinyboard:tinyboard /var/log/tinyboard.log && chmod 0640 /var/log/tinyboard.log
vi /etc/conf.d/tinyboard
rc-update add tinyboard default
rc-service tinyboard start
tail -f /var/log/tinyboard.log
```

OpenRC 脚本使用 `supervise-daemon` 自动拉起进程，进程以 `tinyboard` 用户运行。修改 `/etc/conf.d/tinyboard` 后执行 `rc-service tinyboard restart`。

### Docker / Compose

```sh
# 使用 Compose（默认绑定 127.0.0.1:8080，数据保存在命名卷 tinyboard-data）
cp .env.example .env
docker compose up -d --build
docker compose logs -f tinyboard
docker compose down       # 数据保留在命名卷中
```

或直接构建运行：

```sh
docker build -t tinyboard:1.0.0 .
docker run -d --name tinyboard \
  -p 127.0.0.1:8080:8080 \
  -v tinyboard-data:/data \
  --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  tinyboard:1.0.0
```

- 多阶段构建：`golang:1.27-alpine` 编译，运行阶段为 `alpine:3.22`
- `CGO_ENABLED=0`，运行镜像无需安装 SQLite
- 容器以非 root 用户 `tinyboard`（UID/GID `10001`）运行，数据目录 `/data` 为持久化卷
- 镜像内置 `HEALTHCHECK`（BusyBox `wget` 访问 `/healthz`）；Compose 也定义了健康检查
- Compose 中 `BOARD_ADDR=0.0.0.0:8080`、`BOARD_DB=/data/board.db` 已固定，便于端口映射；其他变量从 `.env` 读取
- 使用 Podman 时，默认 OCI 镜像格式会忽略 `HEALTHCHECK`，可加 `--format docker` 构建；可运行 `podman compose` 或改用上面的 `podman run`

### 反向代理

#### Caddy

参考 [deploy/Caddyfile](deploy/Caddyfile)：

```caddyfile
example.com {
    encode zstd gzip
    reverse_proxy 127.0.0.1:8080
}
```

Caddy 自动处理 HTTPS 并追加 `X-Forwarded-For`。TinyBoard 使用：

```sh
BOARD_ADDR=127.0.0.1:8080
BOARD_TRUSTED_PROXIES=127.0.0.1/32,::1/128
```

#### Nginx

参考 [deploy/nginx.conf](deploy/nginx.conf)，配置了 80 → 443 跳转、TLS、`Host $http_host` 透传、`X-Forwarded-For $proxy_add_x_forwarded_for`、关闭代理缓冲以适配流式输出。TinyBoard 同样使用 `BOARD_TRUSTED_PROXIES=127.0.0.1/32,::1/128`。

**重要：**

- `BOARD_ADDR` 应只监听回环地址（或通过防火墙禁止外部直连 8080），否则客户端可以绕过代理直接伪造 `X-Forwarded-For`
- 只有当直连对端确实是你配置的代理时，`BOARD_TRUSTED_PROXIES` 才会生效
- 使用 Compose 并从宿主机反向代理时，容器内看到的直连对端通常是 Docker/Podman 网桥网关而非 `127.0.0.1`。请查出网桥网关地址后填入 `BOARD_TRUSTED_PROXIES`（例如 `172.18.0.1/32`）。不确定时宁可留空：所有请求会按网桥地址共享限流额度，但不会错误信任伪造的 XFF
- 可在反向代理层额外启用 HSTS；应用本身不发 HSTS，因为无法判断外部是否始终为 HTTPS
- Nginx 的 `client_max_body_size` 保持大于应用自身限制即可；应用会返回精确的 `413`

### 跨平台编译

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=1.0.0" -o tinyboard-linux-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=1.0.0" -o tinyboard-linux-arm64 .
# 或
make release
```

产物为静态链接 ELF，不依赖服务器预装 SQLite、libc 或 Go 运行时。

## 备份、验证与恢复

### 在线备份

```sh
# 默认备份 BOARD_DB（./data/board.db）
./tinyboard backup --output backup-$(date +%F).db

# 或显式指定源数据库
BOARD_DB=/var/lib/tinyboard/board.db ./tinyboard backup --output /var/backups/tinyboard/board-$(date +%F).db
```

`tinyboard backup` 的特点：

- 使用 SQLite `VACUUM INTO` 在一致性快照上备份，**可以在服务持续运行时执行**
- 先写入同目录临时文件，执行 `PRAGMA integrity_check`、结构版本与 `messages` 表可读性检查，再 `fsync` 并通过硬链接原子发布
- 目标文件已存在时拒绝覆盖（退出码 `1`）；不会覆盖已有备份
- 备份文件权限为 `0600`，是独立完整的单文件数据库，不需要携带 `-wal` 或 `-shm`
- 备份期间会持有源库读快照，超大数据库建议在低峰期执行；`VACUUM INTO` 需要额外的目标磁盘空间（约等于压缩后的数据库大小）

**不要**把运行中的 `board.db` 直接 `cp` 作为唯一备份：WAL 中已提交但未 checkpoint 的数据可能不在主文件里，运行中复制还可能得到不一致的快照。若要在停机状态手工复制，必须同时复制 `board.db`、`board.db-wal`、`board.db-shm`（若存在）。

### 备份验证

- 正常通过 `tinyboard backup` 生成时，命令退出码为 `0` 即表示已经通过完整性与表可读性检查
- 可选人工复核（在备份副本上进行，避免改动备份原件）：

```sh
mkdir -p ./backup-check
cp backup-2026-12-21.db ./backup-check/board.db
# 若系统安装了 sqlite3：
sqlite3 ./backup-check/board.db 'PRAGMA integrity_check;'   # 期望输出 ok

# 或用 TinyBoard 启动一个临时只读实例（换端口，使用临时库副本）
BOARD_ADDR=127.0.0.1:18081 BOARD_DB=./backup-check/board.db BOARD_READ_ONLY=true ./tinyboard &
curl -fsS http://127.0.0.1:18081/api/count
curl -fsS 'http://127.0.0.1:18081/raw?limit=5'
kill %1
rm -rf ./backup-check
```

将临时实例返回的计数与生产 `/api/count` 对比（在线备份只保证备份开始后的快照，若期间有新留言，计数可能略小）。

### 恢复

1. 停止服务，确保没有进程占用数据库：

```sh
sudo systemctl stop tinyboard        # 或 rc-service tinyboard stop / docker compose stop
```

2. 将旧的数据库及 WAL/SHM 文件整体移走留档（不要直接删除，便于回滚）：

```sh
cd /var/lib/tinyboard
sudo mv board.db board.db.old-$(date +%s)
[ -f board.db-wal ] && sudo mv board.db-wal board.db-wal.old-$(date +%s)
[ -f board.db-shm ] && sudo mv board.db-shm board.db-shm.old-$(date +%s)
```

3. 复制备份并修正权限：

```sh
sudo install -o tinyboard -g tinyboard -m 0600 /path/to/backup-2026-12-21.db /var/lib/tinyboard/board.db
```

4. 启动并验证：

```sh
sudo systemctl start tinyboard
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/api/count
```

Docker / Compose 恢复：停止容器后把备份文件放入 `tinyboard-data` 卷对应的 `/data/board.db`（并移走旧 `-wal`/`-shm`），再启动容器。恢复后 ID 序列随备份一并恢复，不会复用备份中已存在的 ID。

## 测试与实测结果

测试环境：Fedora Linux 45 x86_64，Go 1.27.5，GCC 可用（用于 `-race`），内核 7.3.9。测试全部在本工作目录内执行，SQLite 使用 `modernc.org/sqlite v1.64.0`。加入 Markdown/KaTeX/Chroma 与 `/raw` 纯文本转换后，也在 Windows 上使用 Go 1.27.5 重新跑通全部测试（覆盖率 78.2%）。

### 自动化测试

| 命令 | 结果 |
| --- | --- |
| `go fmt ./...` | 通过，无格式变更 |
| `go vet ./...` | 通过 |
| `go test ./... -count=1` | 通过（0.920s；Windows 复核 0.641s） |
| `go test -cover ./... -count=1` | 通过，语句覆盖率 78.2% |
| `CGO_ENABLED=1 go test -race ./... -count=1` | 通过（2.759s），无数据竞争 |
| `go build ./...` | 通过 |
| `make build` | 通过，生成静态二进制；`./tinyboard --version` 输出 `tinyboard 1.0.0` |
| `TINYBOARD_STRESS=1 go test -run TestConcurrentStress -count=1 -v .` | 通过 |

已覆盖的场景包括：三种提交格式；匿名与自定义发帖人、发帖人首尾空白裁剪、50 字符边界、换行/控制字符/双向控制符/非法 UTF-8 拒绝、作者字段 XSS 转义、`/raw?format=content` 不包含作者；中文、Emoji、多行文本；空白、超长（按码点计数）、非法 UTF-8、NUL；HTML/XSS 转义；SQL 注入输入；`/raw` 各查询参数与终端控制字符净化；`/latest` 与空库 204；`/api/messages*` 全部接口与 JSON 404/405；增量读取、分页、排序、超过 128 条的多批次流式输出；Markdown/GFM 渲染、原始 HTML 丢弃、危险链接过滤、围栏代码块 Chroma 高亮、KaTeX 公式分隔符（含代码块内 `$` 与金额误判保护）、公式转义与占位符冲突、ASCII 缩进保留、`/raw` 纯文本转换（表格对齐、常见 LaTeX→Unicode）、KaTeX 静态资源路由与缓存版本参数；Skill 页面与 `/skill.md` 原始内容、首页 Skill 入口、嵌入技能与 `.trae/skills/tinyboard-api/SKILL.md` 同步校验、技能页不含脚本或管理 Token；数据库持久化、重启与 v1→v2 迁移/版本保护、损坏库不被修改；并发写入与读取；请求取消；限流、过期清理、条目上限、可信代理与 IPv6；管理员 API 鉴权与 ID 不复用；网页管理删帖（Token 未配置禁用、错误/缺失 Token、跨站提交、只读模式、分页回跳、管理页不泄露 Token）；只读模式；CSRF；安全响应头；panic 恢复；日志不泄漏正文/IP/Token；在线备份、备份不覆盖、恢复演练与写入并发时的备份快照。

无法在本环境验证、或只做了静态检查的部分见“已知限制与潜在风险”。

### 并发压力测试

| 场景 | 结果 |
| --- | --- |
| 普通压力测试（`TINYBOARD_STRESS=1`） | 32 个写协程 × 8 条 = 256 条留言，16 个读协程共 1360 次读取请求；耗时 391 ms，写入速率 654.3 条/秒；全部 ID 无重复、无丢失，最终 `/api/count = 256`，`/raw` 块数 = 256 |
| 压力测试堆内存（Go `HeapAlloc`） | 测试前 530 KiB → 测试后 1918 KiB；`HeapSys` 17088 KiB，`Sys` 28698 KiB |
| 压力测试 goroutine | 测试前 5 → 结束后 4（无泄漏） |
| `-race` 压力测试 | 256 条写入 + 1360 次读取，耗时 1.304 s（写入 196.4 条/秒）；`HeapAlloc` 521 KiB → 1874 KiB；goroutine 5 → 4；race 检测无告警 |

### 真实进程 curl 验证与资源占用

使用 `make build` 产物实际启动进程，通过 `curl` 与并发脚本验证；验证脚本依次覆盖功能、重启持久化、限流、只读模式、CLI、在线备份与恢复，所有检查通过：

- 提交：`text/plain`、JSON、urlencoded 表单、浏览器 `POST /messages`（303 PRG）
- 页面：HTML 转义 XSS、Raw/JSON 入口、CSS、安全响应头
- 读取：`/raw`（`limit`、`after`、`order`、`format=content`）、`/latest`、`/api/messages*`、`/api/count`
- 拒绝：空白、非法 UTF-8、超长、未知 Content-Type、跨站 `Origin`、无/错误 Token；未知参数与 405 等方法测试见自动化测试
- 删除与序列：删除 ID 6 后新留言 ID 为 7；重启后总数为 207（208 条已提交 − 1 条已删除）
- 终端净化：含 ESC/BEL/退格的控制字符在 `/raw` 与 `/latest` 中被替换，在 JSON 中保留原文
- 重启：数据与计数保持不变，新留言 ID 为 209
- 限流：同一 IP 连续提交，第 2 次返回 `429`，`Retry-After: 10`；读取限流为 `1/m` 时第 2 次读取返回 `429`，`Retry-After: 60`；`/healthz` 不受读取限流影响；`/healthz`、`/readyz` 始终可用
- 只读：首页显示只读提示且不渲染表单；`POST` 与有效 Token 的 `DELETE` 均返回 `403`，计数不变
- 备份：服务运行中执行 `tinyboard backup` 成功，权限 `0600`，重复写入同一路径失败且原备份哈希不变；恢复出的副本计数为 208 且最新留言为 `rate-limit-one`
- 优雅关闭：每次 `SIGTERM` 退出码均为 `0`，日志包含启动、关闭信号与停止记录；日志中未出现留言正文或管理 Token

资源测量（同一进程，数据为 207 条留言、数据库约 24 KiB）：

| 指标 | 实测值 |
| --- | --- |
| 二进制大小 | 约 18.4 MiB（19,294,208 字节；`-s -w -trimpath`，静态链接） |
| 嵌入 HTML + CSS | `index.html` 3487 字节 + `style.css` 6622 字节 = 10,109 字节（目标 < 15 KiB）；另有 KaTeX 运行时与字体 558,773 字节（约 546 KiB）、`skill.html` 806 字节与 `skill/SKILL.md` 8889 字节 |
| 启动后空闲 RSS | 12032 KiB（约 11.8 MiB） |
| 写入 207 条留言后 RSS | 17848 KiB（约 17.4 MiB） |
| 1000 次并发混合读取后 RSS | 21396 KiB（约 20.9 MiB） |
| 文件描述符 | 空闲 37 → 负载后 49（`/raw`、`/api/messages`、页面等混合请求） |
| 负载能力 | 16 并发、1000 次混合读取（`/raw`、`/api/messages?limit=50`、首页、`/api/count`、`/latest`）耗时 0.534 s，约 1872 请求/秒 |
| 同期 CPU | 200 次并发写入 + 1000 次读取合计约 0.85 s CPU 时间（该进程 `/proc/<pid>/stat` 差分） |

说明：以上是当前开发机（非低配 VPS）上的单次实测，仅用于反映量级；Go 运行时不会在每次请求后立即把空闲堆归还操作系统，RSS 随峰值增长后可能保持一段时间。

### 部署配置的实际验证程度

- **Dockerfile**：已用 Podman 6.2.1 实际完成镜像构建（`golang:1.27-alpine` + `alpine:3.22`），镜像配置为 `User=10001:10001`、`Entrypoint=/app/tinyboard`、`BOARD_ADDR=0.0.0.0:8080`、`BOARD_DB=/data/board.db`
- **容器运行**：因当前沙箱禁止 Podman 的 pasta 端口映射网络命名空间，`-p` 端口发布未能验证；改用 `--network=host` 成功启动容器，进程以 `tinyboard`（UID 10001）运行，`/healthz`、`/api/count`、提交留言、重启容器后数据保留均验证通过。命名卷与 `read_only`、`cap_drop` 参数未在本次运行中逐一验证
- **Compose**：当前环境无 Docker/Compose，未实际执行 `compose.yaml`
- **systemd**：`systemd-analyze verify` 通过（将 `ExecStart` 临时指向已编译二进制进行校验）；未在 PID 1 为 systemd 的环境中实际启动服务
- **OpenRC**：当前环境无 `openrc-run`，未实际执行
- **Caddy / Nginx**：当前环境未安装，配置示例未实际启动验证

## 已知限制与潜在风险

1. **单实例单节点**：SQLite 面向单进程设计。不要同时运行多个 TinyBoard 进程写同一个数据库文件；限流状态在进程内存中，重启会清空，也不能跨实例共享。
2. **限流是基础防滥用，不是专业风控**：没有验证码、全局全站配额或持久化封禁；重启后限流清零。IPv6 按完整地址计数，攻击者若拥有大段 IPv6 地址可能轮换绕过；NAT/CDN 后的多个用户可能共享同一 IP 额度。可通过反代层限流补充。
3. **跨站保护依赖浏览器安全头**：`Sec-Fetch-Site`、`Origin`、`Referer` 都缺失的客户端会被视为 `curl` 类工具而放行；现代浏览器提交表单会携带 `Origin`。极旧浏览器或剥离这些头的代理环境需要额外防护。
4. **`/raw` 与 `/latest` 的控制字符净化**：危险控制字符会替换为 `U+FFFD`；`/raw` 还会把 Markdown/常见 LaTeX 转换为可读纯文本并丢弃原始 HTML，因此这两个文本接口返回的不是逐字节原文；需要原始 Markdown/HTML 内容请使用 JSON API 或 `/latest`。HTML 页面不会执行留言中的脚本。
5. **只读模式仍需要可写的数据目录**：WAL 与 checkpoint 需要写权限；若数据目录只读，进程启动或运行可能失败。只读模式不阻止外部程序直接修改数据库文件。
6. **备份成本**：`VACUUM INTO` 会持有一个读快照，超大数据库或高频备份可能推迟 WAL checkpoint；备份文件需要与数据库大致相当的额外磁盘空间。备份命令不负责上传、加密或轮换，请配合系统定时任务与异地存储。
7. **磁盘空间不足**：代码将 SQLITE_FULL/IOERR 等错误映射为 `503` 并记录日志，不会返回虚假的成功；但本次测试未实际耗尽磁盘，仅通过错误码映射单元测试验证分类逻辑。磁盘满时 SQLite 文件本身的行为由 SQLite 决定。
8. **日志与监控**：访问日志输出到 stderr，不含内置轮转；systemd 由 journald 管理，Docker 由容器日志驱动管理，OpenRC 示例输出到 `/var/log/tinyboard.log`，需要配合 logrotate。未提供 Prometheus 指标或管理后台。
9. **管理功能有限**：提供网页 `/admin` 与 `DELETE /api/messages/{id}` 两种删除方式；没有批量删除、编辑、封禁、恢复、操作审计或独立登录后台。网页删帖不使用 Cookie/会话，每次删除都需重新输入管理 Token；持有 Token 的人可删除任意留言。Token 以明文环境变量传入，需保护主机与环境文件权限；配置 Token 后管理入口会显示在页面上，但实际删除受 Token 保护。连续暴力猜测 Token 未单独限流，公网部署可配合反向代理限流并使用高强度随机 Token。
10. **HTTP 层**：应用不终止 TLS，不发送 HSTS；公网部署应通过 Caddy/Nginx 等提供 HTTPS。优雅关闭最多等待 15 秒，之后仍在传输的超大流式连接会被强制关闭。
11. **接口语义细节**：`/api/messages` 忽略 `format` 参数；`limit` 没有上限值，极大值等价于不限制；`/api/messages/latest` 在空库时与 `/latest` 一样返回 `204`。默认 `BOARD_READ_RATE_LIMIT=20/s` 的突发量由配置自动计算为约 2 秒的量。
12. **部署文件验证范围**：如上一节所述，Compose、OpenRC、Caddy、Nginx 未在当前环境实际运行，首次上线前请结合目标发行版做配置检查（例如 `nginx -t`、`caddy validate`、`docker compose config`）。
13. **发帖人不做身份认证**：`author` 只是留言者自填的显示名称，不验证真实性、不要求唯一、不防止冒用，任何人都可以填写任意名称。它不应被当作可信身份；限流、删除权限等安全机制也不依赖发帖人。
14. **`/raw` 头行兼容性**：带发帖人的留言会在 `[id] 时间` 后追加 ` Author: <name>`。若既有脚本严格按两个空格分隔字段解析头行，需要兼容这段可选后缀；匿名留言格式保持不变。

## 项目结构

```text
.
├── main.go                 # CLI 入口、启动、优雅关闭
├── config.go               # 环境变量解析与校验
├── database.go             # SQLite 连接池、PRAGMA、迁移、查询与流式读取
├── handlers.go             # 页面、纯文本、JSON API、管理接口与校验
├── markdown.go             # Markdown/代码高亮渲染与数学公式占位、Chroma 样式生成
├── plaintext.go            # /raw 用的 Markdown→可读纯文本与常见 LaTeX→Unicode 转换
├── middleware.go           # 访问日志、安全头、panic 恢复、客户端 IP、CSRF
├── ratelimit.go            # 内存令牌桶限流与过期清理
├── backup.go               # 在线备份、完整性校验与原子发布
├── templates/index.html    # 嵌入的主页面模板
├── templates/skill.html    # 嵌入的 Skill 页面模板
├── static/style.css        # 嵌入的样式
├── static/math.js          # 嵌入的前端 KaTeX 渲染脚本
├── static/katex/           # 嵌入的 KaTeX 发行版（JS、CSS、WOFF2 字体，MIT）
├── skill/SKILL.md          # 嵌入二进制的 Skill 副本（由 make sync-skill 同步）
├── .trae/skills/tinyboard-api/SKILL.md  # 项目级 Skill 源文件
├── deploy/
│   ├── openrc/tinyboard        # OpenRC 服务脚本
│   ├── openrc/tinyboard.conf   # OpenRC 环境变量示例
│   ├── systemd/tinyboard.service
│   ├── Caddyfile
│   └── nginx.conf
├── Dockerfile
├── compose.yaml
├── Makefile
├── .env.example
├── .gitignore / .dockerignore
├── go.mod / go.sum
├── config_test.go / database_test.go / ratelimit_test.go
├── handlers_test.go / handlers_security_test.go / middleware_test.go
├── markdown_test.go        # Markdown、数学公式、代码高亮、缩进保留与 KaTeX 静态资源测试
├── plaintext_test.go       # /raw 纯文本转换、LaTeX→Unicode 与表格对齐测试
├── skill_test.go
├── backup_test.go / stress_test.go
├── README.md
└── LICENSE
```

`data/`、`dist/`、编译产物 `tinyboard` 和本地工具链目录 `buildenv/` 均被 `.gitignore` / `.dockerignore` 排除。`stress_test.go` 默认跳过，仅在设置 `TINYBOARD_STRESS=1` 时运行。

## Makefile 目标

| 目标 | 作用 |
| --- | --- |
| `make build` | 同步 Skill 文件并以 `CGO_ENABLED=0` 编译静态二进制 `tinyboard` |
| `make sync-skill` | 将 `.trae/skills/tinyboard-api/SKILL.md` 同步到 `skill/SKILL.md` 供二进制嵌入 |
| `make test` | 运行全部测试（跳过可选压力测试） |
| `make race` | 以 `-race` 运行全部测试 |
| `make stress` | 运行并发压力测试 |
| `make fmt` / `make vet` | 格式化 / 静态检查 |
| `make check` | 依次执行 fmt、vet、test、race、build |
| `make release` | 交叉编译 `dist/tinyboard-linux-amd64` 与 `dist/tinyboard-linux-arm64` |
| `make run` / `make clean` | 编译并运行 / 清理构建产物 |

## 许可证

[MIT](LICENSE) © 2026 TinyBoard contributors
