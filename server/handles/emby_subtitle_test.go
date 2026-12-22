package handles

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	_ "github.com/OpenListTeam/OpenList/v4/drivers/local"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
)

func TestMatchExternalSubtitles(t *testing.T) {
	entries := []string{
		"流人 - S01E01.mkv",
		"流人 - S01E01.srt",
		"流人 - S01E01.zh.srt",
		"流人 - S01E01.chs.ass",
		"流人 - S01E01.cht.ssa",
		"流人 - S01E01.en.vtt",
		"流人 - S01E01.eng.sub",
		"流人 - S01E01.jpn.srt",
		"流人 - S01E01.kor.srt",
		"流人 - S01E01.简体.srt",
		"流人 - S01E01.繁体.srt",
		"流人 - S01E01.中文.srt",
		"流人 - S01E01.SRT",    // 大小写不敏感扩展名
		"流人 - S01E02.zh.srt", // 不同集不匹配
		"other.zh.srt",       // 不同名不匹配
		"流人 - S01E01.nfo",    // 非字幕扩展名
	}
	subs := matchExternalSubtitles("流人 - S01E01.mkv", entries)
	byName := map[string]externalSubtitle{}
	for _, s := range subs {
		byName[s.FileName] = s
	}
	// 不应匹配其他集、其他视频、非字幕文件
	for _, bad := range []string{"流人 - S01E02.zh.srt", "other.zh.srt", "流人 - S01E01.nfo", "流人 - S01E01.mkv"} {
		if _, ok := byName[bad]; ok {
			t.Errorf("unexpected match: %s", bad)
		}
	}
	cases := []struct {
		name string
		ext  string
		lang string
	}{
		{"流人 - S01E01.srt", "srt", "und"},
		{"流人 - S01E01.zh.srt", "srt", "chi"},
		{"流人 - S01E01.chs.ass", "ass", "chi"},
		{"流人 - S01E01.cht.ssa", "ssa", "cht"},
		{"流人 - S01E01.en.vtt", "vtt", "eng"},
		{"流人 - S01E01.eng.sub", "sub", "eng"},
		{"流人 - S01E01.jpn.srt", "srt", "jpn"},
		{"流人 - S01E01.kor.srt", "srt", "kor"},
		{"流人 - S01E01.简体.srt", "srt", "chi"},
		{"流人 - S01E01.繁体.srt", "srt", "cht"},
		{"流人 - S01E01.中文.srt", "srt", "chi"},
		{"流人 - S01E01.SRT", "SRT", "und"},
	}
	for _, tc := range cases {
		s, ok := byName[tc.name]
		if !ok {
			t.Errorf("missing match for %s", tc.name)
			continue
		}
		if !strings.EqualFold(s.Ext, tc.ext) || s.Language != tc.lang {
			t.Errorf("%s: got ext=%q lang=%q, want ext=%q lang=%q", tc.name, s.Ext, s.Language, tc.ext, tc.lang)
		}
	}
	// movie.chi.srt 这类常见写法
	mv := matchExternalSubtitles("movie.mkv", []string{"movie.chi.srt"})
	if len(mv) != 1 || mv[0].Language != "chi" {
		t.Errorf("movie.chi.srt match = %+v", mv)
	}
	// 无后缀的同名字幕
	same := matchExternalSubtitles("clip.mp4", []string{"clip.ass", "clip2.ass", "clip.extra.ass"})
	if len(same) != 2 {
		t.Fatalf("clip match len = %d, want 2: %+v", len(same), same)
	}
}

func TestSelectDefaultSubtitleStreamPriority(t *testing.T) {
	// 1. 外挂中文 > 外挂繁体 > 内嵌中文 > 外挂任意
	streams := []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
		{Type: "Subtitle", Index: 1, Language: "chi"}, // 内嵌中文
		{Type: "Subtitle", Index: 2, Language: "eng", IsExternal: true},
		{Type: "Subtitle", Index: 3, Language: "cht", IsExternal: true},
		{Type: "Subtitle", Index: 4, Language: "chi", IsExternal: true},
	}
	src := &embyMediaSource{MediaStreams: streams}
	applyDefaultSubtitleStream(src)
	if src.DefaultSubtitleStreamIndex == nil || *src.DefaultSubtitleStreamIndex != 4 {
		t.Fatalf("default index = %v, want 4 (external chi)", src.DefaultSubtitleStreamIndex)
	}
	for _, st := range src.MediaStreams {
		if st.Type == "Subtitle" && st.IsDefault != (st.Index == 4) {
			t.Errorf("stream index %d IsDefault = %v, want %v", st.Index, st.IsDefault, st.Index == 4)
		}
	}

	// 2. 只有外挂繁体时，外挂繁体 > 内嵌中文？按要求：外挂中文（chi 优先于 cht）> 内嵌中文
	src2 := &embyMediaSource{MediaStreams: []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
		{Type: "Subtitle", Index: 1, Language: "zho"},
		{Type: "Subtitle", Index: 2, Language: "cht", IsExternal: true},
	}}
	applyDefaultSubtitleStream(src2)
	if src2.DefaultSubtitleStreamIndex == nil || *src2.DefaultSubtitleStreamIndex != 2 {
		t.Fatalf("default index = %v, want 2 (external cht)", src2.DefaultSubtitleStreamIndex)
	}

	// 3. 无外挂中文时选择内嵌中文（zho/zh/chs 兼容）
	src3 := &embyMediaSource{MediaStreams: []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
		{Type: "Subtitle", Index: 1, Language: "eng"},
		{Type: "Subtitle", Index: 2, Language: "chs"},
		{Type: "Subtitle", Index: 3, Language: "en", IsExternal: true},
	}}
	applyDefaultSubtitleStream(src3)
	if src3.DefaultSubtitleStreamIndex == nil || *src3.DefaultSubtitleStreamIndex != 2 {
		t.Fatalf("default index = %v, want 2 (embedded chs)", src3.DefaultSubtitleStreamIndex)
	}
	if src3.MediaStreams[2].IsDefault != true || src3.MediaStreams[3].IsDefault != false {
		t.Fatalf("IsDefault flags wrong: %+v", src3.MediaStreams)
	}

	// 4. 只有外挂任意语言时选择第一条外挂
	src4 := &embyMediaSource{MediaStreams: []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
		{Type: "Subtitle", Index: 1, Language: "eng"},
		{Type: "Subtitle", Index: 2, Language: "jpn", IsExternal: true},
	}}
	applyDefaultSubtitleStream(src4)
	if src4.DefaultSubtitleStreamIndex == nil || *src4.DefaultSubtitleStreamIndex != 2 {
		t.Fatalf("default index = %v, want 2 (first external)", src4.DefaultSubtitleStreamIndex)
	}

	// 5. 无可用字幕轨时为 nil
	src5 := &embyMediaSource{MediaStreams: []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
		{Type: "Subtitle", Index: 1, Language: "eng"},
	}}
	applyDefaultSubtitleStream(src5)
	if src5.DefaultSubtitleStreamIndex != nil {
		t.Fatalf("default index = %v, want nil", *src5.DefaultSubtitleStreamIndex)
	}
	if src5.MediaStreams[1].IsDefault {
		t.Fatal("subtitle stream should not be default when nothing selected")
	}
}

// setupExternalSubtitleTest 准备本地存储、用户与电影条目（含外挂字幕文件）
func setupExternalSubtitleTest(t *testing.T) (*model.User, *model.MediaItem) {
	t.Helper()
	_, user := setupEmbySecurityTest(t)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	mediaDir := filepath.Join(root, "movies")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"film.mkv":     "video",
		"film.eng.srt": "1\n00:00:01,000 --> 00:00:02,000\nhello\n",
		"film.chi.srt": "1\n00:00:01,000 --> 00:00:02,000\n你好\n",
		"film.cht.ass": "[Script Info]\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(mediaDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	addition, err := json.Marshal(struct {
		RootFolderPath string `json:"root_folder_path"`
	}{RootFolderPath: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := op.CreateStorage(context.Background(), model.Storage{
		Driver: "Local", MountPath: "/", Addition: string(addition),
	}); err != nil {
		t.Fatal(err)
	}
	item := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/movies",
		FileName:   "film.mkv",
		MediaInfo:  `{"size":5,"duration":100,"streams":[{"type":"Video","codec":"h264"},{"type":"Audio","codec":"aac"},{"type":"Subtitle","codec":"subrip","language":"chi"}]}`,
	}
	if err := db.UpdateMediaItem(item); err != nil {
		t.Fatal(err)
	}
	return user, item
}

func TestEmbyPlaybackInfoIncludesExternalSubtitles(t *testing.T) {
	user, item := setupExternalSubtitleTest(t)
	id := "mv-" + strconv.FormatUint(uint64(item.ID), 10)
	src := playbackInfoSource(t, user, id)

	// 3 条内嵌轨 + 3 条外挂字幕轨
	var embedded, external []embyMediaStream
	for _, st := range src.MediaStreams {
		if st.Type == "Subtitle" && st.IsExternal {
			external = append(external, st)
		} else {
			embedded = append(embedded, st)
		}
	}
	if len(embedded) != 3 {
		t.Fatalf("embedded streams = %+v, want 3", embedded)
	}
	if len(external) != 3 {
		t.Fatalf("external subtitle streams = %+v, want 3", external)
	}
	// Index 顺延
	for i, st := range src.MediaStreams {
		if st.Index != i {
			t.Errorf("stream[%d].Index = %d, want %d", i, st.Index, i)
		}
	}
	// 外挂轨字段
	seenLang := map[string]string{}
	for _, st := range external {
		if !st.IsTextSubtitleStream || !st.SupportsExternalStream || st.DeliveryMethod != "External" {
			t.Errorf("external stream fields wrong: %+v", st)
		}
		if !strings.Contains(st.DeliveryUrl, "/Subtitles/") || !strings.Contains(st.DeliveryUrl, "sub=") {
			t.Errorf("DeliveryUrl = %q", st.DeliveryUrl)
		}
		seenLang[st.Language] = st.Codec
	}
	if seenLang["chi"] != "subrip" || seenLang["cht"] != "ass" || seenLang["eng"] != "subrip" {
		t.Fatalf("external codecs = %v", seenLang)
	}
	// 默认轨：外挂中文 chi 优先于内嵌中文
	if src.DefaultSubtitleStreamIndex == nil {
		t.Fatal("DefaultSubtitleStreamIndex is nil")
	}
	idx := *src.DefaultSubtitleStreamIndex
	if idx != 3 {
		t.Fatalf("DefaultSubtitleStreamIndex = %d, want 3 (first external chi)", idx)
	}
	for _, st := range src.MediaStreams {
		if st.Type == "Subtitle" && st.IsDefault != (st.Index == idx) {
			t.Errorf("subtitle %d IsDefault = %v", st.Index, st.IsDefault)
		}
	}
}

func TestEmbySubtitleStreamExternal(t *testing.T) {
	user, item := setupExternalSubtitleTest(t)
	id := "mv-" + strconv.FormatUint(uint64(item.ID), 10)
	c, w := newEmbyTestContext(http.MethodGet, "/Videos/"+id+"/"+id+"/Subtitles/3/Stream.srt?sub=0", "", "192.0.2.70:1234")
	embySubtitleStream(c, user, id)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != subtitleContentType("srt") {
		t.Errorf("Content-Type = %q, want %q", ct, subtitleContentType("srt"))
	}
	// 排序后 sub=0 对应 film.chi.srt
	if !strings.Contains(w.Body.String(), "你好") {
		t.Fatalf("body = %q, want film.chi.srt content", w.Body.String())
	}

	// sub=2 对应 film.eng.srt（按文件名排序：chi, cht, eng）
	c2, w2 := newEmbyTestContext(http.MethodGet, "/Videos/"+id+"/"+id+"/Subtitles/5/Stream.srt?sub=2", "", "192.0.2.70:1234")
	embySubtitleStream(c2, user, id)
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), "hello") {
		t.Fatalf("sub=2 status=%d body=%q", w2.Code, w2.Body.String())
	}

	// 未带 sub 参数时按 index 减内嵌轨数推算 rel=1 -> film.cht.ass
	c3, w3 := newEmbyTestContext(http.MethodGet, "/Videos/"+id+"/"+id+"/Subtitles/4/Stream.ass", "", "192.0.2.70:1234")
	embySubtitleStream(c3, user, id)
	if w3.Code != http.StatusOK || w3.Header().Get("Content-Type") != subtitleContentType("ass") {
		t.Fatalf("rel by index status=%d ct=%q body=%q", w3.Code, w3.Header().Get("Content-Type"), w3.Body.String())
	}

	// 越界序号返回 404
	c4, w4 := newEmbyTestContext(http.MethodGet, "/Videos/"+id+"/"+id+"/Subtitles/99/Stream.srt?sub=99", "", "192.0.2.70:1234")
	embySubtitleStream(c4, user, id)
	if w4.Code != http.StatusNotFound {
		t.Fatalf("out of range status = %d, want 404", w4.Code)
	}
}

func TestEmbySubtitleStreamLyricsUnchanged(t *testing.T) {
	_, user := setupEmbySecurityTest(t)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeMusic, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	song := &model.MediaItem{
		MediaType:  model.MediaTypeMusic,
		FolderPath: "/music",
		FileName:   "song.mp3",
		Lyrics:     "[00:01.00]hello",
	}
	if err := db.UpdateMediaItem(song); err != nil {
		t.Fatal(err)
	}
	id := "so-" + strconv.FormatUint(uint64(song.ID), 10)
	c, w := newEmbyTestContext(http.MethodGet, "/Items/"+id+"/"+id+"/Subtitles/1/Stream.js", "", "192.0.2.71:1234")
	embySubtitleStream(c, user, id)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "TrackEvents") {
		t.Fatalf("lyrics status=%d body=%s", w.Code, w.Body.String())
	}
}
