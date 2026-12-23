package handles

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	stdpath "path"
	"regexp"
	"strconv"
	"strings"
	"time"

	share115 "github.com/OpenListTeam/OpenList/v4/drivers/115_share"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/media/imgmime"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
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
	rawPath, name := MediaItemFilePath(it), it.FileName
	mediaInfo := it.MediaInfo
	// 文件夹型电影条目：FileName 是文件夹名，真正的视频文件在
	// episodes[0]，直接拿文件夹路径去取直链会 500
	if eps := parseEpisodeList(it); len(eps) > 0 && eps[0].FileName != "" {
		rawPath = MediaEpisodeFilePath(it, &eps[0])
		name = eps[0].FileName
		// 文件夹型电影若在首集上已有 media_info，优先使用集的
		if eps[0].MediaInfo != "" {
			mediaInfo = eps[0].MediaInfo
		}
	}
	if progressItemID == 0 {
		progressItemID = it.ID
	}
	return &embyPlayTarget{
		Item: it, RawPath: rawPath, Container: embyExt(name),
		Size: it.FileSize, Name: name, Duration: it.Duration,
		MediaInfo: mediaInfo, ItemID: progressItemID,
	}
}

func (l *embyLibrary) playTarget(id string) (*embyPlayTarget, bool) {
	id = l.origID(id)
	switch {
	case strings.HasPrefix(id, "mv-"):
		n, err := strconv.ParseUint(strings.TrimPrefix(id, "mv-"), 10, 64)
		if err != nil {
			return nil, false
		}
		for i := range l.videos {
			if l.videos[i].ID == uint(n) {
				return playTargetForMovieItem(&l.videos[i], l.movieGroupRepresentativeItemID(l.videos[i].ID)), true
			}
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
		raw := MediaItemFilePath(ep.Item)
		if ep.Episode.FileName != "" {
			raw = stdpath.Join(mediaFolderOf(ep.Item), ep.Item.FileName, ep.Episode.FileName)
		}
		return &embyPlayTarget{
			Item: ep.Item, Episode: &ep.Episode, RawPath: raw, Container: embyExt(raw),
			Size: ep.Item.FileSize, Name: ep.Episode.FileName, Duration: ep.Item.Duration,
			MediaInfo: episodeMediaInfo(ep.Item, &ep.Episode),
			ItemID:    ep.Item.ID, EpisodeNo: ep.Index,
		}, true
	}
	return nil, false
}

// embyPlaybackInfo 返回直连播放信息。
// 多版本电影返回全部版本（画质降序；请求指定 MediaSourceId 时该版本置顶），
// 客户端默认选择第一个源播放。
// 注意：PlaybackInfo 不触发 115 Share 的 lazy receive（客户端会反复请求此接口）；
// 转存只在取流 embyStream 时按需执行。
func embyPlaybackInfo(c *gin.Context, lib *embyLibrary, id string) {
	target, ok := lib.playTarget(id)
	if !ok {
		embyNotFound(c)
		return
	}
	requestedSourceID := embyRequestedMediaSourceID(c)
	sources := buildEmbySourcesForID(c, lib, id, target, requestedSourceID, true)
	if len(sources) == 0 {
		embyNotFound(c)
		return
	}
	c.JSON(200, gin.H{
		"MediaSources":  sources,
		"PlaySessionId": fmt.Sprintf("openlist-%d-%d", target.ItemID, target.EpisodeNo),
	})
}

// embyRequestedMediaSourceID 读取客户端请求中指定的 MediaSourceId（query 或 JSON body）。
func embyRequestedMediaSourceID(c *gin.Context) string {
	for key, values := range c.Request.URL.Query() {
		if strings.EqualFold(key, "MediaSourceId") && len(values) > 0 {
			if v := strings.TrimSpace(values[0]); v != "" {
				return v
			}
		}
	}
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead &&
		strings.Contains(strings.ToLower(c.GetHeader("Content-Type")), "json") {
		var body struct {
			MediaSourceId string `json:"MediaSourceId"`
		}
		_ = c.ShouldBindJSON(&body)
		if v := strings.TrimSpace(body.MediaSourceId); v != "" {
			return v
		}
	}
	return ""
}

// buildEmbySourcesForID 构造条目的全部媒体源：多版本电影按画质降序返回所有版本，
// 单版本条目/剧集/歌曲保持原有单源行为（ID 不变）。
func buildEmbySourcesForID(c *gin.Context, lib *embyLibrary, id string, target *embyPlayTarget, requestedSourceID string, discoverSubs bool) []embyMediaSource {
	if lib != nil && target != nil && target.Episode == nil &&
		target.Item != nil && target.Item.MediaType != model.MediaTypeMusic {
		if strings.HasPrefix(lib.origID(id), "mv-") {
			versions := lib.moviePlayVersions(target.Item.ID)
			if len(versions) > 0 {
				ordered := orderEmbyPlayVersions(lib, versions, requestedSourceID)
				// 单版本：沿用请求 ID 与原始文件名，保持原有对外 ID 与行为不变
				if len(ordered) == 1 {
					return []embyMediaSource{buildEmbyMediaSource(c, id, ordered[0].Target, discoverSubs)}
				}
				out := make([]embyMediaSource, 0, len(ordered))
				for _, v := range ordered {
					// 多版本时每个版本的源 ID 用该版本条目自己的对外 ID，
					// 客户端取流/取字幕时回传它即可定位到对应文件。
					sourceID := v.SourceID
					source := buildEmbyMediaSource(c, sourceID, v.Target, discoverSubs)
					source.ItemId = id
					if v.Label != "" {
						source.Name = v.Label
					}
					out = append(out, source)
				}
				return out
			}
		}
	}
	return []embyMediaSource{buildEmbyMediaSource(c, id, target, discoverSubs)}
}

// buildEmbyMediaSource 构造直连媒体源。discoverSubs 为 true 时额外探测
// 外挂字幕（会列目录）；条目详情只需让客户端判定可播放，传 false 避免额外请求。
func buildEmbyMediaSource(c *gin.Context, id string, target *embyPlayTarget, discoverSubs bool) embyMediaSource {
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
	var subtitleIndex *int
	if isAudio && target.Item.Lyrics != "" {
		// 歌词以"外挂字幕轨"的形式提供给客户端（Emby Theater 的歌词面板
		// 只遍历 Subtitle 流，并请求 Subtitles/{index}/Stream.js）
		lyricsIndex := len(streams)
		streams = append(streams, embyLyricsMediaStream(lyricsIndex))
		subtitleIndex = &lyricsIndex
	}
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
		DefaultSubtitleStreamIndex: subtitleIndex,
	}
	// 统一应用持久化的 media_info：电影用条目级，剧集用逐集信息（无则回落条目级）
	applyEmbyMediaInfo(&source, target.MediaInfo, target.Duration)
	// 默认音轨 = 文件 default 轨（无标记时第一条），显式下发
	// DefaultAudioStreamIndex，避免客户端按语言偏好强行选 chi 等配音轨。
	applyDefaultAudioStream(&source)
	if isAudio {
		// 歌曲保持原有歌词轨行为（上面已设置 DefaultSubtitleStreamIndex）
	} else {
		// 外挂字幕必须在 applyEmbyMediaInfo 之后追加（apply 会整体替换 MediaStreams）
		if discoverSubs {
			if subs := discoverExternalSubtitles(c.Request.Context(), target.RawPath); len(subs) > 0 {
				appendExternalSubtitleStreams(&source, subs, id, embyRequestToken(c))
			}
		}
		applyDefaultSubtitleStream(&source)
	}
	return source
}

// embyStream 直接 302 到网盘 CDN 直链，省一跳签名 /d/ 中转；
// 解析失败时回落到签名直链。必须透传请求头：115 直链与 UA 绑定。
func embyStream(c *gin.Context, user *model.User, id string, isAudio bool) {
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	// 多版本条目：客户端可能用条目 ID 请求并在 query 里带 MediaSourceId，
	// 优先按 MediaSourceId 解析到选中的版本。
	if ok && target != nil && target.Episode == nil {
		if requested := embyRequestedMediaSourceID(c); requested != "" {
			if t, ok2 := lib.playTarget(requested); ok2 && t.Episode == nil && t.ItemID == target.ItemID {
				target, ok = t, true
			}
		}
	}
	if !ok {
		embyNotFound(c)
		return
	}
	playPath := target.RawPath
	// 115 Share 挂载只支持列表，直链会 50029；取流前先 lazy receive 到 115 Open 网盘，
	// 再用落盘路径走原有直链逻辑。PlaybackInfo 不触发此逻辑。
	if storage, _, err := op.GetStorageAndActualPath(target.RawPath); err == nil {
		if share, isShare := storage.(*share115.Pan115Share); isShare {
			receivedPath, err := ensureEmbyLazyReceive(c.Request.Context(), target.RawPath, share)
			if err != nil {
				// 转存/落盘失败直接返回明确错误，不回落到分享直链（必 50029）。
				c.JSON(http.StatusBadGateway, gin.H{"Error": err.Error()})
				return
			}
			playPath = receivedPath
		}
	}
	if storage, err := fs.GetStorage(playPath, &fs.GetStoragesArgs{}); err == nil && !common.ShouldProxy(storage, stdpath.Base(playPath)) {
		if link, _, err := fs.Link(c.Request.Context(), playPath, model.LinkArgs{
			IP:       c.ClientIP(),
			Header:   c.Request.Header,
			Redirect: true,
		}); err == nil && link.URL != "" {
			defer link.Close()
			c.Header("Referrer-Policy", "no-referrer")
			c.Header("Cache-Control", "max-age=0, no-cache, no-store, must-revalidate")
			c.Redirect(http.StatusFound, link.URL)
			return
		}
	}
	c.Redirect(http.StatusFound, SignedStreamURL(c, playPath))
}

// ==================== 图片 ====================

var dataURIPrefix = "data:image/"

// embyImage 返回条目封面
func embyImage(c *gin.Context, id string, segs []string, allowAnon bool) {
	var lib *embyLibrary
	anonTagOnly := false
	if user, ok := embyAuth(c); ok {
		lib = loadEmbyLibrary(user)
	} else if c.IsAborted() {
		return
	} else if allowAnon {
		// 部分 Emby 客户端（如 Yamby）的封面 URL 不带 token，只能允许匿名访问。
		// 访客启用时按访客身份做权限过滤；访客被禁用时退化为 tag 能力校验：
		// 图片 URL 携带的 tag 是封面内容的哈希，只有拿到过条目数据的客户端
		// 才知道正确 tag，校验通过才放行，避免把全库封面暴露给未登录用户。
		guest, err := op.GetGuest()
		if err == nil && !guest.Disabled {
			lib = loadEmbyLibrary(guest)
		} else if c.Query("tag") != "" {
			anonTagOnly = true
			probe := &model.User{BasePath: "/"}
			lib = loadEmbyLibrary(probe)
		} else {
			embyUnauthorized(c)
			return
		}
	} else {
		embyUnauthorized(c)
		return
	}
	// 客户端回传的是 GUID，这里先还原成内部 ID 再做前缀判断。
	// 注意不能先走 resolveItem：匿名库的 user 为 nil，剧集条目会被权限校验判为不可见。
	id = lib.origID(id)
	var mediaItem *model.MediaItem
	switch {
	case isEmbyVideoLibraryID(id) || id == embyLibMusic:
		// 媒体库卡片封面：专用图标（Views 已下发对应 ImageTags）
		if anonTagOnly && subtle.ConstantTimeCompare([]byte(c.Query("tag")), []byte(libraryCoverTag(id))) != 1 {
			embyUnauthorized(c)
			return
		}
		serveLibraryCover(c, id)
		return
	case strings.HasPrefix(id, "mv-"):
		n, _ := strconv.ParseUint(strings.TrimPrefix(id, "mv-"), 10, 64)
		for i := range lib.videos {
			if lib.videos[i].ID == uint(n) {
				mediaItem = &lib.videos[i]
			}
		}
	case strings.HasPrefix(id, "so-"):
		mediaItem, _ = lib.songByID(id)
	case strings.HasPrefix(id, "ep-"):
		// 图片 URL 不带 token，匿名库的 user 为 nil；
		// findEpisode 会做用户权限校验并直接失败，这里只按库内条目定位封面来源
		if it, ok := lib.episodeSourceItem(id); ok {
			mediaItem = it
		}
	case strings.HasPrefix(id, "sr-"):
		if s := lib.seriesByKey(strings.TrimPrefix(id, "sr-")); s != nil && len(s.Items) > 0 {
			mediaItem = &s.Items[0]
		}
	case strings.HasPrefix(id, "sn-"):
		rest := strings.TrimPrefix(id, "sn-")
		if idx := strings.LastIndex(rest, "-"); idx > 0 {
			if s := lib.seriesByKey(rest[:idx]); s != nil && len(s.Items) > 0 {
				mediaItem = &s.Items[0]
			}
		}
	case strings.HasPrefix(id, "al-"):
		if al := lib.albumByKey(strings.TrimPrefix(id, "al-")); al != nil && len(al.Items) > 0 {
			mediaItem = &al.Items[0]
		}
	case strings.HasPrefix(id, "ar-"):
		key := strings.TrimPrefix(id, "ar-")
		for i := range lib.music {
			if artistKeyOf(&lib.music[i]) == key {
				mediaItem = &lib.music[i]
				break
			}
		}
	}
	if mediaItem == nil {
		c.Status(404)
		return
	}
	if anonTagOnly {
		want := embyImageTag(mediaItem)
		if strings.EqualFold(embyImageTypeFromSegs(segs), "backdrop") {
			want = embyBackdropTag(mediaItem)
		}
		if want == "" || subtle.ConstantTimeCompare([]byte(c.Query("tag")), []byte(want)) != 1 {
			embyUnauthorized(c)
			return
		}
	}
	serveEmbyImage(c, mediaItem, embyImageTypeFromSegs(segs))
}

// embyImageTypeFromSegs 从 /Items/{id}/Images/{type} 路径中取图片类型，默认 Primary
func embyImageTypeFromSegs(segs []string) string {
	for i, s := range segs {
		if strings.EqualFold(s, "images") && i+1 < len(segs) {
			if t := strings.TrimSpace(segs[i+1]); t != "" {
				return strings.ToLower(t)
			}
		}
	}
	return "primary"
}

// episodeSourceItem 按 ep-<itemID>-<season>-<num>（兼容旧的两段格式）在库内
// 定位剧集所属条目，不做权限校验。仅用于封面这类匿名可访问的资源，
// 播放与条目详情仍走 findEpisode 的权限校验。
func (l *embyLibrary) episodeSourceItem(id string) (*model.MediaItem, bool) {
	itemID, _, _, ok := parseEpisodeID(id)
	if !ok {
		return nil, false
	}
	for i := range l.videos {
		if l.videos[i].ID == itemID {
			return &l.videos[i], true
		}
	}
	return nil, false
}

func serveEmbyCover(c *gin.Context, item *model.MediaItem) {
	serveEmbyImage(c, item, "primary")
}

// serveEmbyImage 输出指定类型的图片：Backdrop 优先使用 item.Backdrop，
// 未刮削到背景图时回退封面；其他类型保持使用封面。
func serveEmbyImage(c *gin.Context, item *model.MediaItem, imageType string) {
	cover := strings.TrimSpace(item.Cover)
	if strings.EqualFold(imageType, "backdrop") {
		if backdrop := strings.TrimSpace(item.Backdrop); backdrop != "" {
			cover = backdrop
		}
	}
	if cover == "" {
		c.Status(404)
		return
	}
	if strings.HasPrefix(cover, dataURIPrefix) {
		idx := strings.Index(cover, ";base64,")
		if idx < 0 {
			c.Status(404)
			return
		}
		data, err := base64.StdEncoding.DecodeString(cover[idx+8:])
		if err != nil {
			c.Status(404)
			return
		}
		// 数据库里的 data URI 声明的 MIME 不可信（历史数据可能来自内嵌标签/远端响应），
		// 响应头只使用按魔数嗅探出的四种栅格类型，SVG/HTML 一律拒绝。
		mime := imgmime.Sniff(data)
		if mime == "" {
			c.Status(404)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Disposition", `inline; filename="cover"`)
		c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
		c.Header("Cache-Control", "private, max-age=86400")
		c.Data(200, mime, data)
		return
	}
	if strings.HasPrefix(cover, "http://") || strings.HasPrefix(cover, "https://") {
		// 直返图片而非 302：部分客户端（如网易爆米花 Filmly）的图片加载器
		// 不跟随跨域重定向，302 会导致海报全部加载失败。真实 Emby 也是
		// 200 直返。响应带长缓存头，前置 CDN（ESA）边缘缓存后源站只付
		// 首次取图流量；取图失败回落 302。
		if serveRemoteEmbyImage(c, rewriteImageProxy(cover)) {
			return
		}
		c.Redirect(302, rewriteImageProxy(cover))
		return
	}
	// 本地缩略图路径
	c.Redirect(302, SignedStreamURL(c, cover))
}

var embyImageHTTPClient = &http.Client{Timeout: 15 * time.Second}

// serveRemoteEmbyImage 服务端取远端封面并直返。仅接受栅格图片 MIME
// （按魔数嗅探），大小上限 10MB。成功返回 true。
func serveRemoteEmbyImage(c *gin.Context, rawURL string) bool {
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "OpenList-Emby/1.0")
	resp, err := embyImageHTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil || len(data) == 0 {
		return false
	}
	mime := imgmime.Sniff(data)
	if mime == "" {
		return false
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", `inline; filename="cover"`)
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Cache-Control", "public, max-age=604800, immutable")
	c.Data(200, mime, data)
	return true
}

// rewriteImageProxy 按 media_image_proxy_base 设置把 image.tmdb.org 的图片
// 重写到镜像/代理根地址并保留路径与查询参数；其他地址原样返回。
func rewriteImageProxy(raw string) string {
	base := strings.TrimSpace(setting.GetStr(conf.MediaImageProxyBase))
	if base == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Hostname(), "image.tmdb.org") {
		return raw
	}
	return strings.TrimRight(base, "/") + u.RequestURI()
}

// ==================== 歌词 ====================

var lrcLineRe = regexp.MustCompile(`\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\](.*)`)

func parseLrc(content string) []gin.H {
	var out []gin.H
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
	lib := loadEmbyLibrary(user)
	if item, ok := lib.songByID(lib.origID(id)); ok {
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
	if !ok {
		embyNotFound(c)
		return
	}
	rel, ok := embyRequestedSubtitleRel(c, target)
	if !ok {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	subs := discoverExternalSubtitles(c.Request.Context(), target.RawPath)
	if rel < 0 || rel >= len(subs) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	sub := subs[rel]
	subPath := stdpath.Join(stdpath.Dir(target.RawPath), sub.FileName)
	// 再校验一次路径权限，避免越权访问
	if !CanUserAccessPath(user, subPath) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	serveExternalSubtitle(c, subPath, sub)
}

// ==================== 播放会话 / 用户状态 ====================

type embyPlaybackBody struct {
	ItemId        string `json:"ItemId"`
	ItemID        string `json:"ItemID"`
	PositionTicks int64  `json:"PositionTicks"`
	PlayMethod    string `json:"PlayMethod"`
	EventName     string `json:"EventName"`
	MediaSourceId string `json:"MediaSourceId"`
}

func (b embyPlaybackBody) itemID() string {
	if b.ItemId != "" {
		return b.ItemId
	}
	return b.ItemID
}

func embySessionPlaying(c *gin.Context, user *model.User, action string) {
	var body embyPlaybackBody
	_ = c.ShouldBindJSON(&body)
	if action == "ping" {
		c.Status(204)
		return
	}
	id := body.itemID()
	if id == "" {
		id = c.Query("ItemId")
	}
	if id == "" {
		c.Status(204)
		return
	}
	stopped := action == "stopped" || action == "stop"
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		c.Status(204)
		return
	}
	position := body.PositionTicks
	if position == 0 {
		if v, err := strconv.ParseInt(c.DefaultQuery("PositionTicks", "0"), 10, 64); err == nil {
			position = v
		}
	}
	played := false
	if stopped && target.Duration > 0 {
		ratio := float64(position) / float64(embyTicks(target.Duration))
		played = ratio >= 0.9
	}
	applyProgress(user, target, position, played, stopped)
	c.Status(204)
}

func embySaveProgress(c *gin.Context, user *model.User, id string, start bool) {
	var body embyPlaybackBody
	_ = c.ShouldBindJSON(&body)
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		c.Status(204)
		return
	}
	position := body.PositionTicks
	if position == 0 {
		position, _ = strconv.ParseInt(c.DefaultQuery("PositionTicks", "0"), 10, 64)
	}
	played := false
	stopped := c.Request.Method == "DELETE"
	if stopped && target.Duration > 0 {
		played = float64(position)/float64(embyTicks(target.Duration)) >= 0.9
	}
	applyProgress(user, target, position, played, stopped)
	c.Status(204)
}

func applyProgress(user *model.User, target *embyPlayTarget, position int64, played bool, stopped bool) {
	if user == nil || target == nil {
		return
	}
	d, err := db.GetMediaUserData(user.ID, target.ItemID, target.EpisodeNo)
	if err != nil || d == nil {
		d = &model.MediaUserData{UserID: user.ID, ItemID: target.ItemID, EpisodeIndex: target.EpisodeNo}
	}
	d.PositionTicks = position
	if played {
		d.Played = true
		d.PositionTicks = 0
		d.PlayCount++
	}
	now := time.Now()
	d.LastPlayedAt = &now
	_ = db.SaveMediaUserData(d)
}

func embySetPlayed(c *gin.Context, user *model.User, id string, played bool) {
	lib := loadEmbyLibrary(user)
	id = lib.origID(id)
	target, ok := lib.playTarget(id)
	if !ok {
		// 剧集/季整体标记
		if strings.HasPrefix(id, "sr-") || strings.HasPrefix(id, "sn-") {
			embyMarkContainerPlayed(c, user, lib, id, played)
			return
		}
		embyNotFound(c)
		return
	}
	d, err := db.GetMediaUserData(user.ID, target.ItemID, target.EpisodeNo)
	if err != nil || d == nil {
		d = &model.MediaUserData{UserID: user.ID, ItemID: target.ItemID, EpisodeIndex: target.EpisodeNo}
	}
	d.Played = played
	if played {
		d.PositionTicks = 0
		d.PlayCount++
	} else {
		d.PlayCount = 0
	}
	now := time.Now()
	d.LastPlayedAt = &now
	_ = db.SaveMediaUserData(d)
	c.JSON(200, gin.H{
		"PlaybackPositionTicks": d.PositionTicks,
		"PlayCount":             d.PlayCount,
		"Played":                d.Played,
		"IsFavorite":            d.IsFavorite,
	})
}

func embyMarkContainerPlayed(c *gin.Context, user *model.User, lib *embyLibrary, id string, played bool) {
	var targets []*embyPlayTarget
	if strings.HasPrefix(id, "sr-") {
		key := strings.TrimPrefix(id, "sr-")
		for _, ep := range lib.episodesOf(key, 0) {
			if t, ok := lib.playTarget(ep.ID); ok {
				targets = append(targets, t)
			}
		}
	} else {
		rest := strings.TrimPrefix(id, "sn-")
		idx := strings.LastIndex(rest, "-")
		if idx > 0 {
			key := rest[:idx]
			season, _ := strconv.Atoi(rest[idx+1:])
			for _, ep := range lib.episodesOf(key, season) {
				if t, ok := lib.playTarget(ep.ID); ok {
					targets = append(targets, t)
				}
			}
		}
	}
	for _, t := range targets {
		d, err := db.GetMediaUserData(user.ID, t.ItemID, t.EpisodeNo)
		if err != nil || d == nil {
			d = &model.MediaUserData{UserID: user.ID, ItemID: t.ItemID, EpisodeIndex: t.EpisodeNo}
		}
		d.Played = played
		d.PositionTicks = 0
		if !played {
			d.PlayCount = 0
		}
		_ = db.SaveMediaUserData(d)
	}
	c.Status(204)
}

func embySetFavorite(c *gin.Context, user *model.User, id string, fav bool) {
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		embyNotFound(c)
		return
	}
	d, err := db.GetMediaUserData(user.ID, target.ItemID, target.EpisodeNo)
	if err != nil || d == nil {
		d = &model.MediaUserData{UserID: user.ID, ItemID: target.ItemID, EpisodeIndex: target.EpisodeNo}
	}
	d.IsFavorite = fav
	_ = db.SaveMediaUserData(d)
	c.JSON(200, gin.H{
		"PlaybackPositionTicks": d.PositionTicks,
		"PlayCount":             d.PlayCount,
		"Played":                d.Played,
		"IsFavorite":            d.IsFavorite,
	})
}

// embyUpdateUserData 部分更新用户状态
func embyUpdateUserData(c *gin.Context, user *model.User, id string) {
	lib := loadEmbyLibrary(user)
	target, ok := lib.playTarget(id)
	if !ok {
		embyNotFound(c)
		return
	}
	var body map[string]any
	_ = c.ShouldBindJSON(&body)
	d, err := db.GetMediaUserData(user.ID, target.ItemID, target.EpisodeNo)
	if err != nil || d == nil {
		d = &model.MediaUserData{UserID: user.ID, ItemID: target.ItemID, EpisodeIndex: target.EpisodeNo}
	}
	if v, ok := body["Played"].(bool); ok {
		d.Played = v
		if v {
			d.PositionTicks = 0
		}
	}
	if v, ok := body["IsFavorite"].(bool); ok {
		d.IsFavorite = v
	}
	if v, ok := body["PlaybackPositionTicks"].(float64); ok {
		d.PositionTicks = int64(v)
	}
	if v, ok := body["PlayCount"].(float64); ok {
		d.PlayCount = int(v)
	}
	_ = db.SaveMediaUserData(d)
	c.JSON(200, gin.H{
		"PlaybackPositionTicks": d.PositionTicks,
		"PlayCount":             d.PlayCount,
		"Played":                d.Played,
		"IsFavorite":            d.IsFavorite,
	})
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

// embyBodyJSON 便于调试时输出请求体
func embyBodyJSON(c *gin.Context) string {
	raw, _ := c.GetRawData()
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}
