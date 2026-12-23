package handles

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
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
