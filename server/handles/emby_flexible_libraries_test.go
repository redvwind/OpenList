package handles

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sort"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func flexibleVideoDefByID(defs []embyVideoLibraryDef, id string) (embyVideoLibraryDef, bool) {
	for _, def := range defs {
		if def.ID == id {
			return def, true
		}
	}
	return embyVideoLibraryDef{}, false
}

func TestResolveVideoLibraryDefinitionsFlexible(t *testing.T) {
	paths := []model.MediaScanPath{
		{ID: 1, MediaType: model.MediaTypeVideo, Name: "Manju", Path: "/115/Private/Manju",
			LibraryName: "  漫剧  ", LibraryType: " TVSHOWS ", LibrarySort: 50, LibraryCover: " manju "},
		{ID: 2, MediaType: model.MediaTypeVideo, Name: "Manju2", Path: "/115/Manju2",
			LibraryName: "漫剧", LibraryType: "tvshows", LibrarySort: 25, LibraryCover: "https://example.com/manju.jpg"},
		{ID: 3, MediaType: model.MediaTypeVideo, Name: "电影", Path: "/Movies",
			LibraryName: "电影", LibraryType: "mixed", LibrarySort: 5, LibraryCover: "https://example.com/movie.jpg"},
		{ID: 4, MediaType: model.MediaTypeVideo, Name: "Anime", Path: "/Anime",
			LibraryName: "动漫（含剧场版）"},
		{ID: 5, MediaType: model.MediaTypeVideo, Name: "Mixed", Path: "/mixed",
			LibraryName: "混合库", LibraryType: " MIXED "},
		{ID: 6, MediaType: model.MediaTypeVideo, Name: "电影自定", Path: "/custom",
			LibraryName: "电影自定"},
		{ID: 7, MediaType: model.MediaTypeVideo, Name: "Misc", Path: "/misc",
			LibraryName: "无类型"},
		{ID: 8, MediaType: model.MediaTypeVideo, Name: "电视剧", Path: "/TV"},
	}
	defs, pathLibraries, pathExplicit := resolveVideoLibraryDefinitions(paths)

	manjuID := customVideoLibraryID("漫剧", "tvshows")
	if manjuID != "lib-custom-62fa54edb12be548" {
		t.Fatalf("custom video library ID = %q, want stable hash", manjuID)
	}
	manju, ok := flexibleVideoDefByID(defs, manjuID)
	if !ok {
		t.Fatalf("missing custom library %s in %+v", manjuID, defs)
	}
	if manju.Name != "漫剧" || manju.CollectionType != "tvshows" || manju.ViewType != "tvshows" {
		t.Errorf("merged manju def = %+v", manju)
	}
	if manju.Sort != 25 {
		t.Errorf("merged manju sort = %d, want smallest non-zero 25", manju.Sort)
	}
	if manju.Cover != "manju" {
		t.Errorf("merged manju cover = %q, want first non-empty cover", manju.Cover)
	}
	if pathLibraries[1] != manjuID || pathLibraries[2] != manjuID {
		t.Errorf("manju path mapping = %d:%q %d:%q", 1, pathLibraries[1], 2, pathLibraries[2])
	}
	if !pathExplicit[1] || !pathExplicit[2] || !pathExplicit[3] {
		t.Errorf("explicit flags not set: %+v", pathExplicit)
	}

	movie, ok := flexibleVideoDefByID(defs, embyLibMovie)
	if !ok {
		t.Fatal("missing legacy movie def")
	}
	if movie.Name != "电影" || movie.CollectionType != "movies" || movie.Sort != 5 || movie.Cover != "https://example.com/movie.jpg" {
		t.Errorf("legacy alias def = %+v", movie)
	}
	if pathLibraries[3] != embyLibMovie {
		t.Errorf("alias path lib = %q, want %q", pathLibraries[3], embyLibMovie)
	}
	anime, ok := flexibleVideoDefByID(defs, embyLibAnime)
	if !ok || anime.Name != "动漫（含剧场版）" || anime.CollectionType != "tvshows" || anime.Cover != "anime" || anime.Sort != 30 {
		t.Errorf("alias anime def = %+v ok=%v", anime, ok)
	}
	if _, ok := flexibleVideoDefByID(defs, customVideoLibraryID("动漫（含剧场版）", "tvshows")); ok {
		t.Error("legacy anime alias forked into a custom library")
	}

	mixedID := customVideoLibraryID("混合库", "mixed")
	mixed, ok := flexibleVideoDefByID(defs, mixedID)
	if !ok {
		t.Fatalf("missing mixed library %s", mixedID)
	}
	if mixed.CollectionType != "mixed" || mixed.ViewType != "" || len(mixed.Subviews) != 0 || mixed.Sort != 100 || mixed.Cover != "" {
		t.Errorf("mixed def = %+v", mixed)
	}

	movieCustomID := customVideoLibraryID("电影自定", "movies")
	movieCustom, ok := flexibleVideoDefByID(defs, movieCustomID)
	if !ok {
		t.Fatalf("missing inferred movies library %s in %+v", movieCustomID, defs)
	}
	if movieCustom.CollectionType != "movies" || movieCustom.ViewType != "movies" || len(movieCustom.Subviews) != 1 || movieCustom.Subviews[0] != "movies" {
		t.Errorf("inferred movies def = %+v", movieCustom)
	}

	defaultTV, ok := flexibleVideoDefByID(defs, customVideoLibraryID("无类型", "tvshows"))
	if !ok || defaultTV.CollectionType != "tvshows" || defaultTV.Sort != 100 {
		t.Errorf("default inferred tv def = %+v ok=%v", defaultTV, ok)
	}
	if pathLibraries[8] != embyLibTV || pathExplicit[8] {
		t.Errorf("legacy TV path mapping=%q explicit=%v", pathLibraries[8], pathExplicit[8])
	}
	for i := 1; i < len(defs); i++ {
		if defs[i-1].Sort > defs[i].Sort {
			t.Fatalf("defs not sorted by sort: %+v", defs)
		}
	}

	tie := []embyVideoLibraryDef{
		{ID: "lib-z", Name: "B", Sort: 5},
		{ID: "lib-b", Name: "A", Sort: 5},
		{ID: "lib-a", Name: "A", Sort: 5},
	}
	sortVideoLibraryDefs(tie)
	got := []string{tie[0].ID, tie[1].ID, tie[2].ID}
	want := []string{"lib-a", "lib-b", "lib-z"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("tie sort order = %v, want %v", got, want)
		}
	}
}

func TestEmbyExplicitVideoLibraryClassificationAndChildren(t *testing.T) {
	admin, _ := setupEmbySecurityTest(t)
	resetEmbySnapshots()
	resetEmbyImageCache()
	t.Cleanup(resetEmbyImageCache)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	privatePath := model.MediaScanPath{
		MediaType: model.MediaTypeVideo, Name: "漫剧", Path: "/115/Private/Manju",
		LibraryName: "漫剧", LibraryType: "tvshows", LibraryCover: "manju",
	}
	legacyTVPath := model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "电视剧", Path: "/TV"}
	for _, p := range []*model.MediaScanPath{&privatePath, &legacyTVPath} {
		if err := db.CreateMediaScanPath(p); err != nil {
			t.Fatal(err)
		}
	}
	privateReality := model.MediaItem{
		MediaType: model.MediaTypeVideo, ScanPathID: privatePath.ID,
		FolderPath: privatePath.Path, FileName: "私密真人秀", ScrapedName: "私密真人秀",
		VideoType: "tv", IsFolder: true, Genre: "真人秀",
	}
	privateMovie := model.MediaItem{
		MediaType: model.MediaTypeVideo, ScanPathID: privatePath.ID,
		FolderPath: privatePath.Path, FileName: "PrivateMovie.mkv", ScrapedName: "私密电影",
		VideoType: "movie", Genre: "动作",
	}
	legacyReality := model.MediaItem{
		MediaType: model.MediaTypeVideo, ScanPathID: legacyTVPath.ID,
		FolderPath: legacyTVPath.Path, FileName: "LegacyReality", ScrapedName: "老真人秀",
		VideoType: "tv", IsFolder: true, Genre: "Reality",
	}
	legacyNormal := model.MediaItem{
		MediaType: model.MediaTypeVideo, ScanPathID: legacyTVPath.ID,
		FolderPath: legacyTVPath.Path, FileName: "NormalTV", ScrapedName: "普通剧",
		VideoType: "tv", IsFolder: true, Genre: "剧情",
	}
	for _, it := range []*model.MediaItem{&privateReality, &privateMovie, &legacyReality, &legacyNormal} {
		if err := db.CreateOrUpdateMediaItem(it); err != nil {
			t.Fatal(err)
		}
	}

	lib := loadEmbyLibrary(admin)
	customID := customVideoLibraryID("漫剧", "tvshows")
	if got := lib.itemLibraries[privateReality.ID]; got != customID {
		t.Errorf("explicit reality item library = %q, want %q (must beat genre override)", got, customID)
	}
	if got := lib.itemLibraries[privateMovie.ID]; got != customID {
		t.Errorf("explicit movie item library = %q, want %q", got, customID)
	}
	if got := lib.itemLibraries[legacyReality.ID]; got != embyLibVariety {
		t.Errorf("legacy reality item library = %q, want %q", got, embyLibVariety)
	}
	if got := lib.itemLibraries[legacyNormal.ID]; got != embyLibTV {
		t.Errorf("legacy normal item library = %q, want %q", got, embyLibTV)
	}
	if got := lib.libraryOf(&privateReality); got != customID {
		t.Errorf("libraryOf explicit reality = %q, want %q", got, customID)
	}

	children := lib.childrenOf(customID)
	if len(children) != 2 {
		t.Fatalf("custom children = %d, want 2 (movie + series)", len(children))
	}
	names := map[string]bool{}
	for _, ch := range children {
		if ch.ParentId != lib.guid(customID) {
			t.Errorf("custom child %s ParentId = %q, want %q", ch.Name, ch.ParentId, lib.guid(customID))
		}
		names[ch.Name] = true
	}
	if !names["私密真人秀"] || !names["私密电影"] || names["老真人秀"] {
		t.Errorf("custom children names = %v", names)
	}
	if got := lib.childrenOf(lib.guid(customID)); len(got) != 2 {
		t.Errorf("custom children by numeric ParentId = %d, want 2", len(got))
	}
	legacyChildren := lib.childrenOf(embyLibTV)
	if len(legacyChildren) != 1 || legacyChildren[0].Name != "普通剧" {
		t.Errorf("legacy TV children = %+v, want only 普通剧", legacyChildren)
	}
	varietyChildren := lib.childrenOf(embyLibVariety)
	if len(varietyChildren) != 1 || varietyChildren[0].Name != "老真人秀" {
		t.Errorf("legacy variety children = %+v, want only 老真人秀", varietyChildren)
	}
}

func TestEmbyFlexibleLibraryVisibility(t *testing.T) {
	_, _ = setupEmbySecurityTest(t)
	resetEmbySnapshots()
	resetEmbyImageCache()
	t.Cleanup(resetEmbyImageCache)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	createUser := func(username, basePath string) *model.User {
		u := &model.User{Username: username, BasePath: basePath, Role: model.GENERAL}
		if err := db.CreateUser(u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	uAll := createUser("flex-all", "/115")
	uMedia := createUser("flex-media", "/115/Media")
	uPrivate := createUser("flex-private", "/115/Private/Manju")

	legacy := []model.MediaScanPath{
		{MediaType: model.MediaTypeVideo, Name: "电影", Path: "/115/Media/Movies"},
		{MediaType: model.MediaTypeVideo, Name: "电视剧", Path: "/115/Media/TV"},
		{MediaType: model.MediaTypeVideo, Name: "动漫", Path: "/115/Media/Anime"},
		{MediaType: model.MediaTypeVideo, Name: "综艺", Path: "/115/Media/Variety"},
	}
	privatePath := model.MediaScanPath{
		MediaType: model.MediaTypeVideo, Name: "漫剧", Path: "/115/Private/Manju",
		LibraryName: "漫剧", LibraryType: "tvshows", LibraryCover: "manju",
	}
	for i := range legacy {
		if err := db.CreateMediaScanPath(&legacy[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.CreateMediaScanPath(&privatePath); err != nil {
		t.Fatal(err)
	}
	publicMovie := model.MediaItem{
		MediaType: model.MediaTypeVideo, ScanPathID: legacy[0].ID,
		FolderPath: legacy[0].Path, FileName: "Public.mkv", ScrapedName: "公开电影", VideoType: "movie",
	}
	privateSeries := model.MediaItem{
		MediaType: model.MediaTypeVideo, ScanPathID: privatePath.ID,
		FolderPath: privatePath.Path, FileName: "私密剧", ScrapedName: "私密剧", VideoType: "tv", IsFolder: true,
	}
	for _, it := range []*model.MediaItem{&publicMovie, &privateSeries} {
		if err := db.CreateOrUpdateMediaItem(it); err != nil {
			t.Fatal(err)
		}
	}
	customID := customVideoLibraryID("漫剧", "tvshows")
	legacyIDs := []string{embyLibMovie, embyLibTV, embyLibAnime, embyLibVariety}

	viewIDs := func(lib *embyLibrary) []string {
		var ids []string
		for _, v := range lib.viewItems() {
			ids = append(ids, lib.origID(v.Id))
		}
		sort.Strings(ids)
		return ids
	}
	assertViews := func(name string, lib *embyLibrary, want []string) {
		got := viewIDs(lib)
		sort.Strings(want)
		if len(got) != len(want) {
			t.Fatalf("%s views = %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s views = %v, want %v", name, got, want)
			}
		}
	}

	allLib := loadEmbyLibrary(uAll)
	allWant := append(append([]string{}, legacyIDs...), customID)
	assertViews("base /115", allLib, allWant)

	mediaLib := loadEmbyLibrary(uMedia)
	assertViews("base /115/Media", mediaLib, append([]string{}, legacyIDs...))
	if len(mediaLib.videos) != 1 || mediaLib.videos[0].ID != publicMovie.ID {
		t.Errorf("Media videos = %+v, want only public movie", mediaLib.videos)
	}
	if got := mediaLib.childrenOf(customID); len(got) != 0 {
		t.Errorf("Media custom children = %d, want 0", len(got))
	}

	privateLib := loadEmbyLibrary(uPrivate)
	assertViews("base private only", privateLib, []string{customID})
	if len(privateLib.videos) != 1 || privateLib.videos[0].ID != privateSeries.ID {
		t.Errorf("private-only videos = %+v, want only private series", privateLib.videos)
	}
	if got := privateLib.childrenOf(customID); len(got) != 1 || got[0].Name != "私密剧" {
		t.Errorf("private-only custom children = %+v, want 私密剧", got)
	}
	for _, legacyID := range legacyIDs {
		if got := privateLib.childrenOf(legacyID); len(got) != 0 {
			t.Errorf("private-only legacy %s children = %+v, want none", legacyID, got)
		}
	}
}

func TestEmbyFlexibleNoVideoScanPathsShowsLegacyFour(t *testing.T) {
	admin, _ := setupEmbySecurityTest(t)
	resetEmbySnapshots()
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	lib := loadEmbyLibrary(admin)
	views := lib.viewItems()
	if len(views) != 4 {
		t.Fatalf("no-scan-path view count = %d, want fresh-install legacy four", len(views))
	}
	got := map[string]bool{}
	for _, v := range views {
		got[lib.origID(v.Id)] = true
	}
	for _, id := range []string{embyLibMovie, embyLibTV, embyLibAnime, embyLibVariety} {
		if !got[id] {
			t.Errorf("missing legacy view %s in %v", id, got)
		}
	}
}

func TestMediaScanPathLibraryFieldsAPI(t *testing.T) {
	setupEmbySecurityTest(t)
	resetEmbyImageCache()
	t.Cleanup(resetEmbyImageCache)

	rec := invokeHandler(t, nil, map[string]any{
		"media_type":    model.MediaTypeVideo,
		"name":          "Manju",
		"path":          "/115/Private/Manju",
		"library_name":  "  漫剧  ",
		"library_type":  " TVSHOWS ",
		"library_sort":  55,
		"library_cover": "  manju ",
	}, CreateMediaScanPath)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Code int                 `json:"code"`
		Data model.MediaScanPath `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Code != 200 || created.Data.ID == 0 {
		t.Fatalf("create response = %s", rec.Body.String())
	}
	stored, err := db.GetMediaScanPath(created.Data.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LibraryName != "漫剧" || stored.LibraryType != "tvshows" || stored.LibrarySort != 55 || stored.LibraryCover != "manju" {
		t.Fatalf("created scan path library fields = %+v", stored)
	}

	rec = invokeHandler(t, nil, map[string]any{
		"id":            stored.ID,
		"name":          "Manju2",
		"path":          stored.Path,
		"library_name":  "  自定义库  ",
		"library_type":  "  INVALID  ",
		"library_sort":  7,
		"library_cover": "  https://example.com/cover.jpg  ",
	}, UpdateMediaScanPath)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d body=%s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Code != 200 {
		t.Fatalf("update response = %s", rec.Body.String())
	}
	stored, err = db.GetMediaScanPath(stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LibraryName != "自定义库" || stored.LibraryType != "" || stored.LibrarySort != 7 || stored.LibraryCover != "https://example.com/cover.jpg" {
		t.Fatalf("updated scan path library fields = %+v", stored)
	}
	if stored.Name != "Manju2" || stored.Path != "/115/Private/Manju" {
		t.Fatalf("updated scan path base fields = %+v", stored)
	}
}

func TestMediaScanPathLibraryFieldsImportRoundTrip(t *testing.T) {
	setupEmbySecurityTest(t)
	existing := model.MediaScanPath{
		MediaType: model.MediaTypeVideo, Name: "old", Path: "/roundtrip/old",
		LibraryName: "旧库", LibraryType: "movies", LibrarySort: 1, LibraryCover: "movie",
	}
	if err := db.CreateMediaScanPath(&existing); err != nil {
		t.Fatal(err)
	}
	incoming := []model.MediaScanPath{
		{
			ID: 9001, MediaType: model.MediaTypeVideo, Name: "updated", Path: existing.Path,
			LibraryName: "漫剧", LibraryType: "tvshows", LibrarySort: 9, LibraryCover: "https://example.com/import.jpg",
		},
		{
			ID: 9002, MediaType: model.MediaTypeVideo, Name: "new", Path: "/roundtrip/new",
			LibraryName: "新库", LibraryType: "mixed", LibrarySort: 3, LibraryCover: "manju",
		},
	}
	raw, err := json.Marshal(incoming)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []model.MediaScanPath
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	idMap, created, updated, err := db.ImportMediaScanPaths(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if created != 1 || updated != 1 || idMap[9001] != existing.ID || idMap[9002] == 0 {
		t.Fatalf("import result created=%d updated=%d idMap=%v", created, updated, idMap)
	}
	gotExisting, err := db.GetMediaScanPath(existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotExisting.Name != "updated" || gotExisting.LibraryName != "漫剧" || gotExisting.LibraryType != "tvshows" ||
		gotExisting.LibrarySort != 9 || gotExisting.LibraryCover != "https://example.com/import.jpg" {
		t.Errorf("imported existing scan path = %+v", gotExisting)
	}
	gotNew, err := db.GetMediaScanPath(idMap[9002])
	if err != nil {
		t.Fatal(err)
	}
	if gotNew.Name != "new" || gotNew.LibraryName != "新库" || gotNew.LibraryType != "mixed" ||
		gotNew.LibrarySort != 3 || gotNew.LibraryCover != "manju" {
		t.Errorf("imported new scan path = %+v", gotNew)
	}
}

func TestEmbyFlexibleLibraryCovers(t *testing.T) {
	_, _ = setupEmbySecurityTest(t)
	resetEmbySnapshots()
	resetEmbyImageCache()
	t.Cleanup(resetEmbyImageCache)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	manjuPath := model.MediaScanPath{
		MediaType: model.MediaTypeVideo, Name: "Manju", Path: "/manju",
		LibraryName: "漫剧", LibraryType: "tvshows", LibraryCover: "manju",
	}
	urlPath := model.MediaScanPath{
		MediaType: model.MediaTypeVideo, Name: "URL", Path: "/url",
		LibraryName: "网图库", LibraryType: "movies", LibraryCover: "https://example.com/cover.jpg",
	}
	defaultMoviePath := model.MediaScanPath{
		MediaType: model.MediaTypeVideo, Name: "DefaultMovie", Path: "/default-movie",
		LibraryName: "默认电影", LibraryType: "movies",
	}
	defaultTVPath := model.MediaScanPath{
		MediaType: model.MediaTypeVideo, Name: "DefaultTV", Path: "/default-tv",
		LibraryName: "默认剧集", LibraryType: "tvshows",
	}
	for _, p := range []*model.MediaScanPath{&manjuPath, &urlPath, &defaultMoviePath, &defaultTVPath} {
		if err := db.CreateMediaScanPath(p); err != nil {
			t.Fatal(err)
		}
	}
	resetEmbyImageLibraryDefsCache()

	paths, err := db.ListMediaScanPaths(model.MediaTypeVideo)
	if err != nil {
		t.Fatal(err)
	}
	defs, _, _ := resolveVideoLibraryDefinitions(paths)
	manjuID := customVideoLibraryID("漫剧", "tvshows")
	urlID := customVideoLibraryID("网图库", "movies")
	defaultMovieID := customVideoLibraryID("默认电影", "movies")
	defaultTVID := customVideoLibraryID("默认剧集", "tvshows")

	manjuDef, ok := flexibleVideoDefByID(defs, manjuID)
	if !ok {
		t.Fatal("missing manju def")
	}
	manjuTag := videoLibraryCoverTag(manjuDef)
	if manjuTag == "" || manjuTag != libraryCoverAssetTag("manju") || len(embyLibraryCoverAssets["manju"]) == 0 {
		t.Fatalf("manju cover tag=%q assetLen=%d", manjuTag, len(embyLibraryCoverAssets["manju"]))
	}
	if got := libraryCoverTag(manjuID); got != manjuTag {
		t.Fatalf("libraryCoverTag(custom) = %q, want %q", got, manjuTag)
	}

	urlDef, ok := flexibleVideoDefByID(defs, urlID)
	if !ok {
		t.Fatal("missing url def")
	}
	urlTag := videoLibraryCoverTag(urlDef)
	if urlTag == "" || urlTag != hashLibraryCoverData([]byte("https://example.com/cover.jpg")) {
		t.Fatalf("url cover tag = %q", urlTag)
	}
	if got := libraryCoverTag(urlID); got != urlTag {
		t.Fatalf("libraryCoverTag(url) = %q, want %q", got, urlTag)
	}
	if got := videoLibraryCoverTag(embyVideoLibraryDef{CollectionType: "movies"}); got != libraryCoverAssetTag("movie") {
		t.Errorf("empty movie cover tag = %q, want movie asset", got)
	}
	if got := videoLibraryCoverTag(embyVideoLibraryDef{CollectionType: "tvshows"}); got != libraryCoverAssetTag("tv") {
		t.Errorf("empty tv cover tag = %q, want tv asset", got)
	}
	if _, ok := flexibleVideoDefByID(defs, defaultMovieID); !ok {
		t.Errorf("missing default movie custom def %s", defaultMovieID)
	}
	if _, ok := flexibleVideoDefByID(defs, defaultTVID); !ok {
		t.Errorf("missing default TV custom def %s", defaultTVID)
	}

	setEmbySecuritySetting(conf.MediaEmbyRequireImageTag, "true")
	for _, id := range []string{manjuID, embyNumericID(manjuID), embyGUID(manjuID)} {
		w := embyImageRequest(id, "/?tag="+manjuTag)
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), embyLibraryCoverAssets["manju"]) {
			t.Errorf("manju cover %s status=%d bodyLen=%d, want 200 manju PNG", id, w.Code, w.Body.Len())
		}
		w = embyImageRequest(id, "/?tag=wrong")
		if w.Code != http.StatusUnauthorized {
			t.Errorf("manju cover %s wrong tag status = %d, want 401", id, w.Code)
		}
	}
	w := embyImageRequest(urlID, "/?tag="+urlTag)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://example.com/cover.jpg" {
		t.Errorf("url cover status=%d location=%q, want 302 redirect", w.Code, w.Header().Get("Location"))
	}
	w = embyImageRequest(urlID, "/?tag=wrong")
	if w.Code != http.StatusUnauthorized {
		t.Errorf("url cover wrong tag status = %d, want 401", w.Code)
	}
}
