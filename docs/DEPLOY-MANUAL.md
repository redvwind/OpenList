# 手动部署教程

本文带你在一台自己的服务器（VPS、NAS 或家用主机）上手动部署本分支，并完成媒体库初始化。只想让 AI agent 代劳的，看[AI 辅助部署教程](DEPLOY-AI.md)；部署完成后的找片、转存、字幕流程见[使用教程](USAGE.md)；功能与设置的完整说明见[分支指南](FORK.md)。

## 0. 准备

- 一台能长期运行的 Linux 主机（x86-64 或 arm64），建议至少 1 核 CPU、1 GB 内存、10 GB 可用磁盘（媒体文件在网盘里，本机只存数据库和缓存）。
- 一个域名（可选但推荐）：对外访问和 Emby 客户端连接都建议走 HTTPS。没有域名时先在局域网或受控网络里用 IP + 端口验证，确认无误再考虑公网暴露。
- 网盘账号：115 和/或夸克（按需）。本分支的媒体库、分享转存等功能围绕这两个网盘设计；只用本地存储或其他网盘也可以，但部分功能用不上。
- TMDB API 密钥（可选）：需要自动刮削海报和元数据时，在 [TMDB](https://www.themoviedb.org/settings/api) 申请。

三种安装方式选一：**Docker（推荐）**、二进制包、源码构建。

## 1. 方式一：Docker（推荐）

需要已安装 Docker 和 Docker Compose。

```bash
mkdir -p ~/openlist/data
cd ~/openlist
cat > compose.yaml <<'EOF'
services:
  openlist:
    image: ghcr.io/redvwind/openlist:v4.3.0
    restart: unless-stopped
    ports:
      - "127.0.0.1:5244:5244"
    volumes:
      - ./data:/opt/openlist/data
    environment:
      - TZ=Asia/Shanghai
EOF
docker compose up -d
docker compose logs -f   # 看到启动日志后 Ctrl-C 退出，容器继续运行
```

要点：

- 端口只绑 `127.0.0.1`，先不要直接暴露公网；第 4 节用反向代理对外提供 HTTPS。只在局域网用时可改成 `"5244:5244"`。
- `data` 目录保存配置和数据库，务必持久化并定期备份（见第 6 节）。容器用户需要对该目录有读写权限；启动报权限错误时，先 `chown` 或调整目录权限再重试。
- 固定版本号（如 `v4.3.0`）而不是 `latest`，升级时机由你控制。可用版本见[安装与发布指南](RELEASING.md)。
- 若镜像拉取失败（例如该版本尚未发布或包未公开），改用下面的二进制包或源码构建。

验证服务已起来：

```bash
curl -s http://127.0.0.1:5244/ping        # 应返回 pong
```

## 2. 方式二：二进制包

在[本分支 Releases](https://github.com/redvwind/OpenList/releases) 的 Assets 中下载与系统和架构匹配的压缩包（例如 Linux x86-64 的 `openlist-linux-musl-amd64.tar.gz`）。

```bash
mkdir -p ~/openlist/data
cd ~/openlist
tar -xzf openlist-linux-musl-amd64.tar.gz
./openlist version
./openlist server --data ./data
```

长期运行建议用 systemd 托管（路径按实际修改）：

```ini
# /etc/systemd/system/openlist.service
[Unit]
Description=OpenList
After=network-online.target

[Service]
WorkingDirectory=/root/openlist
ExecStart=/root/openlist/openlist server --data /root/openlist/data
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload
systemctl enable --now openlist
curl -s http://127.0.0.1:5244/ping
```

## 3. 方式三：源码构建

适合想跟最新代码或改功能的用户。需要 Go 工具链（`go.mod` 声明的版本）和 Git。注意：干净检出只有前端占位文件，直接构建没有 Web 管理界面，必须先放入前端产物。

```bash
git clone https://github.com/redvwind/OpenList.git
cd OpenList
# 从 OpenList 前端项目 Releases 下载 openlist-frontend-dist-v*.tar.gz，改名为 frontend.tar.gz
mkdir -p public/dist
tar -xzf frontend.tar.gz -C public/dist
test -s public/dist/index.html
go build -tags=jsoniter -o openlist .
./openlist server --data ./data
```

细节和干净安装冒烟检查见[分支指南：部署与升级](FORK.md#部署与升级)。

## 4. 反向代理与 HTTPS（对外访问时）

用 Nginx / Caddy 等把域名反代到 `127.0.0.1:5244`，并申请 TLS 证书。以 Caddy 为例：

```text
emby.example.com {
    reverse_proxy 127.0.0.1:5244
}
```

注意事项（完整说明见[分支指南：TLS 与反向代理](FORK.md#tls-与反向代理)）：

- 保留 302 重定向和 Range（206）响应，否则播放和拖动会出问题；转发认证头、Host、原始协议和 User-Agent。
- 字幕上传走 Base64，请求体上限建议至少 12 MiB；分享转存可能等待数分钟，代理读写超时要留足。
- 管理入口不要裸奔公网：至少强密码，建议再用代理层访问控制或仅内网可达管理路径。

## 5. 首次初始化

1. 在受控网络打开 `http://127.0.0.1:5244`（或你的域名），按向导创建管理员账号，立即改强密码并妥善保存。
2. 添加存储挂载（管理端「存储」）：
   - `/115`：115 Open 驱动，日常浏览、扫描和取直链。
   - `/115-ops`：115 Cloud Cookie 驱动，执行 115 原生分享转存；建议用一个平时不用的登录方式（如小程序）获取 Cookie，避免与日常登录互相踢下线。
   - `/quark`：夸克/UC 驱动（按需）。
   两个 115 挂载应指向同一网盘、能看到同一目录；扫描只选一边，避免重复入库。详见[使用教程第二节](USAGE.md#二配置挂载媒体库和客户端)。
3. 在网盘里建好目录结构，例如 `/115/Media/Movies`、`TV`、`Anime`、`Variety`，并预建转存收件目录（如 `/115/Inbox`，放在扫描路径之外）。
4. 开启媒体库：管理端设置里打开 `media_enabled` 和 `media_emby_enabled`，启用视频库，填 TMDB 密钥（可选），把上面四个目录分别加为扫描路径，运行一次扫描。
5. 安全设置（建议）：开启 `media_emby_hide_public_users`（隐藏公开用户列表）、`media_emby_require_image_tag`（匿名取图必须带 tag，与 Emby 官方行为一致）、`media_emby_disable_admin_login`（禁止管理员从 Emby 入口登录）。各项含义见[分支指南：本分支新增设置](FORK.md#本分支新增设置)。
6. 创建一个普通用户（不要用管理员看片），授予媒体库访问权限。
7. Emby 客户端（Moonfin、Filmly、CapyPlayer 等）添加服务器：地址 `https://<你的域名>/@emby`，用普通用户登录。应能看到电影 / 电视剧 / 动漫 / 综艺四库；随便打开一部已入库影片实际播放并拖动进度，确认画面、声音、字幕都正常。

## 6. 备份、升级与回滚

- **备份**：定期备份整个 `data` 目录（含 `config.json` 和 SQLite `data.db`）。Docker 部署就是备份宿主机上的 `./data`。备份文件含挂载凭据，按敏感文件保管，并验证能恢复。
- **升级**：先备份，再换镜像版本标签（或新二进制）重启。启动时会自动迁移数据库。不要跳过备份直接升级。
- **回滚**：停止新实例，恢复升级前的 `data` 目录，换回旧版本程序再启动。仅换程序无法撤销数据库迁移。完整步骤见[分支指南：先备份，再启动](FORK.md#先备份再启动)。

## 7. 常见问题

| 现象 | 先查什么 |
| --- | --- |
| `curl /ping` 无响应 | 容器/进程是否在跑（`docker compose ps`、`systemctl status openlist`）、端口是否被占用、日志报错 |
| 打开页面空白或无管理界面 | 源码构建时前端没放进 `public/dist`；Docker/二进制包则检查是否下错了上游包 |
| 客户端能登录但看不到库 | `media_enabled` / `media_emby_enabled` 是否开启、扫描路径是否添加并扫完、普通用户权限 |
| 能浏览不能播放 | 反向代理是否吞掉 302/Range；先绕过代理在本机直连验证，再逐层排查 |
| 海报空白 | 开了 `media_emby_require_image_tag` 后个别自拼 URL 的客户端会缺图；换客户端或暂时关闭该设置 |
| 分享转存失败 | 目标目录是否预建且可写、`/115-ops` Cookie 是否失效（重新扫码登录）、分享链接与提取码是否正确 |
| 刮削不到元数据 | TMDB 密钥、文件命名是否含年份或 `{tmdb-123}` 标记、媒体类型是否归对库 |

更多细节见[分支指南](FORK.md)和[使用教程](USAGE.md)。仅使用自己的账号和来源合法、获准使用的内容，遵守各服务条款。
