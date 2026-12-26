package handles

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
)

// embySplitCSV 解析 Emby 的逗号分隔参数，同时兼容 | 分隔
func embySplitCSV(v string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '|' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func embyInList(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

// filterEmbyItems 实现 /Items 查询的通用过滤，覆盖 openemby_tv / Theater / Tsukimi 实际会发送的参数：
// IncludeItemTypes、ExcludeItemTypes、MediaTypes、Ids、IsFolder、SearchTerm、NameStartsWith、Filters
// allItemsFor 按请求的 IncludeItemTypes 只构造需要的类型。
// 客户端无 ParentId 的递归查询（如 Type=Episode / MusicAlbum）必须能返回对应类型，
// 且不应把其他媒体类型混进来。
func (l *embyLibrary) allItemsFor(include []string) []*embyItem {
	if len(include) == 0 {
		return l.allItems()
	}
	want := func(t string) bool { return embyInList(include, t) }
	var out []*embyItem
	if want("Movie") {
		for _, g := range l.movieGroups() {
			if g.Representative != nil {
				out = append(out, l.movieItem(g.Representative))
			}
		}
	}
	if want("Series") || want("Season") || want("Episode") {
		for _, s := range l.seriesList() {
			if want("Series") {
				out = append(out, l.seriesItem(s))
			}
			if want("Season") {
				for _, season := range l.seasonList(s) {
					out = append(out, l.seasonItem(s, season))
				}
			}
			if want("Episode") {
				for _, ep := range l.episodesOf(s.Key, 0) {
					out = append(out, l.episodeItem(ep))
				}
			}
		}
	}
	if want("Audio") {
		for i := range l.music {
			out = append(out, l.songItem(&l.music[i]))
		}
	}
	if want("MusicAlbum") {
		for _, a := range l.albums() {
			out = append(out, l.albumItem(a))
		}
	}
	return out
}

func filterEmbyItems(items []*embyItem, c *gin.Context) []*embyItem {
	genres := embySplitCSV(c.Query("Genres"))
	tags := embySplitCSV(c.Query("Tags"))
	years := embySplitCSV(c.Query("Years"))
	yearSet := map[int]bool{}
	for _, y := range years {
		if n, err := strconv.Atoi(y); err == nil {
			yearSet[n] = true
		}
	}
	include := embySplitCSV(c.Query("IncludeItemTypes"))
	exclude := embySplitCSV(c.Query("ExcludeItemTypes"))
	mediaTypes := embySplitCSV(c.Query("MediaTypes"))
	searchTerm := strings.ToLower(strings.TrimSpace(c.Query("SearchTerm")))
	namePrefix := strings.ToLower(strings.TrimSpace(c.Query("NameStartsWith")))
	filters := strings.ToLower(c.Query("Filters"))
	isFolder := c.Query("IsFolder")
	idSet := map[string]bool{}
	for _, id := range embySplitCSV(c.Query("Ids")) {
		idSet[strings.ToLower(id)] = true
	}
	matchAny := func(values, wanted []string) bool {
		for _, v := range values {
			if embyInList(wanted, v) {
				return true
			}
		}
		return false
	}

	var out []*embyItem
	for _, it := range items {
		if len(include) > 0 && !embyInList(include, it.Type) {
			continue
		}
		if len(exclude) > 0 && embyInList(exclude, it.Type) {
			continue
		}
		if len(mediaTypes) > 0 && !embyInList(mediaTypes, it.MediaType) {
			continue
		}
		if len(genres) > 0 && !matchAny(it.Genres, genres) {
			continue
		}
		if len(tags) > 0 && !matchAny(it.Tags, tags) {
			continue
		}
		if len(years) > 0 {
			if it.ProductionYear == 0 || !yearSet[it.ProductionYear] {
				continue
			}
		}
		if len(idSet) > 0 && !idSet[strings.ToLower(it.Id)] {
			continue
		}
		lname := strings.ToLower(it.Name)
		if searchTerm != "" && !strings.Contains(lname, searchTerm) {
			continue
		}
		if namePrefix != "" && !strings.HasPrefix(lname, namePrefix) {
			continue
		}
		if isFolder != "" {
			want := strings.EqualFold(isFolder, "true")
			if it.IsFolder != want {
				continue
			}
		}
		if strings.Contains(filters, "isfavorite") {
			if it.UserData == nil || !it.UserData.IsFavorite {
				continue
			}
		}
		if strings.Contains(filters, "isunplayed") {
			if it.UserData != nil && it.UserData.Played {
				continue
			}
		} else if strings.Contains(filters, "isplayed") {
			if it.UserData == nil || !it.UserData.Played {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// embyLibraryFacets 汇总当前媒体库可用的类型/标签/年份筛选值。
type embyFacets struct {
	genres, tags []string
	years        []int
}

func embyLibraryFacets(lib *embyLibrary) (genres, tags []string, years []int) {
	lib.facetsOnce.Do(func() {
		lib.facetsCache.genres, lib.facetsCache.tags, lib.facetsCache.years = buildEmbyFacets(lib)
	})
	return lib.facetsCache.genres, lib.facetsCache.tags, lib.facetsCache.years
}

func buildEmbyFacets(lib *embyLibrary) (genres, tags []string, years []int) {
	genreSeen := map[string]bool{}
	tagSeen := map[string]bool{}
	yearSeen := map[int]bool{}
	addGenre := func(g string) {
		if g == "" || genreSeen[g] {
			return
		}
		genreSeen[g] = true
		genres = append(genres, g)
	}
	addTag := func(t string) {
		if t == "" || tagSeen[t] {
			return
		}
		tagSeen[t] = true
		tags = append(tags, t)
	}
	for i := range lib.videos {
		it := &lib.videos[i]
		for _, g := range embyGenresOf(it) {
			addGenre(g)
		}
		mediaInfo := it.MediaInfo
		var extra []string
		if eps := parseEpisodeList(it); len(eps) > 0 && eps[0].FileName != "" {
			extra = append(extra, eps[0].FileName)
			if eps[0].MediaInfo != "" {
				mediaInfo = eps[0].MediaInfo
			}
		}
		for _, t := range deriveEmbyTags(it, mediaInfo, nil, extra...) {
			addTag(t)
		}
		if len(it.ReleaseDate) >= 4 {
			if y, err := strconv.Atoi(it.ReleaseDate[:4]); err == nil && y > 0 {
				yearSeen[y] = true
			}
		}
	}
	for y := range yearSeen {
		years = append(years, y)
	}
	sort.Strings(genres)
	sort.Strings(tags)
	sort.Ints(years)
	return genres, tags, years
}

func embyGenresEndpoint(c *gin.Context, user *model.User) {
	lib := loadEmbyLibrary(user)
	genres, _, _ := embyLibraryFacets(lib)
	items := make([]*embyItem, 0, len(genres))
	for _, g := range genres {
		items = append(items, &embyItem{
			Name: g, SortName: g, ServerId: embyServerID(),
			Id: lib.guid("genre-" + strings.ToLower(g)), Type: "Genre",
			ImageTags: map[string]string{}, UserData: &embyUserData{},
		})
	}
	c.JSON(200, embyQueryResult{Items: items, TotalRecordCount: len(items), StartIndex: 0})
}

func embyFiltersEndpoint(c *gin.Context, user *model.User) {
	lib := loadEmbyLibrary(user)
	genres, tags, years := embyLibraryFacets(lib)
	if genres == nil {
		genres = []string{}
	}
	if tags == nil {
		tags = []string{}
	}
	if years == nil {
		years = []int{}
	}
	c.JSON(200, gin.H{
		"Genres":          genres,
		"Tags":            tags,
		"OfficialRatings": []string{},
		"Years":           years,
	})
}

// sortEmbyItems 支持多个排序键（SortBy=SeriesSortName,ParentIndexNumber,IndexNumber,SortName）
func sortEmbyItems(items []*embyItem, sortBy, order string) {
	if sortBy == "" {
		return
	}
	keys := embySplitCSV(sortBy)
	desc := strings.EqualFold(order, "Descending")
	if len(keys) > 0 && strings.EqualFold(keys[0], "random") {
		for i := len(items) - 1; i > 0; i-- {
			j := int(timeNowUnixNano() % int64(i+1))
			items[i], items[j] = items[j], items[i]
		}
		return
	}
	// Fold each name once per request without mutating shared snapshot items.
	if len(keys) == 1 {
		switch key := strings.ToLower(keys[0]); key {
		case "name", "sortname", "seriessortname":
			type namedItem struct {
				item *embyItem
				name string
			}
			named := make([]namedItem, len(items))
			for i, it := range items {
				name := it.SortName
				if key == "seriessortname" {
					name = it.SeriesName
				}
				named[i] = namedItem{it, strings.ToLower(name)}
			}
			slices.SortStableFunc(named, func(a, b namedItem) int {
				if desc {
					return strings.Compare(b.name, a.name)
				}
				return strings.Compare(a.name, b.name)
			})
			for i, v := range named {
				items[i] = v.item
			}
			return
		}
	}
	cmp := func(a, b *embyItem, key string) int {
		switch strings.ToLower(key) {
		case "sortname", "name", "seriessortname":
			la, lb := strings.ToLower(a.SortName), strings.ToLower(b.SortName)
			if strings.EqualFold(key, "seriessortname") {
				la, lb = strings.ToLower(a.SeriesName), strings.ToLower(b.SeriesName)
			}
			switch {
			case la < lb:
				return -1
			case la > lb:
				return 1
			}
		case "datecreated", "dateplayed":
			switch {
			case a.DateCreated < b.DateCreated:
				return -1
			case a.DateCreated > b.DateCreated:
				return 1
			}
		case "productionyear":
			return a.ProductionYear - b.ProductionYear
		case "parentindexnumber":
			return a.ParentIndexNumber - b.ParentIndexNumber
		case "indexnumber":
			return a.IndexNumber - b.IndexNumber
		case "communityrating":
			switch {
			case a.CommunityRating < b.CommunityRating:
				return -1
			case a.CommunityRating > b.CommunityRating:
				return 1
			}
		}
		return 0
	}
	sort.SliceStable(items, func(i, j int) bool {
		for _, k := range keys {
			if r := cmp(items[i], items[j], k); r != 0 {
				if desc {
					return r > 0
				}
				return r < 0
			}
		}
		return false
	})
}

func embyPaginate(items []*embyItem, start, limit int) []*embyItem {
	if start >= len(items) {
		return []*embyItem{}
	}
	end := start + limit
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

func timeNowUnixNano() int64 {
	return time.Now().UnixNano()
}
