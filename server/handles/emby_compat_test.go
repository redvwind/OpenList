package handles

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/gin-gonic/gin"
)

func TestEmbyArtworkCompatibilityRoutes(t *testing.T) {
	movie, noCover, series := setupEmbyImageCacheTest(t)
	user, err := db.GetUserByName("alice")
	if err != nil {
		t.Fatal(err)
	}
	const token = "compat-routes-token"
	if err := db.CreateEmbyDevice(&model.EmbyDevice{UserID: user.ID, DeviceID: "compat-routes", TokenHash: media.HashToken(token), LastSeenAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	resetEmbySnapshots()
	t.Cleanup(resetEmbySnapshots)
	setEmbySecuritySetting(conf.MediaEnabled, "true")
	setEmbySecuritySetting(conf.MediaEmbyEnabled, "true")
	setEmbySecuritySetting(conf.MediaEmbyRequireImageTag, "false")
	r := gin.New()
	r.GET("/@emby/*path", EmbyAPI)
	get := func(path string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/@emby"+path, nil)
		if auth {
			req.Header.Set("X-Emby-Token", token)
		}
		r.ServeHTTP(w, req)
		return w
	}
	checkImage := func(id, query string, code int, location string) {
		t.Helper()
		w := get("/Items/"+id+"/Images/Primary"+query, false)
		if w.Code != code || w.Header().Get("Location") != location {
			t.Fatalf("image %s%s status=%d location=%q", id, query, w.Code, w.Header().Get("Location"))
		}
	}
	movieID := embyNumericID(fmt.Sprintf("mv-%d", movie.ID))
	checkImage(movieID, "", 302, "/img/t/p/w500/movie.jpg")
	checkImage(movieID, "?tag="+embyImageTag(&movie), 302, "/img/t/p/w500/movie.jpg")
	checkImage(embyNumericID(fmt.Sprintf("mv-%d", noCover.ID)), "", 404, "")
	checkImage(embyNumericID("mv-999999"), "", 404, "")

	// The second episode advertises different own artwork. Its related tags
	// must still match the first row used by the series and season image URLs.
	other := model.MediaItem{MediaType: model.MediaTypeVideo, FolderPath: "/TV", FileName: "S01E02.mkv", ScrapedName: series.ScrapedName,
		VideoType: "tv", Season: 1, Episode: 2, Cover: "https://image.tmdb.org/t/p/w500/episode.jpg"}
	if err := db.CreateOrUpdateMediaItem(&other); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveMediaUserData(&model.MediaUserData{UserID: user.ID, ItemID: other.ID, EpisodeIndex: 2, PositionTicks: 6000}); err != nil {
		t.Fatal(err)
	}
	read := func(path string, dest any) {
		t.Helper()
		w := get(path, true)
		if w.Code != 200 {
			t.Fatalf("%s status=%d body=%s", path, w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
			t.Fatal(err)
		}
	}
	userPath := fmt.Sprintf("/Users/%d", user.ID)
	var resume, items, nextUp embyQueryResult
	read(userPath+"/Items/Resume", &resume)
	read(userPath+"/Items?Recursive=true&IncludeItemTypes=Episode&Fields=Overview", &items)
	read("/Shows/NextUp", &nextUp)
	wantPoster := embyImageTag(&series)
	if len(resume.Items) != 1 || resume.Items[0].ImageTags["Primary"] != embyImageTag(&other) {
		t.Fatalf("missing episode in Resume: %+v", resume.Items)
	}
	for i, result := range []embyQueryResult{resume, items, nextUp} {
		if len(result.Items) == 0 {
			t.Fatalf("empty result at index %d", i)
		}
		for _, item := range result.Items {
			if item.SeriesId == "" || item.ParentId == "" || item.ParentId == item.SeriesId || item.SeriesPrimaryImageTag != wantPoster || item.ParentPrimaryImageTag != wantPoster || item.ParentPrimaryImageItemId != item.ParentId {
				t.Fatalf("invalid relationships in episode %+v", item)
			}
		}
	}
	item := resume.Items[0]
	checkImage(item.SeriesId, "", 302, "/img/t/p/w500/series.jpg")
	setEmbySecuritySetting(conf.MediaEmbyRequireImageTag, "true")
	checkImage(item.SeriesId, "", 401, "")
	checkImage(item.SeriesId, "?tag=wrong", 401, "")
	checkImage(item.SeriesId, "?tag="+item.SeriesPrimaryImageTag, 302, "/img/t/p/w500/series.jpg")
	checkImage(item.ParentId, "?tag="+item.ParentPrimaryImageTag, 302, "/img/t/p/w500/series.jpg")
	if w := get("/Items/"+item.SeriesId+"/Images/Primary?api_key="+token, false); w.Code != 302 {
		t.Fatalf("strict mode api_key status=%d", w.Code)
	}

	var latest []*embyItem
	read(userPath+"/Items/Latest?ParentId="+embyNumericID(embyLibTV), &latest)
	if len(latest) != 1 || latest[0].ImageTags["Primary"] != wantPoster || latest[0].ParentPrimaryImageTag == "" || latest[0].ParentPrimaryImageItemId != latest[0].ParentId {
		t.Fatalf("wrong series in Latest: %+v", latest)
	}
	var search struct{ SearchHints []*embyItem }
	read("/Search/Hints?IncludeItemTypes=Series", &search)
	if len(search.SearchHints) != 1 || search.SearchHints[0].ParentPrimaryImageTag != latest[0].ParentPrimaryImageTag || search.SearchHints[0].ParentPrimaryImageItemId != latest[0].ParentId {
		t.Fatalf("wrong series in search: %+v", search.SearchHints)
	}
	var views, section embyQueryResult
	read(userPath+"/Views", &views)
	read(userPath+"/Sections/userviews/Items", &section)
	if views.TotalRecordCount == 0 || !reflect.DeepEqual(views, section) {
		t.Fatalf("Views and the Home library section differ: %+v vs %+v", views, section)
	}
}

func TestEmbyViewsCountsMatchBrowse(t *testing.T) {
	_, user := setupEmbySecurityTest(t)
	user.BasePath = "/Media"
	for _, mt := range []model.MediaType{model.MediaTypeVideo, model.MediaTypeMusic} {
		if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: mt, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	// The first scan path contributes to the same library but its cover is outside the user's scope.
	hiddenPath := model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "Private", Path: "/Private", LibraryName: "Mixed", LibraryType: "mixed", LibraryCover: "https://example.org/private.jpg"}
	if err := db.CreateMediaScanPath(&hiddenPath); err != nil {
		t.Fatal(err)
	}
	p := model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "Mixed", Path: "/Media/Mixed", LibraryName: "Mixed", LibraryType: "mixed", LibrarySort: 3}
	if err := db.CreateMediaScanPath(&p); err != nil {
		t.Fatal(err)
	}
	checkEmptyMusic := func(want int) {
		t.Helper()
		views, err := loadEmbyViewItems(user)
		if err != nil {
			t.Fatal(err)
		}
		if len(views) != want || views[0].ImageTags["Primary"] == hashLibraryCoverData([]byte(hiddenPath.LibraryCover)) {
			t.Fatalf("unexpected views or inaccessible cover: %+v", views)
		}
		if want == 2 && (views[1].CollectionType != "music" || views[1].ChildCount != 0) {
			t.Fatalf("expected empty music library: %+v", views[1])
		}
	}
	checkEmptyMusic(1)
	if err := db.CreateMediaScanPath(&model.MediaScanPath{MediaType: model.MediaTypeMusic, Name: "Music", Path: "/Media/Music"}); err != nil {
		t.Fatal(err)
	}
	checkEmptyMusic(2)
	for _, it := range []model.MediaItem{
		{ScanPathID: p.ID, MediaType: model.MediaTypeVideo, FolderPath: p.Path, FileName: "A.mkv", ExternalID: "tmdb:01"},
		{ScanPathID: p.ID, MediaType: model.MediaTypeVideo, FolderPath: p.Path, FileName: "B.mkv", ExternalID: "tmdb:1"},
		{ScanPathID: p.ID, MediaType: model.MediaTypeVideo, FolderPath: p.Path, FileName: "C.mkv", ScrapedName: "Show", VideoType: "tv"},
		{ScanPathID: p.ID, MediaType: model.MediaTypeVideo, FolderPath: p.Path, FileName: "D.mkv", ScrapedName: "show", VideoType: "tv"},
		{ScanPathID: p.ID, MediaType: model.MediaTypeVideo, FolderPath: p.Path, FileName: "hidden.mkv", Hidden: true},
		{ScanPathID: p.ID, MediaType: model.MediaTypeVideo, FolderPath: "/Outside", FileName: "outside.mkv"},
		{MediaType: model.MediaTypeMusic, FolderPath: "/Media/Music", FileName: "A.flac", AlbumName: "Album"},
		{MediaType: model.MediaTypeMusic, FolderPath: "/Media/Music", FileName: "B.flac", AlbumName: "album"},
	} {
		if err := db.CreateOrUpdateMediaItem(&it); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantVideo int) {
		t.Helper()
		items, err := loadEmbyViewItems(user)
		if err != nil {
			t.Fatal(err)
		}
		lib, err := buildEmbyLibrary(user)
		if err != nil {
			t.Fatal(err)
		}
		if want := lib.viewItems(); !reflect.DeepEqual(items, want) {
			t.Fatalf("Views payload differs from browse payload: %+v vs %+v", items, want)
		}
		if len(items) != 2 || items[0].ChildCount != wantVideo || items[1].ChildCount != 1 {
			t.Fatalf("unexpected view counts: %+v", items)
		}
	}
	check(2)
	meta := &model.Meta{Path: p.Path + "/B.mkv", ReadUsers: []uint{user.ID + 1}}
	if err := op.CreateMeta(meta); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := op.DeleteMetaById(meta.ID); err != nil {
			t.Error(err)
		}
	})
	check(2) // A remains visible, so the two movie versions still count once.
	meta.Path = p.Path
	meta.ReadUsersSub = true
	if err := op.UpdateMeta(meta); err != nil {
		t.Fatal(err)
	}
	items, err := loadEmbyViewItems(user)
	if err != nil || len(items) != 1 || items[0].CollectionType != "music" {
		t.Fatalf("restricted library remained visible: items=%+v err=%v", items, err)
	}
}

func BenchmarkEmbyViews(b *testing.B) {
	_, user := setupEmbySecurityTest(b)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		b.Fatal(err)
	}
	const count = 10000
	for start := 0; start < count; start += 100 {
		rows := make([]model.MediaItem, 0, 100)
		for i := start; i < start+100; i++ {
			rows = append(rows, model.MediaItem{MediaType: model.MediaTypeVideo, VideoType: "movie", FolderPath: "/Movies",
				FileName: fmt.Sprintf("Movie-%05d.1080p.mkv", i), ExternalID: fmt.Sprintf("tmdb:%d", i/2+1),
				MediaInfo: `{"container":"mkv","duration":5400,"streams":[{"type":"Video","height":1080}]}`})
		}
		if err := db.GetDb().CreateInBatches(rows, 20).Error; err != nil {
			b.Fatal(err)
		}
	}
	database := db.GetDb()
	old := database.Logger
	counter := &bench50SQL{Interface: old}
	database.Logger = counter
	b.Cleanup(func() {
		database.Logger = old
		resetEmbySnapshots()
	})
	for _, tc := range []struct {
		name string
		run  func() []*embyItem
	}{
		{"Projected", func() []*embyItem { return embyViewResult(user).Items }},
		{"ColdBrowseSnapshot", func() []*embyItem {
			resetEmbySnapshots()
			return loadEmbyLibrary(user).viewItems()
		}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			counter.count.Store(0)
			for b.Loop() {
				items := tc.run()
				if len(items) == 0 || items[0].ChildCount != count/2 {
					b.Fatal("invalid view counts")
				}
			}
			b.ReportMetric(float64(counter.count.Load())/float64(b.N), "SQL/op")
		})
	}
}
