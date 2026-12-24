package db

import (
	"bytes"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestMediaSubtitleWarehouseRoundTrip(t *testing.T) {
	db = openTestDB(t, "ol_")
	if err := db.AutoMigrate(&model.MediaSubtitle{}, &model.MediaSubtitleState{}); err != nil {
		t.Fatal(err)
	}

	videoPath := "/movies/film.mkv"
	sub := &model.MediaSubtitle{
		PathHash:  model.SubtitlePathHash(videoPath),
		VideoPath: videoPath,
		FileName:  "film.zh.srt",
		Ext:       "srt",
		Language:  "chi",
		Source:    "assrt",
		Content:   []byte("old"),
		Size:      3,
	}
	if err := UpsertMediaSubtitle(sub); err != nil {
		t.Fatal(err)
	}

	// 同一槽位再次上传必须覆盖而不是新增一行。
	if err := UpsertMediaSubtitle(&model.MediaSubtitle{
		PathHash:  model.SubtitlePathHash(videoPath),
		VideoPath: videoPath,
		FileName:  "film.zh.srt",
		Ext:       "srt",
		Language:  "chi",
		Source:    "manual",
		Content:   []byte("new"),
		Size:      3,
	}); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&model.MediaSubtitle{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("row count = %d, err = %v, want 1", count, err)
	}

	meta, err := ListMediaSubtitleMetaByPath(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(meta) != 1 || meta[0].Language != "chi" || meta[0].Source != "manual" || meta[0].FileName != "film.zh.srt" {
		t.Fatalf("meta = %+v", meta)
	}
	if len(meta[0].Content) != 0 {
		t.Fatalf("meta query unexpectedly loaded content (%d bytes)", len(meta[0].Content))
	}

	content, err := GetMediaSubtitleContent(videoPath, "chi", "srt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, []byte("new")) {
		t.Fatalf("content = %q, want new", content)
	}
	full, err := ListMediaSubtitlesByPath(videoPath)
	if err != nil || len(full) != 1 || string(full[0].Content) != "new" {
		t.Fatalf("full list = %+v, err = %v", full, err)
	}

	if err := DeleteMediaSubtitle(videoPath, "chi", "srt"); err != nil {
		t.Fatal(err)
	}
	content, err = GetMediaSubtitleContent(videoPath, "chi", "srt")
	if err == nil {
		t.Fatalf("content after delete = %q, want error", content)
	}
	meta, err = ListMediaSubtitleMetaByPath(videoPath)
	if err != nil || len(meta) != 0 {
		t.Fatalf("meta after delete = %+v, err = %v", meta, err)
	}
}

func TestMediaSubtitleStateRoundTrip(t *testing.T) {
	db = openTestDB(t, "ol_")
	if err := db.AutoMigrate(&model.MediaSubtitleState{}); err != nil {
		t.Fatal(err)
	}
	videoPath := "/tv/show/ep-01.mkv"
	state := &model.MediaSubtitleState{
		PathHash:  model.SubtitlePathHash(videoPath),
		VideoPath: videoPath,
		State:     "embedded",
		Source:    "media_info",
		CheckedAt: time.Now(),
	}
	if err := UpsertMediaSubtitleState(state); err != nil {
		t.Fatal(err)
	}
	got, err := GetMediaSubtitleState(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "embedded" || got.Source != "media_info" {
		t.Fatalf("state = %+v", got)
	}

	// 状态变化时按同一个 path_hash 覆盖。
	state.State = "none"
	state.Source = "warehouse"
	if err := UpsertMediaSubtitleState(state); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&model.MediaSubtitleState{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("state count = %d, err = %v, want 1", count, err)
	}
	got, err = GetMediaSubtitleState(videoPath)
	if err != nil || got.State != "none" || got.Source != "warehouse" {
		t.Fatalf("updated state = %+v, err = %v", got, err)
	}

	list, total, err := ListMediaSubtitleStates("none", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(list) != 1 || list[0].VideoPath != videoPath {
		t.Fatalf("list none = (%d, %+v)", total, list)
	}
	_, total, err = ListMediaSubtitleStates("external", 10, 0)
	if err != nil || total != 0 {
		t.Fatalf("filtered total = %d, err = %v, want 0", total, err)
	}
}
