package db

import (
	"slices"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ==================== MediaSubtitle（字幕仓库） ====================

// UpsertMediaSubtitle 按（path_hash, language, ext）写入或更新字幕仓库条目。
// 正文与仓库状态同时提交。
func UpsertMediaSubtitle(sub *model.MediaSubtitle) error {
	if sub == nil {
		return nil
	}
	if sub.PathHash == "" {
		sub.PathHash = model.SubtitlePathHash(sub.VideoPath)
	}
	sub.Ext = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(sub.Ext, ".")))
	sub.Language = strings.ToLower(strings.TrimSpace(sub.Language))
	return db.Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "path_hash"}, {Name: "language"}, {Name: "ext"}},
			DoUpdates: clause.AssignmentColumns([]string{"video_path", "file_name", "content", "size", "source", "updated_at"}),
		}).Create(sub).Error
		if err != nil {
			return err
		}
		return upsertMediaSubtitleState(tx, &model.MediaSubtitleState{PathHash: sub.PathHash, VideoPath: sub.VideoPath, State: "external", Source: "warehouse", CheckedAt: time.Now()})
	})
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
	return ListMediaSubtitleMetaByHashes([]string{model.SubtitlePathHash(videoPath)})
}

// ListMediaSubtitleMetaByHashes 只取轨道元数据，同一视频内顺序固定。
func ListMediaSubtitleMetaByHashes(hashes []string) ([]model.MediaSubtitle, error) {
	var list []model.MediaSubtitle
	for chunk := range slices.Chunk(hashes, 500) {
		var rows []model.MediaSubtitle
		err := db.Select("id", "created_at", "updated_at", "path_hash", "video_path",
			"file_name", "ext", "language", "source", "size").Where("path_hash IN ?", chunk).
			Order("path_hash, language, ext, id").Find(&rows).Error
		if err != nil {
			return nil, err
		}
		list = append(list, rows...)
	}
	return list, nil
}

func MediaSubtitleStatesByHashes(hashes []string) (map[string]model.MediaSubtitleState, error) {
	states := make(map[string]model.MediaSubtitleState, len(hashes))
	for chunk := range slices.Chunk(hashes, 500) {
		var rows []model.MediaSubtitleState
		if err := db.Where("path_hash IN ?", chunk).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			states[row.PathHash] = row
		}
	}
	return states, nil
}

// GetMediaSubtitleContent 取单条字幕的正文，仅供播放接口按需读取。
func GetMediaSubtitleContent(videoPath, language, ext string) ([]byte, error) {
	var sub model.MediaSubtitle
	ext = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(ext, ".")))
	language = strings.ToLower(strings.TrimSpace(language))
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
	hash := model.SubtitlePathHash(videoPath)
	ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("path_hash = ? AND language = ? AND ext = ?", hash, strings.ToLower(strings.TrimSpace(language)), ext).Delete(&model.MediaSubtitle{}).Error; err != nil {
			return err
		}
		// 删除后需重新探测目录与内嵌轨，不能直接推断为 none。
		return upsertMediaSubtitleState(tx, &model.MediaSubtitleState{PathHash: hash, VideoPath: videoPath, State: "unknown", CheckedAt: time.Now()})
	})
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
	return upsertMediaSubtitleState(db, st)
}

func upsertMediaSubtitleState(tx *gorm.DB, st *model.MediaSubtitleState) error {
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "path_hash"}},
		DoUpdates: clause.AssignmentColumns([]string{"video_path", "state", "source", "checked_at", "updated_at"}),
	}).Create(st).Error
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
	if limit <= 0 {
		limit = 50
	}
	tx := q.Order("id desc").Limit(min(limit, 500))
	if offset > 0 {
		tx = tx.Offset(offset)
	}
	var list []model.MediaSubtitleState
	if err := tx.Find(&list).Error; err != nil {
		return nil, 0, err
	}
	return list, total, nil
}
