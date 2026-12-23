package scraper

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestParseTMDBIDFromNameFormats(t *testing.T) {
	cases := []struct {
		name  string
		id    int
		title string
		ok    bool
	}{
		{"肖申克的救赎 (1994) {tmdb-278}", 278, "肖申克的救赎 (1994)", true},
		{"某电影 (TMDB-308926)", 308926, "某电影", true},
		{"某电影 [tmdbid=12345]", 12345, "某电影", true},
		{"某剧 Season 01 {tmdb-139798}", 139798, "某剧 Season 01", true},
		{"某电影 [tmdb-999]", 999, "某电影", true},
		{"普通电影 (2020)", 0, "普通电影 (2020)", false},
		{"tmdb-123 无括号", 0, "tmdb-123 无括号", false},
	}
	for _, c := range cases {
		id, title, ok := ParseTMDBIDFromName(c.name)
		if id != c.id || title != c.title || ok != c.ok {
			t.Errorf("ParseTMDBIDFromName(%q) = %d,%q,%v want %d,%q,%v", c.name, id, title, ok, c.id, c.title, c.ok)
		}
	}
}

func TestApplyTMDBIDFromItemName(t *testing.T) {
	it := &model.MediaItem{FileName: "某电影 (TMDB-308926)", FolderPath: "/115/MuseMedia/_share/x", ScrapedName: "某电影 (TMDB-308926)"}
	if !ApplyTMDBIDFromItemName(it) || it.ExternalID != "tmdb:308926" || it.ScrapedName != "某电影" {
		t.Fatalf("got %+v", it)
	}
	// 父目录命中
	it2 := &model.MediaItem{FileName: "movie.mkv", FolderPath: "/share/肖申克 (1994) {tmdb-278}", ScrapedName: "movie"}
	if !ApplyTMDBIDFromItemName(it2) || it2.ExternalID != "tmdb:278" {
		t.Fatalf("got %+v", it2)
	}
	// 不覆盖已有
	it3 := &model.MediaItem{FileName: "x {tmdb-1}", ExternalID: "tmdb:2"}
	if ApplyTMDBIDFromItemName(it3) || it3.ExternalID != "tmdb:2" {
		t.Fatalf("got %+v", it3)
	}
}
