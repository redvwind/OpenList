package handles

import (
	"crypto/subtle"
	"encoding/base64"
	"net/url"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/media/imgmime"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/gin-gonic/gin"
)

// ==================== 图片 ====================

var dataURIPrefix = "data:image/"

// embyImage 返回条目封面。
//
// 热路径不做全库加载：内部 ID 单行查 DB，外部 ID/聚合 key 走进程内
// 索引，条目图片信息走进程内缓存（见 emby_image_cache.go）。
func embyImage(c *gin.Context, id string, segs []string, allowAnon bool) {
	var user *model.User
	checkTag := false
	u, ok := embyAuthOptional(c)
	if !ok {
		return
	}
	if u != nil {
		user = u
	} else if allowAnon {
		// 部分客户端既不带 token 也不带 tag，默认兼容。严格模式同时保留访客权限过滤。
		requireTag := setting.GetBool(conf.MediaEmbyRequireImageTag)
		if requireTag && c.Query("tag") == "" {
			embyUnauthorized(c)
			return
		}
		if guest := embyImageGuest(); guest != nil && !guest.Disabled {
			user = guest
			checkTag = requireTag
		} else {
			checkTag = true
			user = &model.User{BasePath: "/"}
		}
	} else {
		embyUnauthorized(c)
		return
	}
	embyImageCacheEnsureFresh()
	orig, candidates := embyImageResolveCandidates(id)
	c.Header("Referrer-Policy", "no-referrer")
	if orig == embyLibMusic {
		if u != nil && !loadEmbyLibrary(u).isMusicLibraryVisible() {
			embyNotFound(c)
			return
		}
		// 媒体库卡片封面：专用图标（Views 已下发对应 ImageTags）
		if checkTag && c.Query("tag") != "" && subtle.ConstantTimeCompare([]byte(c.Query("tag")), []byte(libraryCoverTag(orig))) != 1 {
			embyUnauthorized(c)
			return
		}
		serveLibraryCover(c, orig)
		return
	}
	if isEmbyVideoLibraryID(orig) || strings.HasPrefix(orig, "lib-custom-") {
		def, ok := embyImageLibraryDefByID(orig)
		if u != nil {
			lib := loadEmbyLibrary(u)
			if !lib.isVideoLibraryVisible(orig) {
				embyNotFound(c)
				return
			}
			def, ok = lib.videoLibraryByID(orig)
		}
		if !ok {
			c.Status(404)
			return
		}
		wantTag := videoLibraryCoverTag(def)
		if checkTag && c.Query("tag") != "" &&
			(wantTag == "" || subtle.ConstantTimeCompare([]byte(c.Query("tag")), []byte(wantTag)) != 1) {
			embyUnauthorized(c)
			return
		}
		if !serveVideoLibraryCover(c, def) {
			c.Status(404)
		}
		return
	}
	// 候选逐个做权限判断，取第一个可访问条目（与旧全库加载的
	// 代表条目选择一致）；类型不符的直查 ID（如 mv- 指向音乐条目）跳过。
	wantType := model.MediaType("")
	switch {
	case strings.HasPrefix(orig, "mv-"), strings.HasPrefix(orig, "ep-"),
		strings.HasPrefix(orig, "sr-"), strings.HasPrefix(orig, "sn-"):
		wantType = model.MediaTypeVideo
	case strings.HasPrefix(orig, "so-"), strings.HasPrefix(orig, "al-"),
		strings.HasPrefix(orig, "ar-"):
		wantType = model.MediaTypeMusic
	}
	pick := func(force bool) *model.MediaItem {
		for _, itemID := range candidates {
			item := embyImageItemByID(itemID, force)
			if item == nil {
				continue
			}
			if wantType != "" && item.MediaType != wantType {
				continue
			}
			if !embyImageCanAccess(user, item) {
				continue
			}
			return item
		}
		return nil
	}
	mediaItem := pick(false)
	if mediaItem == nil {
		c.Status(404)
		return
	}
	if checkTag {
		wantTag := func(item *model.MediaItem) string {
			if strings.EqualFold(embyImageTypeFromSegs(segs), "backdrop") {
				return embyBackdropTag(item)
			}
			return embyImageTag(item)
		}
		status := embyAnonImageStatus(wantTag(mediaItem), c.Query("tag"))
		if status != 0 && c.Query("tag") != "" {
			// 刚刮削完时列表已下发新 tag、缓存可能还是旧封面：
			// 强制单行刷新一次再判，避免把新 tag 误判 401/404。
			if fresh := pick(true); fresh != nil {
				mediaItem = fresh
				status = embyAnonImageStatus(wantTag(mediaItem), c.Query("tag"))
			}
		}
		switch status {
		case 404:
			// 无图是确定性结果：短负缓存抑制客户端在列表滚动时
			// 对同一无封面条目反复请求；刮削完成后最多延迟 2 分钟。
			c.Header("Cache-Control", "public, max-age=120")
			c.Status(404)
			return
		case 401:
			embyUnauthorized(c)
			return
		}
	}
	serveEmbyImage(c, mediaItem, embyImageTypeFromSegs(segs))
}

// embyAnonImageStatus 决定匿名图片请求的结果：0=放行，404=条目无图，
// 401=有图但 tag 不正确。无图必须与鉴权失败区分，否则部分客户端会
// 对 401 无限重试，放大列表页请求量。tag 缺失时放行：真实 Emby 的
// tag 只是缓存标识，网易爆米花详情头图/Backdrop 请求不带 tag。
func embyAnonImageStatus(wantTag, gotTag string) int {
	if wantTag == "" {
		return 404
	}
	if gotTag == "" {
		return 0
	}
	if subtle.ConstantTimeCompare([]byte(gotTag), []byte(wantTag)) != 1 {
		return 401
	}
	return 0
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
		c.Header("Cache-Control", "public, max-age=120")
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
		// 通过重定向交给图片代理或 CDN，避免源站转发图片流量。
		c.Redirect(302, rewriteImageProxy(cover))
		return
	}
	// 本地缩略图路径
	c.Redirect(302, SignedStreamURL(c, cover))
}

// rewriteImageProxy 按 media_image_proxy_base 设置把 image.tmdb.org 的图片
// 重写到镜像/代理根地址并保留路径与查询参数；根地址可以是同域路径
// （如 /img，生成相对重定向由前置 CDN 回源）或完整域名；其他地址原样返回。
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
