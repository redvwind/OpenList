# OpenList Fork 改动说明

本文档说明本 fork 相对上游 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 的全部改动，面向社区用户与开发者。内容基于仓库代码与 `git log` 核实，不包含任何个人部署信息（域名、IP、账号、Cookie、Token 或真实分享码）。

## 总览

- **上游基点**：`b3061d8`（`chore(deps): update go toolchain directive to v1.27.4 (#3377)`，2026-12-08）。
- **差异规模**：以 `git diff b3061d8..HEAD` 复核为 **35 个文件，+6269 / -472**（截至合并 PR #11 的 `ab59f90`）。
- **定位**：面向云盘媒体库场景的 OpenList 分支，重点增强 **Emby 兼容层**（四库拆分、自动标签、多版本、外挂字幕、播放直链加速、媒体信息持久化）、**115/夸克分享转存**、**115 种子秒传** 与 **115 分享 lazy receive**。
- **改动阶段**：
  1. **前期工作（2026-12-13）**：`a00431f` 新增手动触发的本地构建工作流，为 115 秒传修复提供构建通道。
  2. **后续 PR #3–#11**：集中在 Emby 兼容层、分享转存、种子秒传与 115 Share 按需转存。

### 改动阶段与提交

| 阶段 | 提交 / PR | 主题 |
| --- | --- | --- |
| 前期 | `a00431f` | `ci: add local build workflow for the 115 rapid-upload fixes` |
| PR #3 | `0c58c48`（含 `52ad862`…`d1ddf51`） | Emby 安全设置与兼容性修复（认证 scheme、封面/背景图、文件夹型电影、115 直链缓存、媒体信息持久化、逐集 media_info、外挂字幕、默认中文字幕、Resume QueryResult 等） |
| PR #4 | `2376dc8` / `e732c02` | 管理员 `POST /api/admin/share/save`，115/夸克分享转存 |
| PR #5 | `66c38cb` / `bb57ddc` | Emby 四库拆分与自动标签 |
| PR #6 | `f3bab5e` / `268978c` | 电影多版本分组与最高画质默认 |
| PR #7 | `3adfbfe` / `ed2ee54` | share/save 目标路径与轮询修复 |
| PR #8 | `9e10523` | 种子秒传支持大文件与 115 上传信息初始化 |
| PR #9 | `08bae21` / `9ddd3c1` | 可播容器优先（ISO 排后）、默认音轨跟随文件标记 |
| PR #10 | `1ae4606` / `9ca3473` | 115 分享播放时 lazy receive |
| PR #11 | `ab59f90` / `1c4f137` | 外挂字幕进程级缓存，列表只读缓存 |

## 文件级差异表

| 文件 | 改动性质 | 所属功能 |
| --- | --- | --- |
| `.github/workflows/custom-build.yml` | 新增 | 前期工作：手动触发的 linux-amd64 本地构建工作流 |
| `drivers/115/seed_rapid.go` | 修改 | 种子秒传：调用 `UploadAvailable()` 初始化 115 上传信息 |
| `drivers/115/share_save.go` | 新增 | 115 原生 `share/receive` 转存接口 |
| `drivers/115_open/driver.go` | 修改 | 115 Open 直链进程级缓存、TTL 与克隆保留过期时间 |
| `drivers/115_open/link_cache_test.go` | 新增 | 直链缓存单元测试 |
| `drivers/115_open/rapid_save.go` | 新增 | 115 Open 基于 SHA1 的秒传初始化与 SignCheck |
| `drivers/quark_uc/share_save.go` | 新增 | 夸克/UC 分享原生转存与任务轮询 |
| `drivers/quark_uc/share_save_test.go` | 新增 | 夸克转存轮询与空目标校验测试 |
| `drivers/quark_open/types.go`、`drivers/quark_open/util.go`、`drivers/quark_open/types_test.go`、`pkg/utils/hash.go` | 修改/新增 | 夸克 Open `content_hash` 探针：以独立哈希类型 `quark_content_hash` 在列表透出供比对，绝不作 SHA1 秒传复用；刷新令牌日志脱敏（不再明文记录新旧 token） |
| `internal/bootstrap/data/setting.go` | 修改 | 新增图片代理、Emby 安全、lazy receive 与 115 ops 挂载设置项 |
| `internal/conf/const.go` | 修改 | 新增设置项常量 |
| `internal/db/media.go` | 修改 | 重扫保留 media_info / 语言地区 / 手动标签与逐集 media_info |
| `internal/db/media_item_upsert_test.go` | 修改 | 逐集 media_info 保留测试 |
| `internal/media/scraper/tmdb.go` | 修改 | TMDB 背景图、原始语言/地区/语言列表、按 TMDB ID 回填、日志密钥脱敏 |
| `internal/media/scraper/tmdb_metadata_test.go` | 新增 | TMDB 元数据解析与脱敏测试 |
| `internal/model/media.go` | 修改 | `MediaItem` 增加 Backdrop / MediaInfo / 语言地区 / ManualTags；`EpisodeInfo` 增加 MediaInfo |
| `server/handles/emby.go` | 修改 | 双 Authorization scheme、安全设置、图片/字幕路由、过滤器与 `/Genres` 分面 |
| `server/handles/emby_backdrop_test.go` | 新增 | 背景图、图片代理重写与图片输出测试 |
| `server/handles/emby_browse.go` | 修改 | 四库拆分、标签/类型/年份过滤、分面接口、Resume QueryResult、图片 tag 匿名校验 |
| `server/handles/emby_four_libraries_test.go` | 新增 | 四库归类与隔离测试 |
| `server/handles/emby_lazy_receive.go` | 新增 | 115 Share 播放前按需转存（lazy receive） |
| `server/handles/emby_lazy_receive_test.go` | 新增 | lazy receive 路径、去重与失败重试测试 |
| `server/handles/emby_mediainfo.go` | 新增 | `media_info` 解析、MediaStreams 生成、默认音轨选择 |
| `server/handles/emby_mediainfo_test.go` | 新增 | 媒体信息与默认音轨测试 |
| `server/handles/emby_play.go` | 修改 | CDN 302 直达、多版本 MediaSources、文件夹型电影、外挂字幕、默认音轨、图片代理 |
| `server/handles/emby_subtitle.go` | 新增 | 外挂字幕发现/匹配/输出、默认中文字幕、进程级缓存 |
| `server/handles/emby_subtitle_test.go` | 新增 | 外挂字幕与缓存测试 |
| `internal/model/media_subtitle.go`、`internal/db/media_subtitle.go` | 新增 | 服务端字幕仓库（按视频路径哈希存字幕正文）与字幕状态持久化（unknown/embedded/external/none + 来源 + checked_at）；只读分享挂载无法写同目录字幕时，仓库字幕作为外挂轨出现在 PlaybackInfo 并由服务端出流 |
| `server/handles/media_subtitle_admin.go` | 新增 | 管理员字幕仓库接口：`POST /api/admin/media/subtitle`（上传/覆盖）、`/subtitle/delete`、`GET /subtitle/list`、`POST /subtitle/state`、`GET /subtitle/states` |
| `server/handles/emby_tags.go` | 新增 | 自动标签推导（地区、原语言、音轨、字幕、年代、画质、原声、手动标签） |
| `server/handles/emby_user_test.go` | 修改 | 安全设置、认证 scheme、用户 DTO 测试 |
| `server/handles/emby_versions.go` | 新增 | 电影多版本分组、可播容器优先与画质排序、版本标签 |
| `server/handles/emby_versions_test.go` | 新增 | 多版本分组与排序测试 |
| `server/handles/media.go` | 修改 | 管理端可编辑字段（Backdrop/MediaInfo/语言/标签）、长度校验、TMDB 元数据回填接口 |
| `server/handles/share_save.go` | 新增 | 管理端分享转存（115 原生优先 + SHA1 秒传回退；夸克原生转存） |
| `server/handles/share_save_test.go` | 新增 | 目标路径挂载校验测试 |
| `server/handles/torrent.go` | 修改 | 种子内容改用 Range 读取的 streamer，支持大文件与 SignCheck 窗口 |
| `server/router.go` | 修改 | 注册 `POST /api/admin/share/save` 与 `POST /api/admin/media/scrape/backfill` |

## Emby 兼容层

### 四库拆分

视频媒体库按扫描路径 basename 归类为四个独立 Emby 库：

- **电影**（`movies`）
- **电视剧**（`tvshows`）
- **动漫（含剧场版）**（`tvshows`）
- **综艺**（`tvshows`）

归类关键字支持中英文（如 `Movies/电影`、`TV/电视剧`、`Anime/动漫/番剧`、`Variety/综艺`）；无法从路径识别时回落到条目的 `VideoType` 或文件夹/单文件规则。条目 Genre 含精确标签 `真人秀` 或 `Reality`（英文不区分大小写）时，优先归入综艺库，覆盖扫描路径映射（电影/剧集均适用）。同名剧集在不同库中彼此隔离，不会合并。动漫库中的电影条目同样归入动漫库。

### 自动标签与过滤

标签由条目元数据、`media_info` 与外挂字幕实时推导，不持久化，修改刮削字段或字幕文件后立即生效：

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

### 默认音轨

`media_info` 中保留文件轨道的 `disposition.default` 标记（`is_default`），`DefaultAudioStreamIndex` 与音频流 `IsDefault` 跟随文件默认轨；无 default 标记时回落到第一条音轨，不按客户端语言偏好强行选轨。

### media_info 持久化

- `MediaItem.MediaInfo` 与 `EpisodeInfo.MediaInfo` 持久化容器、大小、时长、码率与视频/音频/字幕轨道信息（JSON）。
- 重扫条目时保留已有 `media_info`、语言/地区/手动标签；剧集重扫按 `file_name` 将旧选集的 `media_info` 复制到新选集。
- 管理端可编辑 `media_info`（上限 64KB）、`backdrop`（上限 12MB）、`episodes`（上限 2MB）。
- 详情/播放路径统一用 `media_info` 填充 `Size`、`Bitrate`、`RunTimeTicks` 与 `MediaStreams`。

### Moonfin / Yamby 兼容

- 图片接口支持匿名访问时按图片 tag 校验（封面/背景图内容哈希，常量时间比较），访客禁用时避免暴露全库图片。
- 详情与 `PlaybackInfo` 返回 `MediaSources`（多版本时为多源）。
- `DirectStreamUrl` 与字幕 `DeliveryUrl` 使用相对路径。
- 同时接受 `Authorization: Emby ...` 与 `Authorization: MediaBrowser ...` 两种 scheme，并支持从 `Authorization` 回退读取设备信息。
- `/Users/{id}/Items/Resume` 返回标准 `QueryResult` 对象（`Items` / `TotalRecordCount` / `StartIndex`）。
- 支持 `backdrop` 背景图与 TMDB 图片代理重写设置 `media_image_proxy_base`（仅重写 `image.tmdb.org` 的图片地址并保留路径与查询参数）。

### 115 直链缓存与 302 直达 CDN

- 115 Open 驱动按 `pickcode + User-Agent` 缓存直链（TTL 25 分钟），并设置 `Expiration` 让上层链接缓存命中；克隆缓存条目时保留剩余过期时间。
- Emby 取流时优先直接 302 到网盘 CDN 直链，跳过签名 `/d/` 中转；解析失败时回落到签名直链。

### 文件夹型电影

文件夹型电影条目（`FileName` 为文件夹名、视频在 `episodes[0]`）在播放与版本信息中解析到内部视频文件，避免拿文件夹路径取直链。

### TMDB 刮削增强

- 刮削详情新增 `backdrop_path`、`original_language`、`origin_country` / `production_countries`、`spoken_languages`，并做普通话（`cmn`）/粤语（`yue`）归一化。
- 新增按 TMDB ID 回填接口 `POST /api/admin/media/scrape/backfill`（可指定 `media_type`、`item_id`，不访问存储，仅补空字段）。
- 日志中的 TMDB `api_key` 统一脱敏为 `***`。
- 文件夹/文件名带 `{tmdb-123}`、`(TMDB-123)`、`[tmdbid=123]` 等标注时，扫描即解析为 `external_id=tmdb:123` 并去掉标题中的 ID 后缀；刮削按 ID 直达详情，不走标题搜索、不读 NFO（零额外存储请求）。存量未刮削条目在刮削时同样补解析，无需重扫。
- Emby Views 媒体库卡片下发专用图标封面（电影场记板/电视剧电视/动漫星星/综艺麦克风/音乐音符，内嵌 PNG），图片接口按库 ID 返回图标。

## 安全设置

| 设置项 | 默认 | 说明 |
| --- | --- | --- |
| `media_emby_hide_public_users` | `false` | 开启后 Emby `/Users/Public` 返回空列表，客户端需手动输入用户名密码登录 |
| `media_emby_disable_admin_login` | `false` | 开启后禁止 `admin` 账号通过 Emby 认证（登录接口、设备令牌与应用密钥），不影响 OpenList 管理端登录 |

两项均只影响 `/@emby`，默认关闭。

## share / save

管理员接口：`POST /api/admin/share/save`。

请求字段（JSON）：

| 字段 | 说明 |
| --- | --- |
| `type` | `115` 或 `quark` |
| `url` | 分享链接（115 匹配 `115(?:cdn)?\.com/s/<code>`，夸克匹配 `pan\.quark\.cn/s/<code>`） |
| `password` | 提取码/访问码；留空时从链接查询参数读取（115 为 `password`，夸克为 `pwd`） |
| `target_path` | 目标目录 VFS 路径；115 必须位于 `/115` 或配置的 115 ops 挂载下，夸克必须位于 `/quark` 下 |

行为：

- **115**：优先通过 `media_115_ops_mount`（默认 `/115-ops`）的 115 Cloud cookie 挂载调用原生 `share/receive`（整分享转存，零流量、无二次校验）；原生转存不可用时回退递归 SHA1 秒传（`115_open` 的 `RapidSave`，遇到状态 6/7/8 时按 `SignCheck` 范围从分享直链 Range 读取内容计算 SHA1 后重试）。已部分转存成功时不回退，避免重复。
- **夸克**：走原生转存链路 `share token -> share detail -> save -> poll task`（轮询间隔 2 秒，最多 150 次，任务状态 `2` 成功、`3` 失败）。
- 目标路径解析会排除缓存中的 `Temp` 占位对象，确保拿到真实目录 ID；空目标 ID 直接报错，绝不静默落到默认目录。
- 响应：115 返回 `saved` 与 `failed` 列表；夸克返回 `saved` 名称列表。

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

当 Emby 播放目标位于 115 Share 挂载（`115 Share` 驱动）时，分享直链会返回 `50029`。本 fork 在取流前执行 lazy receive：

1. 构造确定性落盘路径：`<media_lazy_receive_base>/<shareCode>/<相对分享挂载的路径>`，默认根目录 `/115/_Inbox/lazy-receive`。
2. 若目标已存在且可用则直接复用，不再转存。
3. 否则取源文件 ID，经配置的 115 cookie 挂载（`media_115_ops_mount`，默认 `/115-ops`）调用原生 `share/receive` 单文件转存到目标目录。
4. 轮询确认落盘（间隔 2.5 秒，超时 60 秒），随后使用落盘路径走 115 Open 直链逻辑并 302。
5. 同一 `shareCode|目标路径` 使用进程内 singleflight 去重；失败结果不缓存，下次请求可重试。

说明与前提：

- `PlaybackInfo` 不触发 lazy receive（客户端会反复请求该接口），仅在实际取流时执行。
- 转存或落盘失败直接返回明确错误，不回落到分享直链。
- 需要：115 Open 挂载（默认落盘根位于 `/115` 下）、已登录的 115 Cloud cookie 挂载、可用的 115 Share 挂载。

设置项：

| 设置项 | 默认 | 说明 |
| --- | --- | --- |
| `media_lazy_receive_base` | `/115/_Inbox/lazy-receive` | lazy receive 落盘根目录（VFS 路径，位于 115 Open 挂载下） |
| `media_115_ops_mount` | `/115-ops` | 115 cookie 挂载路径，用于原生转存与 SHA1 秒传 |

## 架构

- **后端**：Go + Gin，OpenList 驱动/存储抽象与 VFS 位于 `internal/`、`drivers/`，媒体库扫描/刮削位于 `internal/media/`，Emby 兼容层位于 `server/handles/emby*.go`，路由注册在 `server/router.go`。
- **Emby API**：挂载在 `/@emby`，由 `EmbyAPI` 分发；媒体库数据来自本地媒体数据库，播放时通过 OpenList VFS 解析存储与直链。
- **媒体库数据**：GORM 持久化 `MediaItem`（含 `media_info`、语言/地区、手动标签、逐集信息）与用户播放进度。
- **转存/播放链路**：
  - 115 Open 挂载：直链缓存 → 302 CDN。
  - 115 cookie 挂载：原生 `share/receive`（share/save 与 lazy receive 共用，路径由 `media_115_ops_mount` 配置）。
  - 115 Share 挂载：仅列目录；Emby 取流前 lazy receive 到 115 Open 挂载。
  - 夸克挂载：原生分享转存。

## 快速开始

1. 构建：

   ```bash
   go build -o openlist .
   ```

2. 启动后开启媒体库与 Emby：

   - 设置 `media_enabled = true`
   - 设置 `media_emby_enabled = true`
   - 客户端接入地址：`http://<host>:<port>/@emby`

3. 配置媒体扫描路径（`Movies/电影`、`TV/电视剧`、`Anime/动漫`、`Variety/综艺` 等），执行扫描与刮削；可选配置 TMDB API Key。

4. 如需分享转存或 lazy receive：

   - 添加 115 Open 挂载（如 `/115`）。
   - 添加 115 Cloud cookie 挂载（默认路径 `/115-ops`，可通过 `media_115_ops_mount` 修改）。
   - 添加 115 Share 挂载；必要时调整 `media_lazy_receive_base`（默认 `/115/_Inbox/lazy-receive`）。
   - 夸克转存需添加 `/quark` 挂载。

5. 可选设置：

   - `media_image_proxy_base`：TMDB 图片代理根地址（如 `https://img.example.com`）。
   - `media_emby_hide_public_users` / `media_emby_disable_admin_login`。

## 已知限制

- **ISO 原盘不可直接播放**：ISO/IMG 等原盘镜像无法通过 HTTP 直链在常见 Emby 客户端播放，需要 REMUX 为可播容器；版本排序中 ISO 会排在所有可播版本之后。
- **115 分享直链 50029**：115 Share 挂载不支持直接取直链；依赖 lazy receive 转存到自有盘后播放，转存失败时无法播放。
- **剧集多版本未分组**：多版本分组仅支持电影；剧集与单集保持原有行为。
- **不读取 NFO**：元数据依赖 TMDB 刮削与本地媒体库字段，不解析 NFO。
- 字幕缓存与 lazy receive singleflight 为进程内状态，多实例部署不共享。
- 115 秒传/分享转存依赖网盘接口行为，可能随服务端调整而变化。

## 路线图

- 剧集/单集多版本分组。
- 外挂字幕缓存失效与手动刷新能力。
- lazy receive 缓存目录清理策略。
- 更多播放器兼容性回归测试与自动化验证。

## 致谢

感谢上游 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 及其前身 AList 的长期维护与社区贡献；本 fork 的全部改动建立在它们的代码与协议实现之上。

## 许可证

本项目遵循 **GNU Affero General Public License v3.0（AGPL-3.0）**，详见仓库根目录的 [LICENSE](../LICENSE)。
