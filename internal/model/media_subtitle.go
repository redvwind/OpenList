package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

// MediaSubtitle 字幕仓库条目。
// 按视频文件路径哈希归组：同一视频可以同时存 srt/ass 等多种语言版本，
// （path_hash, language, ext）唯一约束保证同一槽位只有一份。
type MediaSubtitle struct {
	ID        uint      `gorm:"primarykey"                  json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// 范围 VFS 路径，完整目录路径。
	PathHash  string `gorm:"size:64;uniqueIndex:idx_media_subtitle_path_lang_ext;not null" json:"path_hash"`
	VideoPath string `gorm:"type:text;not null" json:"video_path"`
	FileName  string `json:"file_name"`
	// 小写扩展名：srt/ass/ssa/vtt/sub。
	Ext string `gorm:"size:16;uniqueIndex:idx_media_subtitle_path_lang_ext;not null" json:"ext"`
	// chi/cht/eng/jpn/kor/und。
	Language string `gorm:"size:16;uniqueIndex:idx_media_subtitle_path_lang_ext;not null" json:"language"`
	// 来源标记：assrt/subhd/manual/...（仅展示与排查用，不参与去重）。
	Source string `gorm:"size:64" json:"source"`
	// 不写 type:blob：MySQL blob 上限 64KiB 会截断字幕；默认映射为 longblob/bytea。
	Content []byte `json:"-"`
	Size    int64  `json:"size"`
}

// MediaSubtitleState 视频文件的字幕探测状态，避免每次播放都重复扫盘。
// 状态值：unknown（未知）/ embedded（仅内嵌）/ external（外挂或入库）/ none（确无字幕）。
type MediaSubtitleState struct {
	ID        uint      `gorm:"primarykey"        json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	PathHash  string `gorm:"size:64;uniqueIndex;not null" json:"path_hash"`
	VideoPath string `gorm:"type:text;not null" json:"video_path"`
	// unknown/embedded/external/none。
	State string `gorm:"size:16;index;not null" json:"state"`
	// 探测来源：warehouse/sidecar/media_info/assrt/manual/...
	Source    string    `gorm:"size:64" json:"source"`
	CheckedAt time.Time `gorm:"index" json:"checked_at"`
}

// SubtitlePathHash 返回视频路径的规范化 sha256 哈希（小写十六进制）。
// 统一走 FixAndCleanPath，保证同一 VFS 路径在不同拼写下落到同一仓库分组。
func SubtitlePathHash(videoPath string) string {
	sum := sha256.Sum256([]byte(utils.FixAndCleanPath(videoPath)))
	return hex.EncodeToString(sum[:])
}

// SubtitleExt normalizes a subtitle extension with or without its leading dot.
func SubtitleExt(ext string) string {
	return strings.ToLower(strings.TrimPrefix(ext, "."))
}
