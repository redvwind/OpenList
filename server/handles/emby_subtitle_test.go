package handles

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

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

// 详情（MediaSources + 顶层 MediaStreams）必须与 PlaybackInfo 一致：
// 网易爆米花/Filmly 在详情阶段就按这两处判定外挂字幕与直连。
func TestEmbyGetItemMediaStreamsMatchPlaybackInfo(t *testing.T) {
	user, item := setupExternalSubtitleTest(t)
	id := "mv-" + strconv.FormatUint(uint64(item.ID), 10)
	lib := loadEmbyLibrary(user)
	c, w := newEmbyTestContext(http.MethodGet, "/Users/x/Items/"+id, "", "192.0.2.61:1234")
	embyGetItem(c, lib, id)
	if w.Code != http.StatusOK {
		t.Fatalf("GetItem status = %d, body=%s", w.Code, w.Body.String())
	}
	var detail embyItem
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.MediaSources) != 1 {
		t.Fatalf("detail MediaSources len = %d, want 1", len(detail.MediaSources))
	}
	src := playbackInfoSource(t, user, id)
	if !reflect.DeepEqual(detail.MediaSources[0].MediaStreams, src.MediaStreams) {
		t.Fatalf("detail source streams != PlaybackInfo streams\ndetail: %+v\nplayback: %+v",
			detail.MediaSources[0].MediaStreams, src.MediaStreams)
	}
	if !reflect.DeepEqual(detail.MediaStreams, src.MediaStreams) {
		t.Fatalf("detail top MediaStreams != PlaybackInfo streams\ndetail: %+v\nplayback: %+v",
			detail.MediaStreams, src.MediaStreams)
	}
	external := 0
	for _, st := range detail.MediaStreams {
		if st.Type == "Subtitle" && st.IsExternal {
			external++
		}
	}
	if external != 3 {
		t.Fatalf("detail external subtitles = %d, want 3", external)
	}
	if detail.MediaSources[0].DefaultSubtitleStreamIndex == nil ||
		*detail.MediaSources[0].DefaultSubtitleStreamIndex != *src.DefaultSubtitleStreamIndex {
		t.Fatalf("detail default subtitle index mismatch")
	}
}

// 无 media_info 的分享条目：详情同样要带推断的视频+音频轨，
// 否则客户端在详情阶段判定不支持直连、改走转码。
func TestEmbyGetItemInferredStreamsMatchPlaybackInfo(t *testing.T) {
	user, item := setupEmbyEpisodeMediaInfoTest(t)
	id := "ep-" + strconv.FormatUint(uint64(item.ID), 10) + "-1-2"
	lib := loadEmbyLibrary(user)
	c, w := newEmbyTestContext(http.MethodGet, "/Users/x/Items/"+id, "", "192.0.2.62:1234")
	embyGetItem(c, lib, id)
	if w.Code != http.StatusOK {
		t.Fatalf("GetItem status = %d, body=%s", w.Code, w.Body.String())
	}
	var detail embyItem
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	src := playbackInfoSource(t, user, id)
	if len(detail.MediaSources) != 1 ||
		!reflect.DeepEqual(detail.MediaSources[0].MediaStreams, src.MediaStreams) ||
		!reflect.DeepEqual(detail.MediaStreams, src.MediaStreams) {
		t.Fatalf("detail streams mismatch: sources=%+v top=%+v playback=%+v",
			detail.MediaSources, detail.MediaStreams, src.MediaStreams)
	}
	if len(detail.MediaStreams) != 2 || detail.MediaStreams[0].Codec != "h264" ||
		detail.MediaStreams[1].Type != "Audio" || detail.MediaStreams[1].Codec != "aac" {
		t.Fatalf("inferred streams = %+v", detail.MediaStreams)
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

// isolateSubtitleCache 为单个测试替换进程级字幕缓存与探测函数，并在结束时恢复。
func isolateSubtitleCache(t *testing.T) *externalSubtitleCache {
	t.Helper()
	oldCache := processExternalSubtitleCache
	oldProbe := probeExternalSubtitles
	cache := newExternalSubtitleCache(defaultExternalSubtitleCacheTTL)
	processExternalSubtitleCache = cache
	t.Cleanup(func() {
		processExternalSubtitleCache = oldCache
		probeExternalSubtitles = oldProbe
	})
	return cache
}

func TestEmbyListMetadataDoesNotProbeSubtitles(t *testing.T) {
	isolateSubtitleCache(t)
	probes := 0
	probeExternalSubtitles = func(context.Context, string) ([]externalSubtitle, error) {
		probes++
		return []externalSubtitle{{FileName: "film.chi.srt", Ext: "srt", Language: "chi", DisplayTitle: "简体中文"}}, nil
	}
	lib := &embyLibrary{}
	item := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/movies",
		FileName:   "film.mkv",
		MediaInfo:  `{"size":5,"duration":100,"streams":[{"type":"Video","codec":"h264"}]}`,
	}

	// 列表构造路径（movieItem / seriesItem）只读缓存，不触发探测
	e := lib.movieItem(item)
	if probes != 0 {
		t.Fatalf("movieItem triggered %d probes, want 0", probes)
	}
	if embyTestHasTag(e.Tags, embyTagSubtitleChinese) {
		t.Fatalf("unexpected 中文字幕 tag on cache miss: %v", e.Tags)
	}
	_ = lib.seriesItem(&embySeries{Key: "k", Name: "Series", Items: []model.MediaItem{*item}})
	if probes != 0 {
		t.Fatalf("seriesItem triggered %d probes, want 0", probes)
	}
	if subs := lib.externalSubtitlesFor(MediaItemFilePath(item)); len(subs) != 0 {
		t.Fatalf("cache miss returned subs: %+v", subs)
	}
	if probes != 0 {
		t.Fatalf("externalSubtitlesFor triggered %d probes, want 0", probes)
	}
}

func TestExternalSubtitleCacheTTLAndNegativeCache(t *testing.T) {
	cache := isolateSubtitleCache(t)
	now := time.Unix(1_700_000_000, 0)
	cache.now = func() time.Time { return now }

	probes := 0
	var nextSubs []externalSubtitle
	probeExternalSubtitles = func(context.Context, string) ([]externalSubtitle, error) {
		probes++
		return nextSubs, nil
	}
	rawPath := "/movies/film.mkv"

	// 空结果写入负缓存，重复探测命中缓存不再调用 fs.List
	if subs := discoverExternalSubtitles(context.Background(), rawPath); len(subs) != 0 {
		t.Fatalf("first discover subs = %+v, want empty", subs)
	}
	if probes != 1 {
		t.Fatalf("probes = %d, want 1", probes)
	}
	if subs, ok := cachedExternalSubtitles(rawPath); !ok || len(subs) != 0 {
		t.Fatalf("negative cache lookup = (%+v, %v), want (empty, true)", subs, ok)
	}
	if subs := discoverExternalSubtitles(context.Background(), rawPath); len(subs) != 0 {
		t.Fatalf("cached discover subs = %+v, want empty", subs)
	}
	if probes != 1 {
		t.Fatalf("negative cache miss, probes = %d, want 1", probes)
	}

	// TTL 过期后缓存失效；列表只读路径仍未命中且不触发探测
	now = now.Add(defaultExternalSubtitleCacheTTL + time.Second)
	if subs, ok := cachedExternalSubtitles(rawPath); ok || subs != nil {
		t.Fatalf("expired cache lookup = (%+v, %v), want (nil, false)", subs, ok)
	}
	if probes != 1 {
		t.Fatalf("list cache read triggered probe, probes = %d, want 1", probes)
	}

	// 过期后详情探测重新执行并回填结果
	nextSubs = []externalSubtitle{{FileName: "film.chi.srt", Ext: "srt", Language: "chi", DisplayTitle: "简体中文"}}
	subs := discoverExternalSubtitles(context.Background(), rawPath)
	if probes != 2 || len(subs) != 1 || subs[0].Language != "chi" {
		t.Fatalf("after expiry probes=%d subs=%+v, want probes=2 chi subtitle", probes, subs)
	}
	if cached, ok := cachedExternalSubtitles(rawPath); !ok || len(cached) != 1 {
		t.Fatalf("refilled cache = (%+v, %v), want 1 subtitle", cached, ok)
	}
}

func TestEmbyDetailProbeBackfillsListSubtitleTag(t *testing.T) {
	isolateSubtitleCache(t)
	probes := 0
	probeExternalSubtitles = func(context.Context, string) ([]externalSubtitle, error) {
		probes++
		return []externalSubtitle{{FileName: "film.chi.srt", Ext: "srt", Language: "chi", DisplayTitle: "简体中文"}}, nil
	}
	lib := &embyLibrary{}
	item := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/movies",
		FileName:   "film.mkv",
		MediaInfo:  `{"size":5,"duration":100,"streams":[{"type":"Video","codec":"h264"}]}`,
	}
	rawPath := MediaItemFilePath(item)

	// 列表先于详情：未命中不探测，暂无中文字幕标签
	before := lib.movieItem(item)
	if probes != 0 || embyTestHasTag(before.Tags, embyTagSubtitleChinese) {
		t.Fatalf("before detail probes=%d tags=%v", probes, before.Tags)
	}

	// 详情/播放路径探测并回填进程级缓存
	if subs := discoverExternalSubtitles(context.Background(), rawPath); len(subs) != 1 {
		t.Fatalf("detail discover subs = %+v, want 1", subs)
	}
	if probes != 1 {
		t.Fatalf("detail probes = %d, want 1", probes)
	}

	// 之后列表复用缓存，带中文字幕标签且不再探测
	after := lib.movieItem(item)
	if probes != 1 {
		t.Fatalf("list after backfill triggered probes=%d, want 1", probes)
	}
	if !embyTestHasTag(after.Tags, embyTagSubtitleChinese) {
		t.Fatalf("list after backfill tags = %v, want 中文字幕", after.Tags)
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

func discoverExternalSubtitles(ctx context.Context, videoRawPath string) []externalSubtitle {
	subs, _ := discoverExternalSubtitlesWithProbe(ctx, videoRawPath)
	return subs
}

func TestSubtitleSlotIdentity(t *testing.T) {
	warehouse := externalSubtitle{Language: "CHI", Ext: ".SRT", FileName: "warehouse.srt"}
	sidecars := []externalSubtitle{{Language: "chi", Ext: "srt"}, {Language: "chi", Ext: "ass"}, {Language: "eng", Ext: "srt"}}
	got := mergeExternalSubtitles([]externalSubtitle{warehouse}, sidecars)
	if len(got) != 3 || got[0].FileName != warehouse.FileName || got[1].Ext != "ass" || got[2].Language != "eng" {
		t.Fatalf("unexpected slots: %+v", got)
	}
}

func TestSubtitleFilenameExtension(t *testing.T) {
	subs := matchExternalSubtitles("film.mkv", []string{"film.SRT", "film. srt", "film.srt "})
	if len(subs) != 1 || subs[0].FileName != "film.SRT" || subs[0].Ext != "srt" {
		t.Fatalf("unexpected matches: %+v", subs)
	}
}
