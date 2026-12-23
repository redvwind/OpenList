package handles

import (
	"context"
	"fmt"
	"io"
	stdnet "net/http"
	"net/url"
	stdpath "path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	inet "github.com/OpenListTeam/OpenList/v4/internal/net"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/gin-gonic/gin"
)

// externalSubtitle 同一目录下与视频同名的外挂字幕文件。
type externalSubtitle struct {
	FileName     string
	Ext          string // 小写扩展名：srt/ass/ssa/vtt/sub
	Language     string // chi/cht/eng/jpn/kor/und
	DisplayTitle string
}

// 支持的外挂字幕扩展名
var externalSubtitleExts = map[string]bool{
	"srt": true,
	"ass": true,
	"ssa": true,
	"vtt": true,
	"sub": true,
}

// 繁体中文语言标记（优先级高于 zh 等通用中文标记）
var subtitleLangTraditional = map[string]bool{
	"cht": true, "tc": true, "繁体": true, "繁體": true,
	"hant": true, "tw": true, "hk": true,
}

var subtitleLangChinese = map[string]bool{
	"zh": true, "zho": true, "chi": true, "chs": true,
	"sc": true, "简体": true, "中文": true, "hans": true, "cn": true,
}

var subtitleLangEnglish = map[string]bool{
	"en": true, "eng": true,
}

var subtitleLangJapanese = map[string]bool{
	"ja": true, "jpn": true, "jp": true,
}

var subtitleLangKorean = map[string]bool{
	"ko": true, "kor": true, "kr": true,
}

// matchExternalSubtitles 从目录条目名中挑出与视频同名的外挂字幕并解析语言。
// 纯函数，便于单元测试：先按文件名排序，保证结果顺序稳定。
func matchExternalSubtitles(videoName string, entries []string) []externalSubtitle {
	videoExt := stdpath.Ext(videoName)
	videoBase := strings.TrimSuffix(videoName, videoExt)
	if videoBase == "" {
		return nil
	}
	out := make([]externalSubtitle, 0, 4)
	for _, name := range entries {
		ext := strings.ToLower(strings.TrimPrefix(stdpath.Ext(name), "."))
		if !externalSubtitleExts[ext] {
			continue
		}
		base := strings.TrimSuffix(name, stdpath.Ext(name))
		var suffix string
		switch {
		case strings.EqualFold(base, videoBase):
			suffix = ""
		case len(base) > len(videoBase) &&
			strings.EqualFold(base[:len(videoBase)], videoBase) &&
			base[len(videoBase)] == '.':
			suffix = base[len(videoBase)+1:]
		default:
			continue
		}
		lang := parseSubtitleLanguage(suffix)
		out = append(out, externalSubtitle{
			FileName:     name,
			Ext:          ext,
			Language:     lang,
			DisplayTitle: subtitleDisplayTitle(lang, name),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FileName < out[j].FileName })
	return out
}

// parseSubtitleLanguage 从字幕文件名去掉视频名后的后缀段解析语言。
// 繁体标记优先判断，避免 zh.hant 被误判为简体。
func parseSubtitleLanguage(suffix string) string {
	suffix = strings.TrimSpace(suffix)
	if suffix == "" {
		return "und"
	}
	fields := strings.FieldsFunc(strings.ToLower(suffix), func(r rune) bool {
		return r == '.' || r == '-' || r == '_' || r == '&' || r == ' ' || r == '+'
	})
	for _, tok := range fields {
		if subtitleLangTraditional[tok] {
			return "cht"
		}
	}
	for _, tok := range fields {
		switch {
		case subtitleLangChinese[tok]:
			return "chi"
		case subtitleLangEnglish[tok]:
			return "eng"
		case subtitleLangJapanese[tok]:
			return "jpn"
		case subtitleLangKorean[tok]:
			return "kor"
		}
	}
	return "und"
}

func subtitleDisplayTitle(lang, fileName string) string {
	switch lang {
	case "chi":
		return "简体中文"
	case "cht":
		return "繁体中文"
	case "eng":
		return "英语"
	case "jpn":
		return "日语"
	case "kor":
		return "韩语"
	default:
		return fileName
	}
}

// subtitleCodec 把字幕扩展名映射为 Emby 的 Codec 字段
func subtitleCodec(ext string) string {
	switch strings.ToLower(ext) {
	case "srt", "sub":
		return "subrip"
	case "ass", "ssa":
		return "ass"
	case "vtt":
		return "webvtt"
	default:
		return strings.ToLower(ext)
	}
}

// subtitleContentType 返回字幕响应 Content-Type
func subtitleContentType(ext string) string {
	switch strings.ToLower(ext) {
	case "srt", "sub":
		return "application/x-subrip; charset=utf-8"
	case "ass", "ssa":
		return "text/x-ssa"
	case "vtt":
		return "text/vtt"
	default:
		return "text/plain; charset=utf-8"
	}
}

// 进程级外挂字幕缓存：key 为视频 rawPath，同时缓存空结果（负缓存）。
// 列表构造路径只读缓存，详情/播放路径探测后回填，避免列表逐条 fs.List。
const defaultExternalSubtitleCacheTTL = 30 * time.Minute

type externalSubtitleCacheEntry struct {
	subs      []externalSubtitle
	expiresAt time.Time
}

type externalSubtitleCache struct {
	mu      sync.RWMutex
	entries map[string]externalSubtitleCacheEntry
	ttl     time.Duration
	now     func() time.Time
}

func newExternalSubtitleCache(ttl time.Duration) *externalSubtitleCache {
	return &externalSubtitleCache{
		entries: map[string]externalSubtitleCacheEntry{},
		ttl:     ttl,
		now:     time.Now,
	}
}

var processExternalSubtitleCache = newExternalSubtitleCache(defaultExternalSubtitleCacheTTL)

// get 返回缓存结果；ok=false 表示未命中或已过期（含负缓存命中时 subs=nil, ok=true）。
func (c *externalSubtitleCache) get(rawPath string) ([]externalSubtitle, bool) {
	if c == nil || rawPath == "" {
		return nil, false
	}
	c.mu.RLock()
	e, ok := c.entries[rawPath]
	now := c.now()
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if !now.Before(e.expiresAt) {
		c.mu.Lock()
		if cur, ok := c.entries[rawPath]; ok && !c.now().Before(cur.expiresAt) {
			delete(c.entries, rawPath)
		}
		c.mu.Unlock()
		return nil, false
	}
	return e.subs, true
}

func (c *externalSubtitleCache) set(rawPath string, subs []externalSubtitle) {
	if c == nil || rawPath == "" {
		return
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]externalSubtitleCacheEntry{}
	}
	c.entries[rawPath] = externalSubtitleCacheEntry{
		subs:      subs,
		expiresAt: c.now().Add(c.ttl),
	}
	c.mu.Unlock()
}

// cachedExternalSubtitles 只读进程级缓存，不触发任何目录探测（列表路径使用）。
func cachedExternalSubtitles(rawPath string) ([]externalSubtitle, bool) {
	return processExternalSubtitleCache.get(rawPath)
}

// probeExternalSubtitles 实际执行目录列举与字幕匹配；测试可替换以计数/注入结果。
var probeExternalSubtitles = func(ctx context.Context, videoRawPath string) ([]externalSubtitle, error) {
	dir := stdpath.Dir(videoRawPath)
	entries, err := fs.List(ctx, dir, &fs.ListArgs{NoLog: true})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e == nil || e.IsDir() {
			continue
		}
		names = append(names, e.GetName())
	}
	return matchExternalSubtitles(stdpath.Base(videoRawPath), names), nil
}

// discoverExternalSubtitles 探测外挂字幕并写入进程级缓存；失败时静默返回 nil。
// 详情/播放路径调用此函数；列表路径通过 cachedExternalSubtitles 只读复用。
func discoverExternalSubtitles(ctx context.Context, videoRawPath string) []externalSubtitle {
	if videoRawPath == "" {
		return nil
	}
	if subs, ok := processExternalSubtitleCache.get(videoRawPath); ok {
		return subs
	}
	subs, err := probeExternalSubtitles(ctx, videoRawPath)
	if err != nil {
		// 列举失败不写入负缓存，便于后续请求重试
		return nil
	}
	processExternalSubtitleCache.set(videoRawPath, subs)
	return subs
}

// appendExternalSubtitleStreams 把外挂字幕作为 Subtitle 流追加到 MediaStreams 末尾。
// DeliveryUrl 里同时携带外挂字幕相对序号 sub=N，便于字幕接口直接定位。
func appendExternalSubtitleStreams(source *embyMediaSource, subs []externalSubtitle, api, id, token string) {
	for rel, sub := range subs {
		idx := len(source.MediaStreams)
		q := url.Values{}
		q.Set("sub", strconv.Itoa(rel))
		if token != "" {
			q.Set("api_key", token)
		}
		// DeliveryUrl 用相对路径（官方 Emby/Jellyfin 格式）：客户端会拼到服务器
		// 基地址（.../@emby）后面；给绝对 URL 时 Moonfin 拼出双重地址导致取不到字幕。
		_ = api
		deliveryURL := fmt.Sprintf("/Videos/%s/%s/Subtitles/%d/Stream.%s?%s",
			id, id, idx, sub.Ext, q.Encode())
		source.MediaStreams = append(source.MediaStreams, embyMediaStream{
			Type:                   "Subtitle",
			Index:                  idx,
			Codec:                  subtitleCodec(sub.Ext),
			Language:               sub.Language,
			DisplayTitle:           sub.DisplayTitle,
			IsExternal:             true,
			IsTextSubtitleStream:   true,
			SupportsExternalStream: true,
			DeliveryMethod:         "External",
			DeliveryUrl:            deliveryURL,
		})
	}
}

// subtitleLangNormalized 归一化字幕语言标记：chi/cht/eng/jpn/kor/und
func subtitleLangNormalized(lang string) string {
	raw := strings.ToLower(strings.TrimSpace(lang))
	if raw == "" || raw == "und" {
		return "und"
	}
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '.' || r == '-' || r == '_' || r == ' '
	})
	// 先判断繁体，zh-hant / zh-tw 这类组合标记优先归为 cht
	for _, tok := range tokens {
		if subtitleLangTraditional[tok] {
			return "cht"
		}
	}
	for _, tok := range tokens {
		switch {
		case subtitleLangChinese[tok]:
			return "chi"
		case subtitleLangEnglish[tok]:
			return "eng"
		case subtitleLangJapanese[tok]:
			return "jpn"
		case subtitleLangKorean[tok]:
			return "kor"
		}
	}
	return raw
}

func isSubtitleMediaStream(st embyMediaStream) bool {
	return strings.EqualFold(st.Type, "Subtitle")
}

// selectDefaultSubtitleStream 按优先级选择默认字幕轨：
// 外挂中文（chi 优先于 cht）> 内嵌中文轨 > 外挂任意 > 无。
func selectDefaultSubtitleStream(streams []embyMediaStream) *int {
	// 1. 外挂中文，chi 优先于 cht
	for _, want := range []string{"chi", "cht"} {
		for i := range streams {
			st := streams[i]
			if isSubtitleMediaStream(st) && st.IsExternal && subtitleLangNormalized(st.Language) == want {
				idx := st.Index
				return &idx
			}
		}
	}
	// 2. 内嵌中文轨（chi/zho/zh/chs）
	for i := range streams {
		st := streams[i]
		if isSubtitleMediaStream(st) && !st.IsExternal && subtitleLangNormalized(st.Language) == "chi" {
			idx := st.Index
			return &idx
		}
	}
	// 3. 外挂任意
	for i := range streams {
		st := streams[i]
		if isSubtitleMediaStream(st) && st.IsExternal {
			idx := st.Index
			return &idx
		}
	}
	return nil
}

// applyDefaultSubtitleStream 设置 DefaultSubtitleStreamIndex 并同步 Subtitle 流的 IsDefault。
func applyDefaultSubtitleStream(source *embyMediaSource) {
	if source == nil {
		return
	}
	for i := range source.MediaStreams {
		if isSubtitleMediaStream(source.MediaStreams[i]) {
			source.MediaStreams[i].IsDefault = false
		}
	}
	idx := selectDefaultSubtitleStream(source.MediaStreams)
	source.DefaultSubtitleStreamIndex = idx
	if idx != nil {
		for i := range source.MediaStreams {
			if isSubtitleMediaStream(source.MediaStreams[i]) && source.MediaStreams[i].Index == *idx {
				source.MediaStreams[i].IsDefault = true
				break
			}
		}
	}
}

// embyEmbeddedStreamCount 计算 media_info 对应的内嵌轨数量（外挂字幕 Index 的起点）。
func embyEmbeddedStreamCount(target *embyPlayTarget) int {
	if target == nil {
		return 0
	}
	if info, ok := parseEmbyMediaInfo(target.MediaInfo); ok {
		if streams := info.toMediaStreams(); len(streams) > 0 {
			return len(streams)
		}
	}
	// 没有 media_info 时 PlaybackInfo 只构造一条视频轨
	return 1
}

// embyRequestedSubtitleRel 解析请求的字幕相对序号：
// 优先使用 DeliveryUrl 里的 ?sub=N，其次根据路径 Subtitles/{index} 减去内嵌轨数推算。
func embyRequestedSubtitleRel(c *gin.Context, target *embyPlayTarget) (int, bool) {
	if raw, ok := c.GetQuery("sub"); ok && raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return 0, false
		}
		return n, true
	}
	path := c.Request.URL.Path
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if strings.EqualFold(seg, "subtitles") && i+1 < len(segs) {
			// Subtitles/{index}/Stream.srt
			idx, err := strconv.Atoi(segs[i+1])
			if err != nil {
				return 0, false
			}
			rel := idx - embyEmbeddedStreamCount(target)
			if rel < 0 {
				return 0, false
			}
			return rel, true
		}
	}
	return 0, false
}

// serveExternalSubtitle 读取外挂字幕内容并原样返回。
func serveExternalSubtitle(c *gin.Context, subPath string, sub externalSubtitle) {
	ctx := c.Request.Context()
	link, file, err := fs.Link(ctx, subPath, model.LinkArgs{
		IP:     c.ClientIP(),
		Header: c.Request.Header,
	})
	if err != nil || link == nil {
		c.Status(stdnet.StatusBadGateway)
		return
	}
	defer link.Close()
	data, err := readExternalSubtitleContent(ctx, c, link, file)
	if err != nil {
		c.Status(stdnet.StatusBadGateway)
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(stdnet.StatusOK, subtitleContentType(sub.Ext), data)
}

// readExternalSubtitleContent 优先走 RangeReader（本地存储等），否则通过直链 HTTP 拉取。
// 字幕文件通常很小，限制读取上限避免异常大文件打满内存。
func readExternalSubtitleContent(ctx context.Context, c *gin.Context, link *model.Link, file model.Obj) ([]byte, error) {
	const maxSubtitleSize = 32 << 20
	if link.RangeReader != nil {
		size := link.ContentLength
		if size <= 0 && file != nil {
			size = file.GetSize()
		}
		rr, err := stream.GetRangeReaderFromLink(size, link)
		if err != nil {
			return nil, err
		}
		// 本地 FileRangeReader 需要明确的长度，长度未知时按上限读取
		length := size
		if length <= 0 {
			length = maxSubtitleSize
		}
		rc, err := rr.RangeRead(ctx, http_range.Range{Length: length})
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, maxSubtitleSize))
	}
	if link.URL == "" {
		return nil, fmt.Errorf("empty link url")
	}
	// 透传请求头（115 直链与 UA 绑定），过滤不安全头并去掉客户端 Range
	header := inet.ProcessHeader(c.Request.Header, link.Header)
	header.Del("Range")
	resp, err := inet.RequestHttp(ctx, stdnet.MethodGet, header, link.URL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdnet.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxSubtitleSize))
}
