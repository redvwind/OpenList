# OpenList 媒体库独立分支

本仓库由独立维护者基于 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 开发。上游发布包、镜像和构建状态只代表上游。要使用这里的功能，请从本分支构建，先阅读 [分支功能、部署与升级说明](docs/FORK.md)。

想从找片、转存一路走到配字幕和播放，请看[个人媒体库端到端使用教程](docs/USAGE.md)。

## 支持范围（截至 PR #29）

- 可用 Emby 客户端连接 `/@emby` 或 `/@mediabrowser`，浏览电影、电视剧、动漫和综艺，按标签筛选，选择电影版本、音轨和字幕。
- 支持 TMDB 标识提取与元数据回填、服务端字幕仓库、图片与列表缓存、播放直链预取。
- 支持 115 和夸克分享转存、115 大文件种子秒传以及播放 115 分享时按需转存。

## 使用限制

这里只提供 Emby 兼容 API，没有 Emby Web 客户端。多版本分组仅支持电影，原盘镜像可能无法直放。云盘功能依赖对应挂载、权限与服务商接口。匿名图片请求可能不带 tag，私有部署应额外限制入口访问。

全新检出仅含前端占位文件，直接构建后没有管理界面。先准备前端资源，升级前备份持久化数据和数据库，启动时会自动迁移。

## English summary

This independent OpenList fork adds four video libraries, tag filters, movie versions, a subtitle store, TMDB matching, playback prefetch and share saving for 115 and Quark. It provides an Emby-compatible API only. Cloud operations require configured mounts. Build from this checkout with frontend assets and back up the database before startup. See the [fork guide in Chinese](docs/FORK.md) for setup, limitations and API details.

## 上游与许可证

感谢 OpenList 和 AList 社区的工作。本分支遵循 [GNU AGPL-3.0](LICENSE)。[贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md)
