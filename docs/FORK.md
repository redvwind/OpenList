# OpenList 独立分支指南

本指南对应合并 PR #37 后的状态，上游基点为 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 的 `4df9d8d`（2026-12-26 合并上游 6 个提交）。功能矩阵按合并阶段整理。要复核当前检出的提交差异，在仓库根目录运行以下命令（需要本地已有基点历史）。

```bash
git log --first-parent --oneline 4df9d8d..HEAD
git diff --stat 4df9d8d..HEAD
git diff 4df9d8d..HEAD
```

搭建自动化个人媒体库的完整流程见[使用教程](USAGE.md)。

| 版本阶段 | 主要变化 |
| --- | --- |
| `a00431f`、PR #3–#4 | 手动构建工作流、Emby 认证和播放兼容、媒体信息持久化、115 与夸克分享转存 |
| #5–#9 | 四库与标签、电影多版本、可播版本优先、目标目录校验、任务轮询和大文件种子秒传 |
| #10–#12 | 115 分享按需转存、列表外挂字幕缓存、分支文档 |
| #13–#15 | 真人秀归类、扫描提取 TMDB ID、媒体库封面图标、登录 SessionInfo |
| #16–#20 | 图片重定向、同域代理、无图 404、按 ID 取图及可见性缓存 |
| #21–#22 | 浏览快照、Fields 裁剪、gzip、匿名图片兼容省略 tag |
| #23–#25 | 字幕仓库与探测状态、TMDB 类型优先与标题匹配下限 |
| #26–#27 | 播放直链预取、夸克 Open 独立内容哈希 |
| #28–#29 | 转存完整性与范围读取校验、回填并发保护、快照并发构建与字幕批量查询 |
| #30–#33 | 文档对齐与分类器统一、剧集/版本构建器合并与大文件拆分、50k 基准与名称排序优化、图标溯源与干净安装冒烟及安全复核准备 |
| #34–#35 | 分支指南基线对齐、端到端使用教程（USAGE.md） |
| #36（2026-12-26 上游同步） | 合并上游 `b3061d8..4df9d8d` 共 6 个提交：net 临时容量压力不再误报 416、189pc 批量任务部分失败按错误处理、wopan 初始化时刷新过期令牌、smb/local 复制保留修改时间、rclone v1.76.1 与 bleve v2.6.4 依赖升级 |
| #37 | 修复独立 AI 审计发现的问题，收紧用户查询、全库刷新和公开用户列表权限，增加匿名图片 tag 校验选项、出站地址检查和预取去重上限。详见[安全复核](SECURITY-REVIEW.md) |

## 部署与升级

本分支沿用上游版本号继续递增，首个分支版本为 `v4.3.0`。镜像、二进制包和版本规则见[安装与发布指南](RELEASING.md)。

### 快速检查干净安装

在仓库根目录准备 Bash、Git、tar、Python 3、Go 工具链及构建依赖，然后执行

    scripts/smoke_clean_install.sh

脚本用 git archive HEAD 导出当前提交，工作区未提交的修改和本地前端产物不会进入构建。干净检出仅含 public/dist 占位说明，启动需要 index.html，因此脚本只在临时副本补一个最小页面，再用 go build -tags=jsoniter 构建。此检查不覆盖管理界面。正式部署请按下节安装前端。

脚本使用临时数据目录和回环空闲端口，等待 /ping。普通首次启动默认等待安装向导，脚本通过 OPENLIST_ADMIN_PASSWORD 设置一次性随机密码，从临时启动日志读取后登录管理 API，开启媒体库和 Emby，检查 /@emby/System/Info/Public、Emby 登录及认证后的 Views。空库允许返回零项。结束时停止进程并清理临时文件。若沙箱禁止本地套接字，脚本报告 FAIL 并返回非零状态，需在可监听回环地址的机器上重跑。

发布前请阅读[封面来源与许可](ASSETS.md)和[安全复核清单](SECURITY-REVIEW.md)。

### 从干净检出构建

`go.mod` 声明 `go 1.26.10`，指定工具链 `go1.27.4`。可直接准备 Go 1.27.4、Git、tar 及构建所需的本机编译工具。`public/public.go` 在编译时嵌入 `public/dist`。干净检出只有占位说明，直接 `go build` 得到的程序没有 Web 管理界面。

从 [OpenList 前端项目](https://github.com/OpenListTeam/OpenList-Frontend/releases) 选择兼容版本的标准 `openlist-frontend-dist-v*.tar.gz`，核对来源和校验值，将下载的包命名为 `frontend.tar.gz`。也可以按所选前端版本的说明自行构建，将产物目录的**内容**复制到 `public/dist/`，跳过解压步骤。确认 `index.html` 没有多套一层目录。更新前端后需要重新编译后端。

```bash
mkdir -p public/dist
tar -xzf frontend.tar.gz -C public/dist
test -s public/dist/index.html && go build -o openlist .
```

### 先备份，再启动

1. 升级已有实例时，先停止所有写入该数据库的实例。保留旧程序和对应前端，备份整个数据目录（含 `config.json`、默认 SQLite `data.db` 及伴随文件）、外置配置和挂载相关持久化文件。外部数据库需另做一致性备份。限制备份访问权限，先验证可恢复性。
2. 在固定工作目录执行 `./openlist server --data ./data`。相对路径基于工作目录，容器需持久挂载数据目录。默认 HTTP 端口为 `5244`。启动时 GORM 自动迁移媒体字段及 `MediaSubtitle`、`MediaSubtitleState` 等表，数据库用户需要相应权限。迁移失败时先检查日志和表结构，避免反复启动。
3. 首次在受控网络完成管理端初始化，妥善保存并更新初始凭据。按需添加存储，启用 `media_enabled`、`media_emby_enabled`（上游两项均默认 `false`），开启视频库并添加扫描路径，运行扫描；需要刮削时配置 TMDB 密钥。用有权限的普通用户连接 `/@emby` 或 `/@mediabrowser`，检查库、图片、字幕与播放。两个入口均提供兼容 API，没有 Emby Web 界面。部分新增管理操作需直接调用 API。
4. 回滚时停止新实例，将升级前的数据目录、外部数据库及配置按同一备份时间点恢复，配套换回旧程序和前端。核对文件权限、挂载和数据库连接后启动，检查登录、条目数量、播放进度及原有字幕。仅替换程序无法撤销数据库迁移。

### TLS 与反向代理

- 对外启用 HTTPS，限制管理 API 和源站访问。转发两个 API 前缀、查询参数、认证头、Host、原始协议、Range 和 User-Agent，保留 302 与 206 响应。避免在访问日志中记录敏感查询串或请求体，避免跨用户共享缓存认证响应。
- 8 MiB 字幕编码为 Base64 后约 10.67 MiB，另有 JSON 开销。可为字幕上传单独设置 12 MiB 或更大的请求体上限，并检查每层代理。为慢速上传预留写入时间；115 等待落盘可达 60 秒，夸克轮询等待约 300 秒，读取及上游超时还需覆盖分页和网络耗时。
- 若使用同域图片路径，先配置独立的 `/img/` 回源规则，见下文图片策略。

### 本分支新增设置

通过管理端保存设置后，以下六项在后续相关请求中读取，无需重启。直接改库可能绕过设置缓存。更换二进制、前端或启动配置需重新启动服务。

| 设置 | 默认 | 生效范围与刷新 |
| --- | --- | --- |
| `media_image_proxy_base` | 空字符串 | 新图片请求按原地址返回；设置后改写 TMDB 图片重定向。客户端或代理已有缓存需刷新或等待过期 |
| `media_emby_hide_public_users` | `true`（新安装） | 两个入口的 `/Users/Public` 返回空列表，需手工输入用户名。升级保留原值，建议开启。关闭时也不列出管理员 |
| `media_emby_require_image_tag` | `false` | 开启后匿名请求条目图片和固定媒体库封面须带有效 `tag`，部分客户端可能缺图。已认证请求不受影响 |
| `media_emby_disable_admin_login` | `false` | 开启后两入口拒绝管理员登录及设备令牌、应用密钥认证，不影响 OpenList 管理登录。重新认证可验证 |
| `media_lazy_receive_base` | `/115/_Inbox/lazy-receive` | 下次分享取流使用新的 VFS 落盘根目录，旧文件不会搬迁 |
| `media_115_ops_mount` | `/115-ops` | 后续 115 原生转存和按需转存使用此 Cookie 挂载。确保已加载并可写，修改后重新发起操作 |

## Emby 兼容层

### 四库拆分

视频条目分属以下四个独立 Emby 库。

- **电影**（`movies`）
- **电视剧**（`tvshows`）
- **动漫（含剧场版）**（`tvshows`）
- **综艺**（`tvshows`）

先匹配扫描路径的末级目录名，再尝试扫描路径名称。归类关键字支持中英文（如 `Movies/电影`、`TV/电视剧`、`Anime/动漫/番剧`、`Variety/综艺`）；无法从路径识别时回落到条目的 `VideoType` 或文件夹/单文件规则。条目 Genre 含精确标签 `真人秀` 或 `Reality`（英文不区分大小写）时，优先归入综艺库，覆盖扫描路径映射（电影/剧集均适用）。同名剧集在不同库中彼此隔离，不会合并。动漫库中的电影条目同样归入动漫库。

### 自动标签与过滤

标签由条目元数据、`media_info` 与外挂字幕推导，不单独持久化，列表受快照和目录字幕缓存影响：

- **地区标签**：由 `origin_countries` 推导 `中国大陆`、`港台`、`日本`、`韩国`、`欧美`。
- **原语言标签**：`原语言：<语言名>`。
- **音轨标签**：`音轨：<语言名>`，优先取 `media_info` 音轨语言，缺失时回落到 `spoken_languages`。
- **中文字幕**：内嵌/内封字幕或外挂字幕包含中文时打 `中文字幕`。
- **年代标签**：按上映年份推导 `YYYY年代`（如 `1990年代`）。
- **画质标签**：从文件名与 `media_info` 推导 `4K`、`HDR`、`DV`。
- **原声标签**：`普通话原声` / `粤语原声`，依据 `original_language`、`spoken_languages` 与音轨代码；证据不足时不打标，避免误标。
- **手动标签**：`manual_tags` 中的标签原样输出，`classic` / `经典` 归一为 `经典`。

支持 `Tags`、`Genres`、`Years` 等查询参数过滤，并提供 `/Items/Filters`、`/Items/Filters2` 与 `/Genres` 分面接口。

### 多版本分组与可播格式优先

- 同一媒体库内，具有相同 TMDB `ExternalID`（`tmdb:<数字>`）的电影条目合并为同一标题的多版本；不按标题/年份猜测合并。
- 版本排序：**可播放容器优先**（`.iso`、`.img`、`.nrg`、`.mdf` 等原盘镜像排在所有可播版本之后），其次分辨率、HDR/DV、码率与文件大小。
- 列表、计数、搜索与首页展示代表版本（可播版本中画质最高）；详情与 `PlaybackInfo` 返回全部版本并按上述顺序排列，支持通过 `MediaSourceId` 选择版本。
- 剧集与单集暂不做多版本合并。

### 外挂字幕

- 支持与视频同名的 `.srt`、`.ass`、`.ssa`、`.vtt`、`.sub` 外挂字幕，支持语言后缀识别（简体/繁体中文、英语、日语、韩语等）。
- 默认字幕优先级：外挂中文（简体优先于繁体）→ 内嵌中文轨 → 外挂任意字幕。
- `DeliveryUrl` 使用相对路径，兼容 Moonfin 等会自行拼接服务器基址的客户端。
- 字幕接口：`/Videos/{id}/{mediaSourceId}/Subtitles/{index}/Stream.{ext}`。
- **进程级字幕缓存**：按视频路径缓存外挂字幕发现结果（含空结果负缓存，默认 TTL 30 分钟）；列表路径只读缓存，详情/播放路径探测后回填，避免列表逐条列目录。

### 服务端字幕仓库

只读分享也能配字幕。管理员将字幕正文写入数据库，客户端在详情和 `PlaybackInfo` 中看到外挂轨，播放时通过上面的字幕接口按需取正文。批量构建媒体源时只查元数据和状态。下表的 POST 都使用 `application/json`，GET 使用查询参数，均需管理员权限。

| 方法与路径 | 参数与结果 |
| --- | --- |
| `POST /api/admin/media/subtitle` | 必填 `video_path`、`file_name`、`content_base64`，可选 `language`、`source`。标准 Base64 字符串，无 data URI 前缀，解码后 1 字节至 **8 MiB**，编码长度也有限制。返回 `path_hash`、`language`、`ext`、`size` |
| `GET /api/admin/media/subtitle/list` | 必填 `video_path`，返回该视频全部仓库字幕元数据，不含正文，无分页 |
| `POST /api/admin/media/subtitle/delete` | 必填 `video_path`、`language`、`ext`，使用列表返回的语言码和扩展名。返回 `deleted`，不表示一定曾有匹配记录 |
| `POST /api/admin/media/subtitle/state` | 必填 `video_path`、`state`，可选 `source`。手工更新状态和 `checked_at`，不上传字幕 |
| `GET /api/admin/media/subtitle/states` | 可选 `state` 过滤，`limit` 默认 50、最大 500，`offset` 默认 0、负值按 0。按 ID 降序返回 `total` 与 `list` |

**身份与移动**　`video_path` 是实际视频文件的完整 VFS 路径（文件夹电影和剧集应指向具体文件）。清理路径后计算 SHA-256，以 `(path_hash, language, ext)` 唯一定位字幕。扩展名小写且不含点，支持 `srt/ass/ssa/vtt/sub`。上传优先规范化显式语言，否则从文件名推断，无法识别时用 `und`。同一语言和扩展名会覆盖，其他组合可并存；文件名和来源不参与去重。仓库轨排在目录外挂前，同组合只保留第一条。移动或重命名导致路径哈希变化时，旧字幕与状态留在旧键下，重扫不会随文件迁移。保留原字幕文件，在新路径重新上传并核对，再按旧路径清理旧字幕。复用旧路径可能命中旧记录。

**状态生命周期**　每个路径只有一条状态。上传在同一事务写入 `external`、来源 `warehouse`；删除后即使还有其他字幕也重置为 `unknown`，等待再次探测。详情或播放探测优先记 `external`（仓库优先于 `sidecar`），其次为仅内嵌的 `embedded`。确认无外挂且有可解析的 `media_info`、无内嵌字幕才记 `none`，证据不足为 `unknown`。仓库或状态读取失败、目录探测失败且无外挂结果时保留原状态。状态或来源改变时更新，二者未变且距 `checked_at` 不足 24 小时则跳过写入。手工设置可被后续探测更新。列表不会逐项探测，缓存标签可能滞后。

### 默认音轨

`media_info` 中保留文件轨道的 `disposition.default` 标记（`is_default`），`DefaultAudioStreamIndex` 与音频流 `IsDefault` 跟随文件默认轨；无 default 标记时回落到第一条音轨，不按客户端语言偏好强行选轨。

### media_info 持久化

- `MediaItem.MediaInfo` 与 `EpisodeInfo.MediaInfo` 持久化容器、大小、时长、码率与视频/音频/字幕轨道信息（JSON）。
- 重扫条目时保留已有 `media_info`、语言/地区/手动标签；剧集重扫按 `file_name` 将旧选集的 `media_info` 复制到新选集。
- 管理端可编辑 `media_info`（上限 64KB）、`backdrop`（上限 12MB）、`episodes`（上限 2MB）。
- 详情/播放路径统一用 `media_info` 填充 `Size`、`Bitrate`、`RunTimeTicks` 与 `MediaStreams`。

### 图片访问与缓存

- `mv-`、`so-`、`ep-` 内部 ID 可按条目 ID 单行取图。数字 ID、GUID、剧集、季、专辑和艺人等通过轻量索引解析候选，按媒体类型和可见性选择条目。条目与索引 TTL 为 5 分钟，不存在的 ID 负缓存 2 分钟，约每 5 秒按请求检查条目数量及最大更新时间，变化时失效。权限结果按用户 ID、基础路径和角色隔离。变更权限后应考虑缓存窗口。
- 可匿名取图的路由优先使用已认证用户，其次使用启用的访客。**访客禁用或不可用时仍可能匿名取图**。在此分支中，默认有图时省略或留空 `tag` 可以访问，提供非空错误 `tag` 返回 401；条目图片带 tag 校验失败时会尝试强制刷新后再判定。开启 `media_emby_require_image_tag` 后，匿名请求（含访客权限过滤）缺少或留空 tag 时直接返回 401，有图但 tag 错误时也返回 401。通过前置检查后，缺失图片返回 404，缺图响应可缓存 120 秒。背景图缺失时先回退封面。`tag` 不能保护私有图片，需要时在入口增加访问控制。
- 远程图片用 302 重定向。`media_image_proxy_base` 只改写 `image.tmdb.org` 并保留路径和查询串。若设为 `/img`，须先让同域反向代理或 CDN 将 `/img/t/p/...` 去掉 `/img` 后回源至 `https://image.tmdb.org/t/p/...`，设置正确的上游 Host 和 TLS 服务器名。OpenList 不提供该代理路由。也可以使用完整的镜像根地址。
- Views 使用嵌入的电影、电视剧、动漫、综艺和音乐 PNG 图标。生成方式与许可见[封面来源与授权](ASSETS.md)。

### 浏览与客户端兼容

- `/@emby` 和 `/@mediabrowser` 共用处理器。支持 `Emby` 与 `MediaBrowser` 两种 Authorization scheme。登录结果包含 `User`、`SessionInfo`、`AccessToken` 和 `ServerId`，会话中提供设备、客户端版本和播放能力。Resume 返回 `Items`、`TotalRecordCount` 与 `StartIndex`。取流与字幕地址使用相对路径。
- 进程内快照按用户 ID、基础路径和角色隔离，最多 16 个范围，TTL 5 分钟。同范围并发请求复用构建。约每 2 秒按请求检查条目、扫描路径及媒体开关指纹。进度或收藏写入后刷新用户数据并清除相关子项缓存。
- 列表未传 `Fields` 时保留原响应。指定后按需裁剪 `Overview`、`Path`、`Tags`、`Genres`、`ProviderIds` 和 `MediaSources` 等字段，保留核心标识和用户数据。客户端接受 gzip 时，符合条件的 GET 成功 JSON 响应达到 1024 字节才压缩，图片、取流、字幕、下载、重定向及已编码响应跳过。

### 播放预取、115 直链缓存与 302 重定向

- 115 Open 驱动按 `pickcode + User-Agent` 缓存直链（TTL 25 分钟），并设置 `Expiration` 让上层链接缓存命中；克隆缓存条目时保留剩余过期时间。
- Emby 取流时优先直接 302 到网盘 CDN 直链，跳过签名 `/d/` 中转；解析失败时回落到签名直链。

- 打开详情或请求 `PlaybackInfo` 时，后台预取默认或 `MediaSourceId` 指定版本的直链。跳过音乐、原盘镜像、115 Share 和需代理的存储。按路径和 User-Agent 去重 20 分钟（最多 4096 项，满时优先清理过期项），失败后短暂去重 2 分钟，同时最多保留 4 个任务，启动间隔至少 1.1 秒。队列满时放弃预取，实际播放仍可正常请求直链。

### 文件夹型电影

文件夹型电影条目（`FileName` 为文件夹名、视频在 `episodes[0]`）在播放与版本信息中解析到内部视频文件，避免拿文件夹路径取直链。

### TMDB 扫描、匹配与回填

1. 仅当外部 ID 为空时，扫描器先检查文件名，再由近到远检查父目录名，提取 `{tmdb-123}`、`(TMDB-123)`、`[tmdbid=123]` 等标记，清理标题并写入 `external_id=tmdb:123`。已有条目在刮削时也可补解析。有效 ID 直达详情，无需读取 NFO；已知类型使用对应详情端点，未知时先试电影，失败再试电视。
2. 按标题搜索优先用 `VideoType` 的 `movie` 或 `tv` 选择 `/search/movie` 或 `/search/tv`，未知时才按文件名中的季、集、SxxExx 等信号判断。搜索设置 `include_adult=false`。每次只评估前 10 条候选，排除明确的非影视类型。取本地化标题与原名中的最佳相似度，低于 **0.30** 直接淘汰，降级重试同样适用。剩余候选按标题 50%、年份 30%、评分 20% 选优，年份或评分无法单独越过相似度下限。
3. 配置 TMDB 密钥后，管理员可调用 `POST /api/admin/media/scrape/backfill`，可选 JSON 字段 `media_type`（默认 `video`）或 `item_id`。批量时筛选有有效 TMDB ID 且缺字段的记录，单项须已有有效 ID。返回的 `queued` 是排队数，后台逐条请求 TMDB 详情，不扫描存储。仅补请求前后均为空的 `original_language`、`origin_countries`、`spoken_languages` 和 `backdrop`，避免覆盖并发编辑。检查日志与条目确认结果；任务在进程内执行，重启中断后可重新提交。

## 分享转存

管理员接口：`POST /api/admin/share/save`。

请求字段（JSON）：

| 字段 | 说明 |
| --- | --- |
| `type` | `115` 或 `quark` |
| `url` | 分享链接（115 匹配 `115(?:cdn)?\.com/s/<code>`，夸克匹配 `pan\.quark\.cn/s/<code>`） |
| `password` | 提取码/访问码；留空时从链接查询参数读取（115 为 `password`，夸克为 `pwd`） |
| `target_path` | 目标目录 VFS 路径；115 必须位于 `/115` 或配置的 115 ops 挂载下，夸克必须位于 `/quark` 下 |

### 挂载与完整性检查

先创建可写的目标目录。服务端排除临时占位对象，要求真实目录 ID。对于 115，原生操作用 `media_115_ops_mount`（默认 `/115-ops`，115 Cloud Cookie 驱动），秒传回退固定使用 `/115`（115 Open）。两者应指向同一网盘并能访问同一目标目录。夸克需要在 `/quark` 挂载已登录的 Quark/UC 驱动，使用夸克分享服务。

- **115** 分页读取根目录名称后优先整分享 `share/receive`。原生失败且没有已报告的成功项时，递归尝试 SHA1 秒传，必要时按 SignCheck 请求范围校验内容。已报告部分成功时不重复转存。检查 `saved` 和 `failed` 两个列表，后者也可能包含原生失败原因。原生成功返回的是按分享名称生成的目标路径，未逐文件验证落盘。
- **夸克** 每页最多 100 项，核对分页总数一致、根条目 ID 非空且唯一，收齐后才提交。同步结果或异步任务成功后还要校验保存数量或返回的不同根 ID 数量与预期相符。任务每 2 秒轮询一次，最多 150 次，状态 2 表示完成，3 表示失败。成功返回 `saved` 名称列表。
- 夸克总数缺失或变化、分页异常、重复 ID、缺少完成证据、数量不符、非终态缺任务 ID 或轮询超时等返回 `IncompleteShareSaveError`（`share save incomplete`）。校验范围为分享根条目。结果不确定时可能已有文件写入，先核对目标目录再重试。
- 夸克 Open 列表中的 `content_hash` 仅作为独立的 `quark_content_hash` 供比对，不当作 SHA1 秒传依据。

## 种子秒传修复

- **大文件（>1GiB）**：种子内容不再整体下载或缓冲到 1GiB 前缀缓存，而是使用基于 HTTP Range 的 `SeekableStream`；证明窗口（128KiB 前缀）与 `SignCheck` 片段按需 Range 读取，大偏移量也可用。
- **115 上传信息初始化**：`RapidUploadByHashes` 在调用 `rapidUpload` 前先执行 `UploadAvailable()` 初始化 `UserID`/`Userkey`，避免正确哈希仍返回 `sig invalid`。
- **SignCheck 范围**：115 秒传返回状态 7 时按 `sign_check` 的 `start-end` 范围读取内容计算 SHA1 重试；分享秒传回退同样按该范围从分享直链 Range 读取。
- **边界与已知限制**：
  - 夸克 Open 秒传需要 MD5 + SHA1 与 `proof_code`（需读取内容源）；种子缺少可用 SHA1 或内容源不可用时返回不可用哈希，无法秒传。
  - 不信任列表返回的 `content_hash` 字段，以种子提供的哈希或实际计算结果为准。
  - 种子生成与哈希重算仍为全量读取文件（单文件上限 1GiB）。
  - rapid upload 只尝试秒传、不真正上传文件；失败时按原有流程回退上传/下载。

## lazy receive（115 分享按需转存）

当 Emby 播放目标位于 115 Share 挂载（`115 Share` 驱动）时，分享直链可能返回 `50029`。本 fork 在取流前执行 lazy receive：

1. 构造确定性落盘路径：`<media_lazy_receive_base>/<shareCode>/<相对分享挂载的路径>`，默认根目录 `/115/_Inbox/lazy-receive`。
2. 若目标已存在且可用则直接复用，不再转存。
3. 否则取源文件 ID，经配置的 115 cookie 挂载（`media_115_ops_mount`，默认 `/115-ops`）调用原生 `share/receive` 单文件转存到目标目录。
4. 轮询确认落盘（间隔 2.5 秒，超时 60 秒），随后使用落盘路径走 115 Open 直链逻辑并 302。
5. 同一 `shareCode|目标路径` 使用进程内 singleflight 去重；失败结果不缓存，下次请求可重试。

说明与前提：

- `PlaybackInfo` 不触发 lazy receive（客户端会反复请求该接口），仅在实际取流时执行。
- 转存或落盘失败直接返回明确错误，不回落到分享直链。
- 需要：115 Open 挂载（默认落盘根位于 `/115` 下）、已登录的 115 Cloud cookie 挂载、可用的 115 Share 挂载。

## 已知限制

- **ISO 原盘不可直接播放**：ISO/IMG 等原盘镜像无法通过 HTTP 直链在常见 Emby 客户端播放，需要 REMUX 为可播容器；版本排序中 ISO 会排在所有可播版本之后。
- **115 分享直链 50029**：115 Share 挂载不支持直接取直链；依赖 lazy receive 转存到自有盘后播放，转存失败时无法播放。
- **剧集多版本未分组**：多版本分组仅支持电影；剧集与单集保持原有行为。
- **不读取 NFO**：元数据依赖 TMDB 刮削与本地媒体库字段，不解析 NFO。
- 字幕缓存与 lazy receive singleflight 为进程内状态，多实例部署不共享。
- 115 秒传/分享转存依赖网盘接口行为，可能随服务端调整而变化。

## 致谢

感谢上游 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 及其前身 AList 的长期维护与社区贡献；本 fork 的全部改动建立在它们的代码与协议实现之上。

## 许可证

本项目遵循 **GNU Affero General Public License v3.0（AGPL-3.0）**，详见仓库根目录的 [LICENSE](../LICENSE)。
