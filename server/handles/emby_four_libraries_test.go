package handles

import (
	"net/url"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func embyTestHasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func TestEmbyFourLibraryViewsAndIsolation(t *testing.T) {
	admin, _ := setupEmbySecurityTest(t)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	paths := []model.MediaScanPath{
		{MediaType: model.MediaTypeVideo, Name: "电影", Path: "/Movies"},
		{MediaType: model.MediaTypeVideo, Name: "电视剧", Path: "/TV"},
		{MediaType: model.MediaTypeVideo, Name: "动漫", Path: "/Anime"},
		{MediaType: model.MediaTypeVideo, Name: "综艺", Path: "/Variety"},
	}
	for i := range paths {
		if err := db.CreateMediaScanPath(&paths[i]); err != nil {
			t.Fatal(err)
		}
	}
	items := []model.MediaItem{
		{MediaType: model.MediaTypeVideo, ScanPathID: paths[0].ID, FolderPath: "/Movies", FileName: "Inception.mkv", ScrapedName: "盗梦空间", VideoType: "movie"},
		{MediaType: model.MediaTypeVideo, ScanPathID: paths[1].ID, FolderPath: "/TV", FileName: "同名剧", ScrapedName: "同名剧", VideoType: "tv", IsFolder: true},
		{MediaType: model.MediaTypeVideo, ScanPathID: paths[2].ID, FolderPath: "/Anime", FileName: "AnimeMovie.mkv", ScrapedName: "动漫剧场版", VideoType: "movie"},
		{MediaType: model.MediaTypeVideo, ScanPathID: paths[2].ID, FolderPath: "/Anime", FileName: "同名剧", ScrapedName: "同名剧", VideoType: "tv", IsFolder: true},
		{MediaType: model.MediaTypeVideo, ScanPathID: paths[3].ID, FolderPath: "/Variety", FileName: "同名剧", ScrapedName: "同名剧", VideoType: "tv", IsFolder: true},
	}
	for i := range items {
		if err := db.CreateOrUpdateMediaItem(&items[i]); err != nil {
			t.Fatal(err)
		}
	}

	lib := loadEmbyLibrary(admin)
	views := lib.viewItems()
	if len(views) != 4 {
		t.Fatalf("view count = %d, want 4", len(views))
	}
	wantNames := map[string]string{
		embyLibMovie:   "电影",
		embyLibTV:      "电视剧",
		embyLibAnime:   "动漫（含剧场版）",
		embyLibVariety: "综艺",
	}
	wantCounts := map[string]int{
		embyLibMovie:   1,
		embyLibTV:      1,
		embyLibAnime:   2,
		embyLibVariety: 1,
	}
	for _, v := range views {
		id := lib.origID(v.Id)
		if v.Name != wantNames[id] {
			t.Errorf("view %s name = %q, want %q", id, v.Name, wantNames[id])
		}
		if v.ChildCount != wantCounts[id] || v.RecursiveItemCount != wantCounts[id] {
			t.Errorf("view %s count = %d/%d, want %d", id, v.ChildCount, v.RecursiveItemCount, wantCounts[id])
		}
		if v.ParentId != lib.guid("root") {
			t.Errorf("view %s ParentId = %q, want root", id, v.ParentId)
		}
	}

	// 同名剧集在三个库中各自独立，不能合并
	series := lib.seriesList()
	if len(series) != 3 {
		t.Fatalf("seriesList len = %d, want 3 (isolated per library)", len(series))
	}
	keys := map[string]bool{}
	for _, s := range series {
		if keys[s.Key] {
			t.Fatalf("duplicate series key %s", s.Key)
		}
		keys[s.Key] = true
	}
	if got := len(lib.childrenOf(embyLibTV)); got != 1 {
		t.Fatalf("lib-tv children = %d, want 1", got)
	}
	if got := len(lib.childrenOf(embyLibVariety)); got != 1 {
		t.Fatalf("lib-variety children = %d, want 1", got)
	}
	animeChildren := lib.childrenOf(embyLibAnime)
	if len(animeChildren) != 2 {
		t.Fatalf("lib-anime children = %d, want 2 (movie + series)", len(animeChildren))
	}
	for _, ch := range animeChildren {
		if ch.ParentId != lib.guid(embyLibAnime) {
			t.Errorf("anime child %s ParentId = %q, want %q", ch.Name, ch.ParentId, lib.guid(embyLibAnime))
		}
	}
	// 每个库的剧集只在自身 ParentId 下出现
	for _, s := range series {
		if s.Library != embyLibTV && s.Library != embyLibAnime && s.Library != embyLibVariety {
			t.Errorf("series %s has unexpected library %q", s.Name, s.Library)
		}
		if s.Key != lib.seriesKeyOf(&s.Items[0]) {
			t.Errorf("series key mismatch for %s", s.Name)
		}
	}
}

func TestVideoLibraryForScanPathMapping(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"/Movies", embyLibMovie},
		{"/media/Movies/", embyLibMovie},
		{"/电影", embyLibMovie},
		{"/TV", embyLibTV},
		{"/TV Shows", embyLibTV},
		{"/Anime", embyLibAnime},
		{"/Anime Movies", embyLibAnime},
		{"/动漫", embyLibAnime},
		{"/Variety", embyLibVariety},
		{"/综艺", embyLibVariety},
		{"/Documentary", ""},
		{"/Concerts", ""},
	}
	for _, c := range cases {
		if got := videoLibraryForScanPath(&model.MediaScanPath{Path: c.path}); got != c.want {
			t.Errorf("videoLibraryForScanPath(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

func TestDeriveEmbyTags(t *testing.T) {
	item := &model.MediaItem{
		OriginalLanguage: "zh",
		OriginCountries:  "CN,HK,US",
		SpokenLanguages:  "cmn,yue,en",
		ManualTags:       "经典,收藏",
		Genre:            "动作,科幻",
		ReleaseDate:      "2020-05-01",
		FileName:         "Movie.2160p.HDR.DV.mkv",
	}
	mediaInfo := `{"streams":[{"type":"Video","codec":"hevc","width":3840,"height":2160},{"type":"Audio","codec":"aac","language":"cmn"},{"type":"Subtitle","codec":"subrip","language":"chi"}]}`
	tags := deriveEmbyTags(item, mediaInfo, nil)
	for _, want := range []string{
		"中国大陆", "港台", "欧美", "原语言：中文", "音轨：普通话",
		"中文字幕", "2020年代", "4K", "HDR", "DV", "经典", "收藏", "普通话原声",
	} {
		if !embyTestHasTag(tags, want) {
			t.Errorf("tags missing %q: %v", want, tags)
		}
	}
	// 没有 media_info 时音轨语言回落到 SpokenLanguages
	fallbackTags := deriveEmbyTags(&model.MediaItem{SpokenLanguages: "cmn,yue,en"}, "", nil)
	for _, want := range []string{"音轨：普通话", "音轨：粤语", "音轨：英语"} {
		if !embyTestHasTag(fallbackTags, want) {
			t.Errorf("fallback tags missing %q: %v", want, fallbackTags)
		}
	}
	genres := embyGenresOf(item)
	if len(genres) != 2 || genres[0] != "动作" || genres[1] != "科幻" {
		t.Errorf("genres = %v, want [动作 科幻]", genres)
	}

	// 外挂中文字幕也能产生中文字幕标签
	itemNoSub := &model.MediaItem{FileName: "movie.mkv"}
	subs := []externalSubtitle{{Language: "chi", DisplayTitle: "简体中文"}}
	if tags := deriveEmbyTags(itemNoSub, "", subs); !embyTestHasTag(tags, "中文字幕") {
		t.Errorf("external Chinese subtitle should add 中文字幕: %v", tags)
	}
}

func TestDeriveSceneTagsMandarinCantoneseUncertain(t *testing.T) {
	cases := []struct {
		name      string
		item      model.MediaItem
		mediaInfo string
		want      []string
		notWant   []string
	}{
		{
			name: "original zh is mandarin",
			item: model.MediaItem{OriginalLanguage: "zh"},
			want: []string{"普通话原声"},
		},
		{
			name:    "original cn is cantonese",
			item:    model.MediaItem{OriginalLanguage: "cn"},
			want:    []string{"粤语原声"},
			notWant: []string{"普通话原声"},
		},
		{
			name: "original yue is cantonese",
			item: model.MediaItem{OriginalLanguage: "yue"},
			want: []string{"粤语原声"},
		},
		{
			name:      "unknown original with cmn audio is mandarin",
			item:      model.MediaItem{},
			mediaInfo: `{"streams":[{"type":"Audio","codec":"aac","language":"cmn"}]}`,
			want:      []string{"普通话原声"},
		},
		{
			name:      "unknown original with yue audio is cantonese",
			item:      model.MediaItem{},
			mediaInfo: `{"streams":[{"type":"Audio","codec":"aac","language":"yue"}]}`,
			want:      []string{"粤语原声"},
			notWant:   []string{"普通话原声"},
		},
		{
			name:      "generic chi audio is uncertain",
			item:      model.MediaItem{},
			mediaInfo: `{"streams":[{"type":"Audio","codec":"aac","language":"chi"}]}`,
			notWant:   []string{"普通话原声", "粤语原声"},
		},
		{
			name:    "empty metadata is uncertain",
			item:    model.MediaItem{},
			notWant: []string{"普通话原声", "粤语原声"},
		},
		{
			name:    "conflicting zh original with yue-only spoken is uncertain",
			item:    model.MediaItem{OriginalLanguage: "zh", SpokenLanguages: "yue"},
			notWant: []string{"普通话原声"},
		},
		{
			name:    "non chinese original never gets chinese scene tag",
			item:    model.MediaItem{OriginalLanguage: "ja", SpokenLanguages: "cmn"},
			notWant: []string{"普通话原声", "粤语原声"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tags := deriveSceneTags(&c.item, c.mediaInfo)
			for _, w := range c.want {
				if !embyTestHasTag(tags, w) {
					t.Errorf("missing %q in %v", w, tags)
				}
			}
			for _, nw := range c.notWant {
				if embyTestHasTag(tags, nw) {
					t.Errorf("unexpected %q in %v", nw, tags)
				}
			}
		})
	}
}

func TestFilterEmbyItemsGenresTagsYears(t *testing.T) {
	items := []*embyItem{
		{Name: "A", Type: "Movie", Genres: []string{"动作", "科幻"}, Tags: []string{"经典", "普通话原声"}, ProductionYear: 2020},
		{Name: "B", Type: "Movie", Genres: []string{"喜剧"}, Tags: []string{"中文字幕"}, ProductionYear: 2019},
	}
	q := url.Values{}
	q.Set("Genres", "动作")
	q.Set("Tags", "经典")
	q.Set("Years", "2020,2019")
	c, _ := newEmbyTestContext("GET", "/Items?"+q.Encode(), "", "192.0.2.1:1234")
	got := filterEmbyItems(items, c)
	if len(got) != 1 || got[0].Name != "A" {
		t.Fatalf("filtered = %+v, want only A", got)
	}

	q = url.Values{}
	q.Set("Tags", "中文字幕|经典")
	q.Set("Years", "2019")
	c, _ = newEmbyTestContext("GET", "/Items?"+q.Encode(), "", "192.0.2.1:1234")
	got = filterEmbyItems(items, c)
	if len(got) != 1 || got[0].Name != "B" {
		t.Fatalf("filtered = %+v, want only B", got)
	}

	// 不匹配的筛选条件应返回空
	q = url.Values{}
	q.Set("Genres", "纪录片")
	c, _ = newEmbyTestContext("GET", "/Items?"+q.Encode(), "", "192.0.2.1:1234")
	if got := filterEmbyItems(items, c); len(got) != 0 {
		t.Fatalf("expected empty result, got %+v", got)
	}

	// CSV 解析兼容逗号/竖线/空白
	if got := embySplitCSV(" 动作, 科幻 |喜剧 "); strings.Join(got, "|") != "动作|科幻|喜剧" {
		t.Fatalf("embySplitCSV = %v", got)
	}
}

func TestEmbyRealityGenreMapsToVariety(t *testing.T) {
	admin, _ := setupEmbySecurityTest(t)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	tvPath := model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "电视剧", Path: "/TV"}
	moviePath := model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "电影", Path: "/Movies"}
	if err := db.CreateMediaScanPath(&tvPath); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateMediaScanPath(&moviePath); err != nil {
		t.Fatal(err)
	}
	realityTV := model.MediaItem{MediaType: model.MediaTypeVideo, ScanPathID: tvPath.ID, FolderPath: "/TV", FileName: "真人秀节目", ScrapedName: "真人秀节目", VideoType: "tv", IsFolder: true, Genre: "真人秀,脱口秀"}
	realityMovie := model.MediaItem{MediaType: model.MediaTypeVideo, ScanPathID: moviePath.ID, FolderPath: "/Movies", FileName: "RealityShow.mkv", ScrapedName: "RealityShow", VideoType: "movie", Genre: "reality"}
	normalTV := model.MediaItem{MediaType: model.MediaTypeVideo, ScanPathID: tvPath.ID, FolderPath: "/TV", FileName: "普通剧", ScrapedName: "普通剧", VideoType: "tv", IsFolder: true, Genre: "剧情"}
	for _, it := range []*model.MediaItem{&realityTV, &realityMovie, &normalTV} {
		if err := db.CreateOrUpdateMediaItem(it); err != nil {
			t.Fatal(err)
		}
	}

	lib := loadEmbyLibrary(admin)
	for _, c := range []struct {
		item *model.MediaItem
		want string
	}{
		{&realityTV, embyLibVariety},
		{&realityMovie, embyLibVariety},
		{&normalTV, embyLibTV},
	} {
		if got := lib.libraryOf(c.item); got != c.want {
			t.Errorf("libraryOf(%q) = %q, want %q", c.item.FileName, got, c.want)
		}
	}
	// 加载时预解析结果同样生效：扫描路径为 TV 的真人秀应归入综艺库
	if got := lib.itemLibraries[realityTV.ID]; got != embyLibVariety {
		t.Errorf("itemLibraries[realityTV] = %q, want %q", got, embyLibVariety)
	}
	if got := lib.itemLibraries[normalTV.ID]; got != embyLibTV {
		t.Errorf("itemLibraries[normalTV] = %q, want %q", got, embyLibTV)
	}
	// libraryOf 对未预加载的条目也应按 Genre 解析
	unresolved := &model.MediaItem{ID: 999999, Genre: "Reality, Talk Show", VideoType: "tv", IsFolder: true}
	if got := lib.libraryOf(unresolved); got != embyLibVariety {
		t.Errorf("libraryOf(unresolved reality) = %q, want %q", got, embyLibVariety)
	}
	unresolvedNon := &model.MediaItem{ID: 999998, Genre: "Surreal, RealityTV", VideoType: "tv", IsFolder: true}
	if got := lib.libraryOf(unresolvedNon); got != embyLibTV {
		t.Errorf("libraryOf(unresolved substring genre) = %q, want %q", got, embyLibTV)
	}
}

func TestIsRealityGenreItemTokenParsing(t *testing.T) {
	cases := []struct {
		genre string
		want  bool
	}{
		{"真人秀,脱口秀", true},
		{"真人秀", true},
		{"Reality", true},
		{"reality", true},
		{"REALITY", true},
		{"剧情，Reality；喜剧", true},
		{"剧情、真人秀", true},
		{"真人秀; 音乐", true},
		{"真人秀节目", false},
		{"RealityTV", false},
		{"Surreal", false},
		{"剧情,喜剧", false},
		{"", false},
	}
	for _, c := range cases {
		it := &model.MediaItem{Genre: c.genre}
		if got := isRealityGenreItem(it); got != c.want {
			t.Errorf("isRealityGenreItem(%q) = %v, want %v", c.genre, got, c.want)
		}
	}
	if isRealityGenreItem(nil) {
		t.Error("isRealityGenreItem(nil) = true, want false")
	}
}

func TestLibraryCoverIcons(t *testing.T) {
	for _, id := range []string{embyLibMovie, embyLibTV, embyLibAnime, embyLibVariety, embyLibMusic} {
		if libraryCoverTag(id) == "" || len(embyLibraryCovers[id]) == 0 {
			t.Fatalf("library %s missing cover icon", id)
		}
	}
	if libraryCoverTag("lib-unknown") != "" {
		t.Fatal("unknown library should have no cover tag")
	}
	lib := &embyLibrary{scanPathLibraries: map[uint]string{}, itemLibraries: map[uint]string{}}
	for _, v := range lib.viewItems() {
		if v.ImageTags["Primary"] == "" {
			t.Fatalf("view %s missing Primary tag", v.Name)
		}
	}
}

func TestClassifyVideoLibrary(t *testing.T) {
	paths := map[uint]string{0: embyLibVariety, 1: embyLibAnime}
	for _, tc := range []struct {
		name         string
		item         *model.MediaItem
		cached, want string
	}{
		{"nil", nil, "", embyLibTV},
		{"reality overrides cache", &model.MediaItem{Genre: "Drama,REALITY", ScanPathID: 1}, embyLibMovie, embyLibVariety},
		{"reality overrides path", &model.MediaItem{Genre: "真人秀", ScanPathID: 1}, "", embyLibVariety},
		{"cached", &model.MediaItem{ScanPathID: 1}, embyLibTV, embyLibTV},
		{"path overrides type", &model.MediaItem{ScanPathID: 1, VideoType: "movie", Genre: "Unreality"}, "", embyLibAnime},
		{"type overrides folder", &model.MediaItem{ScanPathID: 2, VideoType: "movie", IsFolder: true}, "", embyLibMovie},
		{"folder", &model.MediaItem{IsFolder: true}, "", embyLibTV},
		{"file", &model.MediaItem{}, "", embyLibMovie},
	} {
		if got := classifyVideoLibrary(tc.item, tc.cached, paths); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
