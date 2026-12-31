package db

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
)

// ==================== MediaConfig ====================

// GetMediaConfig 获取指定类型的媒体库配置，不存在则返回默认值
func GetMediaConfig(mediaType model.MediaType) (*model.MediaConfig, error) {
	var cfg model.MediaConfig
	result := db.Where("media_type = ?", mediaType).First(&cfg)
	if result.Error == gorm.ErrRecordNotFound {
		return &model.MediaConfig{
			MediaType: mediaType,
			Enabled:   false,
		}, nil
	}
	return &cfg, result.Error
}

// GetAllMediaConfigs 获取所有媒体库配置
func GetAllMediaConfigs() ([]model.MediaConfig, error) {
	var cfgs []model.MediaConfig
	err := db.Find(&cfgs).Error
	return cfgs, err
}

// SaveMediaConfig 保存媒体库配置（upsert）
func SaveMediaConfig(cfg *model.MediaConfig) error {
	var existing model.MediaConfig
	result := db.Where("media_type = ?", cfg.MediaType).First(&existing)
	if result.Error == gorm.ErrRecordNotFound {
		return db.Create(cfg).Error
	}
	cfg.ID = existing.ID
	return db.Save(cfg).Error
}

// ==================== MediaScanPath ====================

// ListMediaScanPaths 获取指定媒体类型的所有扫描路径
func ListMediaScanPaths(mediaType model.MediaType) ([]model.MediaScanPath, error) {
	var paths []model.MediaScanPath
	tx := db.Model(&model.MediaScanPath{})
	if mediaType != "" {
		tx = tx.Where("media_type = ?", mediaType)
	}
	err := tx.Order("id asc").Find(&paths).Error
	return paths, err
}

// GetMediaScanPath 按ID获取扫描路径
func GetMediaScanPath(id uint) (*model.MediaScanPath, error) {
	var p model.MediaScanPath
	err := db.First(&p, id).Error
	return &p, err
}

// CreateMediaScanPath 创建扫描路径
func CreateMediaScanPath(p *model.MediaScanPath) error {
	return db.Create(p).Error
}

// UpdateMediaScanPath 更新扫描路径
func UpdateMediaScanPath(p *model.MediaScanPath) error {
	return db.Save(p).Error
}

// DeleteMediaScanPath 删除扫描路径（硬删除）
func DeleteMediaScanPath(id uint) error {
	return db.Unscoped().Delete(&model.MediaScanPath{}, id).Error
}

// ==================== MediaItem ====================

// escapeLike 转义 LIKE 通配符，避免路径中的 % _ 影响前缀匹配
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	s = strings.ReplaceAll(s, "_", `\_`)
	return s
}

// MediaItemQuery 媒体条目查询参数
type MediaItemQuery struct {
	MediaType  model.MediaType
	ScanPathID uint   // 按扫描路径ID筛选
	FolderPath string // 按文件夹路径筛选
	TypeTag    string // 按类型标签筛选（电影、电视剧等）
	ContentTag string // 按内容标签筛选（喜剧、惊悚等）
	Artist     string // 按专辑艺术家筛选（音乐）
	ArtistSet  bool   // 显式空艺术家筛选
	CanAccess  func(*model.MediaItem) bool
	PathPrefix string // 按文件夹路径前缀筛选（用于用户 base_path 隔离）
	Hidden     *bool
	Keyword    string
	OrderBy    string // "name", "date", "size"
	OrderDir   string // "asc", "desc"
	Page       int
	PageSize   int
}

// ListMediaItems 分页查询媒体条目
func ListMediaItems(q MediaItemQuery) ([]model.MediaItem, int64, error) {
	tx := db.Model(&model.MediaItem{})
	if q.MediaType != "" {
		tx = tx.Where("media_type = ?", q.MediaType)
	}
	if q.ScanPathID > 0 {
		tx = tx.Where("scan_path_id = ?", q.ScanPathID)
	}
	if q.FolderPath != "" {
		tx = tx.Where("folder_path = ?", q.FolderPath)
	}
	if q.PathPrefix != "" {
		prefix := strings.TrimSuffix(q.PathPrefix, "/") + "/"
		tx = tx.Where(`folder_path LIKE ? ESCAPE '\'`, escapeLike(prefix)+"%")
	}
	if q.Hidden != nil {
		tx = tx.Where("hidden = ?", *q.Hidden)
	}
	if q.Keyword != "" {
		like := "%" + q.Keyword + "%"
		tx = tx.Where("file_name LIKE ? OR scraped_name LIKE ?", like, like)
	}
	// 按类型标签筛选（通过关联扫描路径的type_tag）
	if q.TypeTag != "" {
		tx = tx.Joins("JOIN media_scan_paths ON media_scan_paths.id = media_items.scan_path_id").
			Where("media_scan_paths.type_tag = ?", q.TypeTag)
	}
	// 按内容标签筛选（通过关联扫描路径的content_tags）
	if q.ContentTag != "" {
		tx = tx.Joins("JOIN media_scan_paths ON media_scan_paths.id = media_items.scan_path_id").
			Where("media_scan_paths.content_tags LIKE ?", "%"+q.ContentTag+"%")
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// 排序
	orderCol := "created_at"
	switch q.OrderBy {
	case "name":
		orderCol = "COALESCE(NULLIF(scraped_name,''), file_name)"
	case "date":
		orderCol = "release_date"
	case "size":
		orderCol = "file_size"
	}
	dir := "asc"
	if q.OrderDir == "desc" {
		dir = "desc"
	}
	tx = tx.Order(orderCol + " " + dir)

	// 分页
	if q.PageSize <= 0 {
		q.PageSize = 20
	}
	if q.Page <= 0 {
		q.Page = 1
	}
	tx = tx.Offset((q.Page - 1) * q.PageSize).Limit(q.PageSize)

	var items []model.MediaItem
	err := tx.Find(&items).Error
	return items, total, err
}

// GetMediaItemByID 按ID获取媒体条目
func GetMediaItemByID(id uint) (*model.MediaItem, error) {
	var item model.MediaItem
	err := db.First(&item, id).Error
	return &item, err
}

// mediaItemImageColumns 是图片接口所需的轻量列投影：不取
// episodes/media_info/plot 等大字段，单行查询与索引构建都走它。
const mediaItemImageColumns = "id, media_type, scan_path_id, folder_path, file_name, " +
	"album_name, album_artist, authors, scraped_name, is_folder, video_type, season, episode, genre, " +
	"hidden, cover, backdrop, updated_at"

// GetMediaItemImageByID 按 ID 单行查询图片所需字段（Emby 图片接口热路径）。
func GetMediaItemImageByID(id uint) (*model.MediaItem, error) {
	var item model.MediaItem
	err := db.Select(mediaItemImageColumns).First(&item, id).Error
	return &item, err
}

// ListMediaItemImageIndex 列出全部条目的轻量图片索引列（按 id 升序），
// 供 Emby 外部 ID / 聚合 key 到代表条目的进程内索引构建；不含大字段。
func ListMediaItemImageIndex() ([]model.MediaItem, error) {
	var items []model.MediaItem
	err := db.Model(&model.MediaItem{}).
		Select(mediaItemImageColumns).
		Order("id asc").
		Find(&items).Error
	return items, err
}

// ListMediaItemEpisodesIndex 只取 id + episodes 两列，供 Emby 单集外部
// ID 映射构建；episodes 为空的条目不返回。
func ListMediaItemEpisodesIndex() ([]model.MediaItem, error) {
	var items []model.MediaItem
	err := db.Model(&model.MediaItem{}).
		Select("id, episodes").
		Where("episodes <> ''").
		Order("id asc").
		Find(&items).Error
	return items, err
}

// MediaItemsVersion 返回条目总数与最大 updated_at，作为进程内图片
// 缓存的失效指纹：扫描新增、刮削/编辑更新、删除都会改变它。
func MediaItemsVersion() (int64, string, error) {
	// MAX(updated_at) 在 SQLite 返回字符串、MySQL 返回时间，统一按
	// 字符串扫描作指纹，不做时间解析。
	var row struct {
		Count     int64
		MaxUpdate *string
	}
	err := db.Model(&model.MediaItem{}).
		Select("COUNT(*) AS count, MAX(updated_at) AS max_update").
		Scan(&row).Error
	if err != nil {
		return 0, "", err
	}
	if row.MaxUpdate == nil {
		return row.Count, "", nil
	}
	return row.Count, *row.MaxUpdate, nil
}

// GetMediaItemByFolderPath 按文件夹路径获取媒体条目（用于合并模式）
func GetMediaItemByFolderPath(folderPath string) (*model.MediaItem, error) {
	var item model.MediaItem
	result := db.Where("folder_path = ?", folderPath).First(&item)
	return &item, result.Error
}

// CreateOrUpdateMediaItem 创建或更新媒体条目（按 folder_path + file_name + album_name 组合唯一）
// 更新时保留已有的刮削数据，避免重新扫描时把已刮削的字段清空
//
// 注意：使用 Unscoped() 查询是为了把软删除残留记录也包含进来，
// 否则唯一索引 idx_media_folder_file_album 会与软删除行冲突，
// 导致新建条目时报 UNIQUE constraint failed。
func CreateOrUpdateMediaItem(item *model.MediaItem) error {
	// 复合唯一索引三列在 MySQL 下限定为 191 字符（见 model.MediaItem）。
	// 超长值在严格模式下会写入失败、非严格模式下会被静默截断并造成不同文件撞同一条目，
	// 因此显式拒绝，由调用方记录告警并跳过。
	if utf8.RuneCountInString(item.FolderPath) > model.MediaIndexColumnMax ||
		utf8.RuneCountInString(item.FileName) > model.MediaIndexColumnMax ||
		utf8.RuneCountInString(item.AlbumName) > model.MediaIndexColumnMax {
		return fmt.Errorf("media item path/name exceeds %d characters, skipped", model.MediaIndexColumnMax)
	}
	var existing model.MediaItem
	result := db.Unscoped().Where("folder_path = ? AND file_name = ? AND album_name = ?", item.FolderPath, item.FileName, item.AlbumName).First(&existing)
	if result.Error == gorm.ErrRecordNotFound {
		return db.Create(item).Error
	}
	if result.Error != nil {
		return result.Error
	}
	item.ID = existing.ID
	item.CreatedAt = existing.CreatedAt
	// 复用已有记录时清除软删除标记，确保该条目“恢复”为正常记录
	item.DeletedAt = gorm.DeletedAt{}
	// 如果已有刮削数据，保留刮削字段，防止重新扫描时覆盖刮削结果
	if existing.ScrapedAt != nil {
		item.ScrapedAt = existing.ScrapedAt
		item.ScrapedName = existing.ScrapedName
		item.Cover = existing.Cover
		item.AlbumName = existing.AlbumName
		item.AlbumArtist = existing.AlbumArtist
		item.TrackNumber = existing.TrackNumber
		item.Duration = existing.Duration
		item.Genre = existing.Genre
		item.ReleaseDate = existing.ReleaseDate
		item.Rating = existing.Rating
		item.Plot = existing.Plot
		item.Authors = existing.Authors
		item.Description = existing.Description
		item.Publisher = existing.Publisher
		item.ISBN = existing.ISBN
		item.ExternalID = existing.ExternalID
	}
	// 扫描只在类型标签能判定时才写 video_type；标签为空（未配置或被移除）时保留原值，
	// 否则每次重扫都会把 TMDB 刮削出的 movie/tv 清空，Emby 里的电影/剧集分类跟着翻转。
	if item.VideoType == "" {
		item.VideoType = existing.VideoType
	}
	// 扫描不覆盖用户手动隐藏的状态
	item.Hidden = existing.Hidden
	// 扫描不会产生 media_info，重新扫描时保留已保存的技术信息
	if item.MediaInfo == "" {
		item.MediaInfo = existing.MediaInfo
	}
	// 语言/地区元数据来自 TMDB 刮削，手动标签由用户维护；重扫时一律保留
	if item.OriginalLanguage == "" {
		item.OriginalLanguage = existing.OriginalLanguage
	}
	if item.OriginCountries == "" {
		item.OriginCountries = existing.OriginCountries
	}
	if item.SpokenLanguages == "" {
		item.SpokenLanguages = existing.SpokenLanguages
	}
	if item.ManualTags == "" {
		item.ManualTags = existing.ManualTags
	}
	// 逐集 media_info 同样来自探测而不是扫描：按 file_name 匹配新旧选集，
	// 把旧集的 MediaInfo 复制到新集，新集已自带则不覆盖。
	if item.Episodes != "" && existing.Episodes != "" && item.Episodes != existing.Episodes {
		item.Episodes = preserveEpisodeMediaInfo(item.Episodes, existing.Episodes)
	}
	return db.Unscoped().Save(item).Error
}

// preserveEpisodeMediaInfo 按 file_name 把旧选集的 media_info 复制到新选集，
// 新选集已有的 media_info 优先保留。解析失败或无需变更时返回原新选集字符串。
func preserveEpisodeMediaInfo(newRaw, oldRaw string) string {
	var newEps, oldEps []model.EpisodeInfo
	if err := json.Unmarshal([]byte(newRaw), &newEps); err != nil {
		return newRaw
	}
	if err := json.Unmarshal([]byte(oldRaw), &oldEps); err != nil {
		return newRaw
	}
	oldInfo := make(map[string]string, len(oldEps))
	for _, ep := range oldEps {
		if ep.FileName != "" && ep.MediaInfo != "" {
			oldInfo[ep.FileName] = ep.MediaInfo
		}
	}
	if len(oldInfo) == 0 {
		return newRaw
	}
	changed := false
	for i := range newEps {
		if newEps[i].MediaInfo != "" {
			continue
		}
		if info, ok := oldInfo[newEps[i].FileName]; ok {
			newEps[i].MediaInfo = info
			changed = true
		}
	}
	if !changed {
		return newRaw
	}
	b, err := json.Marshal(newEps)
	if err != nil {
		return newRaw
	}
	return string(b)
}

// ListMediaBackfillCandidates 仅取筛选 TMDB 条目所需的列。
func ListMediaBackfillCandidates(mediaType model.MediaType) ([]model.MediaItem, error) {
	var rows []model.MediaItem
	err := db.Select("id", "external_id").Where("media_type = ?", mediaType).
		Where("COALESCE(original_language, '') = '' OR COALESCE(origin_countries, '') = '' OR COALESCE(spoken_languages, '') = '' OR COALESCE(backdrop, '') = ''").Order("id asc").Find(&rows).Error
	return rows, err
}

// MergeMediaBackfill 仅补请求前后均为空的字段，避免覆盖编辑或复活已删除条目。
func MergeMediaBackfill(before, candidate *model.MediaItem) error {
	current, err := GetMediaItemByID(before.ID)
	if err == gorm.ErrRecordNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if current.ExternalID != before.ExternalID || current.VideoType != before.VideoType || current.MediaType != before.MediaType {
		return nil
	}
	changes := map[string]any{}
	tx := db.Model(current).Where("external_id = ? AND updated_at = ?", current.ExternalID, current.UpdatedAt)
	fill := func(column, old, now, value string) {
		if old == "" && now == "" && value != "" {
			changes[column] = value
			tx = tx.Where("COALESCE(" + column + ", '') = ''")
		}
	}
	fill("original_language", before.OriginalLanguage, current.OriginalLanguage, candidate.OriginalLanguage)
	fill("origin_countries", before.OriginCountries, current.OriginCountries, candidate.OriginCountries)
	fill("spoken_languages", before.SpokenLanguages, current.SpokenLanguages, candidate.SpokenLanguages)
	fill("backdrop", before.Backdrop, current.Backdrop, candidate.Backdrop)
	if len(changes) == 0 {
		return nil
	}
	return tx.Updates(changes).Error
}

// UpdateMediaItem 更新媒体条目
// 使用 Unscoped 确保即使存在软删除标记也能正确更新（避免命中唯一索引但行不可见的诡异情况）。
func UpdateMediaItem(item *model.MediaItem) error {
	return db.Unscoped().Save(item).Error
}

func HasMediaCoverReference(cover string) (bool, error) {
	var count int64
	err := db.Unscoped().Model(&model.MediaItem{}).Where("cover = ?", cover).Count(&count).Error
	return count > 0, err
}

// UpdateMediaItems 在一个事务里批量保存条目，任一失败整批回滚。
// 专辑级修改要同时落到多首曲目，逐条 Save 中途失败会留下「改了一半」的中间状态。
func UpdateMediaItems(items []model.MediaItem) error {
	if len(items) == 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for i := range items {
			if err := tx.Unscoped().Save(&items[i]).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteMediaItem 硬删除媒体条目（真正从数据库删除），并清理该条目的批注
func DeleteMediaItem(id uint) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Unscoped().Delete(&model.MediaItem{}, id).Error; err != nil {
			return err
		}
		return tx.Where("item_id = ?", id).Delete(&model.MediaAnnotation{}).Error
	})
}

// DeleteMediaItemByPath 按 folder_path + file_name 硬删除媒体条目，并清理对应批注。
// 用于清理扫描规则调整后遗留的重复条目（例如旧版本把「第一季」「第二季」各自
// 入库，现在统一并入剧名目录，那些季条目就成了重复记录）。
// 返回被删除的条目数。
func DeleteMediaItemByPath(folderPath, fileName string) (int64, error) {
	var ids []uint
	if err := db.Unscoped().Model(&model.MediaItem{}).
		Where("folder_path = ? AND file_name = ?", folderPath, fileName).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Unscoped().Where("id IN ?", ids).Delete(&model.MediaItem{}).Error; err != nil {
			return err
		}
		return tx.Where("item_id IN ?", ids).Delete(&model.MediaAnnotation{}).Error
	})
	if err != nil {
		return 0, err
	}
	return int64(len(ids)), nil
}

// ClearMediaItems 硬删除指定类型的所有媒体条目（真正从数据库删除），并清理对应批注
func ClearMediaItems(mediaType model.MediaType) error {
	return db.Transaction(func(tx *gorm.DB) error {
		ids := []uint{}
		if err := tx.Unscoped().Model(&model.MediaItem{}).
			Where("media_type = ?", mediaType).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if err := tx.Unscoped().Where("media_type = ?", mediaType).
			Delete(&model.MediaItem{}).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		return tx.Where("item_id IN ?", ids).Delete(&model.MediaAnnotation{}).Error
	})
}

// ClearMediaItemsByScanPath 硬删除指定扫描路径的所有媒体条目，并清理对应批注
func ClearMediaItemsByScanPath(scanPathID uint) error {
	return db.Transaction(func(tx *gorm.DB) error {
		ids := []uint{}
		if err := tx.Unscoped().Model(&model.MediaItem{}).
			Where("scan_path_id = ?", scanPathID).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if err := tx.Unscoped().Where("scan_path_id = ?", scanPathID).
			Delete(&model.MediaItem{}).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		return tx.Where("item_id IN ?", ids).Delete(&model.MediaAnnotation{}).Error
	})
}

// ClearMediaScrapedData 清空指定类型的所有刮削数据（保留扫描出的文件记录本身）
// 仅清空刮削结果相关字段，不删除条目，便于重新刮削。
// mediaType 为空时表示对所有类型生效。
func ClearMediaScrapedData(mediaType model.MediaType) (int64, error) {
	tx := db.Unscoped().Model(&model.MediaItem{})
	if mediaType != "" {
		tx = tx.Where("media_type = ?", mediaType)
	}
	updates := map[string]interface{}{
		"scraped_name":      "",
		"description":       "",
		"cover":             "",
		"release_date":      "",
		"rating":            0,
		"genre":             "",
		"authors":           "",
		"plot":              "",
		"reviews":           "",
		"external_id":       "",
		"original_language": "",
		"origin_countries":  "",
		"spoken_languages":  "",
		"album_artist":      "",
		"publisher":         "",
		"isbn":              "",
		"lyrics":            "",
		"scraped_at":        nil,
	}
	result := tx.Updates(updates)
	return result.RowsAffected, result.Error
}

// ListAllValidMediaItemsForCheck 列出指定类型下所有未删除的媒体条目（仅取必要字段，用于失效检查）
// mediaType 为空时返回所有类型条目。
func ListAllValidMediaItemsForCheck(mediaType model.MediaType) ([]model.MediaItem, error) {
	var items []model.MediaItem
	tx := db.Model(&model.MediaItem{}).
		Select("id, media_type, scan_path_id, file_name, folder_path, is_folder")
	if mediaType != "" {
		tx = tx.Where("media_type = ?", mediaType)
	}
	err := tx.Find(&items).Error
	return items, err
}

// DeleteMediaItemsByIDs 按ID列表硬删除媒体条目，并清理对应批注
func DeleteMediaItemsByIDs(ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Unscoped().Where("id IN ?", ids).Delete(&model.MediaItem{}).Error; err != nil {
			return err
		}
		return tx.Where("item_id IN ?", ids).Delete(&model.MediaAnnotation{}).Error
	})
}

func mediaAggregatePathQuery(tx *gorm.DB, prefix string) *gorm.DB {
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" {
		return tx
	}
	return tx.Where("(folder_path = ? OR folder_path LIKE ? ESCAPE '\\' OR (folder_path = ? AND file_name = ?))",
		prefix, escapeLike(prefix)+"/%", path.Dir(prefix), path.Base(prefix))
}

func forEachAccessibleMedia(tx *gorm.DB, canAccess func(*model.MediaItem) bool, visit func(*model.MediaItem)) error {
	var items []model.MediaItem
	return tx.FindInBatches(&items, 256, func(_ *gorm.DB, _ int) error {
		for i := range items {
			if canAccess(&items[i]) {
				visit(&items[i])
			}
		}
		return nil
	}).Error
}

func mediaAggregatePage(total, page, pageSize int) (int, int) {
	if pageSize <= 0 {
		pageSize = 20
	}
	if page <= 0 {
		page = 1
	}
	if total == 0 || page > (total-1)/pageSize+1 {
		return total, total
	}
	start, end := (page-1)*pageSize, total
	if pageSize < total-start {
		end = start + pageSize
	}
	return start, end
}

func listAccessibleAlbums(tx *gorm.DB, q MediaItemQuery) ([]AlbumInfo, int64, error) {
	groups := make(map[[2]string]*AlbumInfo)
	err := forEachAccessibleMedia(tx, q.CanAccess, func(item *model.MediaItem) {
		key := [2]string{item.AlbumName, item.AlbumArtist}
		album := groups[key]
		if album == nil {
			album = &AlbumInfo{AlbumName: item.AlbumName, AlbumArtist: item.AlbumArtist}
			groups[key] = album
		}
		album.TrackCount++
		if item.Cover > album.Cover {
			album.Cover = item.Cover
		}
		if item.ReleaseDate > album.ReleaseDate {
			album.ReleaseDate = item.ReleaseDate
		}
		if item.ScanPathID > album.ScanPathID {
			album.ScanPathID = item.ScanPathID
		}
	})
	if err != nil {
		return nil, 0, err
	}
	albums := make([]AlbumInfo, 0, len(groups))
	for _, album := range groups {
		albums = append(albums, *album)
	}
	sort.Slice(albums, func(i, j int) bool {
		if albums[i].AlbumName == albums[j].AlbumName {
			return albums[i].AlbumArtist < albums[j].AlbumArtist
		}
		return albums[i].AlbumName < albums[j].AlbumName
	})
	start, end := mediaAggregatePage(len(albums), q.Page, q.PageSize)
	return albums[start:end], int64(len(albums)), nil
}

func listAccessibleArtists(tx *gorm.DB, q MediaItemQuery) ([]ArtistInfo, int64, error) {
	type artistAggregate struct {
		info   ArtistInfo
		albums map[string]struct{}
	}
	groups := make(map[string]*artistAggregate)
	err := forEachAccessibleMedia(tx, q.CanAccess, func(item *model.MediaItem) {
		artist := groups[item.AlbumArtist]
		if artist == nil {
			artist = &artistAggregate{info: ArtistInfo{Artist: item.AlbumArtist}, albums: make(map[string]struct{})}
			groups[item.AlbumArtist] = artist
		}
		artist.info.TrackCount++
		artist.albums[item.AlbumName] = struct{}{}
		if item.Cover > artist.info.Cover {
			artist.info.Cover = item.Cover
		}
		if item.ScanPathID > artist.info.ScanPathID {
			artist.info.ScanPathID = item.ScanPathID
		}
	})
	if err != nil {
		return nil, 0, err
	}
	artists := make([]ArtistInfo, 0, len(groups))
	for _, artist := range groups {
		artist.info.AlbumCount = len(artist.albums)
		artists = append(artists, artist.info)
	}
	sort.Slice(artists, func(i, j int) bool { return artists[i].Artist < artists[j].Artist })
	start, end := mediaAggregatePage(len(artists), q.Page, q.PageSize)
	return artists[start:end], int64(len(artists)), nil
}

// ListAlbums 列出所有专辑（音乐专用）
func ListAlbums(q MediaItemQuery) ([]AlbumInfo, int64, error) {
	type albumRow struct {
		AlbumName   string
		AlbumArtist string
		Cover       string
		ReleaseDate string
		TrackCount  int
		ScanPathID  uint
	}

	// 构建基础查询
	baseQuery := db.Model(&model.MediaItem{}).
		Where("media_type = ?", model.MediaTypeMusic)
	if q.Hidden != nil {
		baseQuery = baseQuery.Where("hidden = ?", *q.Hidden)
	}
	if q.ScanPathID > 0 {
		baseQuery = baseQuery.Where("scan_path_id = ?", q.ScanPathID)
	}
	baseQuery = mediaAggregatePathQuery(baseQuery, q.PathPrefix)
	if q.ArtistSet || q.Artist != "" {
		if q.Artist == "" {
			baseQuery = baseQuery.Where("album_artist = '' OR album_artist IS NULL")
		} else {
			baseQuery = baseQuery.Where("album_artist = ?", q.Artist)
		}
	}
	if q.Keyword != "" {
		like := "%" + q.Keyword + "%"
		baseQuery = baseQuery.Where("album_name LIKE ? OR album_artist LIKE ? OR scraped_name LIKE ?", like, like, like)
	}
	if q.CanAccess != nil {
		return listAccessibleAlbums(baseQuery, q)
	}

	// 统计分组数（用子查询）
	var total int64
	if err := db.Table("(?) as sub", baseQuery.
		Select("album_name, album_artist").
		Group("album_name, album_artist")).
		Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if q.PageSize <= 0 {
		q.PageSize = 20
	}
	if q.Page <= 0 {
		q.Page = 1
	}

	tx := baseQuery.
		Select("album_name, album_artist, MAX(cover) as cover, MAX(release_date) as release_date, COUNT(*) as track_count, MAX(scan_path_id) as scan_path_id").
		Group("album_name, album_artist").
		// 固定排序：分组 + 分页时没有 ORDER BY 会导致翻页结果不稳定（同一张专辑重复/漏出）
		Order("album_name asc, album_artist asc").
		Offset((q.Page - 1) * q.PageSize).Limit(q.PageSize)

	var rows []albumRow
	if err := tx.Scan(&rows).Error; err != nil {
		return nil, 0, err
	}

	albums := make([]AlbumInfo, len(rows))
	for i, r := range rows {
		albums[i] = AlbumInfo{
			AlbumName:   r.AlbumName,
			AlbumArtist: r.AlbumArtist,
			Cover:       r.Cover,
			ReleaseDate: r.ReleaseDate,
			TrackCount:  r.TrackCount,
			ScanPathID:  r.ScanPathID,
		}
	}
	return albums, total, nil
}

// AlbumInfo 专辑信息
type AlbumInfo struct {
	AlbumName   string `json:"album_name"`
	AlbumArtist string `json:"album_artist"`
	Cover       string `json:"cover"`
	ReleaseDate string `json:"release_date"`
	TrackCount  int    `json:"track_count"`
	ScanPathID  uint   `json:"scan_path_id"`
}

// ArtistInfo 艺术家聚合信息
type ArtistInfo struct {
	Artist     string `json:"artist"`
	AlbumCount int    `json:"album_count"`
	TrackCount int    `json:"track_count"`
	Cover      string `json:"cover"`
	ScanPathID uint   `json:"scan_path_id"`
}

// ListArtists 按专辑艺术家聚合（音乐专用），列表按艺术家名排序，分页稳定
func ListArtists(q MediaItemQuery) ([]ArtistInfo, int64, error) {
	type artistRow struct {
		Artist     string
		AlbumCount int
		TrackCount int
		Cover      string
		ScanPathID uint
	}

	baseQuery := db.Model(&model.MediaItem{}).
		Where("media_type = ?", model.MediaTypeMusic)
	if q.Hidden != nil {
		baseQuery = baseQuery.Where("hidden = ?", *q.Hidden)
	}
	if q.ScanPathID > 0 {
		baseQuery = baseQuery.Where("scan_path_id = ?", q.ScanPathID)
	}
	baseQuery = mediaAggregatePathQuery(baseQuery, q.PathPrefix)
	if q.Keyword != "" {
		baseQuery = baseQuery.Where("album_artist LIKE ?", "%"+q.Keyword+"%")
	}
	if q.CanAccess != nil {
		return listAccessibleArtists(baseQuery, q)
	}

	var total int64
	if err := db.Table("(?) as sub", baseQuery.
		Select("album_artist").
		Group("album_artist")).
		Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if q.PageSize <= 0 {
		q.PageSize = 20
	}
	if q.Page <= 0 {
		q.Page = 1
	}

	tx := baseQuery.
		Select("album_artist AS artist, COUNT(DISTINCT album_name) AS album_count, COUNT(*) AS track_count, MAX(cover) AS cover, MAX(scan_path_id) AS scan_path_id").
		Group("album_artist").
		Order("album_artist asc").
		Offset((q.Page - 1) * q.PageSize).Limit(q.PageSize)

	var rows []artistRow
	if err := tx.Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]ArtistInfo, len(rows))
	for i, r := range rows {
		out[i] = ArtistInfo{
			Artist:     r.Artist,
			AlbumCount: r.AlbumCount,
			TrackCount: r.TrackCount,
			Cover:      r.Cover,
			ScanPathID: r.ScanPathID,
		}
	}
	return out, total, nil
}

// ListMediaItemsByAlbum 列出某个专辑下的真实条目（不展开合并文件夹的 episodes）。
// 后台按专辑管理需要「可编辑的真实记录」：GetAlbumTracks 展开出来的虚拟曲目没有 id，
// 改一份等于没改。
func ListMediaItemsByAlbum(albumName, albumArtist string, scanPathID uint) ([]model.MediaItem, error) {
	tx := db.Model(&model.MediaItem{}).Where("media_type = ?", model.MediaTypeMusic)
	if albumName == "" {
		tx = tx.Where("(album_name = '' OR album_name IS NULL)")
	} else {
		tx = tx.Where("album_name = ?", albumName)
	}
	if albumArtist == "" {
		tx = tx.Where("(album_artist = '' OR album_artist IS NULL)")
	} else {
		tx = tx.Where("album_artist = ?", albumArtist)
	}
	if scanPathID > 0 {
		tx = tx.Where("scan_path_id = ?", scanPathID)
	}
	var items []model.MediaItem
	if err := tx.Order("track_number asc, file_name asc").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// GetAlbumTracks 获取专辑曲目列表
// 支持两种模式：
//  1. 普通模式（is_folder=false）：直接返回独立文件记录
//  2. 合并文件夹模式（is_folder=true）：把 episodes 展开成虚拟 MediaItem 列表
//     展开后每条记录的 folder_path = 原folder_path/file_name（文件夹实际路径），file_name = episode.FileName
func GetAlbumTracks(albumName, albumArtist string) ([]model.MediaItem, error) {
	var items []model.MediaItem
	tx := db.Where("media_type = ?", model.MediaTypeMusic)
	if albumName != "" {
		tx = tx.Where("album_name = ?", albumName)
	} else {
		tx = tx.Where("(album_name = '' OR album_name IS NULL)")
	}
	if albumArtist != "" {
		tx = tx.Where("album_artist = ?", albumArtist)
	}
	err := tx.Order("track_number asc").Find(&items).Error
	if err != nil {
		return nil, err
	}

	// 展开合并文件夹条目的 episodes
	var result []model.MediaItem
	for _, item := range items {
		if !item.IsFolder || item.Episodes == "" {
			result = append(result, item)
			continue
		}
		// 解析 episodes
		type EpisodeInfo struct {
			FileName string `json:"file_name"`
			Index    int    `json:"index"`
			Title    string `json:"title"`
		}
		var eps []EpisodeInfo
		if err := json.Unmarshal([]byte(item.Episodes), &eps); err != nil || len(eps) == 0 {
			// 解析失败则跳过该条目（不返回文件夹本身，避免播放路径错误）
			continue
		}
		// 文件夹实际路径 = folder_path + "/" + file_name
		actualDir := strings.TrimRight(item.FolderPath, "/") + "/" + item.FileName
		for _, ep := range eps {
			track := item // 复制基础信息（封面、专辑名、艺术家等）
			track.ID = 0
			track.IsFolder = false
			track.FolderPath = actualDir
			track.FileName = ep.FileName
			track.TrackNumber = ep.Index
			track.ScrapedName = ep.Title
			track.Episodes = ""
			result = append(result, track)
		}
	}
	return result, nil
}

// ListFolderPaths 列出指定媒体类型下的所有文件夹路径（目录浏览模式）
func ListFolderPaths(mediaType model.MediaType) ([]string, error) {
	var paths []string
	err := db.Model(&model.MediaItem{}).
		Where("media_type = ?", mediaType).
		Distinct("folder_path").
		Pluck("folder_path", &paths).Error
	return paths, err
}

// GetUnscrappedItems 获取未刮削或刮削不完整的媒体条目
// 只要 scraped_at 为空，或 cover/scraped_name/plot 任一为空，就需要重新刮削
// limit <= 0 表示不限制数量，返回所有未刮削条目
func GetUnscrappedItems(mediaType model.MediaType, limit int) ([]model.MediaItem, error) {
	var items []model.MediaItem
	tx := db.Where(
		"media_type = ? AND (scraped_at IS NULL OR cover = '' OR cover IS NULL OR scraped_name = '' OR scraped_name IS NULL OR plot = '' OR plot IS NULL)",
		mediaType,
	)
	if limit > 0 {
		tx = tx.Limit(limit)
	}
	err := tx.Find(&items).Error
	return items, err
}

// ==================== 导入/导出 ====================

// ListAllMediaItems 列出指定媒体类型下的所有条目（不分页，用于导出）
// mediaType 为空时返回全部类型的所有条目
func ListAllMediaItems(mediaType model.MediaType) ([]model.MediaItem, error) {
	var items []model.MediaItem
	tx := db.Model(&model.MediaItem{})
	if mediaType != "" {
		tx = tx.Where("media_type = ?", mediaType)
	}
	err := tx.Order("id asc").Find(&items).Error
	return items, err
}

// ListEmbyViewCountItems projects only the fields used for access checks,
// library classification and title grouping.
func ListEmbyViewCountItems(types []model.MediaType) ([]model.MediaItem, error) {
	var items []model.MediaItem
	if len(types) == 0 {
		return items, nil
	}
	err := db.Select("id, media_type, scan_path_id, folder_path, file_name, album_name, album_artist, authors, scraped_name, is_folder, video_type, genre, external_id").
		Where("media_type IN ?", types).Where("hidden = ? OR hidden IS NULL", false).Find(&items).Error
	return items, err
}

// ListMediaItemsByScanPath 列出指定扫描路径下的所有条目（不分页，用于导出）
func ListMediaItemsByScanPath(scanPathID uint) ([]model.MediaItem, error) {
	var items []model.MediaItem
	err := db.Where("scan_path_id = ?", scanPathID).Order("id asc").Find(&items).Error
	return items, err
}

// ListAllMediaScanPaths 列出所有扫描路径（不区分类型，用于全量导出）
func ListAllMediaScanPaths() ([]model.MediaScanPath, error) {
	var paths []model.MediaScanPath
	err := db.Order("id asc").Find(&paths).Error
	return paths, err
}

// ImportMediaItems 批量导入媒体条目
// 策略：按 (folder_path, file_name, album_name) 唯一键 upsert：
//   - 已存在则覆盖刮削字段（导入是用户主动行为，覆盖优先于保留）
//   - 不存在则新建
//
// 注意：导入数据中的 ID/CreatedAt/UpdatedAt 会被忽略，由数据库重新分配，
// 避免和现有记录的主键冲突。
func ImportMediaItems(items []model.MediaItem, scanPathIDOverride *uint) (created, updated int, err error) {
	for i := range items {
		it := items[i]
		// 清空主键和时间戳，让数据库重新生成
		it.ID = 0
		it.CreatedAt = time.Time{}
		it.UpdatedAt = time.Time{}
		it.DeletedAt = gorm.DeletedAt{}
		// 如果指定了覆盖的 scan_path_id（按扫描路径导入场景），则强制覆盖
		if scanPathIDOverride != nil {
			it.ScanPathID = *scanPathIDOverride
		}

		var existing model.MediaItem
		result := db.Unscoped().Where(
			"folder_path = ? AND file_name = ? AND album_name = ?",
			it.FolderPath, it.FileName, it.AlbumName,
		).First(&existing)
		if result.Error == gorm.ErrRecordNotFound {
			if e := db.Create(&it).Error; e != nil {
				return created, updated, e
			}
			created++
			continue
		}
		if result.Error != nil {
			return created, updated, result.Error
		}
		// 覆盖更新
		it.ID = existing.ID
		it.CreatedAt = existing.CreatedAt
		it.DeletedAt = gorm.DeletedAt{}
		if e := db.Unscoped().Save(&it).Error; e != nil {
			return created, updated, e
		}
		updated++
	}
	return created, updated, nil
}

// ImportMediaScanPaths 批量导入扫描路径
// 策略：按 (media_type, path) 唯一对去重：
//   - 已存在则更新名称/标签等可编辑字段
//   - 不存在则新建并返回新ID
//
// 返回值 idMap：导入数据中的原始ID -> 数据库实际ID 的映射，
// 供随后的 MediaItem 导入用于把 scan_path_id 重新指向新ID。
func ImportMediaScanPaths(paths []model.MediaScanPath) (idMap map[uint]uint, created, updated int, err error) {
	idMap = make(map[uint]uint, len(paths))
	for i := range paths {
		p := paths[i]
		originalID := p.ID
		p.ID = 0
		p.CreatedAt = time.Time{}
		p.UpdatedAt = time.Time{}
		p.DeletedAt = gorm.DeletedAt{}

		var existing model.MediaScanPath
		result := db.Where("media_type = ? AND path = ?", p.MediaType, p.Path).First(&existing)
		if result.Error == gorm.ErrRecordNotFound {
			if e := db.Create(&p).Error; e != nil {
				return idMap, created, updated, e
			}
			idMap[originalID] = p.ID
			created++
			continue
		}
		if result.Error != nil {
			return idMap, created, updated, result.Error
		}
		// 已存在：更新可编辑字段
		existing.Name = p.Name
		existing.PathMerge = p.PathMerge
		existing.MergeDepth = p.MergeDepth
		existing.TypeTag = p.TypeTag
		existing.ContentTags = p.ContentTags
		existing.LibraryName = p.LibraryName
		existing.LibraryType = p.LibraryType
		existing.LibrarySort = p.LibrarySort
		existing.LibraryCover = p.LibraryCover
		existing.EnableScrape = p.EnableScrape
		if e := db.Save(&existing).Error; e != nil {
			return idMap, created, updated, e
		}
		idMap[originalID] = existing.ID
		updated++
	}
	return idMap, created, updated, nil
}
