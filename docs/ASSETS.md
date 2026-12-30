# 媒体库封面来源与授权

本说明覆盖 `server/handles/assets/` 下的 `lib-movie.png`、`lib-tv.png`、`lib-anime.png`、`lib-variety.png`、`lib-music.png` 和 `lib-manju.png`。

原有五张封面由项目内部于 2026-12-23 以程序绘制，首次提交为 3b544cc；`lib-manju.png` 为漫剧库新增封面，由同一生成器生成。没有使用外部美术素材。六张封面均为 1280 × 720 RGB PNG，无 PNG 文本元数据。

六张封面由[重新编写的生成器](../scripts/gen_library_covers.py)统一输出。程序用 Pillow 绘制暗色渐变、中央光晕、图标及中英文库名；新增漫剧封面使用 `漫剧 / MANJU` 与书页、星形图标。各封面的尺寸、色彩模式和无文本元数据特性保持一致，文件内容变化会更新 `ImageTags.Primary`。

## 重新生成

安装 Python 3、Pillow 和 Noto Sans CJK Bold（Debian 可用 fonts-noto-cjk）。从仓库根目录运行

    python3 scripts/gen_library_covers.py --out /tmp/openlist-covers

确认预览后可将输出目录改为 server/handles/assets。默认使用 NotoSansCJK-Bold.ttc 的简体中文字体（索引 2）。用 --font 指定支持中英文的字体文件，必要时用 --index 指定字体集合索引。自选字体默认索引为 0。

本次使用 Pillow 10.2.0 和上述默认字体，连续两次生成的文件逐字节相同。跨环境复现应固定字体版本、Pillow、FreeType 和压缩库版本。

[Noto Sans CJK](https://github.com/notofonts/noto-cjk) 采用 SIL Open Font License 1.1（OFL）。PNG 只包含栅格化字形，未随封面分发字体文件。更换字体时需核对其许可。六张封面与本仓库采用相同的 [GNU AGPL v3 许可](../LICENSE)。
