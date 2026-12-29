# OpenList 媒体库独立分支

基于 [OpenListTeam/OpenList](https://github.com/OpenListTeam/OpenList) 的独立分支。用 Emby 客户端浏览电影、电视剧、动漫和综艺，按标签筛选，选择电影版本、音轨和字幕。本分支还支持 TMDB 匹配与回填、字幕仓库、图片与列表缓存、播放预取、115 和夸克分享转存、115 大文件种子秒传和播放分享时按需转存。上游发布包、镜像和构建状态只代表上游。

## 快速开始

当前稳定版为 [v4.3.3](https://github.com/redvwind/OpenList/releases/tag/v4.3.3)。可单挂 115 Cloud Cookie 到 `/115`，设置 `media_115_ops_mount=/115`。本版改进了 Filmly 兼容性和字幕编码识别。浏览剧集或请求播放信息时，115 Share 预取可能在播放前转存文件。旧版 v4.3.0 的秒传回退须另挂 115 Open，详见[更新记录](CHANGELOG.md)。

首次启动请在受控网络初始化。默认 HTTP 端口为 `5244`。

| 方式 | 开始步骤 |
| --- | --- |
| Docker | [Compose 文件](docker-compose.yml)预设 `ghcr.io/redvwind/openlist:v4.3.3`。按[手动部署](docs/DEPLOY-MANUAL.md)准备或迁移 `./data`，再运行 `docker compose up -d`。仅监听本机 `127.0.0.1:5244`。 |
| 二进制 | 从[v4.3.3](https://github.com/redvwind/OpenList/releases/tag/v4.3.3) 下载对应系统和架构的包。解压后在固定目录运行 `./openlist server --data ./data`，Windows 使用 `openlist.exe`。 |
| 源码 | 检出本仓库，按[干净检出构建步骤](docs/FORK.md#从干净检出构建)准备前端并编译。 |

## 文档

| 文档 | 内容 |
| --- | --- |
| [手动部署](docs/DEPLOY-MANUAL.md) | 安装、反向代理、初始化和备份升级 |
| [AI 辅助部署](docs/DEPLOY-AI.md) | 可复制的部署指令和验收清单 |
| [使用教程](docs/USAGE.md) | 找片、转存、入库、配字幕和播放 |
| [分支指南](docs/FORK.md) | 分支差异、设置、API 和限制。安装或升级前先读 |
| [安装与发布指南](docs/RELEASING.md) | 固定镜像版本、持久化配置和发布流程 |

感谢 OpenList 和 AList 社区。[GNU AGPL-3.0](LICENSE) · [贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md)

## 友情链接

- [LINUX DO](https://linux.do) — 新的理想型社区
