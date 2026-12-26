package handles

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestEmbySnapshotCacheAndInvalidation(t *testing.T) {
	admin, _ := setupEmbySecurityTest(t)
	resetEmbySnapshots()
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	path := model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "电影", Path: "/Movies"}
	if err := db.CreateMediaScanPath(&path); err != nil {
		t.Fatal(err)
	}
	item := model.MediaItem{MediaType: model.MediaTypeVideo, ScanPathID: path.ID, FolderPath: "/Movies", FileName: "A.mkv", ScrapedName: "甲", VideoType: "movie"}
	if err := db.CreateOrUpdateMediaItem(&item); err != nil {
		t.Fatal(err)
	}
	lib1 := loadEmbyLibrary(admin)
	lib2 := loadEmbyLibrary(admin)
	if lib1 != lib2 {
		t.Fatal("snapshot not reused")
	}
	if got := lib1.childrenOf(embyLibMovie); len(got) != 1 {
		t.Fatalf("children = %d, want 1", len(got))
	}
	// 新增条目改变指纹，节流窗口后应重建
	item2 := model.MediaItem{MediaType: model.MediaTypeVideo, ScanPathID: path.ID, FolderPath: "/Movies", FileName: "B.mkv", ScrapedName: "乙", VideoType: "movie"}
	if err := db.CreateOrUpdateMediaItem(&item2); err != nil {
		t.Fatal(err)
	}
	embySnapshots.mu.Lock()
	embySnapshots.versionChecked = embySnapshots.versionChecked.Add(-embySnapshotVersionGap)
	embySnapshots.mu.Unlock()
	lib3 := loadEmbyLibrary(admin)
	if lib3 == lib1 {
		t.Fatal("snapshot not invalidated after item added")
	}
	if got := lib3.childrenOf(embyLibMovie); len(got) != 2 {
		t.Fatalf("children after rebuild = %d, want 2", len(got))
	}
}

func TestEmbyTrimFields(t *testing.T) {
	items := []*embyItem{{Name: "甲", Overview: "简介", Path: "/Movies/A.mkv", Tags: []string{"高分"}, Genres: []string{"剧情"}}}
	trimmed := embyTrimFields(items, "PrimaryImageAspectRatio,SortName")
	if trimmed[0].Overview != "" || trimmed[0].Path != "" || trimmed[0].Tags != nil || trimmed[0].Genres != nil {
		t.Fatalf("heavy fields not trimmed: %+v", trimmed[0])
	}
	if items[0].Overview == "" {
		t.Fatal("trim mutated snapshot DTO")
	}
	kept := embyTrimFields(items, "Overview,Path")
	if kept[0].Overview == "" || kept[0].Path == "" {
		t.Fatal("requested fields trimmed")
	}
	if got := embyTrimFields(items, ""); got[0].Overview == "" {
		t.Fatal("empty Fields must keep original")
	}
}

func TestEmbyGzipMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload := strings.Repeat(`{"Name":"甲","Overview":"简介"}`, 100)
	handler := embyGzipMiddleware(func(c *gin.Context) {
		c.Data(200, "application/json; charset=utf-8", []byte(payload))
	})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/@emby/Users/1/Items", nil)
	c.Request.Header.Set("Accept-Encoding", "gzip")
	handler(c)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil || string(out) != payload {
		t.Fatalf("gunzip mismatch err=%v len=%d", err, len(out))
	}
	if rec.Body.Len() >= len(payload) {
		t.Fatalf("gzip body %d not smaller than %d", rec.Body.Len(), len(payload))
	}
}

func TestEmbyFacetsConcurrentFirstRead(t *testing.T) {
	lib := &embyLibrary{videos: []model.MediaItem{{Genre: "Drama", ReleaseDate: "2024-01-01"}}}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			<-start
			genres, _, years := embyLibraryFacets(lib)
			if len(genres) != 1 || genres[0] != "Drama" || len(years) != 1 || years[0] != 2024 {
				t.Errorf("genres=%v years=%v", genres, years)
			}
		})
	}
	close(start)
	wg.Wait()
}

func TestEmbyProgressPersistenceFailure(t *testing.T) {
	admin, items := setupEmbyMultiVersionTest(t)
	lib := loadEmbyLibrary(admin)
	itemID := items[2].ID
	id := "mv-" + strconv.Itoa(int(itemID))
	save := func(position string) int {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/?PositionTicks="+position, nil)
		embySaveProgress(c, admin, id, false)
		return c.Writer.Status()
	}
	if status := save("123"); status != 204 || lib.userDataOf(itemID, 0).PlaybackPositionTicks != 123 {
		t.Fatalf("initial save status=%d", status)
	}
	database := db.GetDb()
	const callback = "test:reject_progress_update"
	if err := database.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) { tx.AddError(errors.New("update failed")) }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Callback().Update().Remove(callback) })
	if status := save("456"); status != 500 {
		t.Fatalf("failed save status=%d", status)
	}
	if got := lib.userDataOf(itemID, 0).PlaybackPositionTicks; got != 123 {
		t.Fatalf("cached position=%d", got)
	}
	d, err := db.GetMediaUserData(admin.ID, itemID, 0)
	if err != nil || d.PositionTicks != 123 {
		t.Fatalf("persisted progress=%v err=%v", d, err)
	}
}

func TestEmbySnapshotEvictsOneScopeAtCapacity(t *testing.T) {
	s := &embySnapshotState{entries: make(map[string]*embySnapshotEntry)}
	base := time.Now()
	for i := range embySnapshotMaxScopes {
		s.entries[strconv.Itoa(i)] = &embySnapshotEntry{builtAt: base.Add(time.Duration(i) * time.Second)}
	}
	s.publishLocked("new", &embyLibrary{})
	if len(s.entries) != embySnapshotMaxScopes {
		t.Fatalf("scope count = %d, want %d", len(s.entries), embySnapshotMaxScopes)
	}
	if s.entries["0"] != nil || s.entries["new"] == nil {
		t.Fatalf("oldest scope was not individually evicted: %#v", s.entries)
	}
	for i := 1; i < embySnapshotMaxScopes; i++ {
		if s.entries[strconv.Itoa(i)] == nil {
			t.Fatalf("scope %d was unexpectedly evicted", i)
		}
	}
}

func resetEmbySnapshots() {
	embySnapshots.mu.Lock()
	embySnapshots.invalidateLocked()
	embySnapshots.version = ""
	embySnapshots.versionChecked = time.Time{}
	embySnapshots.dbPtr = nil
	embySnapshots.mu.Unlock()
}
