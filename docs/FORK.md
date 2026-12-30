# OpenList 独立分支指南

本分支在上游基础上增加灵活媒体库、标签过滤、电影多版本、字幕仓库、播放预取及 115 / 夸克分享转存。云盘功能依赖挂载、权限和服务商接口。`/@emby` 和 `/@mediabrowser` 只提供 Emby 兼容 API，无 Emby Web 界面。

- **部署**。看[手动部署](DEPLOY-MANUAL.md)或 [AI 辅助部署](DEPLOY-AI.md)。升级前先[备份](#先备份再启动)。
- **使用**。看[使用教程](USAGE.md)。本页集中说明分支设置、API 行为和限制。
- **核对改动**。看[合并记录](#合并记录)。

## 部署与升级

[v4.3.3](https://github.com/redvwind/OpenList/releases/tag/v4.3.3) 已发布，本指南描述该版。旧版 v4.3.0 的 115 秒传回退需要在 `/115` 挂载 115 Open，原生转存使用同账号的 Cookie 挂载 `/115-ops`。镜像和二进制包见[安装与发布指南](RELEASING.md)。

### 快速检查干净安装

在仓库根目录准备 Bash、Git、tar、Python 3、Go 工具链及构建依赖，然后执行

    scripts/smoke_clean_install.sh

- **构建范围**。`git archive HEAD` 只导出当前提交。脚本在临时副本补最小 `public/dist/index.html`，用 `go build -tags=jsoniter` 构建。未提交修改和本地前端不参与。此检查不覆盖管理界面，正式部署按下节安装前端。
- **启动验证**。脚本用临时数据目录和回环空闲端口等待 `/ping`。普通首启等待安装向导。脚本以 `OPENLIST_ADMIN_PASSWORD` 设置一次性随机密码，从启动日志读取后登录管理 API，开启媒体库和 Emby，检查 `/@emby/System/Info/Public`、Emby 登录和认证后的 Views。空库可返回零项。
- **结束**。脚本停止进程并清理临时文件。沙箱禁止本地套接字时会报告 FAIL 并返回非零状态。请在允许监听回环地址的机器上重跑。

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

1. **备份**。停掉所有写入数据库的实例，保留旧程序和对应前端。备份整个数据目录（含 `config.json`、默认 SQLite `data.db` 及伴随文件）、外置配置和挂载持久化文件。外部数据库另做一致性备份。限制访问并验证可恢复性。
2. **启动**。在固定工作目录运行 `./openlist server --data ./data`。相对路径基于工作目录。容器需持久挂载数据目录，默认 HTTP 端口 `5244`。启动时 GORM 自动迁移媒体字段及 `MediaSubtitle`、`MediaSubtitleState` 等表，数据库用户须有相应权限。失败时先查日志和表结构，避免反复启动。
3. **首装或升级后检查**。按[首次初始化](DEPLOY-MANUAL.md#5-首次初始化)保护初始凭据、配置挂载并扫描，再用普通用户检查库、图片、字幕和播放。上游 `media_enabled` 和 `media_emby_enabled` 均默认 `false`。部分新增管理操作需直接调用 API。
4. **回滚**。停止新实例，将数据目录、外部数据库和配置恢复到同一备份时间点，配套换回旧程序和前端。核对文件权限、挂载与数据库连接后启动，检查登录、条目数、播放进度和原有字幕。仅换程序无法撤销数据库迁移。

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
| `media_lazy_receive_base` | `/115/_Inbox/lazy-receive` | 下次分享预取或取流使用新的 VFS 落盘根目录，旧文件不会搬迁 |
| `media_115_ops_mount` | `/115-ops` | 115 原生转存、秒传回退和按需转存使用的 Cookie 挂载。只用 cookie 时设为 `/115`；双挂载时填 ops 挂载。确保已加载并可写 |

## Emby 兼容层

### 媒体库与灵活拆分

默认四个独立 Emby 库为电影（`movies`）、电视剧、动漫（含剧场版）和综艺（后三个均为 `tvshows`）；ID、名称、类型和顺序保持旧值。

- **默认路径分类**。扫描路径未设置 `library_name` 时，先匹配末级目录名，再尝试扫描路径名称。支持中英文[目录关键字](USAGE.md#配置视频扫描路径和媒体库)。无法识别时，回落到 `VideoType` 或文件夹/单文件规则。旧路径没有新字段时行为不变。
- **按扫描路径定义库（仅 API）**。扫描路径管理 API 及导入导出支持 `library_name`、`library_type`、`library_sort`、`library_cover`；当前仓库没有这些字段的管理页面。`library_name` 非空即创建或合并显式库：`电影`、`电视剧`、`动漫`、`动漫（含剧场版）`、`综艺` 映射到原四库，其余按 `sha256(name + "\x00" + collectionType)` 前 16 位生成 `lib-custom-*`。`library_type` 只接受 `movies`、`tvshows`、`mixed`（忽略大小写和首尾空白，非法值按空处理）；空值按名称/路径关键字、类型标签推断，否则为 `tvshows`。`mixed` 的 `ViewType` 为空，电影类型带 `movies` 子视图。
- **合并与排序**。同名同类型路径合并为一个库；取路径中最小的非零 `library_sort`，默认电影/电视剧/动漫/综艺为 10/20/30/40，自定义库为 100，同排序按名称再按 ID；封面取第一条非空 `library_cover`。
- **可见范围**。账号能访问库的任一扫描路径，或能访问归入该库的任一条目时，才看到该库卡片和条目。没有任何视频扫描路径时保留传统四库；已有视频扫描路径时传统库也按同一规则隐藏。例如 `/115/Private/Manju` 设为 `library_name=漫剧`、`library_type=tvshows`、`library_cover=manju`，基础路径 `/115/Media` 的账号看不到该库；`/115` 账号可见传统四库和漫剧；只覆盖 `/115/Private/Manju` 的账号看不到范围外的传统库。
- **综艺优先与显式库**。未设置 `library_name` 时，Genre 精确包含 `真人秀` 或 `Reality`（英文不区分大小写）会覆盖路径映射，电影和剧集均适用；显式库优先于该覆盖。
- **库间隔离**。不同库的同名剧集不会合并。动漫库中的电影仍归动漫库。
- **封面**。`library_cover` 可填 `movie`、`tv`、`anime`、`variety`、`music`、`manju` 内嵌键或 `http(s)` 地址；URL 封面取地址哈希作 tag 并 302 跳转，空值按类型默认 `movie`（电影库）或 `tv`（其他视频库）。自定义库的数字/GUID ID 也可取封面，严格 tag 校验失败返回 401。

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
- 上传和下发时将文本字幕统一为 UTF-8，处理 BOM，尝试识别 GB18030/GBK 和 Big5，并逐行修复混合编码。启发式判断可能出错，请保留原件并试播核对。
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

**字幕身份与移动**

- `video_path` 指向实际视频的完整 VFS 路径。清理后用 SHA-256 计算 `path_hash`，以 `(path_hash, language, ext)` 去重。扩展名小写无点，支持 `srt/ass/ssa/vtt/sub`。
- 优先规范化显式语言，否则从文件名推断，无法识别用 `und`。同语言和扩展名覆盖，其他组合并存。文件名与来源不参与去重。仓库轨排在目录外挂前，同组合只保留第一条。
- 移动或改名后旧字幕和状态留在旧键。重扫不会迁移，复用旧路径可能命中旧记录。保留原文件，按新路径重传并核对，再清理旧路径的字幕。

**状态更新**

- 每个路径一条状态。上传在同一事务写入 `external`，来源 `warehouse`。删除后即使仍有字幕也重置为 `unknown`，等待探测。
- 详情或播放优先记录 `external`（`warehouse` 优先于 `sidecar`），仅有内嵌字幕记 `embedded`。确认无外挂且可解析的 `media_info` 也无内嵌字幕时记 `none`。证据不足记 `unknown`。
- 仓库或状态读取失败时保留原状态。目录探测失败且无外挂结果时也保留原值。状态或来源变化时更新。两者不变且距 `checked_at` 不足 24 小时则跳过写入。
- 手工状态可被后续探测更新。列表不逐项探测，缓存标签可能滞后。

### 默认音轨

`media_info` 中保留文件轨道的 `disposition.default` 标记（`is_default`），`DefaultAudioStreamIndex` 与音频流 `IsDefault` 跟随文件默认轨；无 default 标记时回落到第一条音轨，不按客户端语言偏好强行选轨。

### media_info 持久化

- `MediaItem.MediaInfo` 与 `EpisodeInfo.MediaInfo` 持久化容器、大小、时长、码率与视频/音频/字幕轨道信息（JSON）。
- 重扫条目时保留已有 `media_info`、语言/地区/手动标签；剧集重扫按 `file_name` 将旧选集的 `media_info` 复制到新选集。
- 管理端可编辑 `media_info`（上限 64KB）、`backdrop`（上限 12MB）、`episodes`（上限 2MB）。
- 详情/播放路径统一用 `media_info` 填充 `Size`、`Bitrate`、`RunTimeTicks` 与 `MediaStreams`。

### 图片访问与缓存

- **查找**。`mv-`、`so-`、`ep-` 按条目 ID 单行取图。数字 ID、GUID、剧集、季、专辑和艺人通过轻量索引按类型及可见性找条目。
- **缓存**。条目和索引 TTL 为 5 分钟，不存在的 ID 缓存 2 分钟。约每 5 秒按请求检查条目数量和最大更新时间，变化时失效。权限按用户 ID、基础路径和角色隔离。改权限时留意缓存窗口。
- **身份**。可匿名取图的路由优先用已认证用户，其次用启用的访客。**访客禁用或不可用时仍可能匿名取图**。`tag` 无法保护私有图片，需要时在入口限制访问。
- **响应**。默认有图时可省略或留空 `tag`。条目图片带 tag 校验失败时尝试强制刷新再判定，错误非空 tag 返回 401。开启 `media_emby_require_image_tag` 后，匿名请求（含访客权限过滤）缺少、留空或有图但 tag 错误均返回 401。背景图缺失先回退封面，通过前置检查后无图返回 404，可缓存 120 秒。
- **远程图片**。用 302 重定向。`media_image_proxy_base` 只改写 `image.tmdb.org`，保留路径与查询串。可用完整镜像根地址。若设为 `/img`，需在同域反向代理或 CDN 去掉 `/img/t/p/...` 的 `/img` 前缀，回源至 `https://image.tmdb.org/t/p/...`，设置上游 Host 和 TLS 服务器名。OpenList 无此代理路由。
- **Views 图标**。电影、电视剧、动漫、综艺、音乐和漫剧使用内嵌 PNG；自定义库可覆盖为内嵌键或 URL。生成方式与许可见[封面来源与授权](ASSETS.md)。

### 浏览与客户端兼容

- 为兼容 Filmly（网易爆米花），改进直接播放，补全字幕轨的 Codec 字段，让详情、剧集列表与 `PlaybackInfo` 的媒体源及轨道信息保持一致。客户端不带令牌也可获取外挂字幕正文，私有库请先阅读[访问边界](SECURITY-REVIEW.md#外挂字幕匿名访问)。
- `/@emby` 和 `/@mediabrowser` 共用处理器。支持 `Emby` 与 `MediaBrowser` 两种 Authorization scheme。登录结果包含 `User`、`SessionInfo`、`AccessToken` 和 `ServerId`，会话中提供设备、客户端版本和播放能力。Resume 返回 `Items`、`TotalRecordCount` 与 `StartIndex`。取流与字幕地址使用相对路径。
- 进程内快照按用户 ID、基础路径和角色隔离，最多 16 个范围，TTL 5 分钟。同范围并发请求复用构建。约每 2 秒按请求检查条目、扫描路径及媒体开关指纹。进度或收藏写入后刷新用户数据并清除相关子项缓存。
- 列表未传 `Fields` 时保留原响应。指定后按需裁剪 `Overview`、`Path`、`Tags`、`Genres`、`ProviderIds` 和 `MediaSources` 等字段，保留核心标识和用户数据。客户端接受 gzip 时，符合条件的 GET 成功 JSON 响应达到 1024 字节才压缩，图片、取流、字幕、下载、重定向及已编码响应跳过。

### 播放预取、115 直链缓存与 302 重定向

- 115 Open 驱动按 `pickcode + User-Agent` 缓存直链（TTL 25 分钟），并设置 `Expiration` 让上层链接缓存命中；克隆缓存条目时保留剩余过期时间。
- Emby 取流时优先直接 302 到网盘 CDN 直链，跳过签名 `/d/` 中转；解析失败时回落到签名直链。

- 预取默认版本或 `MediaSourceId` 指定版本的直链，跳过音乐、原盘镜像和需代理的存储。批量浏览详情时跳过 115 Share。
- **播放前可能转存**。`Episodes`、`NextUp` 和 `PlaybackInfo` 可触发 115 Share 按需转存，再预取落盘文件的直链。即使未点播放也可能占用网盘空间。
- 单个工作线程串行执行，启动间隔至少 1.1 秒，最多排队 8 项。上述播放请求优先于详情预取，队满时优先丢弃低优先级任务。按路径和 User-Agent 去重 20 分钟（最多 4096 项），失败后去重 2 分钟。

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

先创建可写的目标目录。服务端排除临时占位对象，要求真实目录 ID。对于 115，原生转存与秒传回退都用 `media_115_ops_mount` 指向的 115 Cloud Cookie 挂载（只用 cookie 时即 `/115`，不再需要 115 Open）。夸克需要在 `/quark` 挂载已登录的 Quark/UC 驱动，使用夸克分享服务。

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
3. 否则取源文件 ID，经配置的 115 cookie 挂载（`media_115_ops_mount`，只用 cookie 时为 `/115`）调用原生 `share/receive` 单文件转存到目标目录。
4. 轮询确认落盘（间隔 2.5 秒，超时 60 秒），随后使用落盘路径取 115 直链并 302。
5. 同一 `shareCode|目标路径` 使用进程内 singleflight 去重；失败结果不缓存，下次请求可重试。

- 预取和实际取流共用已落盘路径缓存，有效期 30 分钟。实际取流时若转存或落盘失败，会明确报错，不回落到分享直链。
- 需要已登录的 115 Cloud Cookie 挂载（默认落盘根在 `/115` 下）和可用的 115 Share 挂载。

## 已知限制

- ISO/IMG 等原盘镜像无法在常见 Emby 客户端通过 HTTP 直链播放，需 REMUX 为可播容器。排序见[多版本分组](#多版本分组与可播格式优先)，剧集和单集不分组。
- 115 Share 返回 `50029` 时依赖[按需转存](#lazy-receive115-分享按需转存)，转存失败时无法播放。115 秒传和转存依赖可能变化的服务商接口。
- 元数据依赖 TMDB 刮削与本地媒体库字段，不解析 NFO。
- 字幕缓存和 lazy receive singleflight 均为进程内状态，多实例不共享。

## 合并记录

本指南记录至 PR #62，上游基点为 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 的 `4df9d8d`（2026-12-26 合并上游 6 个提交）。功能矩阵按合并阶段整理。要复核当前检出的提交差异，在仓库根目录运行以下命令（需要本地已有基点历史）。

```bash
git log --first-parent --oneline 4df9d8d..HEAD
git diff --stat 4df9d8d..HEAD
git diff 4df9d8d..HEAD
```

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
| #38–#39、#41 | 建立二进制与镜像发布流程，#39 发布 v4.3.0，#41 跳过 LoongArch ABI1 构建 |
| #40、#42 | 补充部署教程，精简首页和使用说明 |
| #43–#46 | 115 支持单 Cookie 挂载，修复按需转存挂载回退、目录刷新和落盘文件名大小写匹配 |
| #47 | 上传和下发时统一字幕编码 |
| #48–#51 | 兼容 Filmly 直放和匿名外挂字幕，补齐媒体源和轨道信息 |
| #52–#54 | 115 Share 起播预取、落盘路径缓存、播放优先的串行队列 |
| #55 | 开源发布 P1 修复：安全 Compose 默认、私密报告渠道、许可随包、文档版本区分 |
| #56–#60 | 首播提速：取流取消低优先级预取、浅层哈希落盘目录、祖先 ID 缓存持久化、推测预取延迟 |
| #62 | 合并预取/lazy 重复逻辑；修复预取失败冷却失效与目录 ID 缓存持久化清空全部缓存 |

## 致谢

感谢上游 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 及其前身 AList 的长期维护与社区贡献；本 fork 的全部改动建立在它们的代码与协议实现之上。

## 许可证

本项目遵循 **GNU Affero General Public License v3.0（AGPL-3.0）**，详见仓库根目录的 [LICENSE](../LICENSE)。
