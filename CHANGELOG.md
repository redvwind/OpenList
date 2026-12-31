# 更新记录

## [v4.3.5](https://github.com/redvwind/OpenList/releases/tag/v4.3.5)（自动发布）

- fix(emby): populate series/parent image tags, normalize artwork tags, fast Views counts (638cf2d4)

## [v4.3.4](https://github.com/redvwind/OpenList/releases/tag/v4.3.4)（自动发布）

- ci: auto-release patch version on merge to main (05b88e30)
- fix(emby): broaden multi-client compatibility without weakening auth (81691d7a)
- feat(media): define flexible Emby libraries on scan paths (c46008ba)
- docs(readme): add LINUX DO friend link (c1e25821)

## v4.3.3

- #62 合并预取与 lazy receive 重复逻辑；修复预取失败冷却失效（失败预取可被连发详情立即重试挤占 115 限速）和目录 ID 缓存持久化清空全部缓存（刚暖好的目录/直链缓存被打冷），进一步稳定 115 Share 首播。

## [v4.3.2](https://github.com/redvwind/OpenList/releases/tag/v4.3.2)（已发布）

- #56–#60 进一步缩短 115 Share 首次播放等待：实际取流可取消低优先级预取，推测性剧集预取延迟 2 秒且不取消同集预取；落盘改浅层哈希目录，祖先目录 ID 缓存持久化，取流直接使用落盘对象获取直链。已落盘集首次播放可能在新哈希目录重新转存一份，旧目录保留。

## [v4.3.1](https://github.com/redvwind/OpenList/releases/tag/v4.3.1)（已发布）

- #43–#46 支持单挂 115 Cloud Cookie 到 `/115` 并设置 `media_115_ops_mount=/115`。修复按需转存的挂载回退、目录刷新和文件名大小写匹配。
- #47 上传和下发文本字幕时统一为 UTF-8，改善中文及混合编码识别。自动判断可能出错。
- #48–#51 改进 Filmly 直接播放、字幕格式和详情、剧集的媒体源信息。允许匿名读取外挂字幕正文，私有库请核对[访问边界](docs/SECURITY-REVIEW.md#外挂字幕匿名访问)。
- #52–#54 115 Share 在剧集列表、下一集和播放信息请求时可能提前转存。批量详情跳过分享，串行队列优先处理播放请求，落盘路径缓存 30 分钟。
- Compose 固定镜像版本，默认以 `1001:1001` 运行，仅绑定本机 HTTP 端口。旧数据请按[部署说明](docs/DEPLOY-MANUAL.md)迁移。
- 二进制包和镜像附带 AGPL 与 gowebdav 许可。更新版本指引、[私密报告渠道](SECURITY.md)和社区入口，固定手动构建所用 Actions 的提交，增加受限 HTTP 客户端测试。

## [v4.3.0](https://github.com/redvwind/OpenList/releases/tag/v4.3.0)（已发布）

首个独立分支稳定版（#39，`da08bed4`），基于上游 `4df9d8d`。提供四库、电影多版本、字幕仓库、115 与夸克分享转存及 Emby 兼容接口。115 原生转存使用 Cookie 挂载，秒传回退仍需在 `/115` 挂载 115 Open。
