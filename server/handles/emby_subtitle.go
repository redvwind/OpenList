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

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	inet "github.com/OpenListTeam/OpenList/v4/internal/net"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/gin-gonic/gin"
)

// externalSubtitle 同一目录下与视频同名的外挂字幕文件。
// Warehouse 标记来自服务端字幕仓库（只读存储/网盘上无法写同目录文件时）；
// Content 字段仅在真正取流时回填，PlaybackInfo 路径只持有元数据。
type externalSubtitle struct {
	FileName     string
	Ext          string // 小写扩展名：srt/ass/ssa/vtt/sub
	Language     string // chi/cht/eng/jpn/kor/und
	DisplayTitle string
	Warehouse    bool
	Source       string
	Content      []byte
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
		ext := model.SubtitleExt(stdpath.Ext(name))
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

// matchSubtitleLanguageTokens 按「繁体优先，其次中文/英语/日语/韩语」把
// 已拆分的语言标记映射为 chi/cht/eng/jpn/kor；无法识别时返回空串。
func matchSubtitleLanguageTokens(tokens []string) string {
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
	return ""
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
	if lang := matchSubtitleLanguageTokens(fields); lang != "" {
		return lang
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
		// 外挂字幕 Codec 用扩展名口径（官方 Emby/Jellyfin 外挂 SRT 为
		// "srt"，内嵌轨才是 ffprobe 的 "subrip"）。Filmly 按 Codec
		// 白名单建外挂字幕菜单并拼 Stream.{codec}，给 subrip 时
		// 字幕取流 200 却不进菜单。
		return "srt"
	case "ass", "ssa":
		return "ass"
	case "vtt":
		return "vtt"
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
		return "text/x-ssa; charset=utf-8"
	case "vtt":
		return "text/vtt; charset=utf-8"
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

// discoverExternalSubtitlesWithProbe 缓存目录外挂字幕并返回
// 本次是否成功完成了目录探测。探测失败（权限不足、目录暂时不可用等）时 subs 为
// nil 但 probed=false；调用方据此避免把"Failed"误记成"没有字幕"。
func discoverExternalSubtitlesWithProbe(ctx context.Context, videoRawPath string) ([]externalSubtitle, bool) {
	if videoRawPath == "" {
		return nil, false
	}
	if subs, ok := processExternalSubtitleCache.get(videoRawPath); ok {
		// 命中缓存（含负缓存）说明该目录此前已成功列举。
		return subs, true
	}
	subs, err := probeExternalSubtitles(ctx, videoRawPath)
	if err != nil {
		// 列举失败不写入负缓存，便于后续请求重试
		return nil, false
	}
	processExternalSubtitleCache.set(videoRawPath, subs)
	return subs, true
}

// discoverExternalSubtitlesForPlayback 限速网盘（115/夸克）走异步探测，
// 本地等廉价存储同步探测，外挂字幕首播即带上。
func discoverExternalSubtitlesForPlayback(ctx context.Context, videoRawPath string) ([]externalSubtitle, bool) {
	if storage, _, err := op.GetStorageAndActualPath(videoRawPath); err == nil {
		switch storage.GetStorage().Driver {
		case "115 Cloud", "115 Share", "Quark", "QuarkTV", "QuarkOpen":
			return discoverExternalSubtitlesAsync(videoRawPath)
		}
	}
	return discoverExternalSubtitlesWithProbe(ctx, videoRawPath)
}

// 后台字幕探测：同目录去重、最多 2 并发、队列满丢弃，绝不挤占播放配额。
var subtitleProbeQueue = struct {
	sync.Mutex
	pending map[string]bool
	slots   chan struct{}
}{pending: make(map[string]bool), slots: make(chan struct{}, 2)}

// discoverExternalSubtitlesAsync 缓存命中返回结果；未命中只调度后台探测
// 并立即返回 probed=false，调用方据此不把"未探测"误记成"没有字幕"。
func discoverExternalSubtitlesAsync(videoRawPath string) ([]externalSubtitle, bool) {
	if videoRawPath == "" {
		return nil, false
	}
	if subs, ok := processExternalSubtitleCache.get(videoRawPath); ok {
		return subs, true
	}
	dir := stdpath.Dir(videoRawPath)
	subtitleProbeQueue.Lock()
	if subtitleProbeQueue.pending[dir] {
		subtitleProbeQueue.Unlock()
		return nil, false
	}
	select {
	case subtitleProbeQueue.slots <- struct{}{}:
	default:
		subtitleProbeQueue.Unlock()
		return nil, false
	}
	subtitleProbeQueue.pending[dir] = true
	subtitleProbeQueue.Unlock()
	go func() {
		defer func() {
			<-subtitleProbeQueue.slots
			subtitleProbeQueue.Lock()
			delete(subtitleProbeQueue.pending, dir)
			subtitleProbeQueue.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		discoverExternalSubtitlesWithProbe(ctx, videoRawPath)
	}()
	return nil, false
}

// 播放请求按路径哈希批量读取，正文仍由字幕流接口按需获取。
type subtitleBatch struct {
	tracks      map[string][]externalSubtitle
	states      map[string]model.MediaSubtitleState
	warehouseOK bool
	statesOK    bool
}

func loadSubtitleBatch(paths []string, withStates bool) *subtitleBatch {
	batch := &subtitleBatch{tracks: make(map[string][]externalSubtitle, len(paths))}
	hashes := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		hash := model.SubtitlePathHash(path)
		if _, ok := batch.tracks[hash]; ok {
			continue
		}
		batch.tracks[hash] = nil
		hashes = append(hashes, hash)
	}
	rows, err := db.ListMediaSubtitleMetaByHashes(hashes)
	if err != nil {
		return batch
	}
	batch.warehouseOK = true
	for _, row := range rows {
		batch.tracks[row.PathHash] = append(batch.tracks[row.PathHash], externalSubtitle{
			FileName:     row.FileName,
			Ext:          model.SubtitleExt(row.Ext),
			Language:     row.Language,
			DisplayTitle: subtitleDisplayTitle(row.Language, row.FileName),
			Warehouse:    true,
			Source:       row.Source,
		})
	}
	if withStates {
		batch.states, err = db.MediaSubtitleStatesByHashes(hashes)
		batch.statesOK = err == nil
	}
	return batch
}

// subtitleDedupKey 区分语言+扩展名槽位；语言按小写比较，与 parseSubtitleLanguage
// 的产物（chi/cht/eng/jpn/kor/und）兼容。
func subtitleDedupKey(sub externalSubtitle) string {
	return strings.TrimSpace(model.SubtitleExt(sub.Ext)) + "\x00" + strings.ToLower(strings.TrimSpace(sub.Language))
}

// mergeExternalSubtitles 把仓库条目排在前面、目录外挂排在后面。仓库中已存在的
// （语言, 扩展名）槽位不再重复追加同目录外挂；两边各自保持输入顺序。
func mergeExternalSubtitles(warehouse, sidecar []externalSubtitle) []externalSubtitle {
	out := make([]externalSubtitle, 0, len(warehouse)+len(sidecar))
	seen := make(map[string]bool, len(warehouse))
	for _, sub := range warehouse {
		key := subtitleDedupKey(sub)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, sub)
	}
	for _, sub := range sidecar {
		key := subtitleDedupKey(sub)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, sub)
	}
	return out
}

const subtitleStateRefreshInterval = 24 * time.Hour

// subtitleStateResolution 记录一次字幕解析的来源与探测结果，供状态持久化判断。
type subtitleStateResolution struct {
	subs        []externalSubtitle
	warehouse   int
	warehouseOK bool
	existing    model.MediaSubtitleState
	probed      bool
}

// resolveExternalSubtitles 合并仓库与目录外挂字幕，并保留探测是否成功的信息。
func resolveExternalSubtitles(ctx context.Context, videoRawPath string) subtitleStateResolution {
	return loadSubtitleBatch([]string{videoRawPath}, false).resolve(ctx, videoRawPath)
}

func (batch *subtitleBatch) resolve(ctx context.Context, videoRawPath string) subtitleStateResolution {
	hash := model.SubtitlePathHash(videoRawPath)
	wh := batch.tracks[hash]
	// 详情/PlaybackInfo 不同步列目录探外挂字幕：Filmly 浏览时批量拉
	// 几十个详情，同步探测会把 115 的 1 rps 配额挤爆，真播放的
	// lazy receive/取链排队到客户端超时。缓存命中直接用，未命中后台
	// 探测回填，仓库字幕（主来源）仍即时下发；下一次详情/PlaybackInfo
	// 即可带上目录外挂。字幕取流接口仍同步探测（见 resolveExternalSubtitles）。
	sidecar, probed := discoverExternalSubtitlesForPlayback(ctx, videoRawPath)
	return subtitleStateResolution{
		subs:        mergeExternalSubtitles(wh, sidecar),
		warehouse:   len(wh),
		warehouseOK: batch.warehouseOK && batch.statesOK,
		existing:    batch.states[hash],
		probed:      probed,
	}
}

// computeSubtitleState 由媒体轨道与探测结果推断持久化状态：
// 外挂优先（与默认轨选择策略一致）；否则有内嵌字幕则为 embedded；
// media_info 已探测且明确没有字幕时为 none；其余情况为 unknown。
func computeSubtitleState(streams []embyMediaStream, hasMediaInfo, hasExternal bool) string {
	if hasExternal {
		return "external"
	}
	for _, st := range streams {
		if isSubtitleMediaStream(st) && !st.IsExternal {
			return "embedded"
		}
	}
	if hasMediaInfo {
		return "none"
	}
	return "unknown"
}

// persistSubtitleState 在详情/播放路径写入探测状态（discoverSubs=true 才调用）。
// 混合来源的条目以仓库为准（人工上传优先）；文件系统探测失败时不下"none"结论。
func persistSubtitleState(target *embyPlayTarget, source *embyMediaSource, res subtitleStateResolution) {
	if target == nil || target.RawPath == "" {
		return
	}
	_, hasMediaInfo := parseEmbyMediaInfo(target.MediaInfo)
	hasExternal := len(res.subs) > 0
	// 目录探测失败、仓库也没有结果时保持原状态，不能把"没看到"写成"确无字幕"。
	if !res.warehouseOK || (!res.probed && !hasExternal) {
		return
	}
	state := computeSubtitleState(source.MediaStreams, hasMediaInfo, hasExternal)
	var sourceName string
	switch {
	case hasExternal && res.warehouse > 0:
		// 人工上传的仓库字幕优先；与外部文件混存时以仓库为知识来源。
		sourceName = "warehouse"
	case hasExternal:
		sourceName = "sidecar"
	case state == "embedded":
		// 内嵌轨只可能来自 media_info。
		sourceName = "media_info"
	case state == "none" && res.probed:
		// none 需要先确认过"没有外挂"，避免把目录列举失败当成确无字幕。
		sourceName = "media_info"
	case res.probed:
		sourceName = "sidecar"
	}
	existing := res.existing
	if existing.State == state && existing.Source == sourceName && time.Since(existing.CheckedAt) < subtitleStateRefreshInterval {
		return
	}
	_ = db.UpsertMediaSubtitleState(&model.MediaSubtitleState{
		PathHash:  model.SubtitlePathHash(target.RawPath),
		VideoPath: target.RawPath,
		State:     state,
		Source:    sourceName,
		CheckedAt: time.Now(),
	})
}

// appendExternalSubtitleStreams 把外挂字幕作为 Subtitle 流追加到 MediaStreams 末尾。
// DeliveryUrl 里同时携带外挂字幕相对序号 sub=N，便于字幕接口直接定位。
func appendExternalSubtitleStreams(source *embyMediaSource, subs []externalSubtitle, id, token string) {
	for rel, sub := range subs {
		idx := len(source.MediaStreams)
		q := url.Values{}
		q.Set("sub", strconv.Itoa(rel))
		if token != "" {
			q.Set("api_key", token)
		}
		// DeliveryUrl 用相对路径（官方 Emby/Jellyfin 格式）：客户端会拼到服务器
		// 基地址（.../@emby）后面；给绝对 URL 时 Moonfin 拼出双重地址导致取不到字幕。
		deliveryURL := fmt.Sprintf("/Videos/%s/%s/Subtitles/%d/Stream.%s?%s",
			id, id, idx, sub.Ext, q.Encode())
		source.MediaStreams = append(source.MediaStreams, embyMediaStream{
			Type:                   "Subtitle",
			Index:                  idx,
			Codec:                  subtitleCodec(sub.Ext),
			Language:               sub.Language,
			DisplayTitle:           sub.DisplayTitle,
			Title:                  sub.DisplayTitle,
			Path:                   sub.FileName,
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
	if lang := matchSubtitleLanguageTokens(tokens); lang != "" {
		return lang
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
	// 没有 media_info 时 PlaybackInfo 构造推断的视频+音频两轨
	// （见 synthesizeEmbyStreams），外挂字幕 Index 从 2 起。
	return 2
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
		Header: embyStorageHeaders(c),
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
	// sidecar 文件编码不可控，下发时统一转 UTF-8 防客户端乱码。
	c.Data(stdnet.StatusOK, subtitleContentType(sub.Ext), normalizeSubtitleUTF8(data))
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
	header := inet.ProcessHeader(embyStorageHeaders(c), link.Header)
	header.Del("Range")
	req, err := stdnet.NewRequestWithContext(ctx, stdnet.MethodGet, link.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header = header
	resp, err := inet.HttpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdnet.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxSubtitleSize))
}
