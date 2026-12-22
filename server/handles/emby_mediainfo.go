package handles

import (
	"encoding/json"
	"math"
	"strings"
)

// embyMediaInfo 对应 MediaItem.MediaInfo 中保存的媒体技术信息 JSON：
//
//	{"container":"mkv","size":123,"duration":5400,"bitrate":8000000,
//	 "streams":[{"type":"Video","codec":"h264","width":1920,"height":1080,"bitrate":7000000},
//	            {"type":"Audio","codec":"aac","channels":2,"language":"chi"},
//	            {"type":"Subtitle","codec":"subrip","language":"chi"}]}
type embyMediaInfo struct {
	Container string                `json:"container"`
	Size      int64                 `json:"size"`
	Duration  float64               `json:"duration"` // 秒
	Bitrate   int                   `json:"bitrate"`
	Streams   []embyMediaInfoStream `json:"streams"`
}

type embyMediaInfoStream struct {
	Type     string `json:"type"`
	Codec    string `json:"codec"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Bitrate  int    `json:"bitrate"`
	Channels int    `json:"channels"`
	Language string `json:"language"`
	// 画质扩展字段（可选）：部分探测/手工数据会写入 HDR / 色彩传输 / Dolby Vision 信息
	HDR           string `json:"hdr"`
	ColorTransfer string `json:"color_transfer"`
	DolbyVision   bool   `json:"dolby_vision"`
}

// parseEmbyMediaInfo 解析持久化的 media_info；空串或非法 JSON 返回 false。
func parseEmbyMediaInfo(raw string) (*embyMediaInfo, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	var info embyMediaInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return nil, false
	}
	return &info, true
}

// embyDurationTicks 把秒（可能带小数）换算成 Emby 的 100ns ticks。
func embyDurationTicks(seconds float64) int64 {
	if seconds <= 0 {
		return 0
	}
	return int64(math.Round(seconds * 10_000_000))
}

func normalizeEmbyStreamType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "video":
		return "Video"
	case "audio":
		return "Audio"
	case "subtitle":
		return "Subtitle"
	default:
		return strings.TrimSpace(t)
	}
}

// toMediaStreams 把持久化轨道映射为 Emby MediaStream：Index 按顺序递增，
// 视频/音频的第一条标记为默认轨道；字幕轨的默认标记由 applyDefaultSubtitleStream 统一选择。
func (m *embyMediaInfo) toMediaStreams() []embyMediaStream {
	if m == nil || len(m.Streams) == 0 {
		return nil
	}
	out := make([]embyMediaStream, 0, len(m.Streams))
	seenType := make(map[string]bool)
	for _, s := range m.Streams {
		typ := normalizeEmbyStreamType(s.Type)
		st := embyMediaStream{
			Type:     typ,
			Index:    len(out),
			Codec:    s.Codec,
			Width:    s.Width,
			Height:   s.Height,
			BitRate:  s.Bitrate,
			Channels: s.Channels,
			Language: s.Language,
		}
		key := strings.ToLower(typ)
		if key != "subtitle" && !seenType[key] {
			st.IsDefault = true
			seenType[key] = true
		}
		out = append(out, st)
	}
	return out
}

// applyEmbyMediaInfo 将 media_info 填充到 MediaSource 的 Size/Bitrate/
// RunTimeTicks/MediaStreams。media_info 缺失或无法解析时保持原值。
func applyEmbyMediaInfo(source *embyMediaSource, raw string, fallbackDuration int) {
	info, ok := parseEmbyMediaInfo(raw)
	if !ok || source == nil {
		return
	}
	if info.Size > 0 {
		source.Size = info.Size
	}
	if info.Bitrate > 0 {
		source.Bitrate = info.Bitrate
	}
	if info.Duration > 0 {
		source.RunTimeTicks = embyDurationTicks(info.Duration)
	} else if source.RunTimeTicks == 0 {
		source.RunTimeTicks = embyTicks(fallbackDuration)
	}
	if streams := info.toMediaStreams(); len(streams) > 0 {
		source.MediaStreams = streams
	}
}
