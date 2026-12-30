package handles

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestEmbyTMDBExternalKey(t *testing.T) {
	cases := map[string]string{
		"tmdb:123":    "tmdb:123",
		" TMDB:00123": "tmdb:123",
		"tmdb:":       "",
		"douban:123":  "",
		"123":         "",
		"":            "",
	}
	for raw, want := range cases {
		if got := embyTMDBExternalKey(raw); got != want {
			t.Errorf("embyTMDBExternalKey(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestEmbyVersionQualityOrdering(t *testing.T) {
	mk := func(width, height int, hdr string, dv bool, bitrate int) string {
		info := embyMediaInfo{
			Bitrate: bitrate,
			Streams: []embyMediaInfoStream{{
				Type: "Video", Codec: "hevc", Width: width, Height: height,
				Bitrate: bitrate, HDR: hdr, DolbyVision: dv,
			}},
		}
		b, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	u2160DV := embyVersionQuality(mk(3840, 2160, "Dolby Vision", true, 2000), "a.mkv", 100)
	u2160HDR := embyVersionQuality(mk(3840, 2160, "HDR10", false, 2000), "a.mkv", 100)
	u2160SDR := embyVersionQuality(mk(3840, 2160, "", false, 2000), "a.mkv", 100)
	u1080 := embyVersionQuality(mk(1920, 1080, "HDR10", false, 2000), "a.mkv", 100)

	if !u2160DV.betterThan(u2160HDR) {
		t.Errorf("2160p DV should beat 2160p HDR: %+v vs %+v", u2160DV, u2160HDR)
	}
	if !u2160HDR.betterThan(u2160SDR) {
		t.Errorf("2160p HDR should beat 2160p SDR")
	}
	if !u2160SDR.betterThan(u1080) {
		t.Errorf("resolution must take precedence over HDR")
	}
	lowBitrate := embyVersionQuality(mk(3840, 2160, "HDR10", false, 1000), "a.mkv", 100)
	highBitrate := embyVersionQuality(mk(3840, 2160, "HDR10", false, 3000), "a.mkv", 100)
	if !highBitrate.betterThan(lowBitrate) {
		t.Errorf("bitrate should tiebreak")
	}
	// 无 media_info 时从文件名兜底分辨率与 HDR 标记
	byName := embyVersionQuality("", "Movie.2160p.DV.mkv", 0)
	if byName.Height != 2160 || byName.HDR != 2 {
		t.Errorf("filename fallback score = %+v, want 2160p DV", byName)
	}
	if got := embyVersionLabel(mk(3840, 2160, "Dolby Vision", true, 2000), "a.mkv"); got != "2160p DV" {
		t.Errorf("label = %q, want 2160p DV", got)
	}
	if got := embyVersionLabel(mk(1920, 1080, "", false, 100), "a.mkv"); got != "1080p" {
		t.Errorf("label = %q, want 1080p", got)
	}
	// ISO 原盘镜像在常见客户端无法直链播放：即使分辨率/体积占优，
	// 也必须排在可播版本之后，避免成为默认播放版本。
	iso2160 := embyVersionQuality("", "Movie.2160p.DV.iso", 90<<30)
	if !u1080.betterThan(iso2160) {
		t.Errorf("playable 1080p mkv should beat 2160p ISO: %+v vs %+v", u1080, iso2160)
	}
	iso1080 := embyVersionQuality("", "Movie.1080p.ISO", 40<<30)
	if !iso2160.betterThan(iso1080) {
		t.Errorf("among ISO versions higher resolution should still win")
	}
	if got := embyVersionLabel("", "Movie.2160p.iso"); got != "2160p ISO原盘" {
		t.Errorf("iso label = %q, want %q", got, "2160p ISO原盘")
	}
}

func setupEmbyMultiVersionTest(t *testing.T) (*model.User, []model.MediaItem) {
	t.Helper()
	admin, _ := setupEmbySecurityTest(t)
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	path := &model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "电影", Path: "/Movies"}
	if err := db.CreateMediaScanPath(path); err != nil {
		t.Fatal(err)
	}
	low := `{"bitrate":1000,"size":100,"duration":100,"streams":[{"type":"Video","codec":"h264","width":1920,"height":1080,"bitrate":1000}]}`
	high := `{"bitrate":3000,"size":300,"duration":100,"streams":[{"type":"Video","codec":"hevc","width":3840,"height":2160,"bitrate":3000,"hdr":"Dolby Vision","dolby_vision":true}]}`
	items := []model.MediaItem{
		{MediaType: model.MediaTypeVideo, ScanPathID: path.ID, FolderPath: "/Movies", FileName: "Film.1080p.mkv", ScrapedName: "测试电影", VideoType: "movie", ExternalID: "tmdb:42", MediaInfo: low, FileSize: 100},
		{MediaType: model.MediaTypeVideo, ScanPathID: path.ID, FolderPath: "/Movies", FileName: "Film.2160p.DV.mkv", ScrapedName: "测试电影", VideoType: "movie", ExternalID: "tmdb:42", MediaInfo: high, FileSize: 300},
		// 无 ExternalID 的同名影片不应被合并
		{MediaType: model.MediaTypeVideo, ScanPathID: path.ID, FolderPath: "/Movies", FileName: "Film.Alt.mkv", ScrapedName: "测试电影", VideoType: "movie", MediaInfo: low},
	}
	for i := range items {
		if err := db.CreateOrUpdateMediaItem(&items[i]); err != nil {
			t.Fatal(err)
		}
	}
	return admin, items
}

func TestEmbyMovieVersionGrouping(t *testing.T) {
	admin, items := setupEmbyMultiVersionTest(t)
	lib := loadEmbyLibrary(admin)
	groups := lib.movieGroups()
	if len(groups) != 2 {
		t.Fatalf("movieGroups len = %d, want 2 (grouped pair + standalone)", len(groups))
	}
	var grouped *embyMovieGroup
	for _, g := range groups {
		if len(g.Versions) == 2 {
			grouped = g
		}
	}
	if grouped == nil {
		t.Fatal("expected a 2-version group")
	}
	if grouped.Representative.ID != items[1].ID {
		t.Fatalf("representative = %d, want highest quality item %d", grouped.Representative.ID, items[1].ID)
	}
	if grouped.Versions[0].Score.Height != 2160 || grouped.Versions[1].Score.Height != 1080 {
		t.Fatalf("versions not sorted by quality desc: %+v", grouped.Versions)
	}
	// 计数只算一次
	if got := len(lib.childrenOf(embyLibMovie)); got != 2 {
		t.Fatalf("childrenOf(movie) = %d, want 2", got)
	}
	if got := len(lib.allItems()); got != 2 {
		t.Fatalf("allItems = %d, want 2 grouped movies", got)
	}
	counts := map[string]int{}
	for _, g := range lib.movieGroups() {
		counts[lib.libraryOf(g.Representative)]++
	}
	if counts[embyLibMovie] != 2 {
		t.Fatalf("movie count = %d, want 2", counts[embyLibMovie])
	}
}

func TestEmbyPlaybackInfoMultiVersionOrderAndSelection(t *testing.T) {
	admin, items := setupEmbyMultiVersionTest(t)
	lib := loadEmbyLibrary(admin)
	lowID := items[0].ID
	highID := items[1].ID
	highPublicID := lib.guid("mv-" + strconv.FormatUint(uint64(highID), 10))
	lowPublicID := lib.guid("mv-" + strconv.FormatUint(uint64(lowID), 10))

	// 默认顺序：画质降序，最高画质在前
	c, w := newEmbyTestContext(http.MethodGet, "/Items/"+highPublicID+"/PlaybackInfo", "", "192.0.2.70:1234")
	embyPlaybackInfo(c, lib, highPublicID)
	if w.Code != 200 {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		MediaSources []embyMediaSource
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.MediaSources) != 2 {
		t.Fatalf("MediaSources len = %d, want 2", len(resp.MediaSources))
	}
	if resp.MediaSources[0].Id != highPublicID || resp.MediaSources[1].Id != lowPublicID {
		t.Fatalf("default order ids = %q, %q; want %q, %q", resp.MediaSources[0].Id, resp.MediaSources[1].Id, highPublicID, lowPublicID)
	}
	if resp.MediaSources[0].Name != "2160p DV" || resp.MediaSources[1].Name != "1080p" {
		t.Fatalf("source names = %q, %q", resp.MediaSources[0].Name, resp.MediaSources[1].Name)
	}

	// 指定 MediaSourceId 时该版本置顶
	c2, w2 := newEmbyTestContext(http.MethodGet, "/Items/"+highPublicID+"/PlaybackInfo?MediaSourceId="+lowPublicID, "", "192.0.2.71:1234")
	embyPlaybackInfo(c2, lib, highPublicID)
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.MediaSources) != 2 || resp.MediaSources[0].Id != lowPublicID {
		t.Fatalf("requested source should be first, got %+v", resp.MediaSources)
	}

	// 取流时按 MediaSourceId 解析到选中版本的文件
	target, ok := lib.playTarget(lowPublicID)
	if !ok || target.RawPath != "/Movies/Film.1080p.mkv" {
		t.Fatalf("playTarget(low) = %+v, ok=%v", target, ok)
	}
	target, ok = lib.playTarget(highPublicID)
	if !ok || target.RawPath != "/Movies/Film.2160p.DV.mkv" {
		t.Fatalf("playTarget(high) = %+v, ok=%v", target, ok)
	}

	// 条目详情列出全部版本并设置 MediaSourceCount
	c3, w3 := newEmbyTestContext(http.MethodGet, "/Items/"+highPublicID, "", "192.0.2.72:1234")
	embyGetItem(c3, lib, highPublicID)
	if w3.Code != 200 {
		t.Fatalf("get item status = %d", w3.Code)
	}
	var detail embyItem
	if err := json.Unmarshal(w3.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.MediaSources) != 2 || detail.MediaSourceCount != 2 {
		t.Fatalf("detail sources=%d count=%d, want 2/2", len(detail.MediaSources), detail.MediaSourceCount)
	}

	// 单版本条目的对外 ID 不变
	single := items[2]
	singlePublicID := lib.guid("mv-" + strconv.FormatUint(uint64(single.ID), 10))
	c4, w4 := newEmbyTestContext(http.MethodGet, "/Items/"+singlePublicID+"/PlaybackInfo", "", "192.0.2.73:1234")
	embyPlaybackInfo(c4, lib, singlePublicID)
	if err := json.Unmarshal(w4.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.MediaSources) != 1 || resp.MediaSources[0].Id != singlePublicID {
		t.Fatalf("single-version source = %+v, want id %q", resp.MediaSources, singlePublicID)
	}
}

func (a embyQualityScore) betterThan(b embyQualityScore) bool {
	return a.compare(b) > 0
}

func TestEmbyResolvedVersionOrderAndDefault(t *testing.T) {
	_, user := setupEmbySecurityTest(t)
	lib := &embyLibrary{user: user, videos: []model.MediaItem{
		{ID: 1, FileName: "Film.4320p.DV.iso"},
		{ID: 2, FileName: "Film.1080p.DV.mkv"},
		{ID: 3, FileName: "Film.2160p.mkv", MediaInfo: `{"bitrate":9000}`},
		{ID: 4, FileName: "Film.2160p.HDR.mkv", MediaInfo: `{"bitrate":1000}`},
		{ID: 5, FileName: "Film.2160p.HDR.mp4", MediaInfo: `{"bitrate":2000}`},
	}}
	for i := range lib.videos {
		lib.videos[i].ExternalID = "tmdb:42"
		lib.videos[i].MediaType = model.MediaTypeVideo
		lib.videos[i].VideoType = "movie"
	}
	const id = "mv-2"
	target := playTargetForMovieItem(&lib.videos[1], 5)
	for _, tc := range []struct {
		requested string
		want      []uint
	}{
		{"", []uint{5, 4, 3, 2, 1}},
		{"unknown", []uint{5, 4, 3, 2, 1}},
		{embyGUID("mv-3"), []uint{3, 5, 4, 2, 1}},
	} {
		c, _ := newEmbyTestContext(http.MethodGet, "/Items/"+id, "", "192.0.2.1:1234")
		playback := lib.resolvePlayback(id, target, tc.requested)
		sources := playback.sources(c, id, false)
		def := playback.defaultTarget
		if len(sources) != len(tc.want) || def == nil || def.Item.ID != tc.want[0] {
			t.Fatalf("request %q: got %d sources and default %+v, want %v", tc.requested, len(sources), def, tc.want)
		}
		for i, itemID := range tc.want {
			want := embyNumericID("mv-" + strconv.FormatUint(uint64(itemID), 10))
			if sources[i].Id != want || sources[i].ItemId != id {
				t.Errorf("request %q: source %d = %q/%q, want %q/%q", tc.requested, i, sources[i].Id, sources[i].ItemId, want, id)
			}
		}
	}
}

func TestEmbyResolvedSingleVersionRequestID(t *testing.T) {
	const id = "mv-7"
	lib := &embyLibrary{videos: []model.MediaItem{{
		ID: 7, VideoType: "movie", MediaType: model.MediaTypeVideo,
		FileName: "Film", FolderPath: "/Movies",
		Episodes:  `[{"file_name":"Film.1080p.mkv"}]`,
		MediaInfo: `{"streams":[{"type":"Video"},{"type":"Audio"},{"type":"Audio","is_default":true}]}`,
	}}}
	target := playTargetForMovieItem(&lib.videos[0], 7)
	c, _ := newEmbyTestContext(http.MethodGet, "/Items/"+id, "", "192.0.2.1:1234")
	playback := lib.resolvePlayback(id, target, embyNumericID(id))
	sources := playback.sources(c, id, false)
	def := playback.defaultTarget
	if len(sources) != 1 || def == nil || def.RawPath != "/Movies/Film/Film.1080p.mkv" {
		t.Fatalf("got %d sources and default %+v", len(sources), def)
	}
	s := sources[0]
	if s.Id != id || s.ItemId != id || s.Name != "Film.1080p.mkv" || s.DirectStreamUrl != "/Videos/mv-7/stream.mkv?MediaSourceId=mv-7&Static=true" {
		t.Fatalf("single source changed: %+v", s)
	}
	if s.DefaultAudioStreamIndex == nil || *s.DefaultAudioStreamIndex != 2 {
		t.Fatalf("default audio = %v, want track 2", s.DefaultAudioStreamIndex)
	}
}
