package handles

import (
	"fmt"
	"sort"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

// ==================== 多版本（电影）分组 / 画质排序 ====================
//
// 同一媒体库内，具有相同 TMDB ExternalID（tmdb:<id>）的电影条目视为同一标题的
// 多个版本（例如 2160p DV + 1080p SDR 兜底）。列表、计数、搜索/首页只展示
// 可播版本中画质最高的代表版本（ISO 原盘镜像排在所有可播版本之后）；详情与
// PlaybackInfo 返回全部版本并按此顺序排列，客户端默认播放第一个，也可以
// 通过 MediaSourceId 选择其他版本。
//
// 只按 TMDB ExternalID 合并，不按标题/年份猜测合并，避免同名影片被误合并。
// ExternalID 为空或非 tmdb:<数字> 形式的条目各自独立，绝不会被合并。
// 剧集与单集暂不做多版本合并（单集跨多个 MediaItem、季/集号与进度记录耦合，
// 风险较高），保持既有行为。

// embyTMDBExternalKey 归一化 TMDB ExternalID；不符合 tmdb:<数字> 时返回空串。
func embyTMDBExternalKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !strings.HasPrefix(s, "tmdb:") {
		return ""
	}
	id := strings.TrimSpace(strings.TrimPrefix(s, "tmdb:"))
	if id == "" {
		return ""
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return ""
		}
	}
	id = strings.TrimLeft(id, "0")
	if id == "" {
		return ""
	}
	return "tmdb:" + id
}

// embyMovieVersionKey 返回电影的多版本分组键。不同媒体库互相隔离。
func embyMovieVersionKey(it *model.MediaItem, lib string) string {
	if it == nil {
		return ""
	}
	if ext := embyTMDBExternalKey(it.ExternalID); ext != "" {
		return ext + "@" + lib
	}
	return fmt.Sprintf("item:%d", it.ID)
}

// embyQualityScore 是版本画质排序依据：可播格式优先（ISO/BDMV 原盘镜像
// 在 Moonfin/Yamby 等客户端无法通过 HTTP 直链播放，只能作存档版本排在
// 可播版本之后），其次分辨率（高 → 宽）、HDR/DV，再按码率、文件大小兜底。
type embyQualityScore struct {
	Playable int // 1=可直接播放的容器，0=ISO 等原盘镜像
	Height   int
	Width    int
	HDR      int // 0=SDR, 1=HDR, 2=DV
	Bitrate  int
	Size     int64
}

// embyIsDiscImage 判断文件名是否为原盘镜像（ISO/IMG 等），这类容器无法
// 通过 HTTP 直链在常见 Emby/Jellyfin 客户端播放。
func embyIsDiscImage(fileName string) bool {
	name := strings.ToLower(strings.TrimSpace(fileName))
	for _, ext := range []string{".iso", ".img", ".nrg", ".mdf"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

// compare 返回 a 相对 b 的画质高低：>0 表示 a 更好，<0 表示 a 更差。
func (a embyQualityScore) compare(b embyQualityScore) int {
	if a.Playable != b.Playable {
		return a.Playable - b.Playable
	}
	if a.Height != b.Height {
		return a.Height - b.Height
	}
	if a.Width != b.Width {
		return a.Width - b.Width
	}
	if a.HDR != b.HDR {
		return a.HDR - b.HDR
	}
	if a.Bitrate != b.Bitrate {
		return a.Bitrate - b.Bitrate
	}
	switch {
	case a.Size > b.Size:
		return 1
	case a.Size < b.Size:
		return -1
	}
	return 0
}

type embyMovieFile struct {
	name      string
	mediaInfo string
	size      int64
	episode   *model.EpisodeInfo
}

// 文件夹型电影以首集为正片，未探测时回落到条目级 media_info。
func embyMovieVersionDetails(it *model.MediaItem) embyMovieFile {
	if it == nil {
		return embyMovieFile{}
	}
	file := embyMovieFile{name: it.FileName, mediaInfo: it.MediaInfo, size: it.FileSize}
	if eps := parseEpisodeList(it); len(eps) > 0 && eps[0].FileName != "" {
		file.episode = &eps[0]
		file.name = file.episode.FileName
		file.mediaInfo = episodeMediaInfo(it, file.episode)
	}
	return file
}

func (file embyMovieFile) path(it *model.MediaItem) string {
	if file.episode != nil {
		return embyEpisodePath(it, file.episode)
	}
	return MediaItemFilePath(it)
}

// embyResolutionFromName 从文件名里的常见分辨率标记推断宽高（仅在 media_info
// 缺少视频尺寸时兜底）。
func embyResolutionFromName(fileName string) (width, height int) {
	for _, tok := range qualityTokenRe.FindAllString(strings.ToLower(fileName), -1) {
		w, h := 0, 0
		switch tok {
		case "8k", "4320p":
			w, h = 7680, 4320
		case "4k", "2160p", "uhd":
			w, h = 3840, 2160
		case "1440p", "2k":
			w, h = 2560, 1440
		case "1080p", "fhd":
			w, h = 1920, 1080
		case "720p", "hd":
			w, h = 1280, 720
		case "576p":
			w, h = 1024, 576
		case "480p":
			w, h = 854, 480
		}
		if h > height {
			width, height = w, h
		}
	}
	return width, height
}

// embyVersionQuality 依据 media_info（缺失时文件名兜底）计算版本画质分。
// HDR/DV 判定复用 deriveQualityTags，保证与标签推导一致。
func embyVersionQuality(mediaInfo, fileName string, fileSize int64) embyQualityScore {
	var score embyQualityScore
	if !embyIsDiscImage(fileName) {
		score.Playable = 1
	}
	var fallbackVideoBitrate int
	if info, ok := parseEmbyMediaInfo(mediaInfo); ok {
		score.Bitrate = info.Bitrate
		score.Size = info.Size
		for _, st := range info.Streams {
			if !strings.EqualFold(strings.TrimSpace(st.Type), "video") {
				continue
			}
			if st.Bitrate > 0 && fallbackVideoBitrate == 0 {
				fallbackVideoBitrate = st.Bitrate
			}
			if st.Height > score.Height || (st.Height == score.Height && st.Width > score.Width) {
				score.Height = st.Height
				score.Width = st.Width
			}
		}
	}
	if score.Bitrate == 0 {
		score.Bitrate = fallbackVideoBitrate
	}
	if score.Height == 0 {
		if w, h := embyResolutionFromName(fileName); h > 0 {
			score.Width, score.Height = w, h
		}
	}
	for _, tag := range deriveQualityTags(mediaInfo, fileName) {
		switch tag {
		case embyTagDV:
			score.HDR = 2
		case embyTagHDR:
			if score.HDR < 1 {
				score.HDR = 1
			}
		}
	}
	if score.Size <= 0 {
		score.Size = fileSize
	}
	return score
}

func embyResolutionLabel(width, height int) string {
	switch {
	case width >= 7000 || height >= 4000:
		return "4320p"
	case width >= 3500 || height >= 2000:
		return "2160p"
	case width >= 2400 || height >= 1400:
		return "1440p"
	case width >= 1800 || height >= 1000:
		return "1080p"
	case width >= 1200 || height >= 700:
		return "720p"
	case width >= 1000 || height >= 540:
		return "576p"
	case width > 0 || height > 0:
		if height > 0 {
			return fmt.Sprintf("%dp", height)
		}
		return fmt.Sprintf("%dp", width)
	default:
		return ""
	}
}

// embyVersionLabel 生成版本展示名，如 "2160p DV" / "2160p HDR" / "1080p"。
func embyVersionLabel(mediaInfo, fileName string) string {
	score := embyVersionQuality(mediaInfo, fileName, 0)
	var parts []string
	if res := embyResolutionLabel(score.Width, score.Height); res != "" {
		parts = append(parts, res)
	}
	switch score.HDR {
	case 2:
		parts = append(parts, "DV")
	case 1:
		parts = append(parts, "HDR")
	}
	if embyIsDiscImage(fileName) {
		parts = append(parts, "ISO原盘")
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " ")
}

type embyMovieVersion struct {
	Item      *model.MediaItem
	MediaInfo string
	FileName  string
	Size      int64
	Score     embyQualityScore
}

func newEmbyMovieVersion(it *model.MediaItem) *embyMovieVersion {
	file := embyMovieVersionDetails(it)
	return &embyMovieVersion{
		Item:      it,
		MediaInfo: file.mediaInfo,
		FileName:  file.name,
		Size:      file.size,
		Score:     embyVersionQuality(file.mediaInfo, file.name, file.size),
	}
}

type embyMovieGroup struct {
	Key            string
	Versions       []*embyMovieVersion // 按画质降序；Versions[0] 为代表版本
	Representative *model.MediaItem
}

// movieGroups 按媒体库 + TMDB ExternalID 汇总电影多版本组。
// 返回的组顺序按首次出现顺序；组内版本按画质降序、同分按条目 ID 升序，保证稳定。
// 结果在 embyLibrary 实例内缓存（实例按请求加载，不会跨请求共享）。
func (l *embyLibrary) movieGroups() []*embyMovieGroup {
	if l == nil {
		return nil
	}
	if l.movieGroupCache != nil {
		return l.movieGroupCache
	}
	groups := map[string]*embyMovieGroup{}
	var order []string
	for i := range l.videos {
		it := &l.videos[i]
		if isEmbySeriesItem(it) {
			continue
		}
		key := embyMovieVersionKey(it, l.libraryOf(it))
		g, ok := groups[key]
		if !ok {
			g = &embyMovieGroup{Key: key}
			groups[key] = g
			order = append(order, key)
		}
		g.Versions = append(g.Versions, newEmbyMovieVersion(it))
	}
	out := make([]*embyMovieGroup, 0, len(order))
	for _, key := range order {
		g := groups[key]
		sort.SliceStable(g.Versions, func(i, j int) bool {
			cmp := g.Versions[i].Score.compare(g.Versions[j].Score)
			if cmp != 0 {
				return cmp > 0
			}
			return g.Versions[i].Item.ID < g.Versions[j].Item.ID
		})
		g.Representative = g.Versions[0].Item
		out = append(out, g)
	}
	l.movieGroupCache = out
	l.movieGroupByItem = make(map[uint]*embyMovieGroup, len(l.videos))
	for _, g := range out {
		for _, v := range g.Versions {
			l.movieGroupByItem[v.Item.ID] = g
		}
	}
	return out
}

// movieGroupForItem 返回包含指定条目的多版本组。
func (l *embyLibrary) movieGroupForItem(itemID uint) *embyMovieGroup {
	if l == nil {
		return nil
	}
	l.movieGroups()
	return l.movieGroupByItem[itemID]
}

// movieGroupRepresentativeItemID 把任一版本条目映射到所属多版本组的代表条目。
// 单版本条目原样返回，保证进度/已播放等用户状态统一挂在代表条目上。
func (l *embyLibrary) movieGroupRepresentativeItemID(itemID uint) uint {
	if g := l.movieGroupForItem(itemID); g != nil && g.Representative != nil {
		return g.Representative.ID
	}
	return itemID
}

type embyPlayVersion struct {
	Item     *model.MediaItem
	Target   *embyPlayTarget
	SourceID string
	Label    string
	Score    embyQualityScore
}

// moviePlayVersions 返回某电影（任一版本条目）的全部可播放版本，按画质降序。
// 每个版本的 MediaSourceId 使用该条目对外的稳定数字 ID（embyNumericID("mv-<id>")），
// 单版本条目在构造媒体源时仍沿用请求 ID，保持对外 ID 与行为不变。
func (l *embyLibrary) moviePlayVersions(itemID uint) []*embyPlayVersion {
	g := l.movieGroupForItem(itemID)
	if g == nil {
		return nil
	}
	out := make([]*embyPlayVersion, 0, len(g.Versions))
	for _, v := range g.Versions {
		internalID := fmt.Sprintf("mv-%d", v.Item.ID)
		sourceID := l.guid(internalID)
		target := playTargetForMovieItem(v.Item, g.Representative.ID)
		if target == nil || target.RawPath == "" || !CanUserAccessPath(l.user, target.RawPath) {
			continue
		}
		label := embyVersionLabel(v.MediaInfo, v.FileName)
		if label == "" {
			label = target.Name
		}
		out = append(out, &embyPlayVersion{
			Item:     v.Item,
			Target:   target,
			SourceID: sourceID,
			Label:    label,
			Score:    v.Score,
		})
	}
	return out
}

// embyVersionMatchesMediaSourceID 判断客户端传入的 MediaSourceId 是否指向该版本。
// 同时兼容内部 ID（mv-N）以及对外数字/GUID 别名。
func (l *embyLibrary) embyVersionMatchesMediaSourceID(v *embyPlayVersion, requested string) bool {
	req := strings.TrimSpace(requested)
	if req == "" || v == nil {
		return false
	}
	candidates := []string{v.SourceID}
	if v.Item != nil {
		internalID := fmt.Sprintf("mv-%d", v.Item.ID)
		candidates = append(candidates, internalID, embyNumericID(internalID), embyGUID(internalID))
	}
	orig := l.origID(req)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if strings.EqualFold(req, c) || strings.EqualFold(orig, c) {
			return true
		}
	}
	return false
}

// orderEmbyPlayVersions 把客户端选中的版本移到首位，其余仍保持画质降序。
func orderEmbyPlayVersions(lib *embyLibrary, versions []*embyPlayVersion, requested string) []*embyPlayVersion {
	if len(versions) <= 1 || strings.TrimSpace(requested) == "" {
		return versions
	}
	idx := -1
	for i, v := range versions {
		if lib.embyVersionMatchesMediaSourceID(v, requested) {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return versions
	}
	out := make([]*embyPlayVersion, 0, len(versions))
	out = append(out, versions[idx])
	out = append(out, versions[:idx]...)
	out = append(out, versions[idx+1:]...)
	return out
}

type embyPlayback struct {
	versions      []*embyPlayVersion
	defaultTarget *embyPlayTarget
}

// 详情和 PlaybackInfo 共用同一次排序，预取目标始终对应首个媒体源。
func (lib *embyLibrary) resolvePlayback(id string, target *embyPlayTarget, requestedSourceID string) embyPlayback {
	playback := embyPlayback{defaultTarget: target}
	if lib != nil && target != nil && target.Episode == nil &&
		target.Item != nil && target.Item.MediaType != model.MediaTypeMusic &&
		strings.HasPrefix(lib.origID(id), "mv-") {
		versions := lib.moviePlayVersions(target.Item.ID)
		playback.versions = orderEmbyPlayVersions(lib, versions, requestedSourceID)
		if len(playback.versions) > 0 {
			playback.defaultTarget = playback.versions[0].Target
		}
	}
	return playback
}
