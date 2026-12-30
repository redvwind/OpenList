package handles

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

// embyWebNoticeHTML 浏览器直接打开 @emby 时显示的提示页。
// OpenList 只实现 Emby API，没有 Emby Web 客户端静态资源。
const embyWebNoticeHTML = `<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>OpenList - Emby API</title></head>
<body style="font-family:system-ui,sans-serif;max-width:720px;margin:64px auto;padding:0 20px;line-height:1.8;color:#222">
<h2>OpenList 仅提供 Emby 兼容 API</h2>
<p>当前地址没有 Emby Web 客户端界面，请使用支持 Emby 协议的客户端添加服务器。</p>
<table style="border-collapse:collapse">
<tr><td style="padding:4px 12px 4px 0;color:#666">服务器地址</td><td><code>http://你的地址:端口/@emby</code></td></tr>
<tr><td style="padding:4px 12px 4px 0;color:#666">用户名</td><td>OpenList 用户名</td></tr>
<tr><td style="padding:4px 12px 4px 0;color:#666">密码</td><td>媒体应用密钥（管理 - 媒体库 - 应用密钥）</td></tr>
</table>
<p style="color:#666">推荐客户端：Infuse、VidHub、SenPlayer、Emby 官方 App 等。</p>
<hr style="margin:24px 0;border:none;border-top:1px solid #eee">
<p style="color:#888;font-size:14px">This endpoint only serves the Emby-compatible API. Please use an Emby client instead of a browser.</p>
</body></html>`

// ==================== 请求分发 ====================

// EmbyAPI Emby 兼容 API 入口，兼容 /@emby 与 /@mediabrowser 前缀，路径大小写不敏感
// EmbyAPI 入口：JSON 响应 gzip（流/图片/字幕路径不缓冲）。
func EmbyAPI(c *gin.Context) {
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "no-store")
	raw := strings.ToLower(c.Param("path"))
	if c.Request.Method == "GET" && !websocket.IsWebSocketUpgrade(c.Request) && !strings.Contains(raw, "/stream") &&
		!strings.Contains(raw, "/images") && !strings.Contains(raw, "/subtitles") &&
		!strings.Contains(raw, "/download") {
		embyGzipMiddleware(embyAPIInner)(c)
		return
	}
	embyAPIInner(c)
}

type embyHeadWriter struct{ gin.ResponseWriter }

func (w embyHeadWriter) Write(p []byte) (int, error) {
	w.WriteHeaderNow()
	return len(p), nil
}

func (w embyHeadWriter) WriteString(s string) (int, error) {
	w.WriteHeaderNow()
	return len(s), nil
}

func embyAPIInner(c *gin.Context) {
	method := c.Request.Method
	if method == http.MethodHead {
		writer := c.Writer
		c.Writer = embyHeadWriter{writer}
		defer func() { c.Writer = writer }()
		method = http.MethodGet
	}
	if !MediaEmbyEnabled() {
		c.AbortWithStatus(404)
		return
	}
	// Cross-origin preflights are handled by server.Cors before dispatch.
	if method == http.MethodOptions {
		c.Status(http.StatusNoContent)
		return
	}
	raw := strings.Trim(c.Param("path"), "/")
	if raw == "" {
		c.JSON(200, gin.H{"Service": "OpenList", "Version": embyVersion()})
		return
	}
	// 兼容把接入地址填成 .../@emby 后客户端又自动追加 /emby（或 /mediabrowser）的情况
	if first, rest, found := strings.Cut(raw, "/"); found {
		switch strings.ToLower(first) {
		case "emby", "mediabrowser":
			raw = rest
		}
	}
	segs := strings.Split(raw, "/")
	lower := make([]string, len(segs))
	for i, s := range segs {
		lower[i] = strings.ToLower(s)
	}

	// 公共端点：无需认证
	switch {
	case len(lower) == 3 && lower[0] == "system" && lower[1] == "info" && lower[2] == "public":
		embyPublicSystemInfo(c)
		return
	case len(lower) == 2 && lower[0] == "system" && lower[1] == "ping":
		c.String(200, "Emby Server")
		return
	// 客户端连接阶段还会拉取公共配置，返回空对象即可，否则同样会 401
	case len(lower) == 3 && lower[0] == "system" && lower[1] == "configuration" && lower[2] == "public":
		c.JSON(200, gin.H{})
		return
	case len(lower) == 2 && lower[0] == "branding" && lower[1] == "configuration":
		c.JSON(200, gin.H{})
		return
	// 离线同步接口：OpenList 不支持客户端下载同步，返回空结果而不是 401
	case len(lower) >= 1 && lower[0] == "sync":
		if method == "GET" {
			c.JSON(200, []any{})
		} else {
			c.Status(204)
		}
		return
	// 浏览器直接打开 @emby 时会拉取 Emby Web 静态资源，这里返回说明页而不是 401
	case lower[0] == "web":
		if strings.HasSuffix(strings.ToLower(c.Request.URL.Path), ".json") {
			c.JSON(200, gin.H{})
			return
		}
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(200, embyWebNoticeHTML)
		return
	// 没有 token 的连接探测：部分客户端直接请求 /System/Info（非 Public）。
	// 必须返回完整结构（含 WebPath），精简版会让客户端在处理 sections 时崩溃
	case len(lower) == 2 && lower[0] == "system" && lower[1] == "info":
		embySystemInfo(c)
		return
	case len(lower) == 2 && lower[0] == "system" && lower[1] == "endpoint":
		// 按实际来源判断，不要固定返回 true：硬编码「内网直连」会让客户端
		// 误以为可直连并跳过中转，也是对匿名访问者宣称内网可达。
		local := embyIsLocalRequest(c)
		c.JSON(200, gin.H{"IsLocal": local, "IsInNetwork": local})
		return
	case len(lower) == 2 && lower[0] == "localization" && lower[1] == "options":
		c.JSON(200, []any{})
		return
	case len(lower) == 2 && lower[0] == "sessions" && lower[1] == "capabilities":
		c.Status(204)
		return
	case len(lower) == 3 && lower[0] == "sessions" && lower[1] == "capabilities" && lower[2] == "full":
		c.Status(204)
		return
	// 播放进度上报：部分客户端的原生播放器不带 token，
	// 这类请求不能 401，否则客户端会中断播放状态跟踪
	case len(lower) >= 2 && lower[0] == "sessions" && lower[1] == "playing" && method == http.MethodPost:
		if user, ok := embyAuth(c); ok {
			embySessionPlaying(c, user, strings.Join(lower[2:], "/"))
		} else if !c.IsAborted() {
			c.Status(204)
		}
		return
	// 电影库页面可能请求的推荐/字母索引接口，返回空结果
	case method == "GET" && len(lower) == 2 && lower[0] == "movies" && lower[1] == "recommendations":
		c.JSON(200, []any{})
		return
	case method == "GET" && len(lower) == 2 && lower[0] == "items" && lower[1] == "prefixes":
		c.JSON(200, []any{})
		return
	// 添加服务器 / 登录流程必须在鉴权前放行，否则客户端只会看到 Unauthorized
	case len(lower) == 2 && lower[0] == "users" && lower[1] == "public":
		embyPublicUsers(c)
		return
	case len(lower) == 2 && lower[0] == "users" && lower[1] == "authenticatebyname" && method == http.MethodPost:
		embyAuthenticateByName(c)
		return
	// 旧版客户端登录：POST /Users/{userId}/Authenticate，密码在 body 或 query
	case len(lower) == 3 && lower[0] == "users" && lower[2] == "authenticate" && method == http.MethodPost:
		embyAuthenticateByID(c, segs[1])
		return
	case method == http.MethodGet && len(lower) >= 3 && lower[0] == "items" && lower[2] == "images":
		// /Items/{id}/Images/Primary 等：图片 URL 不带 token，必须匿名可访问
		embyImage(c, segs[1], segs, true)
		return
	case method == http.MethodGet && len(lower) >= 4 && lower[0] == "videos" &&
		(lower[2] == "subtitles" || (len(lower) >= 5 && lower[3] == "subtitles")):
		// 外挂字幕取流匿名可达（与官方 Emby/Jellyfin 一致）：部分客户端
		// （网易爆米花 Filmly）忽略 DeliveryUrl 的 query、按
		// /Videos/{id}/{sourceId}/Subtitles/{index}/Stream.{codec} 自行拼
		// 地址且不带 token，强制鉴权会让外挂字幕整轨消失。条目 ID 为
		// 客户端公开 ID，且只下发字幕正文；带 token 时仍按用户权限校验。
		user, ok := embyAuthOptional(c)
		if !ok {
			return
		}
		embySubtitleStream(c, user, segs[1])
		return
	}

	user, ok := embyAuth(c)
	if !ok {
		if !c.IsAborted() {
			embyUnauthorized(c)
		}
		return
	}

	switch {
	// Emby 客户端用它做会话与实时通知，缺失时会持续重连
	case c.Request.Method == http.MethodGet && len(lower) == 1 && (lower[0] == "embywebsocket" || lower[0] == "socket"):
		embyWebSocket(c)
	// 客户端启动/仪表盘探测接口，返回空数据避免 404 弹通用错误
	case method == "GET" && len(lower) == 1 && lower[0] == "sessions":
		c.JSON(200, []any{})
	case method == "GET" && len(lower) == 1 && lower[0] == "scheduledtasks":
		c.JSON(200, []any{})
	case len(lower) == 3 && lower[0] == "system" && lower[1] == "activitylog" && lower[2] == "entries":
		c.JSON(200, gin.H{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0})
	// LiveTv：会话页/剧集页会查询录像、节目单等，全部返回空结果
	case len(lower) >= 2 && lower[0] == "livetv":
		c.JSON(200, gin.H{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0})
	// Emby 4.10 客户端首页读取用户设置：GET /usersettings/{userId}
	case len(lower) == 2 && lower[0] == "usersettings":
		if method == "GET" {
			c.JSON(200, gin.H{
				"Screensaver":  gin.H{},
				"HomeSections": []any{},
				"Playback":     gin.H{},
			})
		} else {
			c.Status(204)
		}
	// 客户端登录后会读取/保存界面偏好，字段缺失会让 sectionscontroller 抛异常
	case len(lower) >= 1 && lower[0] == "displaypreferences":
		if method == "GET" {
			c.JSON(200, gin.H{
				"Id":                 "usersettings",
				"ViewType":           "",
				"SortBy":             "SortName",
				"IndexBy":            "",
				"RememberIndexing":   false,
				"PrimaryImageHeight": 250,
				"PrimaryImageWidth":  250,
				"CustomPrefs": gin.H{
					"homeSections": "",
				},
				"ScrollDirection": "Horizontal",
				"ShowBackdrop":    true,
				"RememberSorting": false,
				"SortOrder":       "Ascending",
				"ShowSidebar":     false,
				"Client":          "emby",
			})
		} else {
			c.Status(204)
		}
	case len(lower) == 2 && lower[0] == "system" && lower[1] == "info":
		embySystemInfo(c)
	case len(lower) == 2 && lower[0] == "system" && lower[1] == "endpoint":
		c.JSON(200, gin.H{"IsLocal": true, "IsInNetwork": true})
	case len(lower) == 1 && lower[0] == "users" && method == "GET":
		embyListUsers(c, user)
	case len(lower) == 2 && lower[0] == "users" && lower[1] == "query":
		embyQueryUsers(c, user)
	case len(lower) == 2 && lower[0] == "users" && method == "GET":
		embyGetUser(c, segs[1], user)
	case method == http.MethodGet && ((len(lower) == 3 && lower[0] == "users" && lower[2] == "views") ||
		(len(lower) == 2 && lower[0] == "user" && lower[1] == "views")):
		embyViews(c, user)
	case len(lower) == 2 && lower[0] == "items" && lower[1] == "counts":
		embyItemCounts(c, user)
	case len(lower) == 2 && lower[0] == "library" && lower[1] == "refresh" && method == "POST":
		embyLibraryRefresh(c, user)
	case len(lower) == 2 && lower[0] == "library" && lower[1] == "selectablemediafolders":
		embySelectableFolders(c, user)
	case len(lower) == 3 && lower[0] == "library" && lower[1] == "virtualfolders" && lower[2] == "query":
		embyVirtualFolders(c, user)
	case len(lower) == 2 && lower[0] == "search" && lower[1] == "hints":
		embySearchHints(c, user)
	// 首页「收藏的艺术家 / 人物」分区查询，无对应数据时返回空结果
	case method == "GET" && len(lower) == 1 && lower[0] == "artists":
		c.JSON(200, gin.H{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0})
	case method == "GET" && len(lower) == 1 && lower[0] == "persons":
		c.JSON(200, gin.H{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0})
	case len(lower) == 2 && lower[0] == "artists":
		embyArtists(c, user, lower[1] == "albumartists")
	case len(lower) == 2 && lower[0] == "sessions" && lower[1] == "logout" && method == "POST":
		embyLogout(c, user)
	// 媒体库页（电影/剧集/音乐）筛选栏依赖的分面接口，缺失返回 404 会让整页报错
	case method == "GET" && len(lower) == 2 && lower[0] == "items" && (lower[1] == "filters" || lower[1] == "filters2"):
		embyFiltersEndpoint(c, user)
	case method == "GET" && len(lower) == 1 && lower[0] == "genres":
		embyGenresEndpoint(c, user)
	case method == "GET" && len(lower) == 1 && embyEmptyListRoot[lower[0]]:
		c.JSON(200, gin.H{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0})
	// 用户态条目
	case len(lower) >= 3 && lower[0] == "users":
		embyUserScoped(c, user, segs, lower, method)
	// 全局条目
	case len(lower) >= 1 && lower[0] == "items":
		embyItemsScoped(c, user, segs, lower, method)
	// 播放流
	case len(lower) >= 4 && (lower[0] == "videos" || lower[0] == "audio") &&
		(lower[2] == "subtitles" || (len(lower) >= 5 && lower[3] == "subtitles")):
		// 外挂字幕直链：/Videos/{id}/{mediaSourceId}/Subtitles/{index}/Stream.{ext}
		embySubtitleStream(c, user, segs[1])
	case method == http.MethodGet && len(lower) == 3 && (lower[0] == "videos" || lower[0] == "audio") &&
		(lower[2] == "stream" || strings.HasPrefix(lower[2], "stream.") || lower[2] == "universal" ||
			lower[2] == "main.m3u8" || lower[2] == "master.m3u8"):
		embyStream(c, user, segs[1], lower[0] == "audio")
	case len(lower) == 3 && lower[0] == "audio" && lower[2] == "lyrics":
		embyLyrics(c, user, segs[1])
	// 剧集：/Shows/NextUp 只有两段，/Shows/{id}/Seasons 为三段
	case len(lower) >= 2 && lower[0] == "shows":
		embyShows(c, user, segs, lower, method)
	default:
		embyNotFound(c)
	}
}

func embyUnauthorized(c *gin.Context) {
	// 记录客户端实际请求，便于排查"连接后被判未认证"的兼容问题。
	// 只能记 Path 不能记 RequestURI：query 里可能带 Pw/Password/api_key，
	// 而 X-Emby-Authorization 里是可直接使用的设备令牌，都不能落到日志里。
	utils.Log.Warnf("emby unauthorized: %s %s client=%q ua=%q hasToken=%v",
		c.Request.Method, c.Request.URL.Path, c.ClientIP(),
		c.GetHeader("User-Agent"), embyRequestToken(c) != "")
	embyError(c, http.StatusUnauthorized, "Unauthorized", "Unauthorized")
}

func embyNotFound(c *gin.Context) {
	embyError(c, http.StatusNotFound, "NotFound", "Not Found")
}

func embyError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{
		"Error":          message,
		"ResponseStatus": gin.H{"ErrorCode": code, "Message": message},
	})
}

// embyEmptyListRoot 本服务无对应数据、但客户端页面一定会请求的顶层集合接口
var embyEmptyListRoot = map[string]bool{
	"musicgenres": true, "studios": true, "tags": true,
	"officialratings": true, "years": true, "collections": true,
	"playlists": true, "trailers": true, "channels": true, "livetv": true,
}

// embyAuxItem 处理详情页附带请求（相似、预告片、特辑、片头等）。
// 这类接口缺失时客户端详情页和列表页都会弹"error processing the request"。
// 返回 true 表示已响应。
func embyAuxItem(c *gin.Context, name string) bool {
	switch name {
	case "similar", "suggestions", "instantmix", "intros":
		c.JSON(200, gin.H{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0})
	case "localtrailers", "specialfeatures", "additionalparts", "remoteimages", "thememedia":
		c.JSON(200, []any{})
	case "criticreviews":
		c.JSON(200, gin.H{"Items": []any{}, "TotalRecordCount": 0})
	default:
		return false
	}
	return true
}

var embyWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// embyWebSocket 提供最小可用的 Emby WebSocket 通道。
// 客户端用它做会话/实时通知，缺失时会持续重连并产生大量 404。
func embyWebSocket(c *gin.Context) {
	conn, err := embyWSUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(4096)
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"MessageType":"KeepAlive"}`)); err != nil {
					return
				}
			case <-stop:
				return
			}
		}
	}()
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

// ==================== 系统 / 用户 ====================

func embyPublicSystemInfo(c *gin.Context) {
	api := common.GetApiUrl(c.Request.Context())
	c.JSON(200, gin.H{
		"ServerName":             setting.GetStr(conf.SiteTitle, "OpenList"),
		"Version":                embyVersion(),
		"Id":                     embyServerID(),
		"OperatingSystem":        "Linux",
		"LocalAddress":           api,
		"WebPath":                "",
		"StartupWizardCompleted": true,
	})
}

func embySystemInfo(c *gin.Context) {
	api := common.GetApiUrl(c.Request.Context())
	c.JSON(200, gin.H{
		"ServerName":                 setting.GetStr(conf.SiteTitle, "OpenList"),
		"Version":                    embyVersion(),
		"Id":                         embyServerID(),
		"OperatingSystem":            "Linux",
		"OperatingSystemDisplayName": "Linux",
		"LocalAddress":               api,
		"WebPath":                    "",
		"StartupWizardCompleted":     true,
		"HasPendingRestart":          false,
		"IsShuttingDown":             false,
		"SupportsLibraryMonitor":     false,
		"CanSelfRestart":             false,
		"CanLaunchWebBrowser":        false,
		"SupportsHttps":              false,
		"HasUpdateAvailable":         false,
		"EncoderLocation":            "System",
		"SystemArchitecture":         "X64",
		"SystemUpdateLevel":          "Release",
		// 不返回真实监听端口：这个端点匿名可访问，客户端本来就是从已知端口连进来的，
		// 回了真实端口只是白给一份端口探测信息。
		"HttpServerPortNumber": 0,
		"HttpsPortNumber":      0,
		"ProgramDataPath":      "",
		"ItemsByNamePath":      "",
		"CachePath":            "",
		"LogPath":              "",
		"InternalMetadataPath": "",
		"TranscodingTempPath":  "",
	})
}

// embyIsLocalRequest 判断请求是否来自本机 / 内网，用于 /System/Endpoint。
func embyIsLocalRequest(c *gin.Context) bool {
	ip := net.ParseIP(c.ClientIP())
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// embyReadAuthBody 读取登录凭据，兼容 JSON / 表单 / query 三种提交方式
func embyReadAuthBody(c *gin.Context) (username, pw string) {
	if strings.Contains(strings.ToLower(c.ContentType()), "json") {
		var req struct {
			Username string `json:"Username"`
			Pw       string `json:"Pw"`
			Password string `json:"Password"`
		}
		_ = c.ShouldBindJSON(&req)
		username, pw = req.Username, req.Pw
		if pw == "" {
			pw = req.Password
		}
	} else {
		_ = c.Request.ParseForm()
		username = c.PostForm("Username")
		pw = c.PostForm("Pw")
		if pw == "" {
			pw = c.PostForm("Password")
		}
	}
	if username == "" {
		username = c.Query("Username")
	}
	if pw == "" {
		pw = c.Query("Pw")
	}
	if pw == "" {
		pw = c.Query("Password")
	}
	return strings.TrimSpace(username), strings.TrimSpace(pw)
}

// embyAuthenticateByName 标准登录接口 POST /Users/AuthenticateByName
func embyAuthenticateByName(c *gin.Context) {
	username, pw := embyReadAuthBody(c)
	// 除 IP 外还要检查用户名维度：IP 可被 X-Forwarded-For 伪造
	if mediaAuthLockedFor(c, username) {
		c.JSON(429, gin.H{"Error": model.TooManyAttempts})
		return
	}
	if username == "" || pw == "" {
		embyUnauthorized(c)
		return
	}
	user, err := op.GetUserByName(username)
	if err != nil {
		embyRespondAuthLookupError(c, err, username)
		return
	}
	if user.Disabled || user.IsGuest() || embyAdminLoginDisabled(user) {
		mediaAuthFailedFor(c, username)
		embyUnauthorized(c)
		return
	}
	embyCompleteAuth(c, user, pw)
}

// embyAuthenticateByID 旧版登录接口 POST /Users/{userId}/Authenticate
func embyAuthenticateByID(c *gin.Context, idStr string) {
	if mediaAuthLocked(c) {
		c.JSON(429, gin.H{"Error": model.TooManyAttempts})
		return
	}
	id, err := embyResolveUserID(idStr)
	if err != nil {
		embyRespondAuthLookupError(c, err, "")
		return
	}
	user, err := op.GetUserById(id)
	if err != nil {
		embyRespondAuthLookupError(c, err, "")
		return
	}
	if user.Disabled || user.IsGuest() || embyAdminLoginDisabled(user) {
		mediaAuthFailed(c)
		embyUnauthorized(c)
		return
	}
	// 按 id 登录同样要受用户名维度的锁定约束，否则可以换 id 绕过按用户名的计数
	if mediaAuthLockedFor(c, user.Username) {
		c.JSON(429, gin.H{"Error": model.TooManyAttempts})
		return
	}
	_, pw := embyReadAuthBody(c)
	if pw == "" {
		embyUnauthorized(c)
		return
	}
	embyCompleteAuth(c, user, pw)
}

// embyCompleteAuth 校验密码并签发设备令牌。
// 密码位置既接受 OpenList 登录密码（无 2FA 时），也接受属于该用户的应用密钥。
func embyCompleteAuth(c *gin.Context, user *model.User, pw string) {
	keyUser, _, keyErr := LookUpAppKeyUser(pw)
	// Infra/DB failures must not fall through to password checks (which would
	// inflate lockout). Credential misses from LookUpAppKeyUser still may.
	if keyErr != nil && common.ClassifyAuthError(keyErr).Code >= 500 {
		embyRespondAuthLookupError(c, keyErr, "")
		return
	}
	keyOK := keyErr == nil
	switch {
	case keyOK && keyUser.ID == user.ID:
		// 应用密钥认证通过，2FA 账号也允许（密钥本身即第二因素）
	case keyOK:
		mediaAuthFailedFor(c, user.Username)
		embyUnauthorized(c)
		return
	case user.OtpSecret != "":
		// 2FA 账号不允许用登录密码通过 Emby 认证
		mediaAuthFailedFor(c, user.Username)
		c.JSON(403, gin.H{"Error": "Accounts with two-factor authentication must use an app key"})
		return
	case user.ValidateRawPassword(pw) != nil:
		mediaAuthFailedFor(c, user.Username)
		embyUnauthorized(c)
		return
	}
	mediaAuthSucceededFor(c, user.Username)
	authHeader := embyAuthInfo(c)
	token, err := media.NewDeviceToken()
	if err != nil {
		c.JSON(500, gin.H{"Error": err.Error()})
		return
	}
	dev := &model.EmbyDevice{
		UserID:     user.ID,
		DeviceID:   authHeader["deviceid"],
		DeviceName: authHeader["device"],
		Client:     authHeader["client"],
		Version:    authHeader["version"],
		TokenHash:  media.HashToken(token),
		LastSeenAt: time.Now(),
	}
	if err := db.CreateEmbyDevice(dev); err != nil {
		embyError(c, http.StatusInternalServerError, "AuthenticationUnavailable", "Unable to create session")
		return
	}
	// AuthenticationResult 必须含 SessionInfo：真实 Emby 固定返回
	// {User, SessionInfo, AccessToken, ServerId}，缺失时严格解析的
	// 客户端（如网易爆米花 Filmly）会把 200 登录当作连接错误反复重试。
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")
	sessionID := dev.DeviceID
	if sessionID == "" {
		sessionID = embyUserGUID(user.ID)
	}
	c.JSON(200, gin.H{
		"User": embyUserDtoOf(user),
		"SessionInfo": gin.H{
			"PlayState": gin.H{
				"CanSeek":       false,
				"IsPaused":      false,
				"IsMuted":       false,
				"RepeatMode":    "RepeatNone",
				"ShuffleMode":   "Sorted",
				"PlaybackOrder": "Default",
			},
			"AdditionalUsers": []any{},
			"Capabilities": gin.H{
				"PlayableMediaTypes":           []string{"Video", "Audio"},
				"SupportedCommands":            []string{},
				"SupportsMediaControl":         false,
				"SupportsPersistentIdentifier": true,
				"SupportsSync":                 false,
			},
			"RemoteEndPoint":           c.ClientIP(),
			"PlayableMediaTypes":       []string{"Video", "Audio"},
			"Id":                       sessionID,
			"UserId":                   embyUserGUID(user.ID),
			"UserName":                 user.Username,
			"Client":                   dev.Client,
			"LastActivityDate":         now,
			"LastPlaybackCheckIn":      now,
			"DeviceName":               dev.DeviceName,
			"DeviceId":                 dev.DeviceID,
			"ApplicationVersion":       dev.Version,
			"IsActive":                 true,
			"SupportsRemoteControl":    false,
			"NowPlayingItem":           nil,
			"ServerId":                 embyServerID(),
			"UserPrimaryImageTag":      "",
			"HasCustomDeviceName":      dev.DeviceName != "",
			"SupportedCommands":        []string{},
			"TranscodingInfo":          nil,
			"NowViewingItem":           nil,
			"DeviceType":               "",
			"NowPlayingQueue":          []any{},
			"NowPlayingQueueFullItems": []any{},
		},
		"AccessToken": token,
		"ServerId":    embyServerID(),
	})
}

// embyPublicUsers 匿名可访问的用户选择列表。
//
// 必须返回完整的 UserDto（含 Policy / Configuration）：Emby 客户端的
// /Users/Public 结果会直接被当作 UserDto 使用，缺对象字段时严格类型的客户端
// （Flutter/Dart 的 `user['Policy'] as Map`）会抛 null 异常并中断渲染（issue #3301）。
// 之前这里只给 5 个标量字段，而登录接口给的是完整结构，两边不一致。
func embyPublicUsers(c *gin.Context) {
	out := make([]*embyUserDto, 0)
	if embyHidePublicUsers() {
		c.JSON(200, out)
		return
	}
	users, _, err := op.GetUsers(1, -1)
	if err == nil {
		for i := range users {
			if users[i].IsAdmin() || users[i].IsGuest() || users[i].Disabled {
				continue
			}
			out = append(out, embyUserDtoOf(&users[i]))
		}
	}
	c.JSON(200, out)
}

func embyListUsers(c *gin.Context, current *model.User) {
	out, err := embyVisibleUsers(current)
	if err != nil {
		c.JSON(500, gin.H{"Error": err.Error()})
		return
	}
	c.JSON(200, out)
}

func embyVisibleUsers(current *model.User) ([]*embyUserDto, error) {
	users, _, err := op.GetUsers(1, -1)
	if err != nil {
		return nil, err
	}
	out := make([]*embyUserDto, 0, len(users))
	for i := range users {
		if users[i].IsGuest() {
			continue
		}
		if !current.IsAdmin() && users[i].ID != current.ID {
			continue
		}
		out = append(out, embyUserDtoOf(&users[i]))
	}
	return out, nil
}

func embyQueryUsers(c *gin.Context, current *model.User) {
	out, err := embyVisibleUsers(current)
	if err != nil {
		c.JSON(500, gin.H{"Error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"Items": out, "TotalRecordCount": len(out), "StartIndex": 0})
}

func embyGetUser(c *gin.Context, idStr string, current *model.User) {
	// Jellyfin/部分 Emby 客户端使用 /Users/Me 获取当前用户
	if strings.EqualFold(idStr, "me") {
		c.JSON(200, embyUserDtoOf(current))
		return
	}
	id, err := embyResolveUserID(idStr)
	if err != nil {
		if common.ClassifyAuthError(err).Code >= 500 {
			embyRespondAuthLookupError(c, err, "")
			return
		}
		embyNotFound(c)
		return
	}
	if !current.IsAdmin() && id != current.ID {
		embyNotFound(c)
		return
	}
	user, err := op.GetUserById(id)
	if err != nil {
		if common.ClassifyAuthError(err).Code >= 500 {
			embyRespondAuthLookupError(c, err, "")
			return
		}
		embyNotFound(c)
		return
	}
	c.JSON(200, embyUserDtoOf(user))
}

func embyLogout(c *gin.Context, user *model.User) {
	token := embyRequestToken(c)
	if token != "" {
		if dev, err := db.GetEmbyDeviceByTokenHash(media.HashToken(token)); err == nil {
			_ = db.DeleteEmbyDevice(user.ID, dev.DeviceID)
		}
	}
	c.Status(204)
}

// ==================== 媒体库刷新 ====================

var (
	embyRefreshMu    sync.Mutex
	embyRefreshTimer *time.Timer
)

func scheduleLibraryRefresh() {
	embyRefreshMu.Lock()
	defer embyRefreshMu.Unlock()
	if embyRefreshTimer != nil {
		embyRefreshTimer.Stop()
	}
	embyRefreshTimer = time.AfterFunc(10*time.Second, func() {
		for _, mt := range MediaTypeEnabledList() {
			cfg, err := db.GetMediaConfig(mt)
			if err != nil || cfg == nil {
				continue
			}
			media.ScanMedia(cfg)
		}
	})
}

func embyLibraryRefresh(c *gin.Context, current *model.User) {
	if !current.IsAdmin() {
		c.Status(403)
		return
	}
	scheduleLibraryRefresh()
	c.Status(204)
}
