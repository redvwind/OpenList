package handles

import (
	"testing"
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
		if !st.IsDefault {
			t.Errorf("stream[%d] (%s) should be default first of its type", i, st.Type)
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
