package handles

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
)

func TestEmbyImageTypeFromSegs(t *testing.T) {
	cases := []struct {
		segs []string
		want string
	}{
		{[]string{"Items", "123", "Images", "Backdrop", "0"}, "backdrop"},
		{[]string{"Items", "123", "Images", "Primary"}, "primary"},
		{[]string{"Items", "123", "Images"}, "primary"},
		{[]string{"Items", "123"}, "primary"},
	}
	for _, tc := range cases {
		if got := embyImageTypeFromSegs(tc.segs); got != tc.want {
			t.Errorf("embyImageTypeFromSegs(%v) = %q, want %q", tc.segs, got, tc.want)
		}
	}
}

func TestEmbyItemBackdropTags(t *testing.T) {
	item := &model.MediaItem{
		Cover:    "https://image.tmdb.org/t/p/w500/poster.jpg",
		Backdrop: "https://image.tmdb.org/t/p/w1280/backdrop.jpg",
	}
	e := &embyItem{ImageTags: map[string]string{}}
	setEmbyItemImageTags(e, item)
	if e.ImageTags["Primary"] != embyImageTag(item) {
		t.Fatalf("Primary tag = %q, want %q", e.ImageTags["Primary"], embyImageTag(item))
	}
	if len(e.BackdropImageTags) != 1 || e.BackdropImageTags[0] != embyBackdropTag(item) {
		t.Fatalf("BackdropImageTags = %v, want [%s]", e.BackdropImageTags, embyBackdropTag(item))
	}
	if e.BackdropImageTags[0] == e.ImageTags["Primary"] {
		t.Fatal("Backdrop tag should differ from Primary tag when Backdrop URL differs")
	}

	// 未刮削到背景图时回退到封面
	e = &embyItem{ImageTags: map[string]string{}}
	fallback := &model.MediaItem{Cover: item.Cover}
	setEmbyItemImageTags(e, fallback)
	if len(e.BackdropImageTags) != 1 || e.BackdropImageTags[0] != e.ImageTags["Primary"] {
		t.Fatalf("fallback BackdropImageTags = %v, Primary = %q", e.BackdropImageTags, e.ImageTags["Primary"])
	}

	// 无图时不设置任何 tag
	e = &embyItem{ImageTags: map[string]string{}}
	setEmbyItemImageTags(e, &model.MediaItem{})
	if len(e.ImageTags) != 0 || len(e.BackdropImageTags) != 0 {
		t.Fatalf("empty item should not set tags: ImageTags=%v BackdropImageTags=%v", e.ImageTags, e.BackdropImageTags)
	}
}

func TestRewriteImageProxy(t *testing.T) {
	setupEmbySecurityTest(t)

	setEmbySecuritySetting(conf.MediaImageProxyBase, "")
	if got := rewriteImageProxy("https://image.tmdb.org/t/p/w500/a.jpg"); got != "https://image.tmdb.org/t/p/w500/a.jpg" {
		t.Fatalf("empty proxy base got %q", got)
	}

	setEmbySecuritySetting(conf.MediaImageProxyBase, "https://img.example.com/")
	cases := []struct {
		in   string
		want string
	}{
		{"https://image.tmdb.org/t/p/w500/a.jpg", "https://img.example.com/t/p/w500/a.jpg"},
		{"https://image.tmdb.org/t/p/w1280/b.jpg?v=1", "https://img.example.com/t/p/w1280/b.jpg?v=1"},
		{"https://example.com/t/p/w500/a.jpg", "https://example.com/t/p/w500/a.jpg"},
		{"https://image.tmdb.org.evil.com/t/p/w500/a.jpg", "https://image.tmdb.org.evil.com/t/p/w500/a.jpg"},
	}
	for _, tc := range cases {
		if got := rewriteImageProxy(tc.in); got != tc.want {
			t.Errorf("rewriteImageProxy(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	setEmbySecuritySetting(conf.MediaImageProxyBase, "https://img.example.com")
	if got := rewriteImageProxy("https://image.tmdb.org/t/p/w500/a.jpg"); got != "https://img.example.com/t/p/w500/a.jpg" {
		t.Fatalf("base without trailing slash got %q", got)
	}
}

func TestServeEmbyImageBackdrop(t *testing.T) {
	setupEmbySecurityTest(t)
	gin.SetMode(gin.TestMode)
	setEmbySecuritySetting(conf.MediaImageProxyBase, "https://img.example.com")

	item := &model.MediaItem{
		Cover:    "https://image.tmdb.org/t/p/w500/poster.jpg",
		Backdrop: "https://image.tmdb.org/t/p/w1280/backdrop.jpg",
	}
	cases := []struct {
		name      string
		item      *model.MediaItem
		imageType string
		want      string
	}{
		{"backdrop", item, "Backdrop", "https://img.example.com/t/p/w1280/backdrop.jpg"},
		{"primary uses cover", item, "Primary", "https://img.example.com/t/p/w500/poster.jpg"},
		{"backdrop fallback cover", &model.MediaItem{Cover: item.Cover}, "Backdrop", "https://img.example.com/t/p/w500/poster.jpg"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			serveEmbyImage(c, tc.item, tc.imageType)
			if w.Code != http.StatusFound {
				t.Fatalf("status = %d, want 302", w.Code)
			}
			if got := w.Header().Get("Location"); got != tc.want {
				t.Fatalf("Location = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestServeRemoteEmbyImageDirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpeg)
	}))
	defer up.Close()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/Items/1/Images/Primary", nil)
	if !serveRemoteEmbyImage(c, up.URL+"/t/p/w500/a.jpg") {
		t.Fatal("serveRemoteEmbyImage returned false")
	}
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if cc := rec.Header().Get("Cache-Control"); cc == "" {
		t.Fatal("missing Cache-Control")
	}
	// 非图片内容应拒绝（回落 302）
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>nope</html>"))
	}))
	defer bad.Close()
	rec2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(rec2)
	c2.Request = httptest.NewRequest(http.MethodGet, "/Items/1/Images/Primary", nil)
	if serveRemoteEmbyImage(c2, bad.URL) {
		t.Fatal("non-image should be rejected")
	}
}
