# OpenList 媒体库独立分支

本仓库由独立维护者基于 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 开发。上游发布包、镜像和构建状态只代表上游。安装或升级前请阅读 [分支功能、部署与升级说明](docs/FORK.md)。

想从找片、转存一路走到配字幕和播放，请看[个人媒体库端到端使用教程](docs/USAGE.md)。

部署教程二选一：[手动部署](docs/DEPLOY-MANUAL.md)（Docker / 二进制 / 源码，含反代、初始化、备份升级），或[AI 辅助部署](docs/DEPLOY-AI.md)（把部署交给 AI agent，含可直接复制的指令和验收清单）。

## 安装

首个计划版本为 `v4.3.0`。发布前可从源码构建。发布后可选以下方式安装。

- **Docker**　使用本仓库的 [docker-compose.yml](docker-compose.yml)，在仓库根目录运行 `docker compose up -d`。默认拉取 `ghcr.io/redvwind/openlist:latest`。首次启动请限制外部访问，在受控网络完成初始化。
- **二进制**　从[本分支 Releases](https://github.com/redvwind/OpenList/releases) 下载对应系统和架构的压缩包。解压后在固定目录运行 `./openlist server --data ./data`（Windows 使用 `openlist.exe`）。
- **源码**　检出本仓库，按[干净检出构建步骤](docs/FORK.md#从干净检出构建)准备前端并编译。

默认 HTTP 端口为 `5244`。固定镜像版本、持久化配置和发布流程见[安装与发布指南](docs/RELEASING.md)。

## 支持范围

- 可用 Emby 客户端连接 `/@emby` 或 `/@mediabrowser`，浏览电影、电视剧、动漫和综艺，按标签筛选，选择电影版本、音轨和字幕。
- 支持 TMDB 标识提取与元数据回填、服务端字幕仓库、图片与列表缓存、播放直链预取。
- 支持 115 和夸克分享转存、115 大文件种子秒传以及播放 115 分享时按需转存。

## 使用限制

这里只提供 Emby 兼容 API，没有 Emby Web 客户端。多版本分组仅支持电影，原盘镜像可能无法直放。云盘功能依赖对应挂载、权限与服务商接口。匿名图片请求可能不带 tag，私有部署应额外限制入口访问。

全新检出仅含前端占位文件，直接构建后没有管理界面。先准备前端资源，升级前备份持久化数据和数据库，启动时会自动迁移。

## English summary

This independent OpenList fork adds four video libraries, tag filters, movie versions, a subtitle store, TMDB matching, playback prefetch and share saving for 115 and Quark. It provides an Emby-compatible API only. Cloud operations require configured mounts. See [installation and releases](docs/RELEASING.md) for Docker and binary packages. Back up the database before upgrading. See the [fork guide in Chinese](docs/FORK.md) for setup, limitations and API details.

## 上游与许可证

感谢 OpenList 和 AList 社区的工作。本分支遵循 [GNU AGPL-3.0](LICENSE)。[贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md)
