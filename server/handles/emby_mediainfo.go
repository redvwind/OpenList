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
//	            {"type":"Audio","codec":"aac","channels":2,"language":"eng","is_default":true},
//	            {"type":"Audio","codec":"aac","channels":2,"language":"chi"},
//	            {"type":"Subtitle","codec":"subrip","language":"chi"}]}
//
// is_default 来自文件轨道的 disposition.default（ffprobe 探测时写入），
// 是默认音轨的唯一依据：不按语言强行选轨（如 chi 配音轨）。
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
	// IsDefault 为文件轨道的 disposition.default 标记；Default 为兼容别名。
	IsDefault bool `json:"is_default"`
	Default   bool `json:"default"`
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

// toMediaStreams 把持久化轨道映射为 Emby MediaStream：Index 按顺序递增。
// 视频/音频的默认轨道以文件自带的 default 标记（is_default）为准，
// 同类型多条标记时取第一条标记的；无任何标记时回落到该类型第一条。
// 不按语言强行选轨。字幕轨的默认标记由 applyDefaultSubtitleStream 统一选择
// （默认中文策略不变），这里不标记字幕默认。
func (m *embyMediaInfo) toMediaStreams() []embyMediaStream {
	if m == nil || len(m.Streams) == 0 {
		return nil
	}
	// 先定每种类型（字幕除外）的默认轨位置
	defaultPos := make(map[string]int)
	firstPos := make(map[string]int)
	for i, s := range m.Streams {
		key := strings.ToLower(normalizeEmbyStreamType(s.Type))
		if key == "subtitle" {
			continue
		}
		if _, ok := firstPos[key]; !ok {
			firstPos[key] = i
		}
		if s.IsDefault || s.Default {
			if _, ok := defaultPos[key]; !ok {
				defaultPos[key] = i
			}
		}
	}
	for key, pos := range firstPos {
		if _, ok := defaultPos[key]; !ok {
			defaultPos[key] = pos
		}
	}
	out := make([]embyMediaStream, 0, len(m.Streams))
	for i, s := range m.Streams {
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
		if pos, ok := defaultPos[strings.ToLower(typ)]; ok && pos == i {
			st.IsDefault = true
		}
		out = append(out, st)
	}
	return out
}

// applyDefaultAudioStream 设置 DefaultAudioStreamIndex 并同步 Audio 流的 IsDefault：
// 以已标记 IsDefault 的音轨（即文件 default 轨）为准，无标记时取第一条音轨；
// 无音轨时保持 nil。不按语言选轨。字幕默认由 applyDefaultSubtitleStream 处理，不受影响。
func applyDefaultAudioStream(source *embyMediaSource) {
	if source == nil {
		return
	}
	chosen := -1
	for i, st := range source.MediaStreams {
		if !strings.EqualFold(st.Type, "Audio") {
			continue
		}
		if chosen < 0 {
			chosen = i
		}
		if st.IsDefault {
			chosen = i
			break
		}
	}
	if chosen < 0 {
		source.DefaultAudioStreamIndex = nil
		return
	}
	for i := range source.MediaStreams {
		if strings.EqualFold(source.MediaStreams[i].Type, "Audio") {
			source.MediaStreams[i].IsDefault = i == chosen
		}
	}
	idx := source.MediaStreams[chosen].Index
	source.DefaultAudioStreamIndex = &idx
}

// synthesizeEmbyStreams 在没有 media_info 时按文件名/容器推断视频+音频轨。
// 分享挂载条目普遍没有探测信息，只给一条无 Codec 的 Video 轨会让部分
// 客户端（网易爆米花 Filmly）按 DeviceProfile 判定不支持直连、转而请求
// 转码 main.m3u8，本服务无转码，最终报「获取播放地址失败」；CapyPlayer
// 不做该判定所以能播。推断值只影响客户端选播放方式，实际解码由播放器
// 按真实码流进行。
func synthesizeEmbyStreams(name, container string) []embyMediaStream {
	lower := strings.ToLower(name)
	videoCodec := "h264"
	switch {
	case strings.Contains(lower, "hevc") || strings.Contains(lower, "h265") ||
		strings.Contains(lower, "x265") || strings.Contains(lower, "h.265"):
		videoCodec = "hevc"
	case strings.Contains(lower, "av1"):
		videoCodec = "av1"
	case strings.Contains(lower, "vp9"):
		videoCodec = "vp9"
	case strings.Contains(lower, "mpeg2") || strings.Contains(lower, "mpeg-2"):
		videoCodec = "mpeg2video"
	}
	// 无分辨率标记时给 1080p 默认值：Width/Height 缺失（0）会让
	// Filmly 的 DeviceProfile 条件判定失败、拒绝直连改请求转码。
	width, height := 1920, 1080
	switch {
	case strings.Contains(lower, "2160p") || strings.Contains(lower, "4k"):
		width, height = 3840, 2160
	case strings.Contains(lower, "1080p") || strings.Contains(lower, "1080i"):
		width, height = 1920, 1080
	case strings.Contains(lower, "720p"):
		width, height = 1280, 720
	case strings.Contains(lower, "576p"):
		width, height = 1024, 576
	case strings.Contains(lower, "480p"):
		width, height = 854, 480
	}
	audioCodec := "aac"
	switch {
	case strings.Contains(lower, "truehd") || strings.Contains(lower, "atmos"):
		audioCodec = "truehd"
	case strings.Contains(lower, "dts"):
		audioCodec = "dca"
	case strings.Contains(lower, "eac3") || strings.Contains(lower, "ddp") ||
		strings.Contains(lower, "dd+"):
		audioCodec = "eac3"
	case strings.Contains(lower, "ac3") || strings.Contains(lower, "dd5"):
		audioCodec = "ac3"
	case strings.Contains(lower, "flac"):
		audioCodec = "flac"
	case strings.Contains(lower, "mp3"):
		audioCodec = "mp3"
	}
	_ = container
	videoBitRate := 8000000
	switch {
	case height >= 2160:
		videoBitRate = 20000000
	case height <= 720:
		videoBitRate = 4000000
	}
	return []embyMediaStream{
		{Type: "Video", Index: 0, Codec: videoCodec, Width: width, Height: height, BitRate: videoBitRate, IsDefault: true},
		{Type: "Audio", Index: 1, Codec: audioCodec, Channels: 2, BitRate: 128000, SampleRate: 48000, IsDefault: true},
	}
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
