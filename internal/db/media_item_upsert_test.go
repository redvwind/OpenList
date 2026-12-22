package db

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

// 重扫不能把 video_type 清空：扫描路径没配类型标签时扫描器写入空串，
// 若直接覆盖会把 TMDB 刮削出的 movie/tv 抹掉，Emby 里的分类跟着翻转。
func TestCreateOrUpdateMediaItemKeepsVideoType(t *testing.T) {
	db = openTestDB(t, "ol_")
	if err := db.AutoMigrate(&model.MediaItem{}); err != nil {
		t.Fatal(err)
	}

	scrapedAt := time.Now()
	first := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/tv/show",
		FileName:   "show",
		IsFolder:   true,
		VideoType:  "tv",
		ScrapedAt:  &scrapedAt,
	}
	if err := CreateOrUpdateMediaItem(first); err != nil {
		t.Fatal(err)
	}

	// 重扫：类型标签无法判定 → VideoType 为空，应保留原值
	rescan := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/tv/show",
		FileName:   "show",
		IsFolder:   true,
	}
	if err := CreateOrUpdateMediaItem(rescan); err != nil {
		t.Fatal(err)
	}
	got, err := GetMediaItemByID(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.VideoType != "tv" {
		t.Fatalf("video_type = %q after rescan, want %q", got.VideoType, "tv")
	}

	// 标签能判定时以标签为准（用户改了类型标签要能生效）
	retag := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/tv/show",
		FileName:   "show",
		IsFolder:   true,
		VideoType:  "movie",
	}
	if err := CreateOrUpdateMediaItem(retag); err != nil {
		t.Fatal(err)
	}
	got, err = GetMediaItemByID(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.VideoType != "movie" {
		t.Fatalf("video_type = %q after retag, want %q", got.VideoType, "movie")
	}
}

// 重扫时按 file_name 保留旧集的 media_info；新集自带的 media_info 不覆盖。
func TestCreateOrUpdateMediaItemPreservesEpisodeMediaInfo(t *testing.T) {
	db = openTestDB(t, "ol_")
	if err := db.AutoMigrate(&model.MediaItem{}); err != nil {
		t.Fatal(err)
	}

	first := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/tv/show",
		FileName:   "show",
		IsFolder:   true,
		VideoType:  "tv",
		Episodes:   `[{"file_name":"S01E01.mkv","index":1,"season":1,"title":"ep1","media_info":"{\"size\":111}"},{"file_name":"S01E02.mkv","index":2,"season":1,"title":"ep2","media_info":"{\"size\":222}"}]`,
	}
	if err := CreateOrUpdateMediaItem(first); err != nil {
		t.Fatal(err)
	}

	// 重扫：新选集没有 media_info（E03 为新集），应保留 E01/E02 的旧值
	rescan := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/tv/show",
		FileName:   "show",
		IsFolder:   true,
		Episodes:   `[{"file_name":"S01E01.mkv","index":1,"season":1,"title":"ep1"},{"file_name":"S01E02.mkv","index":2,"season":1,"title":"ep2"},{"file_name":"S01E03.mkv","index":3,"season":1,"title":"ep3"}]`,
	}
	if err := CreateOrUpdateMediaItem(rescan); err != nil {
		t.Fatal(err)
	}
	got, err := GetMediaItemByID(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	var eps []model.EpisodeInfo
	if err := json.Unmarshal([]byte(got.Episodes), &eps); err != nil {
		t.Fatal(err)
	}
	if len(eps) != 3 {
		t.Fatalf("episodes len = %d, want 3", len(eps))
	}
	if eps[0].MediaInfo != `{"size":111}` || eps[1].MediaInfo != `{"size":222}` {
		t.Fatalf("episode media_info not preserved: %+v", eps)
	}
	if eps[2].MediaInfo != "" {
		t.Fatalf("new episode should not get old media_info: %+v", eps[2])
	}

	// 新集自带 media_info 时不覆盖
	withNew := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/tv/show",
		FileName:   "show",
		IsFolder:   true,
		Episodes:   `[{"file_name":"S01E01.mkv","index":1,"season":1,"title":"ep1","media_info":"{\"size\":999}"},{"file_name":"S01E02.mkv","index":2,"season":1,"title":"ep2"}]`,
	}
	if err := CreateOrUpdateMediaItem(withNew); err != nil {
		t.Fatal(err)
	}
	got, err = GetMediaItemByID(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	eps = nil
	if err := json.Unmarshal([]byte(got.Episodes), &eps); err != nil {
		t.Fatal(err)
	}
	if eps[0].MediaInfo != `{"size":999}` || eps[1].MediaInfo != `{"size":222}` {
		t.Fatalf("new episode media_info should win, old others kept: %+v", eps)
	}
}
