package handles

import (
	"fmt"
	stdfs "io/fs"
	"math"
	"net/http"
	"net/url"
	stdpath "path"
	"regexp"
	"strconv"
	"strings"

	share115 "github.com/OpenListTeam/OpenList/v4/drivers/115_share"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

// embyPlayTarget 播放目标（条目或某一集）
type embyPlayTarget struct {
	Item      *model.MediaItem
	Episode   *model.EpisodeInfo
	RawPath   string
	Container string
	Size      int64
	Name      string
	Duration  int
	MediaInfo string // 持久化的技术信息 JSON（单集优先，无则回落到条目级）
	ItemID    uint
	EpisodeNo int
}

// episodeMediaInfo 取单集 media_info：集上已探测的优先，单文件剧集回落到条目级。
func episodeMediaInfo(item *model.MediaItem, ep *model.EpisodeInfo) string {
	if ep != nil && ep.MediaInfo != "" {
		return ep.MediaInfo
	}
	if item != nil {
		return item.MediaInfo
	}
	return ""
}

// playTargetForMovieItem 根据电影条目（任一版本）构造播放目标。
// ItemID 指向多版本组的代表条目，进度/已播放状态按标题统一记录。
func playTargetForMovieItem(it *model.MediaItem, progressItemID uint) *embyPlayTarget {
	if it == nil {
		return nil
	}
	file := embyMovieVersionDetails(it)
	if progressItemID == 0 {
		progressItemID = it.ID
	}
	return &embyPlayTarget{
		Item: it, RawPath: file.path(it), Container: embyExt(file.name),
		Size: file.size, Name: file.name, Duration: it.Duration,
		MediaInfo: file.mediaInfo, ItemID: progressItemID,
	}
}

// Nested season directories are valid. Dot segments and platform-specific
// separators are excluded before joining scanner metadata to the folder.
func embyEpisodePath(item *model.MediaItem, ep *model.EpisodeInfo) string {
	if ep.FileName == "" {
		if !item.IsFolder {
			return MediaItemFilePath(item)
		}
		return ""
	}
	if ep.FileName == "." || !stdfs.ValidPath(ep.FileName) || strings.ContainsAny(ep.FileName, "\\\x00") {
		return ""
	}
	return MediaEpisodeFilePath(item, ep)
}

func (l *embyLibrary) playTarget(id string) (*embyPlayTarget, bool) {
	id = l.origID(id)
	switch {
	case strings.HasPrefix(id, "mv-"):
		n, err := strconv.ParseUint(strings.TrimPrefix(id, "mv-"), 10, 64)
		if err != nil {
			return nil, false
		}
		if it, ok := l.videoByID[uint(n)]; ok {
			return l.scopedMovieTarget(it)
		}
		if it, err := db.GetMediaItemByID(uint(n)); err == nil && it.MediaType == model.MediaTypeVideo && CanUserAccessItem(l.user, it) {
			return l.scopedMovieTarget(it)
		}
	case strings.HasPrefix(id, "so-"):
		it, ok := l.songByID(id)
		if !ok {
			return nil, false
		}
		return &embyPlayTarget{
			Item: it, RawPath: MediaItemFilePath(it), Container: embyExt(it.FileName),
			Size: it.FileSize, Name: it.FileName, Duration: it.Duration,
			MediaInfo: it.MediaInfo, ItemID: it.ID,
		}, true
	case strings.HasPrefix(id, "ep-"):
		ep := l.findEpisode(id)
		if ep == nil {
			return nil, false
		}
		raw := embyEpisodePath(ep.Item, &ep.Episode)
		return &embyPlayTarget{
			Item: ep.Item, Episode: &ep.Episode, RawPath: raw, Container: embyExt(raw),
			Size: ep.Item.FileSize, Name: ep.Episode.FileName, Duration: ep.Item.Duration,
			MediaInfo: episodeMediaInfo(ep.Item, &ep.Episode),
			ItemID:    ep.Item.ID, EpisodeNo: ep.Index,
		}, true
	}
	return nil, false
}

func (l *embyLibrary) scopedMovieTarget(it *model.MediaItem) (*embyPlayTarget, bool) {
	target := playTargetForMovieItem(it, l.movieGroupRepresentativeItemID(it.ID))
	if target.RawPath == "" || !CanUserAccessPath(l.user, target.RawPath) {
		return nil, false
	}
	return target, true
}

// embyPlaybackInfo 返回直连播放信息。
// 多版本电影返回全部版本（画质降序；请求指定 MediaSourceId 时该版本置顶），
// 客户端默认选择第一个源播放。
// 115 Share 的 lazy receive 由预取在后台触发（去重+singleflight，
// 客户端反复请求不会重复转存），取流时通常已落盘，避免同步等待超时。
func embyPlaybackInfo(c *gin.Context, lib *embyLibrary, id string) {
	target, ok := lib.playTarget(id)
	if !ok {
		embyNotFound(c)
		return
	}
	request := embyPlaybackRequest(c)
	playback := lib.resolvePlayback(id, target, request.MediaSourceID)
	sources := playback.sources(c, id, true)
	if !request.EnableDirectPlay {
		// 客户端已判定不能直连、期望转码源：本服务无转码，把直链
		// 作为 TranscodingUrl 下发，播放器核心按真实容器解码，
		// 避免它自行拼 main.m3u8 得到 404 后报获取播放地址失败。
		for i := range sources {
			sources[i].SupportsTranscoding = true
			sources[i].TranscodingUrl = sources[i].DirectStreamUrl
			sources[i].TranscodingContainer = sources[i].Container
			sources[i].TranscodingSubProtocol = "http"
		}
	}
	// 后台预取默认版本直链，点播放时直接命中驱动缓存
	embyPrefetchDefaultLink(c, playback.defaultTarget, embyPrefetchPriorityHigh)
	if len(sources) == 0 {
		embyNotFound(c)
		return
	}
	c.JSON(200, gin.H{
		"MediaSources":  sources,
		"PlaySessionId": fmt.Sprintf("openlist-%d-%d", target.ItemID, target.EpisodeNo),
	})
}

type embyPlaybackOptions struct {
	MediaSourceID    string
	EnableDirectPlay bool
}

func embyPlaybackRequest(c *gin.Context) embyPlaybackOptions {
	out := embyPlaybackOptions{EnableDirectPlay: true}
	if c.Request.Method == http.MethodPost && strings.Contains(strings.ToLower(c.GetHeader("Content-Type")), "json") {
		body := out
		if c.ShouldBindJSON(&body) == nil {
			out = body
		}
	}
	for key, values := range c.Request.URL.Query() {
		if len(values) == 0 {
			continue
		}
		switch {
		case strings.EqualFold(key, "MediaSourceId"):
			if value := strings.TrimSpace(values[0]); value != "" {
				out.MediaSourceID = value
			}
		case strings.EqualFold(key, "EnableDirectPlay"):
			if value, err := strconv.ParseBool(values[0]); err == nil {
				out.EnableDirectPlay = value
			}
		}
	}
	out.MediaSourceID = strings.TrimSpace(out.MediaSourceID)
	return out
}

func (p embyPlayback) sources(c *gin.Context, id string, discoverSubs bool) []embyMediaSource {
	ordered := p.versions
	// 单版本、剧集和歌曲沿用请求 ID 与原始文件名。
	if len(ordered) <= 1 {
		return []embyMediaSource{buildEmbyMediaSource(c, id, p.defaultTarget, discoverSubs)}
	}
	var batch *subtitleBatch
	if discoverSubs {
		paths := make([]string, 0, len(ordered))
		for _, v := range ordered {
			paths = append(paths, v.Target.RawPath)
		}
		batch = loadSubtitleBatch(paths, true)
	}
	out := make([]embyMediaSource, 0, len(ordered))
	for _, v := range ordered {
		// 多版本时每个版本的源 ID 用该版本条目自己的对外 ID，
		// 客户端取流/取字幕时回传它即可定位到对应文件。
		source := buildEmbyMediaSourceWithBatch(c, v.SourceID, v.Target, discoverSubs, batch)
		source.ItemId = id
		if v.Label != "" {
			source.Name = v.Label
		}
		out = append(out, source)
	}
	return out
}

// buildEmbyMediaSource 构造直连媒体源。discoverSubs 为 true 时额外探测
// 外挂字幕（仓库+目录缓存）；详情与 PlaybackInfo 都传 true 保持一致。
func buildEmbyMediaSource(c *gin.Context, id string, target *embyPlayTarget, discoverSubs bool) embyMediaSource {
	return buildEmbyMediaSourceWithBatch(c, id, target, discoverSubs, nil)
}

func buildEmbyMediaSourceWithBatch(c *gin.Context, id string, target *embyPlayTarget, discoverSubs bool, batch *subtitleBatch) embyMediaSource {
	api := common_ApiBase(c)
	isAudio := target.Item.MediaType == model.MediaTypeMusic
	kind, streamType := "Videos", "Video"
	if isAudio {
		kind, streamType = "Audio", "Audio"
	}
	// 流地址必须自带 api_key：播放器取流时不会再附加请求头，
	// 缺失会得到 401，客户端表现为"Playback of this content is currently restricted"
	q := url.Values{}
	q.Set("Static", "true")
	q.Set("MediaSourceId", id)
	if tok := embyRequestToken(c); tok != "" {
		q.Set("api_key", tok)
	}
	streamURL := fmt.Sprintf("%s/@emby/%s/%s/stream.%s?%s", api, kind, id, target.Container, q.Encode())
	// DirectStreamUrl 必须是相对路径：标准 Emby 返回相对地址，客户端会
	// 自行拼上服务器基址。填绝对 URL 会被部分客户端（如 Yamby）再拼一遍
	// 基址，变成 /@emby/embyhttps://... 的畸形路径导致 404 无法播放。
	directURL := fmt.Sprintf("/%s/%s/stream.%s?%s", kind, id, target.Container, q.Encode())
	if target.Container == "" {
		streamURL = fmt.Sprintf("%s/@emby/%s/%s/stream?%s", api, kind, id, q.Encode())
		directURL = fmt.Sprintf("/%s/%s/stream?%s", kind, id, q.Encode())
	}
	// 必须是 Http：客户端看到 File 会当成"服务器本地文件"，
	// 转而调用原生 LocalItemRepository 解析本地路径，必然失败（Playback Error）
	streams := []embyMediaStream{{Type: streamType, Index: 0, IsDefault: true}}

	source := embyMediaSource{
		Protocol: "Http",
		Id:       id,
		ItemId:   id,
		// Emby Theater 在本地播放时会把 Path 直接交给 mpv；
		// 填文件系统路径会让 mpv 去开本机不存在的文件（一直转圈/Playback Error），
		// 这里填可播放的 HTTP 流地址。
		Path:                       streamURL,
		Type:                       "Default",
		Container:                  target.Container,
		Name:                       target.Name,
		Size:                       target.Size,
		ETag:                       embyHash(fmt.Sprintf("%s|%d", target.RawPath, target.Size)),
		RunTimeTicks:               embyTicks(target.Duration),
		SupportsDirectPlay:         true,
		SupportsDirectStream:       true,
		SupportsTranscoding:        false,
		SupportsProbing:            false,
		MediaStreams:               streams,
		MediaAttachments:           []any{},
		Formats:                    []string{},
		RequiredHttpHeaders:        map[string]string{},
		DirectStreamUrl:            directURL,
		AddApiKeyToDirectStreamUrl: false,
	}
	// 统一应用持久化的 media_info：电影用条目级，剧集用逐集信息（无则回落条目级）
	applyEmbyMediaInfo(&source, target.MediaInfo, target.Duration)
	info, ok := parseEmbyMediaInfo(target.MediaInfo)
	hasStreams := ok && len(info.Streams) > 0
	if !hasStreams {
		if !isAudio {
			// 无探测信息（分享挂载条目为主）：推断轨道编码，避免客户端
			// 因 Codec 未知拒绝直连（见 synthesizeEmbyStreams）。
			source.MediaStreams = synthesizeEmbyStreams(target.Name, target.Container)
		} else {
			switch target.Container {
			case "mp3", "aac", "flac", "opus", "alac":
				source.MediaStreams[0].Codec = target.Container
			}
		}
	}
	// 默认音轨 = 文件 default 轨（无标记时第一条），显式下发
	// DefaultAudioStreamIndex，避免客户端按语言偏好强行选 chi 等配音轨。
	if source.Bitrate == 0 && (hasStreams || source.Size > 0) {
		for _, st := range source.MediaStreams {
			source.Bitrate += st.BitRate
		}
	}
	embyFillSourceMetrics(&source, isAudio)
	applyDefaultAudioStream(&source)
	if isAudio {
		if target.Item.Lyrics != "" {
			index := 0
			for _, st := range source.MediaStreams {
				if st.Index >= index {
					index = st.Index + 1
				}
			}
			source.MediaStreams = append(source.MediaStreams, embyLyricsMediaStream(index))
			source.DefaultSubtitleStreamIndex = &index
		}
	} else {
		// 外挂字幕必须在 applyEmbyMediaInfo 之后追加（apply 会整体替换 MediaStreams）
		var resolution subtitleStateResolution
		if discoverSubs {
			if batch == nil {
				batch = loadSubtitleBatch([]string{target.RawPath}, true)
			}
			resolution = batch.resolve(c.Request.Context(), target.RawPath)
			if len(resolution.subs) > 0 {
				appendExternalSubtitleStreams(&source, resolution.subs, id, embyRequestToken(c))
			}
		}
		applyDefaultSubtitleStream(&source)
		if discoverSubs {
			// 状态由最终的 MediaStreams 判定（内嵌/外挂优先级与默认轨策略一致）。
			persistSubtitleState(target, &source, resolution)
		}
	}
	return source
}

// Estimates are response-only. Never infer a file size or duration without
// a known byte count. Prefer measured rates, then the stream defaults.
func embyFillSourceMetrics(s *embyMediaSource, audio bool) {
	s.Size = max(s.Size, 0)
	if s.Size == 0 {
		return
	}
	bits := float64(s.Size) * 8
	if s.Bitrate <= 0 && s.RunTimeTicks > 0 {
		rate := bits * 1e7 / float64(s.RunTimeTicks)
		if rate < float64(math.MaxInt) {
			s.Bitrate = max(1, int(math.Round(rate)))
		}
	}
	if s.Bitrate <= 0 {
		s.Bitrate = 8_000_000
		if audio {
			s.Bitrate = 192_000
		}
	}
	if s.RunTimeTicks <= 0 {
		ticks := bits * 1e7 / float64(s.Bitrate)
		if ticks < float64(math.MaxInt64) {
			s.RunTimeTicks = max(1, int64(math.Round(ticks)))
		}
	}
}

// embyStream 直接 302 到网盘 CDN 直链，省一跳签名 /d/ 中转；
// 解析失败时回落到签名直链。必须透传请求头：115 直链与 UA 绑定。
func embyStream(c *gin.Context, user *model.User, id string, isAudio bool) {
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	// 多版本条目：客户端可能用条目 ID 请求并在 query 里带 MediaSourceId，
	// 优先按 MediaSourceId 解析到选中的版本。
	if ok && target != nil && target.Episode == nil {
		if requested := embyPlaybackRequest(c).MediaSourceID; requested != "" {
			if t, ok2 := lib.playTarget(requested); ok2 && t.Episode == nil && t.ItemID == target.ItemID {
				target, ok = t, true
			}
		}
	}
	if !ok {
		embyNotFound(c)
		return
	}
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "no-store")
	playPath := target.RawPath
	var landedObj model.Obj
	// 115 Share 挂载只支持列表，直链会 50029；取流前先 lazy receive 到 115 Open 网盘，
	// 再用落盘路径走原有直链逻辑；预取通常已提前落盘，此处为兜底。
	if storage, _, err := op.GetStorageAndActualPath(target.RawPath); err == nil {
		if share, isShare := storage.(*share115.Pan115Share); isShare {
			embyPrefetchCancelSpeculative(target.RawPath)
			receivedPath, obj, err := ensureEmbyLazyReceiveWithObj(c.Request.Context(), target.RawPath, share)
			landedObj = obj
			if err != nil {
				// 转存/落盘失败直接返回明确错误，不回落到分享直链（必 50029）。
				embyError(c, http.StatusBadGateway, "PlaybackUnavailable", "Playback unavailable")
				return
			}
			playPath = receivedPath
		}
	}
	if landedObj != nil {
		// 凭落盘对象直接向 115 驱动取链：fs.Link 按路径走时 op 目录
		// 缓存冷则逐级列目录（每级一次 115 调用），首播再等数秒。
		if ops, err := media115OpsStorage(); err == nil {
			if link, err := ops.Link(c.Request.Context(), landedObj, model.LinkArgs{
				IP:       c.ClientIP(),
				Header:   embyStorageHeaders(c),
				Redirect: true,
			}); err == nil && link.URL != "" {
				defer link.Close()
				c.Redirect(http.StatusFound, link.URL)
				return
			}
		}
	}
	if storage, err := fs.GetStorage(playPath, &fs.GetStoragesArgs{}); err == nil && !common.ShouldProxy(storage, stdpath.Base(playPath)) {
		if link, _, err := fs.Link(c.Request.Context(), playPath, model.LinkArgs{
			IP:       c.ClientIP(),
			Header:   embyStorageHeaders(c),
			Redirect: true,
		}); err == nil && link.URL != "" {
			defer link.Close()
			c.Redirect(http.StatusFound, link.URL)
			return
		}
	}
	c.Redirect(http.StatusFound, SignedStreamURL(c, playPath))
}

// ==================== 歌词 ====================

var lrcLineRe = regexp.MustCompile(`\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\](.*)`)

func parseLrc(content string) []gin.H {
	out := make([]gin.H, 0)
	for _, line := range strings.Split(content, "\n") {
		m := lrcLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if len(m) == 0 {
			continue
		}
		min, _ := strconv.Atoi(m[1])
		sec, _ := strconv.Atoi(m[2])
		ms := 0
		if m[3] != "" {
			frac := m[3]
			for len(frac) < 3 {
				frac += "0"
			}
			ms, _ = strconv.Atoi(frac[:3])
		}
		text := strings.TrimSpace(m[4])
		out = append(out, gin.H{
			"Text":  text,
			"Start": int64(min*60000 + sec*1000 + ms),
		})
	}
	return out
}

func embyLyrics(c *gin.Context, user *model.User, id string) {
	lib := loadEmbyLibrary(user)
	item, ok := lib.songByID(id)
	if !ok || item.Lyrics == "" {
		c.Status(404)
		return
	}
	lines := parseLrc(item.Lyrics)
	c.JSON(200, gin.H{"Lyrics": lines, "IsSynced": len(lines) > 0})
}

// embyLyricsMediaStream 构造歌词字幕轨（Emby 用外挂字幕承载歌词）。
func embyLyricsMediaStream(index int) embyMediaStream {
	return embyMediaStream{
		Type:                   "Subtitle",
		Index:                  index,
		Codec:                  "lrc",
		Language:               "und",
		DisplayTitle:           "Lyrics",
		IsExternal:             true,
		IsTextSubtitleStream:   true,
		SupportsExternalStream: true,
		DeliveryMethod:         "External",
		DeliveryUrl:            "",
	}
}

// embyLyricsTrackEvents 把 LRC 转成客户端歌词面板使用的 TrackEvent 列表。
// 客户端按 StartPositionTicks 与当前播放位置比较（1ms = 10000 ticks）。
// 没有时间轴的纯文本歌词会按行均分到歌曲时长，至少能顺序展示。
func embyLyricsTrackEvents(content string, durationSec int) []gin.H {
	lines := parseLrc(content)
	if len(lines) == 0 {
		texts := make([]string, 0, 32)
		for _, l := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
			if t := strings.TrimSpace(l); t != "" {
				texts = append(texts, t)
			}
		}
		if len(texts) > 0 {
			total := int64(durationSec) * 1000
			if total <= 0 {
				total = int64(len(texts)) * 5000
			}
			step := total / int64(len(texts))
			for i, t := range texts {
				lines = append(lines, gin.H{"Text": t, "Start": int64(i) * step})
			}
		}
	}
	events := make([]gin.H, 0, len(lines))
	for _, l := range lines {
		ms, _ := l["Start"].(int64)
		events = append(events, gin.H{
			"StartPositionTicks": ms * 10000,
			"Text":               l["Text"],
		})
	}
	return events
}

// embySubtitleStream 处理 /Items/{id}/{mediaSourceId}/Subtitles/{index}/Stream.js
// 以及 /Videos/{id}/{mediaSourceId}/Subtitles/{index}/Stream.{ext}。
// 歌曲走原有歌词逻辑；视频条目按外挂字幕返回文件内容。
func embySubtitleStream(c *gin.Context, user *model.User, id string) {
	libUser := user
	if libUser == nil {
		// 匿名取字幕：用全盘合成用户定位条目（nil 用户的库为空），
		// 下发范围仍只有该条目的外挂字幕正文。
		libUser = &model.User{BasePath: "/"}
	}
	lib := loadEmbyLibrary(libUser)
	if user == nil && lib.origID(id) == id {
		embyNotFound(c)
		return
	}
	if item, ok := lib.songByID(lib.origID(id)); user != nil && ok {
		// 歌词原有行为保持不变（歌曲条目走原逻辑）
		if item.Lyrics == "" {
			c.JSON(200, gin.H{"TrackEvents": []any{}})
			return
		}
		events := embyLyricsTrackEvents(item.Lyrics, item.Duration)
		c.JSON(200, gin.H{"TrackEvents": events, "TotalRecordCount": len(events)})
		return
	}
	target, ok := lib.playTarget(id)
	if !ok || target.Item.MediaType != model.MediaTypeVideo {
		embyNotFound(c)
		return
	}
	rel, ok := embyRequestedSubtitleRel(c, target)
	if !ok {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	res := resolveExternalSubtitles(c.Request.Context(), target.RawPath)
	if rel < 0 || rel >= len(res.subs) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	sub := res.subs[rel]
	if sub.Warehouse {
		// 仓库字幕同样只服务于用户有权访问的视频路径；正文不经过文件系统。
		// user 为 nil 是匿名取字幕（见 dispatch 注释），条目已由哈希 ID 定位。
		if user != nil && !CanUserAccessPath(user, target.RawPath) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		content, err := db.GetMediaSubtitleContent(target.RawPath, sub.Language, sub.Ext)
		if err != nil || len(content) == 0 {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", "no-cache")
		// 存量仓库条目可能仍是 GBK/Big5/UTF-16，下发时统一转 UTF-8。
		c.Data(http.StatusOK, subtitleContentType(sub.Ext), normalizeSubtitleUTF8(content))
		return
	}
	subPath := stdpath.Join(stdpath.Dir(target.RawPath), sub.FileName)
	// 再校验一次路径权限，避免越权访问（匿名取字幕除外，见 dispatch 注释）
	if !CanUserAccessPath(libUser, subPath) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	serveExternalSubtitle(c, subPath, sub)
}

// embyRefreshItem 触发条目所属扫描路径的增量扫描
func embyRefreshItem(c *gin.Context, id string) {
	lib := loadEmbyLibrary(nil)
	var itemID uint
	switch {
	case strings.HasPrefix(id, "mv-"), strings.HasPrefix(id, "so-"):
		n, _ := strconv.ParseUint(id[3:], 10, 64)
		itemID = uint(n)
	case strings.HasPrefix(id, "ep-"):
		if n, _, _, ok := parseEpisodeID(id); ok {
			itemID = n
		}
	case strings.HasPrefix(id, "sr-"):
		if s := lib.seriesByKey(strings.TrimPrefix(id, "sr-")); s != nil && len(s.Items) > 0 {
			itemID = s.Items[0].ID
		}
	case strings.HasPrefix(id, "al-"):
		if al := lib.albumByKey(strings.TrimPrefix(id, "al-")); al != nil && len(al.Items) > 0 {
			itemID = al.Items[0].ID
		}
	}
	if itemID == 0 {
		c.Status(204)
		return
	}
	item, err := db.GetMediaItemByID(itemID)
	if err != nil {
		c.Status(204)
		return
	}
	if sp, err := db.GetMediaScanPath(item.ScanPathID); err == nil && sp != nil {
		media.ScanMediaPath(sp)
	}
	c.Status(204)
}

// ==================== 内部工具 ====================

func common_ApiBase(c *gin.Context) string {
	return strings.TrimSuffix(common.GetApiUrl(c.Request.Context()), "/")
}
