package handles

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
)

// ==================== 条目分发 ====================

// embyUserScoped 处理 /Users/{uid}/... 下的条目相关请求
func embyUserScoped(c *gin.Context, user *model.User, segs, lower []string, method string) {
	// 服务端首页分区（Emby 4.10+ 客户端）
	if len(lower) >= 3 && lower[2] == "homesections" {
		if method == "GET" && len(lower) == 3 {
			c.JSON(200, embyHomeSections())
		} else {
			c.Status(204)
		}
		return
	}
	// 首页分区条目：/Users/{uid}/Sections/{sectionId}/Items
	if len(lower) == 5 && lower[2] == "sections" && lower[4] == "items" {
		c.JSON(200, embySectionItems(user, lower[3]))
		return
	}
	// /users/{uid}/items...
	if len(lower) >= 3 && lower[2] == "items" {
		lib := loadEmbyLibrary(user)
		switch {
		case len(lower) == 3 && (method == "GET" || method == "POST"):
			// /Users/{uid}/Items?ParentId=...&Recursive=...&IncludeItemTypes=...
			// 必须按查询条件返回真实数据；Playlist/BoxSet 等无对应类型会被过滤为空
			embyItemList(c, lib, c.Query("ParentId"))
		case len(lower) == 4 && lower[3] == "root":
			c.JSON(200, lib.rootItem())
		case len(lower) == 4 && lower[3] == "latest":
			embyLatest(c, lib)
		case len(lower) == 4 && lower[3] == "resume":
			embyResume(c, lib)
		case len(lower) == 4 && method == "GET":
			// 单条目
			embyGetItem(c, lib, segs[3])
		case len(lower) == 5 && lower[4] == "children":
			embyChildren(c, lib, segs[3])
		case len(lower) == 5 && lower[4] == "playbackinfo":
			embyPlaybackInfo(c, lib, segs[3])
		case len(lower) == 5 && lower[4] == "userdata" && method == "POST":
			embyUpdateUserData(c, user, segs[3])
		case len(lower) == 4:
			embyItemList(c, lib, segs[3])
		case len(lower) == 5 && embyAuxItem(c, lower[4]):
		default:
			embyNotFound(c)
		}
		return
	}
	if len(lower) == 3 && embyAuxItem(c, lower[2]) {
		return
	}
	// /users/{uid}/settings：客户端保存/读取首页与播放设置
	if len(lower) == 3 && lower[2] == "settings" {
		if method == "GET" {
			c.JSON(200, gin.H{"HomeSections": []any{}})
		} else {
			c.Status(204)
		}
		return
	}
	// /users/{uid}/views 已在外部处理
	if len(lower) >= 3 && (lower[2] == "playeditems" || lower[2] == "favoriteitems" || lower[2] == "playingitems") {
		if len(lower) < 4 {
			embyNotFound(c)
			return
		}
		kind := lower[2]
		id := segs[3]
		action := ""
		if len(lower) == 5 {
			action = lower[4]
		}
		switch kind {
		case "playeditems":
			if method != "POST" && method != "DELETE" {
				embyNotFound(c)
				return
			}
			played := method == "POST" && action != "delete"
			embySetPlayed(c, user, id, played)
		case "favoriteitems":
			if method != "POST" && method != "DELETE" {
				embyNotFound(c)
				return
			}
			fav := method == "POST" && action != "delete"
			embySetFavorite(c, user, id, fav)
		case "playingitems":
			if method != "POST" && method != "DELETE" {
				embyNotFound(c)
				return
			}
			if len(lower) == 5 && lower[4] == "progress" {
				embySaveProgress(c, user, id, false)
				return
			}
			embySaveProgress(c, user, id, true)
		}
		return
	}
	embyNotFound(c)
}

// embyItemsScoped 处理 /Items/... 全局请求
func embyItemsScoped(c *gin.Context, user *model.User, segs, lower []string, method string) {
	lib := loadEmbyLibrary(user)
	switch {
	case len(lower) == 1 && (method == "GET" || method == "POST"):
		embyItemList(c, lib, c.Query("ParentId"))
	case len(lower) == 2 && lower[1] == "latest" && method == "GET":
		embyLatest(c, lib)
	case len(lower) == 2 && lower[1] == "resume" && method == "GET":
		embyResume(c, lib)
	case len(lower) == 2 && method == "GET":
		embyGetItem(c, lib, segs[1])
	case len(lower) == 3 && lower[2] == "children":
		embyChildren(c, lib, segs[1])
	case len(lower) == 3 && lower[2] == "playbackinfo":
		embyPlaybackInfo(c, lib, segs[1])
	case len(lower) == 3 && lower[2] == "refresh" && method == "POST":
		if !user.IsAdmin() {
			embyError(c, 403, "Forbidden", "Forbidden")
			return
		}
		embyRefreshItem(c, lib.origID(segs[1]))
	// 歌词：/Items/{id}/{mediaSourceId}/Subtitles/{index}/Stream.js
	case len(lower) >= 4 && lower[3] == "subtitles":
		embySubtitleStream(c, user, segs[1])
	case len(lower) >= 3 && lower[2] == "subtitles":
		embySubtitleStream(c, user, segs[1])
	case len(lower) == 3 && embyAuxItem(c, lower[2]):
	default:
		embyNotFound(c)
	}
}

func embyGetItem(c *gin.Context, lib *embyLibrary, id string) {
	item, ok := lib.resolveItem(id)
	if !ok {
		embyNotFound(c)
		return
	}
	// 可播放条目（电影/单集）在详情里带上媒体源：部分客户端（如 Yamby）
	// 只看 item.MediaSources 是否非空来决定是否显示播放按钮，
	// 不带的话详情页没有播放入口（PlaybackInfo 本身是正常的）。
	if target, ok := lib.playTarget(id); ok {
		playback := lib.resolvePlayback(id, target, embyPlaybackRequest(c).MediaSourceID)
		// 详情与 PlaybackInfo 必须一致：部分客户端（如网易爆米花/Filmly）
		// 在详情阶段就按 MediaSources/MediaStreams 判定字幕与直连，
		// 不等 PlaybackInfo。外挂字幕发现走仓库+目录缓存（30 分钟），
		// 无 media_info 时的推断轨道也由同一构造路径生成。
		sources := playback.sources(c, id, true)
		// 打开详情即后台预取默认版本直链（点进去通常会播放）
		embyPrefetchDefaultLink(c, playback.defaultTarget, embyPrefetchPriorityLow)
		item.MediaSources = sources
		item.MediaSourceCount = len(sources)
		if len(sources) > 0 {
			// 顶层 MediaStreams = 默认（首个）媒体源的轨道，与官方 Emby 一致
			item.MediaStreams = append([]embyMediaStream(nil), sources[0].MediaStreams...)
		}
	}
	c.JSON(200, item)
}

func (l *embyLibrary) resolveItem(id string) (*embyItem, bool) {
	id = l.origID(id)
	switch {
	case strings.HasPrefix(id, "mv-"):
		n, err := strconv.ParseUint(strings.TrimPrefix(id, "mv-"), 10, 64)
		if err != nil {
			return nil, false
		}
		if it, ok := l.videoByID[uint(n)]; ok {
			return l.movieItem(it), true
		}
		// 快照指纹节流窗口内新入库条目：单行查 DB 兜底，不等重建
		if it, err := db.GetMediaItemByID(uint(n)); err == nil && CanUserAccessItem(l.user, it) {
			return l.movieItem(it), true
		}
	case strings.HasPrefix(id, "so-"):
		if it, ok := l.songByID(id); ok {
			return l.songItem(it), true
		}
	case strings.HasPrefix(id, "sr-"):
		if s := l.seriesByKey(strings.TrimPrefix(id, "sr-")); s != nil {
			return l.seriesItem(s), true
		}
	case strings.HasPrefix(id, "sn-"):
		rest := strings.TrimPrefix(id, "sn-")
		idx := strings.LastIndex(rest, "-")
		if idx > 0 {
			key := rest[:idx]
			season, _ := strconv.Atoi(rest[idx+1:])
			if s := l.seriesByKey(key); s != nil {
				return l.seasonItem(s, season), true
			}
		}
	case strings.HasPrefix(id, "al-"):
		if al := l.albumByKey(strings.TrimPrefix(id, "al-")); al != nil {
			return l.albumItem(al), true
		}
	case strings.HasPrefix(id, "ep-"):
		if ep := l.findEpisode(id); ep != nil {
			return l.episodeItem(ep), true
		}
	case strings.HasPrefix(id, "ar-"):
		key := strings.TrimPrefix(id, "ar-")
		for i := range l.music {
			if artistKeyOf(&l.music[i]) != key {
				continue
			}
			name := albumArtistOf(&l.music[i])
			e := &embyItem{
				Name: name, SortName: name, ServerId: embyServerID(),
				Id: l.guid("ar-" + key), ParentId: l.guid("lib-music"),
				Type: "MusicArtist", IsFolder: true,
				ImageTags: map[string]string{}, UserData: &embyUserData{},
				LocationType: "FileSystem",
			}
			setEmbyItemImageTags(e, &l.music[i])
			setEmbyParentPrimaryImage(e, libraryCoverTag(embyLibMusic))
			return e, true
		}
	case strings.HasPrefix(id, "lib-") || id == "root":
		for _, v := range l.viewItems() {
			if strings.EqualFold(v.Id, l.guid(id)) {
				return v, true
			}
		}
		if id == "root" {
			return l.rootItem(), true
		}
	}
	return nil, false
}

// descendantsOf 递归展开 parentID 下的全部后代条目。
// 递归必须以 ParentId 为范围：此前直接返回全库条目，导致电影/剧集/音乐库互相串内容。
func (l *embyLibrary) descendantsOf(parentID string) []*embyItem {
	var out []*embyItem
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		if depth > 6 {
			return
		}
		for _, ch := range l.childrenOf(id) {
			out = append(out, ch)
			if ch.IsFolder {
				walk(ch.Id, depth+1)
			}
		}
	}
	walk(parentID, 0)
	return out
}

func embyItemList(c *gin.Context, lib *embyLibrary, parentID string) {
	if q := strings.TrimSpace(c.Query("ParentId")); q != "" {
		parentID = q
	}
	var items []*embyItem
	if embyBoolQuery(c, "Recursive") {
		if lib.origID(parentID) == "" || lib.origID(parentID) == "root" {
			items = lib.allItemsFor(embySplitCSV(c.Query("IncludeItemTypes")))
		} else {
			items = lib.descendantsOf(parentID)
		}
	} else {
		items = lib.childrenOf(parentID)
	}
	items = filterEmbyItems(items, c)
	sortEmbyItems(items, c.Query("SortBy"), c.Query("SortOrder"))
	total := len(items)
	start, limit := embyPaging(c)
	// 先分页再裁剪：只对本页 DTO 做 Fields 副本
	items = embyTrimFields(embyPaginate(items, start, limit), c.Query("Fields"))
	c.JSON(200, embyQueryResult{Items: items, TotalRecordCount: total, StartIndex: start})
}

func embyChildren(c *gin.Context, lib *embyLibrary, parentID string) {
	items := lib.childrenOf(parentID)
	items = filterEmbyItems(items, c)
	start, limit := embyPaging(c)
	total := len(items)
	c.JSON(200, embyQueryResult{Items: embyTrimFields(embyPaginate(items, start, limit), c.Query("Fields")), TotalRecordCount: total, StartIndex: start})
}

func embyLatest(c *gin.Context, lib *embyLibrary) {
	// 客户端按媒体库分别请求"最近添加"：带 ParentId 时只返回该库内容，避免电影/电视剧/音乐互相串
	if pid := lib.origID(c.Query("ParentId")); pid != "" && pid != "root" {
		if !lib.isVideoLibraryVisible(pid) && (pid != embyLibMusic || !lib.isMusicLibraryVisible()) {
			c.JSON(200, []*embyItem{})
			return
		}
		items := filterEmbyItems(lib.childrenOf(pid), c)
		sort.SliceStable(items, func(i, j int) bool { return items[i].DateCreated > items[j].DateCreated })
		_, limit := embyPaging(c)
		c.JSON(200, embyTrimFields(embyPaginate(items, 0, limit), c.Query("Fields")))
		return
	}
	var items []*embyItem
	if MediaTypeEnabled(model.MediaTypeVideo) {
		var movies []model.MediaItem
		for _, g := range lib.movieGroups() {
			if g.Representative != nil {
				movies = append(movies, *g.Representative)
			}
		}
		sort.Slice(movies, func(i, j int) bool { return movies[i].CreatedAt.After(movies[j].CreatedAt) })
		for i := range movies {
			items = append(items, lib.movieItem(&movies[i]))
			if len(items) >= 50 {
				break
			}
		}
	}
	if MediaTypeEnabled(model.MediaTypeMusic) {
		// 快照共享切片不可原地排序，复制后排
		music := make([]model.MediaItem, len(lib.music))
		copy(music, lib.music)
		sort.Slice(music, func(i, j int) bool { return music[i].CreatedAt.After(music[j].CreatedAt) })
		for i := range music {
			items = append(items, lib.songItem(&music[i]))
			if len(items) >= 100 {
				break
			}
		}
	}
	_, limit := embyPaging(c)
	c.JSON(200, embyTrimFields(embyPaginate(items, 0, limit), c.Query("Fields")))
}

func embyResume(c *gin.Context, lib *embyLibrary) {
	// Emby 官方 Resume 返回 QueryResult 对象，不是数组（Latest 才是数组）
	empty := gin.H{"Items": []*embyItem{}, "TotalRecordCount": 0, "StartIndex": 0}
	if lib.user == nil {
		c.JSON(200, empty)
		return
	}
	rows, err := db.ListMediaResume(lib.user.ID, 100)
	if err != nil {
		c.JSON(200, empty)
		return
	}
	var items []*embyItem
	for _, row := range rows {
		id := fmt.Sprintf("mv-%d", row.ItemID)
		if row.EpisodeIndex > 0 {
			id = lib.resumeEpisodeID(row.ItemID, row.EpisodeIndex)
		} else {
			// 多版本电影统一解析到代表条目，避免旧版本条目 ID 指向列表里不存在的条目
			id = fmt.Sprintf("mv-%d", lib.movieGroupRepresentativeItemID(row.ItemID))
		}
		if it, ok := lib.resolveItem(id); ok {
			if it.UserData == nil {
				it.UserData = &embyUserData{}
			}
			it.UserData.PlaybackPositionTicks = row.PositionTicks
			items = append(items, it)
		}
	}
	if items == nil {
		items = []*embyItem{}
	}
	c.JSON(200, embyQueryResult{Items: items, TotalRecordCount: len(items)})
}

func embyItemCounts(c *gin.Context, user *model.User) {
	lib := loadEmbyLibrary(user)
	movies, series, episodes, songs, albums := 0, 0, 0, 0, 0
	movies = len(lib.movieGroups())
	for range lib.seriesList() {
		series++
	}
	for _, s := range lib.seriesList() {
		episodes += len(lib.episodesOf(s.Key, 0))
	}
	songs = len(lib.music)
	albums = len(lib.albums())
	c.JSON(200, gin.H{
		"MovieCount": movies, "SeriesCount": series, "EpisodeCount": episodes,
		"SongCount": songs, "AlbumCount": albums,
		"ArtistCount": len(embyArtistKeys(lib)), "BookCount": 0, "TrailerCount": 0,
	})
}

// ==================== 剧集接口 ====================

func embyShows(c *gin.Context, user *model.User, segs, lower []string, method string) {
	lib := loadEmbyLibrary(user)
	// /Shows/NextUp 只有两段路径
	if len(lower) == 2 && lower[1] == "nextup" {
		embyNextUp(c, lib)
		return
	}
	// /Shows/{id} 返回剧集详情
	if len(lower) == 2 {
		if item, ok := lib.resolveItem(segs[1]); ok {
			c.JSON(200, item)
			return
		}
		embyNotFound(c)
		return
	}
	seriesID := lib.origID(segs[1])
	key := strings.TrimPrefix(seriesID, "sr-")
	s := lib.seriesByKey(key)
	if s == nil {
		embyNotFound(c)
		return
	}
	switch lower[2] {
	case "seasons":
		var items []*embyItem
		for _, season := range lib.seasonList(s) {
			items = append(items, lib.seasonItem(s, season))
		}
		c.JSON(200, embyQueryResult{Items: items, TotalRecordCount: len(items)})
	case "episodes":
		season := embyIntQuery(c, "Season")
		// 客户端也会传 SeasonId（GUID）按季过滤
		if sid := lib.origID(c.Query("SeasonId")); strings.HasPrefix(sid, "sn-") {
			if idx := strings.LastIndex(sid, "-"); idx > 0 {
				season, _ = strconv.Atoi(sid[idx+1:])
			}
		}
		var items []*embyItem
		for _, ep := range lib.episodesOf(key, season) {
			items = append(items, lib.episodeItem(ep))
		}
		embyAttachEpisodeSources(c, lib, items)
		// 剧集页打开即预取本季第一集（分享挂载含 lazy receive）：
		// 用户停留选集的几秒就是落盘窗口，点播放时取流不再同步等转存。
		// 只预取第一集，不整季转存；NextUp 预取的续播集由去重/优先级协调。
		if len(items) > 0 {
			if target, ok := lib.playTarget(items[0].Id); ok {
				embyPrefetchDefaultLinkDelayed(c, target, embyPrefetchPriorityHigh, 2*time.Second)
			}
		}
		c.JSON(200, embyQueryResult{Items: items, TotalRecordCount: len(items)})
	default:
		embyNotFound(c)
	}
}

// embyAttachEpisodeSources 给剧集列表条目补 MediaSources/MediaStreams。
// Filmly 在剧集页点播放时直接用 Episodes/NextUp 返回的条目判定可播性
// （请求里明确带 Fields=...,MediaSources,...），此前这里恒为空数组，
// 客户端在本地就报「获取播放地址失败」、根本不发 PlaybackInfo。
// 字幕只带仓库批量结果（一次 DB 查询），不逐集列目录；目录外挂仍由
// 详情/PlaybackInfo 探测。
func embyAttachEpisodeSources(c *gin.Context, lib *embyLibrary, items []*embyItem) {
	targets := make([]*embyPlayTarget, len(items))
	paths := make([]string, 0, len(items))
	for i, item := range items {
		if target, ok := lib.playTarget(item.Id); ok {
			targets[i] = target
			paths = append(paths, target.RawPath)
		}
	}
	batch := loadSubtitleBatch(paths, false)
	for i, item := range items {
		target := targets[i]
		if target == nil {
			continue
		}
		source := buildEmbyMediaSourceWithBatch(c, item.Id, target, false, batch)
		if subs := batch.tracks[model.SubtitlePathHash(target.RawPath)]; len(subs) > 0 {
			appendExternalSubtitleStreams(&source, subs, item.Id, embyRequestToken(c))
			applyDefaultSubtitleStream(&source)
		}
		item.MediaSources = []embyMediaSource{source}
		item.MediaSourceCount = 1
		item.MediaStreams = append([]embyMediaStream(nil), source.MediaStreams...)
		if item.RunTimeTicks == 0 {
			item.RunTimeTicks = source.RunTimeTicks
		}
	}
}

func embyNextUp(c *gin.Context, lib *embyLibrary) {
	var items []*embyItem
	seriesFilter := strings.TrimPrefix(lib.origID(c.Query("SeriesId")), "sr-")
	// 续播记录只查一次（旧实现每剧查一次 DB，剧数增长即线性放大）
	var resumeRows []model.MediaUserData
	if lib.user != nil {
		resumeRows, _ = db.ListMediaResume(lib.user.ID, 200)
	}
	for _, s := range lib.seriesList() {
		if seriesFilter != "" && s.Key != seriesFilter {
			continue
		}
		if lib.user != nil {
			if rows := resumeRows; rows != nil {
				nextIdx := -1
				for _, row := range rows {
					if lib.seriesKeyOf(&model.MediaItem{ScrapedName: s.Name, ScanPathID: s.Items[0].ScanPathID, VideoType: s.Items[0].VideoType}) == s.Key &&
						row.ItemID == s.Items[0].ID && row.EpisodeIndex > 0 {
						nextIdx = row.EpisodeIndex + 1
						break
					}
				}
				eps := lib.episodesOf(s.Key, 0)
				if nextIdx > 0 {
					for _, ep := range eps {
						if ep.Index == nextIdx {
							items = append(items, lib.episodeItem(ep))
							break
						}
					}
				} else if len(eps) > 0 {
					items = append(items, lib.episodeItem(eps[0]))
				}
				continue
			}
		}
		eps := lib.episodesOf(s.Key, 0)
		if len(eps) > 0 {
			items = append(items, lib.episodeItem(eps[0]))
		}
	}
	embyAttachEpisodeSources(c, lib, items)
	// 剧集页 NextUp（带 SeriesId）是明确的播放意图：后台预取该集
	// （分享挂载含 lazy receive 落盘），点播放时取流不再同步等待。
	// 无 SeriesId 的全库 NextUp 不预取，避免浏览首页触发批量转存。
	if seriesFilter != "" && len(items) > 0 {
		if target, ok := lib.playTarget(items[0].Id); ok {
			embyPrefetchDefaultLinkDelayed(c, target, embyPrefetchPriorityHigh, 2*time.Second)
		}
	}
	c.JSON(200, embyQueryResult{Items: items, TotalRecordCount: len(items)})
}

// ==================== 音乐 / 搜索 ====================

func embyArtistKeys(lib *embyLibrary) []string {
	set := map[string]string{}
	for i := range lib.music {
		key := artistKeyOf(&lib.music[i])
		set[key] = albumArtistOf(&lib.music[i])
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func embyArtists(c *gin.Context, user *model.User, albumOnly bool) {
	lib := loadEmbyLibrary(user)
	seen := map[string]bool{}
	var items []*embyItem
	for i := range lib.music {
		it := &lib.music[i]
		key := artistKeyOf(it)
		if seen[key] {
			continue
		}
		seen[key] = true
		name := albumArtistOf(it)
		e := &embyItem{
			Name: name, SortName: name, ServerId: embyServerID(),
			Id: lib.guid("ar-" + key), ParentId: lib.guid("lib-music"), Type: "MusicArtist", IsFolder: true,
			ImageTags: map[string]string{}, UserData: &embyUserData{},
			LocationType: "FileSystem",
		}
		setEmbyItemImageTags(e, it)
		setEmbyParentPrimaryImage(e, libraryCoverTag(embyLibMusic))
		items = append(items, e)
	}
	start, limit := embyPaging(c)
	c.JSON(200, embyQueryResult{Items: embyPaginate(items, start, limit), TotalRecordCount: len(items), StartIndex: start})
}

func embySearchHints(c *gin.Context, user *model.User) {
	lib := loadEmbyLibrary(user)
	term := strings.ToLower(strings.TrimSpace(c.Query("SearchTerm")))
	items := lib.allItems()
	items = filterEmbyItems(items, c)
	hints := []gin.H{}
	for _, it := range items {
		if term != "" && !strings.Contains(strings.ToLower(it.Name), term) {
			continue
		}
		hint := gin.H{
			"ItemId":         it.Id,
			"Id":             it.Id,
			"Name":           it.Name,
			"Type":           it.Type,
			"MediaType":      it.MediaType,
			"RunTimeTicks":   it.RunTimeTicks,
			"ProductionYear": it.ProductionYear,
			"ImageTags":      it.ImageTags,
		}
		for field, value := range map[string]string{
			"SeriesId": it.SeriesId, "SeriesPrimaryImageTag": it.SeriesPrimaryImageTag,
			"ParentId": it.ParentId, "ParentPrimaryImageItemId": it.ParentPrimaryImageItemId,
			"ParentPrimaryImageTag": it.ParentPrimaryImageTag,
		} {
			if value != "" {
				hint[field] = value
			}
		}
		hints = append(hints, hint)
		if len(hints) >= 50 {
			break
		}
	}
	c.JSON(200, gin.H{"SearchHints": hints, "TotalRecordCount": len(hints)})
}

// ==================== 媒体库目录信息（MoviePilot 需要） ====================

func embySelectableFolders(c *gin.Context, user *model.User) {
	paths, err := db.ListMediaScanPaths("")
	if err != nil {
		c.JSON(500, gin.H{"Error": err.Error()})
		return
	}
	var out []gin.H
	for _, p := range paths {
		if !CanUserAccessPath(user, p.Path) {
			continue
		}
		out = append(out, gin.H{
			"Name": p.Name,
			"SubFolders": []gin.H{{
				"Name": p.Name,
				"Path": p.Path,
				"Id":   strconv.FormatUint(uint64(p.ID), 10),
			}},
		})
	}
	c.JSON(200, out)
}

func embyVirtualFolders(c *gin.Context, user *model.User) {
	paths, err := db.ListMediaScanPaths("")
	if err != nil {
		c.JSON(500, gin.H{"Error": err.Error()})
		return
	}
	var out []gin.H
	for _, p := range paths {
		if !CanUserAccessPath(user, p.Path) {
			continue
		}
		collectionType := "movies"
		switch p.MediaType {
		case model.MediaTypeVideo:
			// 与 Emby 浏览侧的判定保持一致：类型标签决定这个库是电影库还是剧集库
			if media.VideoTypeForTypeTag(p.TypeTag) == "tv" {
				collectionType = "tvshows"
			}
		case model.MediaTypeMusic:
			collectionType = "music"
		case model.MediaTypeImage:
			collectionType = "homevideos"
		case model.MediaTypeBook:
			collectionType = "books"
		}
		out = append(out, gin.H{
			"Name":           p.Name,
			"ItemId":         "libpath-" + strconv.FormatUint(uint64(p.ID), 10),
			"CollectionType": collectionType,
			"Locations":      []string{p.Path},
			"LibraryOptions": gin.H{
				"PathInfos": []gin.H{{"Path": p.Path}},
			},
		})
	}
	c.JSON(200, out)
}
