package handles

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestComputeSubtitleState(t *testing.T) {
	videoOnly := []embyMediaStream{{Type: "Video", Index: 0, IsDefault: true}}
	embedded := []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
		{Type: "Subtitle", Index: 1, Language: "chi"},
	}
	external := []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
		{Type: "Subtitle", Index: 1, Language: "chi"},
		{Type: "Subtitle", Index: 2, Language: "chi", IsExternal: true},
	}
	cases := []struct {
		name         string
		streams      []embyMediaStream
		hasMediaInfo bool
		hasExternal  bool
		want         string
	}{
		{"embedded", embedded, true, false, "embedded"},
		{"none", videoOnly, true, false, "none"},
		{"unknown", videoOnly, false, false, "unknown"},
		{"external wins over embedded", external, true, true, "external"},
		{"external", videoOnly, true, true, "external"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeSubtitleState(tc.streams, tc.hasMediaInfo, tc.hasExternal); got != tc.want {
				t.Fatalf("computeSubtitleState = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMergeExternalSubtitlesWarehouseFirstAndDeduped(t *testing.T) {
	warehouse := []externalSubtitle{{
		FileName:  "film.warehouse.zh.srt",
		Ext:       "srt",
		Language:  "chi",
		Warehouse: true,
		Source:    "manual",
	}}
	sidecar := []externalSubtitle{
		{FileName: "film.chi.srt", Ext: "srt", Language: "chi"}, // 仓库已有该槽位
		{FileName: "film.eng.srt", Ext: "srt", Language: "eng"},
		{FileName: "film.chi.ass", Ext: "ass", Language: "chi"}, // 不同扩展名，不能去重
	}

	merged := mergeExternalSubtitles(warehouse, sidecar)
	if len(merged) != 3 {
		t.Fatalf("merged len = %d, want 3: %+v", len(merged), merged)
	}
	if !merged[0].Warehouse || merged[0].Language != "chi" || merged[0].Ext != "srt" {
		t.Fatalf("warehouse entry not first: %+v", merged[0])
	}
	if merged[1].FileName != "film.eng.srt" || merged[2].FileName != "film.chi.ass" {
		t.Fatalf("sidecar order changed: %+v", merged)
	}
}

func TestAppendExternalSubtitleStreamsWarehouseIndexes(t *testing.T) {
	source := &embyMediaSource{MediaStreams: []embyMediaStream{
		{Type: "Video", Index: 0, IsDefault: true},
	}}
	subs := []externalSubtitle{
		{FileName: "film.zh.srt", Ext: "srt", Language: "chi", Warehouse: true},
		{FileName: "film.en.ass", Ext: "ass", Language: "eng", Warehouse: true},
	}
	appendExternalSubtitleStreams(source, subs, "mv-1", "")
	if len(source.MediaStreams) != 3 {
		t.Fatalf("streams = %+v", source.MediaStreams)
	}
	first, second := source.MediaStreams[1], source.MediaStreams[2]
	if first.Index != 1 || second.Index != 2 || !first.IsExternal || !second.IsExternal {
		t.Fatalf("streams = %+v", source.MediaStreams)
	}
	if first.DeliveryUrl != "/Videos/mv-1/mv-1/Subtitles/1/Stream.srt?sub=0" {
		t.Fatalf("first DeliveryUrl = %q", first.DeliveryUrl)
	}
	if second.DeliveryUrl != "/Videos/mv-1/mv-1/Subtitles/2/Stream.ass?sub=1" {
		t.Fatalf("second DeliveryUrl = %q", second.DeliveryUrl)
	}
	if first.Codec != subtitleCodec("srt") || second.Codec != subtitleCodec("ass") {
		t.Fatalf("codecs = %q/%q", first.Codec, second.Codec)
	}
}

// apiErrorResponse 只解析接口返回的 error code，避免测试依赖完整响应结构。
func apiErrorResponse(t *testing.T, body []byte) int {
	t.Helper()
	var resp struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response %q: %v", body, err)
	}
	return resp.Code
}

func TestMediaSubtitleAdminValidation(t *testing.T) {
	invalidExt, invalidExtW := newEmbyTestContext(http.MethodPost, "/api/admin/media/subtitle",
		`{"video_path":"/movies/film.mkv","file_name":"film.mkv","content_base64":"aGk="}`, "")
	UploadMediaSubtitle(invalidExt)
	if code := apiErrorResponse(t, invalidExtW.Body.Bytes()); code != 400 {
		t.Fatalf("invalid ext code = %d, body=%s", code, invalidExtW.Body.String())
	}

	oversized, oversizedW := newEmbyTestContext(http.MethodPost, "/api/admin/media/subtitle",
		`{"video_path":"/movies/film.mkv","file_name":"film.srt","content_base64":"`+
			base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", maxSubtitleUploadBytes+1)))+`"}`,
		"")
	UploadMediaSubtitle(oversized)
	if code := apiErrorResponse(t, oversizedW.Body.Bytes()); code != 400 {
		t.Fatalf("oversize code = %d, body=%s", code, oversizedW.Body.String())
	}

	invalidState, invalidStateW := newEmbyTestContext(http.MethodPost, "/api/admin/media/subtitle/state",
		`{"video_path":"/movies/film.mkv","state":"bogus"}`, "")
	UpdateMediaSubtitleState(invalidState)
	if code := apiErrorResponse(t, invalidStateW.Body.Bytes()); code != 400 {
		t.Fatalf("invalid state code = %d, body=%s", code, invalidStateW.Body.String())
	}

	missingPath, missingPathW := newEmbyTestContext(http.MethodPost, "/api/admin/media/subtitle/state",
		`{"state":"external"}`, "")
	UpdateMediaSubtitleState(missingPath)
	if code := apiErrorResponse(t, missingPathW.Body.Bytes()); code != 400 {
		t.Fatalf("missing path code = %d, body=%s", code, missingPathW.Body.String())
	}
}

func TestEmbyWarehouseSubtitlePlaybackAndStreaming(t *testing.T) {
	user, item := setupExternalSubtitleTest(t)
	rawPath := MediaItemFilePath(item)
	content := []byte("1\n00:00:01,000 --> 00:00:02,000\n仓库字幕\n")
	if err := db.UpsertMediaSubtitle(&model.MediaSubtitle{
		PathHash:  model.SubtitlePathHash(rawPath),
		VideoPath: rawPath,
		FileName:  "film.warehouse.zh.srt",
		Ext:       "srt",
		Language:  "chi",
		Source:    "manual",
		Content:   content,
		Size:      int64(len(content)),
	}); err != nil {
		t.Fatal(err)
	}
	id := "mv-" + strconv.FormatUint(uint64(item.ID), 10)
	src := playbackInfoSource(t, user, id)

	// 仓库的 chi.srt 顶替同目录外挂 film.chi.srt，避免同槽位出现两条轨。
	var external []embyMediaStream
	for _, st := range src.MediaStreams {
		if st.IsExternal {
			external = append(external, st)
		}
	}
	if len(external) != 3 {
		t.Fatalf("external streams = %+v, want 3", external)
	}
	if external[0].Language != "chi" || !strings.Contains(external[0].DeliveryUrl, "sub=0") {
		t.Fatalf("first external stream = %+v", external[0])
	}

	c, w := newEmbyTestContext(http.MethodGet, "/Videos/"+id+"/"+id+"/Subtitles/3/Stream.srt?sub=0", "", "192.0.2.72:1234")
	embySubtitleStream(c, user, id)
	if w.Code != http.StatusOK {
		t.Fatalf("warehouse stream status = %d, body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "仓库字幕") {
		t.Fatalf("warehouse stream body = %q", w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != subtitleContentType("srt") {
		t.Fatalf("Content-Type = %q, want %q", ct, subtitleContentType("srt"))
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", cc)
	}
}

func TestSubtitleWarehouseLookupFailureDoesNotPersistNone(t *testing.T) {
	_, item := setupExternalSubtitleTest(t)
	path := MediaItemFilePath(item)
	if err := db.GetDb().Migrator().DropTable(&model.MediaSubtitle{}); err != nil {
		t.Fatal(err)
	}
	batch := loadSubtitleBatch([]string{path}, true)
	res := batch.resolve(context.Background(), path)
	if res.warehouseOK {
		t.Fatal("warehouse lookup unexpectedly succeeded")
	}
	persistSubtitleState(&embyPlayTarget{RawPath: path, MediaInfo: `{"streams":[]}`}, &embyMediaSource{}, res)
	if _, err := db.GetMediaSubtitleState(path); err == nil {
		t.Fatal("failed warehouse lookup recorded a subtitle state")
	}
}

func TestPersistSubtitleStateRefreshesChangedSource(t *testing.T) {
	_, item := setupExternalSubtitleTest(t)
	path := MediaItemFilePath(item)
	if err := db.UpsertMediaSubtitleState(&model.MediaSubtitleState{
		VideoPath: path, State: "external", Source: "warehouse",
	}); err != nil {
		t.Fatal(err)
	}
	res := subtitleStateResolution{
		subs:        []externalSubtitle{{FileName: "film.eng.srt", Ext: "srt", Language: "eng"}},
		warehouseOK: true, probed: true,
		existing: model.MediaSubtitleState{State: "external", Source: "warehouse"},
	}
	persistSubtitleState(&embyPlayTarget{RawPath: path, MediaInfo: `{"streams":[]}`}, &embyMediaSource{}, res)
	state, err := db.GetMediaSubtitleState(path)
	if err != nil || state.State != "external" || state.Source != "sidecar" {
		t.Fatalf("state=%+v err=%v, want external/sidecar", state, err)
	}
}
