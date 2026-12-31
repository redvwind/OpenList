package handles

import (
	"fmt"
	stdpath "path"
	"sort"
	"strconv"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
)

// ==================== DTO 构造 ====================

func (l *embyLibrary) setEmbyItemMetadata(e *embyItem, item *model.MediaItem, mediaInfo, rawPath string, extraNames ...string) {
	if e == nil || item == nil {
		return
	}
	e.Genres = embyGenresOf(item)
	e.GenreItems = nil
	for _, g := range e.Genres {
		e.GenreItems = append(e.GenreItems, embyNameID{Name: g, Id: l.guid("genre-" + strings.ToLower(g))})
	}
	var subs []externalSubtitle
	if rawPath != "" && !mediaInfoHasChineseSubtitle(mediaInfo) {
		subs = l.externalSubtitlesFor(rawPath)
	}
	tags := deriveEmbyTags(item, mediaInfo, subs, extraNames...)
	e.Tags = tags
	e.TagItems = nil
	for _, t := range tags {
		e.TagItems = append(e.TagItems, embyNameID{Name: t, Id: l.guid("tag-" + strings.ToLower(t))})
	}
}

func setEmbyParentPrimaryImage(e *embyItem, tag string) {
	if e.ParentId != "" && tag != "" {
		e.ParentPrimaryImageItemId = e.ParentId
		e.ParentPrimaryImageTag = tag
	}
}

func (l *embyLibrary) videoLibraryPrimaryTag(id string) string {
	if def, ok := l.videoLibraryByID(id); ok {
		return videoLibraryCoverTag(def)
	}
	return ""
}

func (l *embyLibrary) movieItem(it *model.MediaItem) *embyItem {
	year := 0
	if len(it.ReleaseDate) >= 4 {
		year, _ = strconv.Atoi(it.ReleaseDate[:4])
	}
	name := it.ScrapedName
	if name == "" {
		name = strings.TrimSuffix(it.FileName, stdpath.Ext(it.FileName))
	}
	file := embyMovieVersionDetails(it)
	var extraNames []string
	if file.episode != nil {
		extraNames = append(extraNames, file.name)
	}
	e := &embyItem{
		Name:            name,
		SortName:        name,
		ServerId:        embyServerID(),
		Id:              l.guid(fmt.Sprintf("mv-%d", it.ID)),
		ParentId:        l.guid(l.libraryOf(it)),
		Type:            "Movie",
		MediaType:       "Video",
		IsFolder:        false,
		Path:            MediaItemFilePath(it),
		Container:       embyExt(it.FileName),
		RunTimeTicks:    embyTicks(it.Duration),
		ProductionYear:  year,
		Overview:        it.Plot,
		CommunityRating: it.Rating,
		PremiereDate:    it.ReleaseDate,
		DateCreated:     embyTimeStr(it.CreatedAt),
		// 多版本电影的进度挂在代表条目上，即使直接请求某个版本条目也读取同一份进度
		UserData:     l.userDataOf(l.movieGroupRepresentativeItemID(it.ID), 0),
		ImageTags:    map[string]string{},
		ProviderIds:  map[string]string{},
		LocationType: "FileSystem",
	}
	if e.RunTimeTicks == 0 {
		if info, ok := parseEmbyMediaInfo(it.MediaInfo); ok && info.Duration > 0 {
			e.RunTimeTicks = embyDurationTicks(info.Duration)
		}
	}
	setEmbyItemImageTags(e, it)
	setEmbyParentPrimaryImage(e, l.videoLibraryPrimaryTag(l.libraryOf(it)))
	l.setEmbyItemMetadata(e, it, file.mediaInfo, file.path(it), extraNames...)
	if it.ExternalID != "" {
		e.ProviderIds["Tmdb"] = it.ExternalID
	}
	// 多版本电影：MediaSourceCount 反映实际版本数
	if g := l.movieGroupForItem(it.ID); g != nil {
		e.MediaSourceCount = len(g.Versions)
	}
	return e
}

func (l *embyLibrary) seriesItem(s *embySeries) *embyItem {
	lib := s.Library
	if lib == "" && len(s.Items) > 0 {
		lib = l.libraryOf(&s.Items[0])
	}
	if lib == "" {
		lib = embyLibTV
	}
	e := &embyItem{
		Name:           s.Name,
		SortName:       s.Name,
		ServerId:       embyServerID(),
		Id:             l.guid("sr-" + s.Key),
		ParentId:       l.guid(lib),
		Type:           "Series",
		IsFolder:       true,
		ProductionYear: s.Year,
		Overview:       s.Overview,
		DateCreated:    embyTimeStr(s.Items[0].CreatedAt),
		ChildCount:     l.seasonCount(s),
		LocationType:   "FileSystem",
		ImageTags:      map[string]string{},
		ProviderIds:    map[string]string{},
		UserData:       &embyUserData{},
	}
	setEmbyItemImageTags(e, &s.Items[0])
	setEmbyParentPrimaryImage(e, l.videoLibraryPrimaryTag(lib))
	first := &s.Items[0]
	mediaInfo := first.MediaInfo
	rawPath := MediaItemFilePath(first)
	var extraNames []string
	if eps := parseEpisodeList(first); len(eps) > 0 && eps[0].FileName != "" {
		rawPath = MediaEpisodeFilePath(first, &eps[0])
		extraNames = append(extraNames, eps[0].FileName)
		if eps[0].MediaInfo != "" {
			mediaInfo = eps[0].MediaInfo
		}
	}
	l.setEmbyItemMetadata(e, first, mediaInfo, rawPath, extraNames...)
	// 系列的类型取所有子条目的并集
	var genres []string
	seen := map[string]bool{}
	for i := range s.Items {
		for _, g := range embyGenresOf(&s.Items[i]) {
			if !seen[g] {
				seen[g] = true
				genres = append(genres, g)
			}
		}
	}
	if len(genres) > 0 {
		e.Genres = genres
		e.GenreItems = nil
		for _, g := range genres {
			e.GenreItems = append(e.GenreItems, embyNameID{Name: g, Id: l.guid("genre-" + strings.ToLower(g))})
		}
	}
	if first.ExternalID != "" {
		e.ProviderIds["Tmdb"] = first.ExternalID
	}
	return e
}

// seasonSetOf 汇总一个系列下出现过的季号：
// 合集条目按每个选集自带的 season 统计（一部剧两季合并成一条时能分出两季），
// 单文件条目回落到条目级 season。
func seasonSetOf(items []model.MediaItem) map[int]bool {
	set := map[int]bool{}
	for i := range items {
		it := &items[i]
		eps := parseEpisodeList(it)
		if len(eps) == 0 {
			season := it.Season
			if season <= 0 {
				season = 1
			}
			set[season] = true
			continue
		}
		for _, ep := range eps {
			set[episodeSeasonOf(it, ep)] = true
		}
	}
	return set
}

func (l *embyLibrary) seasonCount(s *embySeries) int {
	return len(seasonSetOf(s.Items))
}

func (l *embyLibrary) seasonList(s *embySeries) []int {
	set := seasonSetOf(s.Items)
	out := make([]int, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

func (l *embyLibrary) seasonItem(s *embySeries, season int) *embyItem {
	eps := l.episodesOf(s.Key, season)
	unplayed := 0
	for _, ep := range eps {
		if !l.userDataOf(ep.Item.ID, ep.Index).Played {
			unplayed++
		}
	}
	e := &embyItem{
		Name:         fmt.Sprintf("Season %d", season),
		SortName:     fmt.Sprintf("Season %02d", season),
		ServerId:     embyServerID(),
		Id:           l.guid(fmt.Sprintf("sn-%s-%d", s.Key, season)),
		Type:         "Season",
		IsFolder:     true,
		ParentId:     l.guid("sr-" + s.Key),
		SeriesId:     l.guid("sr-" + s.Key),
		SeriesName:   s.Name,
		IndexNumber:  season,
		ChildCount:   len(eps),
		LocationType: "FileSystem",
		ImageTags:    map[string]string{},
		UserData:     &embyUserData{UnplayedItemCount: unplayed},
	}
	if len(s.Items) > 0 {
		setEmbyItemImageTags(e, &s.Items[0])
		e.SeriesPrimaryImageTag = e.ImageTags["Primary"]
		setEmbyParentPrimaryImage(e, e.SeriesPrimaryImageTag)
		if tag := embyBackdropTag(&s.Items[0]); tag != "" {
			e.ParentBackdropItemId = e.SeriesId
			e.ParentBackdropImageTags = []string{tag}
		}
	}
	return e
}

func (l *embyLibrary) episodeItem(ep *embyEpisode) *embyItem {
	title := ep.Episode.Title
	if title == "" {
		title = fmt.Sprintf("Episode %d", ep.Index)
	}
	seriesID := "sr-" + ep.SeriesKey
	seasonID := fmt.Sprintf("sn-%s-%d", ep.SeriesKey, ep.Season)
	rawPath := MediaItemFilePath(ep.Item)
	if ep.Episode.FileName != "" {
		rawPath = stdpath.Join(mediaFolderOf(ep.Item), ep.Item.FileName, ep.Episode.FileName)
	}
	e := &embyItem{
		Name:              title,
		SortName:          fmt.Sprintf("%02d-%03d", ep.Season, ep.Index),
		ServerId:          embyServerID(),
		Id:                l.guid(ep.ID),
		Type:              "Episode",
		MediaType:         "Video",
		IsFolder:          false,
		ParentId:          l.guid(seasonID),
		SeriesId:          l.guid(seriesID),
		SeriesName:        ep.SeriesName,
		SeasonId:          l.guid(seasonID),
		SeasonName:        fmt.Sprintf("Season %d", ep.Season),
		IndexNumber:       ep.Index,
		ParentIndexNumber: ep.Season,
		Path:              rawPath,
		Container:         embyExt(rawPath),
		RunTimeTicks:      embyTicks(ep.Item.Duration),
		Overview:          ep.Item.Plot,
		DateCreated:       embyTimeStr(ep.Item.CreatedAt),
		UserData:          l.userDataOf(ep.Item.ID, ep.Index),
		ImageTags:         map[string]string{},
		ProviderIds:       map[string]string{},
		LocationType:      "FileSystem",
	}
	// 条目未记录时长时，从逐集 media_info 的 duration 填充
	if e.RunTimeTicks == 0 {
		if info, ok := parseEmbyMediaInfo(episodeMediaInfo(ep.Item, &ep.Episode)); ok && info.Duration > 0 {
			e.RunTimeTicks = embyDurationTicks(info.Duration)
		}
	}
	setEmbyItemImageTags(e, ep.Item)
	if s := l.seriesByKey(ep.SeriesKey); s != nil && len(s.Items) > 0 {
		// Series and season image routes use the same representative row.
		e.SeriesPrimaryImageTag = embyImageTag(&s.Items[0])
		setEmbyParentPrimaryImage(e, e.SeriesPrimaryImageTag)
	}
	l.setEmbyItemMetadata(e, ep.Item, episodeMediaInfo(ep.Item, &ep.Episode), rawPath, ep.Episode.FileName)
	if tag := embyBackdropTag(ep.Item); tag != "" {
		e.ParentBackdropItemId = e.SeriesId
		e.ParentBackdropImageTags = []string{tag}
	}
	return e
}

func (l *embyLibrary) albumItem(al *embyAlbum) *embyItem {
	e := &embyItem{
		Name:           al.Name,
		SortName:       al.Name,
		ServerId:       embyServerID(),
		Id:             l.guid("al-" + al.Key),
		ParentId:       l.guid(embyLibMusic),
		Type:           "MusicAlbum",
		IsFolder:       true,
		AlbumArtist:    al.Artist,
		AlbumArtists:   []embyNameID{{Name: al.Artist, Id: l.guid("ar-" + artistKeyOf(&al.Items[0]))}},
		ProductionYear: al.Year,
		ChildCount:     len(al.Items),
		DateCreated:    embyTimeStr(al.Items[0].CreatedAt),
		LocationType:   "FileSystem",
		ImageTags:      map[string]string{},
		UserData:       &embyUserData{},
	}
	setEmbyItemImageTags(e, &al.Items[0])
	setEmbyParentPrimaryImage(e, libraryCoverTag(embyLibMusic))
	return e
}

func (l *embyLibrary) songItem(it *model.MediaItem) *embyItem {
	name := it.ScrapedName
	if name == "" {
		name = strings.TrimSuffix(it.FileName, stdpath.Ext(it.FileName))
	}
	albumName := it.AlbumName
	if albumName == "" {
		albumName = "Unknown Album"
	}
	artist := albumArtistOf(it)
	albumKey := albumKeyOf(it)
	artistKey := artistKeyOf(it)
	e := &embyItem{
		Name:            name,
		SortName:        name,
		ServerId:        embyServerID(),
		Id:              l.guid(fmt.Sprintf("so-%d", it.ID)),
		Type:            "Audio",
		MediaType:       "Audio",
		IsFolder:        false,
		ParentId:        l.guid("al-" + albumKey),
		Album:           albumName,
		AlbumId:         l.guid("al-" + albumKey),
		AlbumArtist:     artist,
		AlbumArtists:    []embyNameID{{Name: artist, Id: l.guid("ar-" + artistKey)}},
		Artists:         []string{artist},
		ArtistItems:     []embyNameID{{Name: artist, Id: l.guid("ar-" + artistKey)}},
		IndexNumber:     it.TrackNumber,
		RunTimeTicks:    embyTicks(it.Duration),
		Path:            MediaItemFilePath(it),
		Container:       embyExt(it.FileName),
		DateCreated:     embyTimeStr(it.CreatedAt),
		CommunityRating: it.Rating,
		UserData:        l.userDataOf(it.ID, 0),
		ImageTags:       map[string]string{},
		ProviderIds:     map[string]string{},
		LocationType:    "FileSystem",
	}
	setEmbyItemImageTags(e, it)
	if al := l.albumByKey(albumKey); al != nil && len(al.Items) > 0 {
		e.AlbumPrimaryImageTag = embyImageTag(&al.Items[0])
		setEmbyParentPrimaryImage(e, e.AlbumPrimaryImageTag)
	}
	return e
}

func (l *embyLibrary) songByID(id string) (*model.MediaItem, bool) {
	id = l.origID(id)
	n, err := strconv.ParseUint(strings.TrimPrefix(id, "so-"), 10, 64)
	if err != nil {
		return nil, false
	}
	if it, ok := l.musicByID[uint(n)]; ok {
		return it, true
	}
	item, err := db.GetMediaItemByID(uint(n))
	if err != nil || !CanUserAccessItem(l.user, item) {
		return nil, false
	}
	return item, true
}

// ==================== 视图 / 列表 ====================

func (l *embyLibrary) viewItems() []*embyItem {
	counts := map[string]int{}
	for _, g := range l.movieGroups() {
		if g.Representative == nil {
			continue
		}
		counts[l.libraryOf(g.Representative)]++
	}
	for _, s := range l.seriesList() {
		lib := s.Library
		if lib == "" {
			lib = embyLibTV
		}
		counts[lib]++
	}
	counts[embyLibMusic] = len(l.albums())
	return l.buildViewItems(counts, MediaTypeEnabled(model.MediaTypeVideo), MediaTypeEnabled(model.MediaTypeMusic))
}

func (l *embyLibrary) buildViewItems(counts map[string]int, video, music bool) []*embyItem {
	out := []*embyItem{}
	if video {
		defs := append([]embyVideoLibraryDef(nil), l.resolvedVideoLibraryDefs()...)
		sortVideoLibraryDefs(defs)
		for _, def := range defs {
			if !l.isVideoLibraryVisible(def.ID) {
				continue
			}
			count := counts[def.ID]
			view := &embyItem{
				Name: def.Name, SortName: def.Name, ServerId: embyServerID(),
				Id: l.guid(def.ID), ParentId: l.guid("root"), Type: "CollectionFolder", IsFolder: true,
				CollectionType: def.CollectionType, ViewType: def.ViewType, LocationType: "FileSystem",
				ChildCount: count, RecursiveItemCount: count,
				Subviews:  def.Subviews,
				ImageTags: map[string]string{}, UserData: &embyUserData{},
			}
			if tag := videoLibraryCoverTag(def); tag != "" {
				view.ImageTags["Primary"] = tag
			}
			out = append(out, view)
		}
	}
	if music && l.isMusicLibraryVisible() {
		albumCount := counts[embyLibMusic]
		view := &embyItem{
			Name: "Music", SortName: "Music", ServerId: embyServerID(),
			Id: l.guid(embyLibMusic), ParentId: l.guid("root"), Type: "CollectionFolder", IsFolder: true,
			CollectionType: "music", ViewType: "music", LocationType: "FileSystem",
			ChildCount: albumCount, RecursiveItemCount: albumCount,
			ImageTags: map[string]string{}, UserData: &embyUserData{},
		}
		view.ImageTags["Primary"] = libraryCoverTag(embyLibMusic)
		out = append(out, view)
	}
	return out
}

func embyViews(c *gin.Context, user *model.User) {
	c.JSON(200, embyViewResult(user))
}

func embyViewResult(user *model.User) embyQueryResult {
	items, err := loadEmbyViewItems(user)
	if err != nil {
		items = loadEmbyLibrary(user).viewItems()
	}
	return embyQueryResult{Items: items, TotalRecordCount: len(items)}
}

// embyHomeSections 返回服务端首页分区配置（Emby 4.10+ 客户端直接使用）。
// ListOptions.fields 必须存在：客户端会无条件调用 fields.includes()。
func embyHomeSections() []gin.H {
	return []gin.H{
		{
			"Id":              "userviews",
			"SectionType":     "userviews",
			"Name":            "Media",
			"CollectionType":  "",
			"ViewType":        "cards",
			"ScrollDirection": "Horizontal",
			"LimitItems":      false,
			"ListOptions": gin.H{
				"fields":                    []string{},
				"shape":                     "auto",
				"context":                   "home",
				"preferThumb":               false,
				"preferSeriesImage":         false,
				"showChildCountIndicator":   false,
				"image":                     nil,
				"sideFooter":                nil,
				"smallSideFooter":           nil,
				"showCurrentProgramImage":   false,
				"showAirDateTime":           false,
				"showAirEndTime":            false,
				"defaultShape":              nil,
				"action":                    nil,
				"multiSelect":               false,
				"albumFirst":                false,
				"lines":                     1,
				"focusTransformTitleAdjust": true,
				"contextMenu":               true,
				"hoverMenu":                 true,
				"hoverPlayButton":           false,
			},
			"QueryOptions": gin.H{},
		},
	}
}

// embySectionItems 返回首页某个分区的条目
func embySectionItems(user *model.User, sectionID string) gin.H {
	if sectionID == "userviews" {
		result := embyViewResult(user)
		return gin.H{"Items": result.Items, "TotalRecordCount": result.TotalRecordCount, "StartIndex": 0}
	}
	lib := loadEmbyLibrary(user)
	if lib.isVideoLibraryID(lib.origID(sectionID)) {
		items := lib.childrenOf(sectionID)
		return gin.H{"Items": items, "TotalRecordCount": len(items), "StartIndex": 0}
	}
	return gin.H{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0}
}

func (l *embyLibrary) rootItem() *embyItem {
	return &embyItem{
		Name: "Media", SortName: "Media", ServerId: embyServerID(),
		Id: l.guid("root"), Type: "CollectionFolder", IsFolder: true,
		LocationType: "FileSystem", ImageTags: map[string]string{}, UserData: &embyUserData{},
	}
}

// childrenOf 返回指定父级下的子项
// childrenOf 返回子项 DTO，快照内缓存（DTO 构造含标签/版本计算，
// 全库构造一次约秒级，不能每请求重做）。返回切片副本防排序污染缓存。
func (l *embyLibrary) childrenOf(parentID string) []*embyItem {
	key := l.origID(parentID)
	l.mu.RLock()
	cached, ok := l.childrenCache[key]
	l.mu.RUnlock()
	if ok {
		out := make([]*embyItem, len(cached))
		copy(out, cached)
		return out
	}
	out := l.buildChildrenOf(parentID)
	l.mu.Lock()
	if l.childrenCache == nil {
		l.childrenCache = map[string][]*embyItem{}
	}
	l.childrenCache[key] = out
	l.mu.Unlock()
	cp := make([]*embyItem, len(out))
	copy(cp, out)
	return cp
}

func (l *embyLibrary) buildChildrenOf(parentID string) []*embyItem {
	parentID = l.origID(parentID)
	switch {
	case parentID == "" || parentID == "root":
		return l.viewItems()
	case l.isVideoLibraryID(parentID):
		var out []*embyItem
		for _, g := range l.movieGroups() {
			if g.Representative == nil || l.libraryOf(g.Representative) != parentID {
				continue
			}
			out = append(out, l.movieItem(g.Representative))
		}
		for _, s := range l.seriesList() {
			lib := s.Library
			if lib == "" {
				lib = embyLibTV
			}
			if lib != parentID {
				continue
			}
			out = append(out, l.seriesItem(s))
		}
		return out
	case parentID == embyLibMusic:
		var out []*embyItem
		for _, a := range l.albums() {
			out = append(out, l.albumItem(a))
		}
		return out
	}
	if strings.HasPrefix(parentID, "sr-") {
		key := strings.TrimPrefix(parentID, "sr-")
		s := l.seriesByKey(key)
		if s == nil {
			return nil
		}
		var out []*embyItem
		for _, season := range l.seasonList(s) {
			out = append(out, l.seasonItem(s, season))
		}
		return out
	}
	if strings.HasPrefix(parentID, "sn-") {
		// sn-<key>-<season>
		rest := strings.TrimPrefix(parentID, "sn-")
		idx := strings.LastIndex(rest, "-")
		if idx < 0 {
			return nil
		}
		key := rest[:idx]
		season, _ := strconv.Atoi(rest[idx+1:])
		var out []*embyItem
		for _, ep := range l.episodesOf(key, season) {
			out = append(out, l.episodeItem(ep))
		}
		return out
	}
	if strings.HasPrefix(parentID, "al-") {
		al := l.albumByKey(strings.TrimPrefix(parentID, "al-"))
		if al == nil {
			return nil
		}
		var out []*embyItem
		for i := range al.Items {
			out = append(out, l.songItem(&al.Items[i]))
		}
		return out
	}
	if strings.HasPrefix(parentID, "ar-") {
		key := strings.TrimPrefix(parentID, "ar-")
		var out []*embyItem
		for _, al := range l.albums() {
			if artistKeyOf(&al.Items[0]) == key {
				out = append(out, l.albumItem(al))
			}
		}
		return out
	}
	return nil
}

// allItems 返回媒体库全部条目（用于搜索/递归），DTO 列表快照内缓存。
func (l *embyLibrary) allItems() []*embyItem {
	l.mu.RLock()
	cached, ok := l.childrenCache["\x00all"]
	l.mu.RUnlock()
	if ok {
		out := make([]*embyItem, len(cached))
		copy(out, cached)
		return out
	}
	var out []*embyItem
	for _, g := range l.movieGroups() {
		if g.Representative != nil {
			out = append(out, l.movieItem(g.Representative))
		}
	}
	for _, s := range l.seriesList() {
		out = append(out, l.seriesItem(s))
	}
	for i := range l.music {
		out = append(out, l.songItem(&l.music[i]))
	}
	l.mu.Lock()
	if l.childrenCache == nil {
		l.childrenCache = map[string][]*embyItem{}
	}
	l.childrenCache["\x00all"] = out
	l.mu.Unlock()
	cp := make([]*embyItem, len(out))
	copy(cp, out)
	return cp
}
