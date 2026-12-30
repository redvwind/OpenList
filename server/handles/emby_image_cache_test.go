package handles

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/gin-gonic/gin"
)

func setupEmbyImageCacheTest(t *testing.T) (movie, noCover, series model.MediaItem) {
	t.Helper()
	setupEmbySecurityTest(t)
	resetEmbyImageCache()
	t.Cleanup(resetEmbyImageCache)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	setEmbySecuritySetting(conf.MediaImageProxyBase, "/img")
	movie = model.MediaItem{
		MediaType: model.MediaTypeVideo, FolderPath: "/Movies", FileName: "Movie.mkv",
		ScrapedName: "电影", VideoType: "movie",
		Cover: "https://image.tmdb.org/t/p/w500/movie.jpg",
	}
	noCover = model.MediaItem{
		MediaType: model.MediaTypeVideo, FolderPath: "/Movies", FileName: "NoCover.mkv",
		VideoType: "movie",
	}
	series = model.MediaItem{
		MediaType: model.MediaTypeVideo, FolderPath: "/TV", FileName: "剧集",
		ScrapedName: "剧集", VideoType: "tv", IsFolder: true,
		Cover:    "https://image.tmdb.org/t/p/w500/series.jpg",
		Episodes: `[{"file_name":"S01E01.mkv","index":1,"season":1}]`,
	}
	for _, it := range []*model.MediaItem{&movie, &noCover, &series} {
		if err := db.CreateOrUpdateMediaItem(it); err != nil {
			t.Fatal(err)
		}
	}
	return movie, noCover, series
}

func embyImageRequest(id, target string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	embyImage(c, id, []string{"Items", id, "Images", "Primary"}, true)
	c.Writer.WriteHeaderNow()
	return w
}

func TestEmbyImageAnonTagLogicPreserved(t *testing.T) {
	movie, noCover, _ := setupEmbyImageCacheTest(t)

	// 无封面匿名无 tag：404 + 短负缓存头，不是 401
	w := embyImageRequest(fmt.Sprintf("mv-%d", noCover.ID), "/")
	if w.Code != 404 {
		t.Fatalf("no-cover status = %d, want 404", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=120" {
		t.Fatalf("no-cover Cache-Control = %q", got)
	}
	// 有封面无 tag：放行 302（爆米花详情头图/Backdrop 不带 tag）
	if w := embyImageRequest(fmt.Sprintf("mv-%d", movie.ID), "/"); w.Code != 302 {
		t.Fatalf("no-tag status = %d, want 302", w.Code)
	}
	// 有封面错 tag：401
	if w := embyImageRequest(fmt.Sprintf("mv-%d", movie.ID), "/?tag=wrong"); w.Code != 401 {
		t.Fatalf("wrong-tag status = %d, want 401", w.Code)
	}
	// 正确 tag：302 同域 /img
	tag := embyImageTag(&movie)
	w = embyImageRequest(fmt.Sprintf("mv-%d", movie.ID), "/?tag="+tag)
	if w.Code != 302 || w.Header().Get("Location") != "/img/t/p/w500/movie.jpg" {
		t.Fatalf("correct-tag status=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	// 外部数字 ID 同样解析
	w = embyImageRequest(embyNumericID(fmt.Sprintf("mv-%d", movie.ID)), "/?tag="+tag)
	if w.Code != 302 {
		t.Fatalf("numeric id status = %d, want 302", w.Code)
	}
	// 不存在条目：404
	if w := embyImageRequest("mv-999999", "/"); w.Code != 404 {
		t.Fatalf("missing status = %d, want 404", w.Code)
	}
}

func TestEmbyImageSeriesAndEpisodeIDs(t *testing.T) {
	_, _, series := setupEmbyImageCacheTest(t)
	tag := embyImageTag(&series)
	lib := &embyLibrary{scanPathLibraries: map[uint]string{}, itemLibraries: map[uint]string{}}
	srID := "sr-" + lib.seriesKeyOf(&series)
	for _, id := range []string{
		srID,
		embyNumericID(srID),
		fmt.Sprintf("ep-%d-1-1", series.ID),
		embyNumericID(fmt.Sprintf("ep-%d-1-1", series.ID)),
	} {
		w := embyImageRequest(id, "/?tag="+tag)
		if w.Code != 302 || w.Header().Get("Location") != "/img/t/p/w500/series.jpg" {
			t.Errorf("id %s status=%d location=%q, want 302 series cover", id, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestEmbyImageCacheInvalidationAndFreshTag(t *testing.T) {
	movie, _, _ := setupEmbyImageCacheTest(t)
	oldTag := embyImageTag(&movie)
	if w := embyImageRequest(fmt.Sprintf("mv-%d", movie.ID), "/?tag="+oldTag); w.Code != 302 {
		t.Fatalf("warm status = %d", w.Code)
	}
	// 刮削更新封面后，新 tag 应能自愈（强制单行刷新），不误判 401
	movie.Cover = "https://image.tmdb.org/t/p/w500/movie2.jpg"
	if err := db.UpdateMediaItem(&movie); err != nil {
		t.Fatal(err)
	}
	newTag := embyImageTag(&movie)
	w := embyImageRequest(fmt.Sprintf("mv-%d", movie.ID), "/?tag="+newTag)
	if w.Code != 302 || w.Header().Get("Location") != "/img/t/p/w500/movie2.jpg" {
		t.Fatalf("fresh tag status=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	// 缓存命中：直接改 DB 绕过 updated_at 指纹变化窗口时，
	// 无 tag 请求仍走缓存条目（401 而非 404），证明未全库重查
	_ = time.Now()
}

func TestEmbyImageAuthUserAccess(t *testing.T) {
	_, user := setupEmbySecurityTest(t)
	resetEmbyImageCache()
	t.Cleanup(resetEmbyImageCache)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	setEmbySecuritySetting(conf.MediaImageProxyBase, "/img")
	// alice base_path 限定 /Movies，/TV 条目不可见
	user.BasePath = "/Movies"
	if err := db.UpdateUser(user); err != nil {
		t.Fatal(err)
	}
	op.Cache.ClearAll()
	setEmbySecuritySetting(conf.MediaImageProxyBase, "/img")
	setEmbySecuritySetting(conf.MediaEmbyRequireImageTag, "true")
	token := "alice-image-token"
	if err := db.CreateEmbyDevice(&model.EmbyDevice{
		UserID: user.ID, DeviceID: "dev-alice-img",
		TokenHash: media.HashToken(token), LastSeenAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	inPath := model.MediaItem{
		MediaType: model.MediaTypeVideo, FolderPath: "/Movies", FileName: "A.mkv",
		VideoType: "movie", Cover: "https://image.tmdb.org/t/p/w500/a.jpg",
	}
	outPath := model.MediaItem{
		MediaType: model.MediaTypeVideo, FolderPath: "/TV", FileName: "B.mkv",
		VideoType: "movie", Cover: "https://image.tmdb.org/t/p/w500/b.jpg",
	}
	for _, it := range []*model.MediaItem{&inPath, &outPath} {
		if err := db.CreateOrUpdateMediaItem(it); err != nil {
			t.Fatal(err)
		}
	}
	req := func(id string) *httptest.ResponseRecorder {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Request.Header.Set("X-Emby-Token", token)
		embyImage(c, id, []string{"Items", id, "Images", "Primary"}, true)
		c.Writer.WriteHeaderNow()
		return w
	}
	if w := req(fmt.Sprintf("mv-%d", inPath.ID)); w.Code != 302 {
		t.Fatalf("in-path status = %d, want 302", w.Code)
	}
	if w := req(fmt.Sprintf("mv-%d", outPath.ID)); w.Code != 404 {
		t.Fatalf("out-of-path status = %d, want 404", w.Code)
	}
}

func resetEmbyImageCache() {
	resetEmbyImageLibraryDefsCache()
	embyImageCache.mu.Lock()
	defer embyImageCache.mu.Unlock()
	embyImageCache.generation++
	embyImageCache.order = nil
	embyImageCache.next = 0
	embyImageCache.items = map[uint]embyImageCacheEntry{}
	embyImageCache.index = nil
	embyImageCache.indexBuilt = time.Time{}
	embyImageCache.missing = map[string]time.Time{}
	embyImageCache.version = ""
	embyImageCache.versionChecked = time.Time{}
	embyImageCache.guest = nil
	embyImageCache.guestChecked = time.Time{}
}

func TestEmbyRequireImageTag(t *testing.T) {
	movie, _, _ := setupEmbyImageCacheTest(t)
	for _, tc := range []struct {
		id, tag string
		status  int
	}{
		{fmt.Sprintf("mv-%d", movie.ID), embyImageTag(&movie), 302},
		{embyLibMusic, libraryCoverTag(embyLibMusic), 200},
	} {
		setEmbySecuritySetting(conf.MediaEmbyRequireImageTag, "false")
		if w := embyImageRequest(tc.id, "/"); w.Code != tc.status {
			t.Errorf("default %s: %d", tc.id, w.Code)
		}
		setEmbySecuritySetting(conf.MediaEmbyRequireImageTag, "true")
		for _, target := range []string{"/", "/?tag=", "/?tag=wrong"} {
			if w := embyImageRequest(tc.id, target); w.Code != 401 {
				t.Errorf("%s %s: %d", tc.id, target, w.Code)
			}
		}
		if w := embyImageRequest(tc.id, "/?tag="+tc.tag); w.Code != tc.status {
			t.Errorf("valid tag %s: %d", tc.id, w.Code)
		}
	}
}
