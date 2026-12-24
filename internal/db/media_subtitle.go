package db

import (
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
)

// ==================== MediaSubtitle（字幕仓库） ====================

// UpsertMediaSubtitle 按（path_hash, language, ext）写入或更新字幕仓库条目。
// 采用 First + Save 的可移植写法，不依赖数据库特有的 upsert 语法。
func UpsertMediaSubtitle(sub *model.MediaSubtitle) error {
	if sub == nil {
		return nil
	}
	if sub.PathHash == "" {
		sub.PathHash = model.SubtitlePathHash(sub.VideoPath)
	}
	sub.Ext = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(sub.Ext, ".")))
	var existing model.MediaSubtitle
	err := db.Where("path_hash = ? AND language = ? AND ext = ?",
		sub.PathHash, sub.Language, strings.ToLower(sub.Ext)).First(&existing).Error
	if err == gorm.ErrRecordNotFound {
		return db.Create(sub).Error
	}
	if err != nil {
		return err
	}
	sub.ID = existing.ID
	sub.CreatedAt = existing.CreatedAt
	return db.Save(sub).Error
}

// ListMediaSubtitlesByPath 列出某视频的全部字幕条目（含正文），已按 language、ext 升序。
// 一般只在确需正文的审计/导出场景使用；播放列表构造应使用元数据版本，避免无谓载入。
func ListMediaSubtitlesByPath(videoPath string) ([]model.MediaSubtitle, error) {
	if videoPath == "" {
		return nil, nil
	}
	var list []model.MediaSubtitle
	err := db.Where("path_hash = ?", model.SubtitlePathHash(videoPath)).
		Order("language asc, ext asc").
		Find(&list).Error
	return list, err
}

// ListMediaSubtitleMetaByPath 列出某视频的字幕元数据（不含正文，播放列表构造用）。
// 已按 language、ext 升序排列，保证多次请求顺序稳定。
func ListMediaSubtitleMetaByPath(videoPath string) ([]model.MediaSubtitle, error) {
	if videoPath == "" {
		return nil, nil
	}
	var list []model.MediaSubtitle
	err := db.Select("id", "created_at", "updated_at", "path_hash", "video_path",
		"file_name", "ext", "language", "source", "size").
		Where("path_hash = ?", model.SubtitlePathHash(videoPath)).
		Order("language asc, ext asc").
		Find(&list).Error
	return list, err
}

// GetMediaSubtitleContent 取单条字幕的正文，仅供播放接口按需读取。
func GetMediaSubtitleContent(videoPath, language, ext string) ([]byte, error) {
	var sub model.MediaSubtitle
	ext = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(ext, ".")))
	err := db.Select("content").
		Where("path_hash = ? AND language = ? AND ext = ?",
			model.SubtitlePathHash(videoPath), language, ext).
		First(&sub).Error
	if err != nil {
		return nil, err
	}
	return sub.Content, nil
}

// DeleteMediaSubtitle 删除某视频、某语言的一条字幕（按扩展名区分）。
func DeleteMediaSubtitle(videoPath, language, ext string) error {
	return db.Where("path_hash = ? AND language = ? AND ext = ?",
		model.SubtitlePathHash(videoPath), language, strings.ToLower(strings.TrimSpace(strings.TrimPrefix(ext, ".")))).
		Delete(&model.MediaSubtitle{}).Error
}

// ==================== MediaSubtitleState（字幕探测状态） ====================

// UpsertMediaSubtitleState 按 path_hash 覆盖写入探测状态。
func UpsertMediaSubtitleState(st *model.MediaSubtitleState) error {
	if st == nil {
		return nil
	}
	if st.PathHash == "" {
		st.PathHash = model.SubtitlePathHash(st.VideoPath)
	}
	var existing model.MediaSubtitleState
	err := db.Where("path_hash = ?", st.PathHash).First(&existing).Error
	if err == gorm.ErrRecordNotFound {
		return db.Create(st).Error
	}
	if err != nil {
		return err
	}
	st.ID = existing.ID
	st.CreatedAt = existing.CreatedAt
	return db.Save(st).Error
}

// GetMediaSubtitleState 读取某视频的探测状态。
func GetMediaSubtitleState(videoPath string) (*model.MediaSubtitleState, error) {
	var st model.MediaSubtitleState
	err := db.Where("path_hash = ?", model.SubtitlePathHash(videoPath)).First(&st).Error
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// ListMediaSubtitleStates 分页列出字幕状态；state 为空表示不过滤。
// 同时返回过滤后的总条数，供后台展示。
func ListMediaSubtitleStates(state string, limit, offset int) ([]model.MediaSubtitleState, int64, error) {
	q := db.Model(&model.MediaSubtitleState{})
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	tx := q.Order("id desc")
	if limit > 0 {
		tx = tx.Limit(limit)
	}
	if offset > 0 {
		tx = tx.Offset(offset)
	}
	var list []model.MediaSubtitleState
	if err := tx.Find(&list).Error; err != nil {
		return nil, 0, err
	}
	return list, total, nil
}
