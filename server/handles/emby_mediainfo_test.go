package handles

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestParseEmbyMediaInfoAndStreams(t *testing.T) {
	raw := `{"container":"mkv","size":123,"duration":5400,"bitrate":8000000,"streams":[{"type":"Video","codec":"h264","width":1920,"height":1080,"bitrate":7000000},{"type":"Audio","codec":"aac","channels":2,"language":"chi"},{"type":"Subtitle","codec":"subrip","language":"chi"}]}`
	info, ok := parseEmbyMediaInfo(raw)
	if !ok {
		t.Fatal("expected media_info to parse")
	}
	if info.Container != "mkv" || info.Size != 123 || info.Duration != 5400 || info.Bitrate != 8000000 {
		t.Fatalf("unexpected info: %+v", info)
	}
	streams := info.toMediaStreams()
	if len(streams) != 3 {
		t.Fatalf("streams len = %d, want 3", len(streams))
	}
	for i, st := range streams {
		if st.Index != i {
			t.Errorf("stream[%d].Index = %d, want %d", i, st.Index, i)
		}
		// 视频/音频第一条为默认；字幕轨默认由 applyDefaultSubtitleStream 选择
		wantDefault := st.Type != "Subtitle"
		if st.IsDefault != wantDefault {
			t.Errorf("stream[%d] (%s) IsDefault = %v, want %v", i, st.Type, st.IsDefault, wantDefault)
		}
	}
	if streams[0].Type != "Video" || streams[0].Codec != "h264" || streams[0].Width != 1920 || streams[0].Height != 1080 || streams[0].BitRate != 7000000 {
		t.Errorf("video stream = %+v", streams[0])
	}
	if streams[1].Type != "Audio" || streams[1].Codec != "aac" || streams[1].Channels != 2 || streams[1].Language != "chi" {
		t.Errorf("audio stream = %+v", streams[1])
	}
	if streams[2].Type != "Subtitle" || streams[2].Codec != "subrip" || streams[2].Language != "chi" {
		t.Errorf("subtitle stream = %+v", streams[2])
	}

	// 第二条同类型轨道不是默认
	multi := &embyMediaInfo{Streams: []embyMediaInfoStream{
		{Type: "Audio", Codec: "aac"},
		{Type: "Audio", Codec: "ac3"},
		{Type: "Video", Codec: "hevc"},
	}}
	ms := multi.toMediaStreams()
	if !ms[0].IsDefault || ms[1].IsDefault || !ms[2].IsDefault {
		t.Fatalf("default flags = %v %v %v, want true false true", ms[0].IsDefault, ms[1].IsDefault, ms[2].IsDefault)
	}
	for i, st := range ms {
		if st.Index != i {
			t.Errorf("multi stream[%d].Index = %d", i, st.Index)
		}
	}

	if _, ok := parseEmbyMediaInfo("  "); ok {
		t.Error("empty media_info should not parse")
	}
	if _, ok := parseEmbyMediaInfo("{bad json"); ok {
		t.Error("invalid media_info should not parse")
	}
}

func TestApplyEmbyMediaInfo(t *testing.T) {
	source := &embyMediaSource{
		Size:         0,
		RunTimeTicks: embyTicks(100),
		MediaStreams: []embyMediaStream{{Type: "Video", Index: 0, IsDefault: true}},
	}
	raw := `{"container":"mkv","size":999,"duration":5400,"bitrate":8000000,"streams":[{"type":"Video","codec":"h264","width":1920,"height":1080,"bitrate":7000000},{"type":"Audio","codec":"aac","channels":2,"language":"chi"}]}`
	applyEmbyMediaInfo(source, raw, 100)
	if source.Size != 999 {
		t.Errorf("Size = %d, want 999", source.Size)
	}
	if source.Bitrate != 8000000 {
		t.Errorf("Bitrate = %d, want 8000000", source.Bitrate)
	}
	if source.RunTimeTicks != embyTicks(5400) {
		t.Errorf("RunTimeTicks = %d, want %d", source.RunTimeTicks, embyTicks(5400))
	}
	if len(source.MediaStreams) != 2 || source.MediaStreams[0].Width != 1920 {
		t.Errorf("MediaStreams = %+v", source.MediaStreams)
	}

	// duration 缺失时回落到条目时长；无 media_info 时保持原样
	source2 := &embyMediaSource{RunTimeTicks: embyTicks(120), MediaStreams: []embyMediaStream{{Type: "Video"}}}
	applyEmbyMediaInfo(source2, `{"size":42}`, 120)
	if source2.Size != 42 {
		t.Errorf("Size = %d, want 42", source2.Size)
	}
	if source2.RunTimeTicks != embyTicks(120) {
		t.Errorf("RunTimeTicks = %d, want fallback %d", source2.RunTimeTicks, embyTicks(120))
	}
	if len(source2.MediaStreams) != 1 || source2.MediaStreams[0].Type != "Video" {
		t.Errorf("MediaStreams should remain unchanged, got %+v", source2.MediaStreams)
	}

	source3 := &embyMediaSource{Size: 7, RunTimeTicks: embyTicks(33), MediaStreams: []embyMediaStream{{Type: "Audio"}}}
	applyEmbyMediaInfo(source3, "", 33)
	if source3.Size != 7 || source3.RunTimeTicks != embyTicks(33) || len(source3.MediaStreams) != 1 {
		t.Errorf("empty media_info should leave source unchanged: %+v", source3)
	}
}

// 构造带逐集 media_info 的剧集库：S01E01 有逐集信息，S01E02 没有。
func setupEmbyEpisodeMediaInfoTest(t *testing.T) (*model.User, *model.MediaItem) {
	t.Helper()
	_, user := setupEmbySecurityTest(t)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	ep1Info := `{"container":"mkv","size":111,"duration":2400,"bitrate":5000000,"streams":[{"type":"Video","codec":"hevc","width":3840,"height":2160,"bitrate":4500000}]}`
	eps := []model.EpisodeInfo{
		{FileName: "S01E01.mkv", Index: 1, Season: 1, Title: "第一集", MediaInfo: ep1Info},
		{FileName: "S01E02.mkv", Index: 2, Season: 1, Title: "第二集"},
	}
	raw, err := json.Marshal(eps)
	if err != nil {
		t.Fatal(err)
	}
	item := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/tv",
		FileName:   "show",
		IsFolder:   true,
		VideoType:  "tv",
		Episodes:   string(raw),
	}
	if err := db.UpdateMediaItem(item); err != nil {
		t.Fatal(err)
	}
	return user, item
}

func playbackInfoSource(t *testing.T, user *model.User, id string) embyMediaSource {
	t.Helper()
	lib := loadEmbyLibrary(user)
	c, w := newEmbyTestContext(http.MethodGet, "/Items/"+id+"/PlaybackInfo", "", "192.0.2.60:1234")
	embyPlaybackInfo(c, lib, id)
	if w.Code != 200 {
		t.Fatalf("PlaybackInfo status = %d, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		MediaSources []embyMediaSource
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.MediaSources) != 1 {
		t.Fatalf("MediaSources len = %d, want 1", len(resp.MediaSources))
	}
	return resp.MediaSources[0]
}

func TestEmbyPlaybackInfoAppliesEpisodeMediaInfo(t *testing.T) {
	user, item := setupEmbyEpisodeMediaInfoTest(t)
	itemID := strconv.FormatUint(uint64(item.ID), 10)

	// S01E01：逐集 media_info 生效
	src := playbackInfoSource(t, user, "ep-"+itemID+"-1-1")
	if src.Size != 111 || src.Bitrate != 5000000 || src.RunTimeTicks != embyTicks(2400) {
		t.Fatalf("ep1 source = size %d bitrate %d ticks %d", src.Size, src.Bitrate, src.RunTimeTicks)
	}
	if len(src.MediaStreams) != 1 || src.MediaStreams[0].Width != 3840 || src.MediaStreams[0].Codec != "hevc" {
		t.Fatalf("ep1 streams = %+v", src.MediaStreams)
	}

	// S01E02：没有逐集信息，按文件名推断视频+音频轨（避免客户端拒绝直连）
	src2 := playbackInfoSource(t, user, "ep-"+itemID+"-1-2")
	if src2.Size != 0 || src2.RunTimeTicks != 0 {
		t.Fatalf("ep2 should not have media_info applied: size %d ticks %d", src2.Size, src2.RunTimeTicks)
	}
	if len(src2.MediaStreams) != 2 || src2.MediaStreams[0].Type != "Video" ||
		src2.MediaStreams[0].Codec != "h264" || src2.MediaStreams[1].Type != "Audio" ||
		src2.MediaStreams[1].Codec != "aac" {
		t.Fatalf("ep2 streams = %+v", src2.MediaStreams)
	}
}

func TestEmbyEpisodeItemDurationFromMediaInfo(t *testing.T) {
	user, item := setupEmbyEpisodeMediaInfoTest(t)
	lib := &embyLibrary{user: user, videos: []model.MediaItem{*item}}
	ep := lib.findEpisode("ep-" + strconv.FormatUint(uint64(item.ID), 10) + "-1-1")
	if ep == nil {
		t.Fatal("episode not found")
	}
	dto := lib.episodeItem(ep)
	if dto.RunTimeTicks != embyTicks(2400) {
		t.Fatalf("episode RunTimeTicks = %d, want %d", dto.RunTimeTicks, embyTicks(2400))
	}
}

func TestEmbyPlaybackInfoMovieFolderPrefersEpisodeMediaInfo(t *testing.T) {
	_, user := setupEmbySecurityTest(t)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	mkEpisodes := func(name, epInfo string) string {
		eps := []model.EpisodeInfo{{FileName: name, Index: 1, Title: "正片", MediaInfo: epInfo}}
		raw, err := json.Marshal(eps)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	item := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/movies",
		FileName:   "film",
		IsFolder:   true,
		VideoType:  "movie",
		MediaInfo:  `{"size":200,"duration":100,"streams":[{"type":"Video","codec":"h264"}]}`,
		Episodes:   mkEpisodes("film.mkv", `{"size":300,"duration":7200,"streams":[{"type":"Video","codec":"hevc"}]}`),
	}
	if err := db.UpdateMediaItem(item); err != nil {
		t.Fatal(err)
	}
	src := playbackInfoSource(t, user, "mv-"+strconv.FormatUint(uint64(item.ID), 10))
	if src.Size != 300 || src.RunTimeTicks != embyTicks(7200) || len(src.MediaStreams) != 1 || src.MediaStreams[0].Codec != "hevc" {
		t.Fatalf("movie folder source = %+v", src)
	}

	// 集上没有 media_info 时回落到条目级
	item2 := &model.MediaItem{
		MediaType:  model.MediaTypeVideo,
		FolderPath: "/movies",
		FileName:   "film2",
		IsFolder:   true,
		VideoType:  "movie",
		MediaInfo:  `{"size":200,"duration":100,"streams":[{"type":"Video","codec":"h264"}]}`,
		Episodes:   mkEpisodes("film2.mkv", ""),
	}
	if err := db.UpdateMediaItem(item2); err != nil {
		t.Fatal(err)
	}
	src2 := playbackInfoSource(t, user, "mv-"+strconv.FormatUint(uint64(item2.ID), 10))
	if src2.Size != 200 || src2.RunTimeTicks != embyTicks(100) || len(src2.MediaStreams) != 1 || src2.MediaStreams[0].Codec != "h264" {
		t.Fatalf("movie folder fallback source = %+v", src2)
	}
}

// 默认音轨以文件 default 标记为准，不按语言强行选 chi；
// 无标记时回落第一条音轨；字幕默认中文策略不受影响。
func TestDefaultAudioStreamFollowsFileDefault(t *testing.T) {
	// chi 配音轨在前、eng 原声轨带 is_default：默认必须是 eng（index 2）
	raw := `{"container":"mkv","streams":[
		{"type":"Video","codec":"h264","is_default":true},
		{"type":"Audio","codec":"aac","channels":2,"language":"chi"},
		{"type":"Audio","codec":"ac3","channels":6,"language":"eng","is_default":true},
		{"type":"Subtitle","codec":"subrip","language":"eng"},
		{"type":"Subtitle","codec":"subrip","language":"chi"}]}`
	source := &embyMediaSource{}
	applyEmbyMediaInfo(source, raw, 0)
	applyDefaultAudioStream(source)
	applyDefaultSubtitleStream(source)
	if source.DefaultAudioStreamIndex == nil || *source.DefaultAudioStreamIndex != 2 {
		t.Fatalf("DefaultAudioStreamIndex = %v, want 2 (file default eng, not chi)", source.DefaultAudioStreamIndex)
	}
	for _, st := range source.MediaStreams {
		if st.Type == "Audio" && st.IsDefault != (st.Index == 2) {
			t.Errorf("audio stream %d (%s) IsDefault = %v, want %v", st.Index, st.Language, st.IsDefault, st.Index == 2)
		}
	}
	// 字幕仍默认中文（index 4）
	if source.DefaultSubtitleStreamIndex == nil || *source.DefaultSubtitleStreamIndex != 4 {
		t.Fatalf("DefaultSubtitleStreamIndex = %v, want 4 (embedded chi)", source.DefaultSubtitleStreamIndex)
	}

	// 无 default 标记（存量 media_info）：回落第一条音轨，即使它是 chi
	rawNoFlag := `{"streams":[
		{"type":"Video","codec":"h264"},
		{"type":"Audio","codec":"aac","language":"chi"},
		{"type":"Audio","codec":"ac3","language":"eng"}]}`
	source2 := &embyMediaSource{}
	applyEmbyMediaInfo(source2, rawNoFlag, 0)
	applyDefaultAudioStream(source2)
	if source2.DefaultAudioStreamIndex == nil || *source2.DefaultAudioStreamIndex != 1 {
		t.Fatalf("no-flag DefaultAudioStreamIndex = %v, want 1 (first audio)", source2.DefaultAudioStreamIndex)
	}

	// 多条音轨带标记时取第一条标记的；default 别名字段同样生效
	rawMulti := `{"streams":[
		{"type":"Audio","codec":"aac","language":"chi"},
		{"type":"Audio","codec":"ac3","language":"eng","default":true},
		{"type":"Audio","codec":"dts","language":"jpn","is_default":true}]}`
	source3 := &embyMediaSource{}
	applyEmbyMediaInfo(source3, rawMulti, 0)
	applyDefaultAudioStream(source3)
	if source3.DefaultAudioStreamIndex == nil || *source3.DefaultAudioStreamIndex != 1 {
		t.Fatalf("multi-flag DefaultAudioStreamIndex = %v, want 1 (first flagged)", source3.DefaultAudioStreamIndex)
	}

	// 无音轨时不下发 DefaultAudioStreamIndex
	source4 := &embyMediaSource{MediaStreams: []embyMediaStream{{Type: "Video", Index: 0, IsDefault: true}}}
	applyDefaultAudioStream(source4)
	if source4.DefaultAudioStreamIndex != nil {
		t.Fatalf("no-audio DefaultAudioStreamIndex = %v, want nil", *source4.DefaultAudioStreamIndex)
	}
}

func TestSynthesizeEmbyStreams(t *testing.T) {
	streams := synthesizeEmbyStreams("Film.2160p.HEVC.DTS-HD.mkv", "mkv")
	if streams[0].Codec != "hevc" || streams[0].Width != 3840 || streams[1].Codec != "dca" {
		t.Fatalf("streams = %+v", streams)
	}
	streams = synthesizeEmbyStreams("爸爸去哪儿 - S01E01 - 第1集.mp4", "mp4")
	if streams[0].Codec != "h264" || streams[1].Codec != "aac" || streams[1].Index != 1 ||
		streams[0].Width != 1920 || streams[0].Height != 1080 || streams[0].BitRate == 0 ||
		streams[1].BitRate == 0 || streams[1].SampleRate == 0 {
		t.Fatalf("streams = %+v", streams)
	}
}
