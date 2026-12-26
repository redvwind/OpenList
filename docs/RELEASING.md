# 安装与发布

本分支沿用上游版本号继续递增（仓库内已有上游 v0.x–v4.2.10 历史标签，独立小版本会撞名），首个分支版本为 `v4.3.0`，对应上游基点 `4df9d8d`。下列命令在对应版本发布后可用。升级前请按[部署与升级说明](FORK.md#部署与升级)备份数据和数据库。

## Docker

按需选择固定版本或随发布更新的 `latest`。

```bash
docker pull ghcr.io/redvwind/openlist:v4.3.0
docker pull ghcr.io/redvwind/openlist:latest
```

以下 Compose 示例只在本机开放 HTTP。先创建 `data` 目录，确保容器用户（UID/GID 1001）可读写，再将以下内容保存为 `compose.yaml` 并运行 `docker compose up -d`。

```yaml
services:
  openlist:
    image: ghcr.io/redvwind/openlist:v4.3.0
    restart: unless-stopped
    ports:
      - "127.0.0.1:5244:5244"
    volumes:
      - ./data:/opt/openlist/data
```

## 二进制包

在[本分支 Releases](https://github.com/redvwind/OpenList/releases) 的 Assets 中选择系统和 CPU 架构对应的压缩包。例如 Linux x86-64 可下载 `openlist-linux-musl-amd64.tar.gz`。

```bash
tar -xzf openlist-linux-musl-amd64.tar.gz
./openlist version
./openlist server --data ./data
```

在受控网络访问本机 `http://127.0.0.1:5244` 完成初始化，再按[使用教程](USAGE.md)配置媒体库。

## 维护者发布流程

1. 确认目标提交已通过 PR 检查，仓库已启用 Actions。默认只使用内置 `GITHUB_TOKEN`。发布说明应列出分支变化、上游基点（当前为 `OpenListTeam/OpenList@4df9d8d`）、升级注意事项和[剩余风险](SECURITY-REVIEW.md)。同步上游升级补丁前，复核 [migrationVersion](../internal/bootstrap/patch.go) 和对应测试。分支版本高于上游 `v4.2.10` 迁移基线，升级补丁按序执行；migrationVersion 仅为可能的 v0.x 构建兜底。
2. 在审核过的提交上创建并只推送本次标签，例如 `git tag v4.3.0` 和 `git push origin v4.3.0`。避免推送历史标签。两个发布工作流均匹配 `v数字.数字.数字`。
3. 等待 [Release builds](../.github/workflows/release.yml) 暂存各平台压缩包，并等 [Docker 工作流](../.github/workflows/release_docker.yml) 推送版本标签和 `latest`。镜像在此时即更新，重跑旧标签也会覆盖 `latest`。首次发布在 GHCR 检查 `openlist` 包与仓库的关联，将可见性设为 Public，验证匿名拉取。
4. 两项均成功后，在 GitHub Releases 选择已有标签，填写说明并手动发布正式版。仅保存草稿不会上传附件。`release.published` 触发上传任务，按标签和提交匹配成功的构建。若暂存产物已过期，先重跑该标签的二进制构建，再重跑上传任务。
5. 确认附件齐全，下载并检查 `./openlist version` 显示的分支标签和前端版本。构建默认嵌入 `OpenListTeam/OpenList-Frontend` 最新正式版的标准前端包。
