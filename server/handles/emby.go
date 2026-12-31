package handles

import (
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"net/url"
	stdpath "path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

// ==================== 数据结构（Emby 使用 PascalCase 字段名） ====================

type embyNameID struct {
	Name string
	// Id 在官方 DTO 中是 Guid?，空字符串必须省略
	Id string `json:",omitempty"`
}

type embyUserData struct {
	PlaybackPositionTicks int64
	PlayCount             int
	IsFavorite            bool
	Played                bool
	UnplayedItemCount     int
	PlayedPercentage      float64
	Rating                float64 `json:",omitempty"`
	Likes                 bool
	// LastPlayedDate 是 DateTime?，空字符串必须省略
	LastPlayedDate string `json:",omitempty"`
}

// embyMediaSource 对应官方 MediaSourceInfo。
// 客户端按 SupportsDirectPlay -> SupportsDirectStream -> TranscodingUrl 的顺序判定播放方式，
// 同时读取 MediaStreams（视频/音频轨）和 RequiresOpening 等字段，缺失会被判定为"不可播放"。
type embyMediaSource struct {
	Protocol                   string
	Id                         string
	Path                       string `json:",omitempty"`
	Type                       string
	Container                  string `json:",omitempty"`
	Name                       string `json:",omitempty"`
	Size                       int64
	IsRemote                   bool
	ETag                       string `json:",omitempty"`
	RunTimeTicks               int64
	ReadAtNativeFramerate      bool
	IgnoreDts                  bool
	IgnoreIndex                bool
	GenPtsInput                bool
	SupportsTranscoding        bool
	SupportsDirectStream       bool
	SupportsDirectPlay         bool
	IsInfiniteStream           bool
	RequiresOpening            bool
	RequiresClosing            bool
	RequiresLooping            bool
	SupportsProbing            bool
	VideoType                  string `json:",omitempty"`
	MediaStreams               []embyMediaStream
	MediaAttachments           []any
	Formats                    []string
	Bitrate                    int
	RequiredHttpHeaders        map[string]string
	DirectStreamUrl            string `json:",omitempty"`
	AddApiKeyToDirectStreamUrl bool
	// DefaultAudioStreamIndex 指向文件自带的默认音轨（无 default 标记时
	// 为第一条音轨）。必须显式下发：缺失时部分客户端会按自身界面语言
	// 偏好选轨（如强行选 chi 配音轨），而不是文件默认轨。
	DefaultAudioStreamIndex *int `json:",omitempty"`
	// DefaultSubtitleStreamIndex 指向歌词字幕轨：客户端歌词面板只认
	// Type=="Subtitle" 且 Index 等于该值的流，缺失就不请求歌词
	DefaultSubtitleStreamIndex *int   `json:",omitempty"`
	ItemId                     string `json:",omitempty"`
	TranscodingUrl             string `json:",omitempty"`
	TranscodingContainer       string `json:",omitempty"`
	TranscodingSubProtocol     string `json:",omitempty"`
}

// embyMediaStream 对应官方 MediaStream，只填写客户端判定播放所需的最小字段。
type embyMediaStream struct {
	Codec                  string `json:",omitempty"`
	Type                   string
	Index                  int
	IsDefault              bool
	IsForced               bool
	IsExternal             bool
	IsInterlaced           bool
	IsTextSubtitleStream   bool
	SupportsExternalStream bool
	Channels               int    `json:",omitempty"`
	SampleRate             int    `json:",omitempty"`
	BitRate                int    `json:",omitempty"`
	Width                  int    `json:",omitempty"`
	Height                 int    `json:",omitempty"`
	DisplayTitle           string `json:",omitempty"`
	Title                  string `json:",omitempty"`
	Path                   string `json:",omitempty"`
	Language               string `json:",omitempty"`
	DeliveryMethod         string `json:",omitempty"`
	DeliveryUrl            string `json:",omitempty"`
}

// embyItem 字段名与类型严格对应 Emby/Jellyfin 的 BaseItemDto：
// Id/ParentId/SeriesId/SeasonId/AlbumId 是 Guid，DateCreated/PremiereDate/EndDate 是 DateTime?。
// 空值必须省略（omitempty），否则客户端会把 "" 当作 Guid/DateTime 解析并抛异常。
type embyItem struct {
	Name                string  `json:",omitempty"`
	ServerId            string  `json:",omitempty"`
	Id                  string  `json:",omitempty"`
	DateCreated         string  `json:",omitempty"`
	Container           string  `json:",omitempty"`
	SortName            string  `json:",omitempty"`
	PremiereDate        string  `json:",omitempty"`
	Overview            string  `json:",omitempty"`
	ProductionYear      int     `json:",omitempty"`
	CommunityRating     float32 `json:",omitempty"`
	OfficialRating      string  `json:",omitempty"`
	RunTimeTicks        int64   `json:",omitempty"`
	IndexNumber         int     `json:",omitempty"`
	ParentIndexNumber   int     `json:",omitempty"`
	Type                string  `json:",omitempty"`
	MediaType           string  `json:",omitempty"`
	IsFolder            bool
	ParentId            string `json:",omitempty"`
	SeriesId            string `json:",omitempty"`
	SeriesName          string `json:",omitempty"`
	SeasonId            string `json:",omitempty"`
	SeasonName          string `json:",omitempty"`
	Album               string `json:",omitempty"`
	AlbumId             string `json:",omitempty"`
	AlbumArtist         string `json:",omitempty"`
	AlbumArtists        []embyNameID
	Artists             []string
	ArtistItems         []embyNameID
	Genres              []string
	GenreItems          []embyNameID
	Studios             []embyNameID
	People              []any
	MediaStreams        []embyMediaStream
	Taglines            []string
	ProductionLocations []string
	Keywords            []string
	RemoteTrailers      []any
	ExternalUrls        []any
	LockedFields        []string
	Path                string `json:",omitempty"`
	ImageTags           map[string]string
	BackdropImageTags   []string
	ProviderIds         map[string]string
	UserData            *embyUserData
	MediaSources        []embyMediaSource
	ChildCount          int    `json:",omitempty"`
	LocationType        string `json:",omitempty"`
	CollectionType      string `json:",omitempty"`
	ViewType            string `json:",omitempty"`
	// Subviews 是电影库页面的必需字段：客户端 videos.js 直接读取
	// item.Subviews 并调用 .includes()，缺失会抛 undefined.includes 导致整页报错
	Subviews                     []string
	EndDate                      string  `json:",omitempty"`
	Status                       string  `json:",omitempty"`
	PlayAccess                   string  `json:",omitempty"`
	Video3DFormat                string  `json:",omitempty"`
	PreferredMetadataLanguage    string  `json:",omitempty"`
	PreferredMetadataCountryCode string  `json:",omitempty"`
	CleanName                    string  `json:",omitempty"`
	PresentationUniqueKey        string  `json:",omitempty"`
	ShortOverview                string  `json:",omitempty"`
	HomePageUrl                  string  `json:",omitempty"`
	SeriesPrimaryImageTag        string  `json:",omitempty"`
	PrimaryImageTag              string  `json:",omitempty"`
	ParentThumbItemId            string  `json:",omitempty"`
	ParentThumbImageTag          string  `json:",omitempty"`
	ParentPrimaryImageItemId     string  `json:",omitempty"`
	ParentPrimaryImageTag        string  `json:",omitempty"`
	AlbumPrimaryImageTag         string  `json:",omitempty"`
	ParentBackdropItemId         string  `json:",omitempty"`
	AirTime                      string  `json:",omitempty"`
	PrimaryImageAspectRatio      float64 `json:",omitempty"`
	CriticRating                 float64 `json:",omitempty"`
	MediaSourceCount             int     `json:",omitempty"`
	LocalTrailerCount            int     `json:",omitempty"`
	RecursiveItemCount           int     `json:",omitempty"`
	SpecialFeatureCount          int     `json:",omitempty"`
	PartCount                    int     `json:",omitempty"`
	IsHD                         bool
	CanDelete                    bool
	CanDownload                  bool
	SupportsSync                 bool
	IsPlaceHolder                bool
	LockData                     bool
	ImageBlurHashes              map[string]any
	TagItems                     []embyNameID
	AirDays                      []string
	ParentBackdropImageTags      []string
	OriginalTitle                string `json:",omitempty"`
	ForcedSortName               string `json:",omitempty"`
	Etag                         string `json:",omitempty"`
	DateLastMediaAdded           string `json:",omitempty"`
	CustomRating                 string `json:",omitempty"`
	ChannelId                    string `json:",omitempty"`
	ChannelName                  string `json:",omitempty"`
	FileName                     string `json:",omitempty"`
	Number                       string `json:",omitempty"`
	SeriesStudio                 string `json:",omitempty"`
	AspectRatio                  string `json:",omitempty"`
	DisplayPreferencesId         string `json:",omitempty"`
	ParentLogoItemId             string `json:",omitempty"`
	ParentLogoImageTag           string `json:",omitempty"`
	IsoType                      string `json:",omitempty"`
	Software                     string `json:",omitempty"`
	CameraMake                   string `json:",omitempty"`
	CameraModel                  string `json:",omitempty"`
	Size                         int64  `json:",omitempty"`
	Bitrate                      int    `json:",omitempty"`
	IndexNumberEnd               int    `json:",omitempty"`
	DisplayOrder                 string `json:",omitempty"`
	Width                        int    `json:",omitempty"`
	Height                       int    `json:",omitempty"`
	Chapters                     []any
	Tags                         []string
}

// MarshalJSON 把 nil 切片/映射输出为空数组/空对象。
// Emby 客户端会对部分字段直接调用 .includes()，
// JSON 里出现 null 或字段缺失都会让客户端抛异常。
func (e embyItem) MarshalJSON() ([]byte, error) {
	type alias embyItem
	a := alias(e)
	if a.AlbumArtists == nil {
		a.AlbumArtists = []embyNameID{}
	}
	if a.Artists == nil {
		a.Artists = []string{}
	}
	if a.ArtistItems == nil {
		a.ArtistItems = []embyNameID{}
	}
	if a.Genres == nil {
		a.Genres = []string{}
	}
	if a.GenreItems == nil {
		a.GenreItems = []embyNameID{}
	}
	if a.Studios == nil {
		a.Studios = []embyNameID{}
	}
	if a.People == nil {
		a.People = []any{}
	}
	if a.MediaStreams == nil {
		a.MediaStreams = []embyMediaStream{}
	}
	if a.Taglines == nil {
		a.Taglines = []string{}
	}
	if a.ProductionLocations == nil {
		a.ProductionLocations = []string{}
	}
	if a.Keywords == nil {
		a.Keywords = []string{}
	}
	if a.RemoteTrailers == nil {
		a.RemoteTrailers = []any{}
	}
	if a.ExternalUrls == nil {
		a.ExternalUrls = []any{}
	}
	if a.LockedFields == nil {
		a.LockedFields = []string{}
	}
	if a.ImageTags == nil {
		a.ImageTags = map[string]string{}
	}
	// 没有封面时不输出 Primary：空 tag 会让 Theater 拼出 ?tag= 的无效图片请求，
	// openemby_tv 等客户端也只在 tag 非空时才请求图片
	if v, ok := a.ImageTags["Primary"]; ok && v == "" {
		delete(a.ImageTags, "Primary")
	}
	// 剧集/歌曲等子项没有自己的封面时，让客户端回退到父级封面，保证列表不出现空白图
	if a.ImageTags["Primary"] == "" && a.ParentPrimaryImageTag != "" {
		if a.ParentPrimaryImageItemId == "" {
			a.ParentPrimaryImageItemId = a.ParentId
		}
	}
	if a.BackdropImageTags == nil {
		a.BackdropImageTags = []string{}
	}
	if a.ProviderIds == nil {
		a.ProviderIds = map[string]string{}
	}
	if a.MediaSources == nil {
		a.MediaSources = []embyMediaSource{}
	}
	if a.ImageBlurHashes == nil {
		a.ImageBlurHashes = map[string]any{}
	}
	if a.TagItems == nil {
		a.TagItems = []embyNameID{}
	}
	if a.AirDays == nil {
		a.AirDays = []string{}
	}
	if a.ParentBackdropImageTags == nil {
		a.ParentBackdropImageTags = []string{}
	}
	if a.Chapters == nil {
		a.Chapters = []any{}
	}
	if a.Subviews == nil {
		a.Subviews = []string{}
	}
	if a.Tags == nil {
		a.Tags = []string{}
	}
	if a.UserData == nil {
		a.UserData = &embyUserData{}
	}
	// PlayAccess 为空会让客户端判定"播放受限"
	if a.PlayAccess == "" {
		a.PlayAccess = "Full"
	}
	if !a.IsFolder {
		a.CanDownload = true
	}
	// 客户端会直接展示 CleanName，并把它当作排序/查找键
	if a.CleanName == "" {
		a.CleanName = a.Name
	}
	if a.PresentationUniqueKey == "" {
		a.PresentationUniqueKey = a.Id
	}
	return json.Marshal(a)
}

type embyQueryResult struct {
	Items            []*embyItem
	TotalRecordCount int
	StartIndex       int
}

func (r embyQueryResult) MarshalJSON() ([]byte, error) {
	type alias embyQueryResult
	if r.Items == nil {
		r.Items = []*embyItem{}
	}
	return json.Marshal(alias(r))
}

type embyUserDto struct {
	Name                      string
	ServerId                  string
	ServerName                string
	Id                        string
	HasPassword               bool
	HasConfiguredPassword     bool
	HasConfiguredEasyPassword bool
	EnableAutoLogin           bool
	Configuration             map[string]any
	Policy                    map[string]any
	PrimaryImageTag           string `json:",omitempty"`
	PrimaryImageAspectRatio   float64
	// DateTime? 字段空值必须省略
	LastLoginDate    string `json:",omitempty"`
	LastActivityDate string `json:",omitempty"`
	IsAdministrator  bool
	IsDisabled       bool
}

type embyAuthResult struct {
	User        *model.User
	AccessToken string
	ServerId    string
}

// ==================== 基础工具 ====================

func embyServerID() string {
	seed := conf.Conf.SiteURL + conf.Conf.JwtSecret + strconv.Itoa(conf.Conf.Scheme.HttpPort)
	sum := sha1.Sum([]byte("openlist-emby:" + seed))
	// Emby 的 ServerId 是 32 位 hex GUID，客户端本地库会用 Guid 解析
	return hex.EncodeToString(sum[:16])
}

// embyCompatVersion 是返回给 Emby 客户端的兼容版本号。
// Emby 客户端会把该值与其要求的最低服务器版本比较，直接返回 OpenList 版本
// （如 v4.1.0 / dev）会被判定为"服务器需要升级"而拒绝连接。
// 客户端在 4.10.0.4 起改用服务端 HomeSections API；
// 低于该版本会走本地生成逻辑，其 section 缺少 ListOptions.fields 会直接报错。
const embyCompatVersion = "4.10.0.5"

func embyVersion() string {
	return embyCompatVersion
}

func embyTicks(seconds int) int64 {
	if seconds <= 0 {
		return 0
	}
	return int64(seconds) * 10_000_000
}

func embyTimeStr(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.0000000Z")
}

func embyExt(name string) string {
	ext := strings.TrimPrefix(strings.ToLower(stdpath.Ext(name)), ".")
	if ext == "" {
		return "mkv"
	}
	return ext
}

var embyAuthHeaderRe = regexp.MustCompile(`(?i)([A-Za-z]+)\s*=\s*"([^"]*)"`)

func embyParseAuthHeader(v string) map[string]string {
	out := map[string]string{}
	for _, m := range embyAuthHeaderRe.FindAllStringSubmatch(v, -1) {
		out[strings.ToLower(m[1])] = m[2]
	}
	return out
}

// embyAuthorizationValue 返回受支持的 Emby Authorization scheme 之后的内容。
// Emby 官方客户端使用 `Emby Client="...", Token="..."`，
// Jellyfin 及部分 Emby 客户端使用 `MediaBrowser Client="..."`，两者都需接受。
// 只接受这两种 scheme，避免把 Bearer 等其它认证头误当设备令牌解析。
func embyAuthorizationValue(v string) (string, bool) {
	v = strings.TrimSpace(v)
	for _, scheme := range []string{"Emby", "MediaBrowser"} {
		if len(v) <= len(scheme) || !strings.EqualFold(v[:len(scheme)], scheme) {
			continue
		}
		if v[len(scheme)] == ' ' || v[len(scheme)] == '\t' {
			return v[len(scheme):], true
		}
	}
	return "", false
}

// Parse quoted and bare token parameters and treat malformed token parameters
// as supplied credentials. Keep quoted device metadata intact.
var embyAuthParamRe = regexp.MustCompile(`(?i)(?:^|,)\s*([a-z]+)\s*=\s*(?:"([^"]*)"|([^,]*))`)

var embyTokenNames = []string{"api_key", "ApiKey", "X-Emby-Token", "X-MediaBrowser-Token"}
var embyTokenHeaders = embyTokenNames[2:]
var embyAuthHeaders = []string{"X-Emby-Authorization", "X-MediaBrowser-Authorization", "Authorization"}

// embyRequestCredential preserves query-before-header precedence. Conflicting
// values within the winning transport are rejected, including duplicate keys.
func embyRequestCredential(c *gin.Context) (token string, present bool) {
	var conflict bool
	add := func(value string) {
		value = strings.TrimSpace(value)
		if present && token != value {
			conflict = true
		}
		token, present = value, true
	}
	for _, field := range strings.Split(c.Request.URL.RawQuery, "&") {
		key, value, _ := strings.Cut(field, "=")
		key, err := url.QueryUnescape(key)
		if err != nil || !embyInList(embyTokenNames, key) {
			continue
		}
		value, err = url.QueryUnescape(value)
		if err != nil {
			conflict = true
		}
		add(value)
	}
	if !present {
		for _, header := range embyTokenHeaders {
			for _, value := range c.Request.Header.Values(header) {
				add(value)
			}
		}
	}
	if !present {
		for _, header := range embyAuthHeaders {
			for _, value := range c.Request.Header.Values(header) {
				if params, ok := embyAuthorizationValue(value); ok {
					value = params
				} else if header == "Authorization" {
					if strings.TrimSpace(value) != "" {
						add("")
					}
					continue
				}
				for _, m := range embyAuthParamRe.FindAllStringSubmatchIndex(value, -1) {
					if !strings.EqualFold(value[m[2]:m[3]], "token") {
						continue
					}
					if m[4] >= 0 {
						rest := strings.TrimSpace(value[m[1]:])
						if rest == "" || strings.HasPrefix(rest, ",") {
							add(value[m[4]:m[5]])
						} else {
							add("")
						}
					} else {
						add(value[m[6]:m[7]])
					}
				}
			}
		}
	}
	if conflict {
		return "", true
	}
	return token, present
}

func embyRequestToken(c *gin.Context) string {
	token, _ := embyRequestCredential(c)
	return token
}

// Keep CDN negotiation headers without forwarding Emby session credentials.
func embyStorageHeaders(c *gin.Context) http.Header {
	h := c.Request.Header.Clone()
	for _, name := range embyTokenHeaders {
		h.Del(name)
	}
	for _, name := range embyAuthHeaders {
		h.Del(name)
	}
	h.Del("Cookie")
	return h
}

// A failed credential may never fall back to an anonymous media response.
func embyAuthOptional(c *gin.Context) (*model.User, bool) {
	if _, present := embyRequestCredential(c); !present {
		return nil, true
	}
	user, ok := embyAuth(c)
	if !ok && !c.IsAborted() {
		embyUnauthorized(c)
	}
	return user, ok
}

// embyAuthInfo 返回客户端上报的设备信息。
// 官方 Emby 客户端把 Client / Device / DeviceId / Version 放在
// Authorization: Emby ... 里，Jellyfin 等则使用 X-Emby-Authorization，
// 因此后者缺失时回退到前者。
func embyAuthInfo(c *gin.Context) map[string]string {
	out := map[string]string{}
	for _, header := range embyAuthHeaders {
		v := c.GetHeader(header)
		if params, ok := embyAuthorizationValue(v); ok {
			v = params
		} else if header == "Authorization" {
			continue
		}
		if v != "" {
			out = embyParseAuthHeader(v)
			break
		}
	}
	// 部分客户端（如网易爆米花 Filmly）不用 Authorization 头，
	// 而是把设备信息放在独立的 X-Emby-* 头 / query 里，逐项补齐。
	for key, sources := range map[string][]string{
		"client":   {"X-Emby-Client"},
		"device":   {"X-Emby-Device-Name", "X-Emby-Device"},
		"deviceid": {"X-Emby-Device-Id", "X-Emby-DeviceId"},
		"version":  {"X-Emby-Client-Version", "X-Emby-Version"},
	} {
		if out[key] != "" {
			continue
		}
		for _, h := range sources {
			if v := c.GetHeader(h); v != "" {
				out[key] = v
				break
			}
			if v := c.Query(h); v != "" {
				out[key] = v
				break
			}
		}
	}
	return out
}

// embyAuth 解析请求身份，token 可以是设备会话令牌或媒体应用密钥
func embyAuth(c *gin.Context) (*model.User, bool) {
	token := embyRequestToken(c)
	if token == "" {
		return nil, false
	}
	if dev, err := db.GetEmbyDeviceByTokenHash(media.HashToken(token)); err == nil {
		db.TouchEmbyDevice(dev.ID)
		user, err := op.GetUserById(dev.UserID)
		if errs.IsDatabaseBusy(err) {
			embyDatabaseBusy(c)
			return nil, false
		}
		if err != nil || user.Disabled || embyAdminLoginDisabled(user) {
			return nil, false
		}
		return user, true
	} else if errs.IsDatabaseBusy(err) {
		embyDatabaseBusy(c)
		return nil, false
	}
	user, _, err := LookUpAppKeyUser(token)
	if errs.IsDatabaseBusy(err) {
		embyDatabaseBusy(c)
		return nil, false
	}
	if err != nil || embyAdminLoginDisabled(user) {
		return nil, false
	}
	return user, true
}

// embyHidePublicUsers 是否隐藏 /Users/Public 的用户列表
func embyHidePublicUsers() bool {
	return setting.GetBool(conf.MediaEmbyHidePublicUsers)
}

// embyDisableAdminLogin 是否禁止 admin 账号通过 Emby 认证
func embyDisableAdminLogin() bool {
	return setting.GetBool(conf.MediaEmbyDisableAdminLogin)
}

// embyAdminLoginDisabled 判断该用户是否因安全设置而不能通过 Emby 认证
func embyAdminLoginDisabled(user *model.User) bool {
	return user != nil && user.IsAdmin() && embyDisableAdminLogin()
}

func embyDatabaseBusy(c *gin.Context) {
	c.JSON(503, gin.H{"Error": model.DatabaseTemporarilyUnavailable})
	c.Abort()
}

// embyRespondAuthLookupError maps user-lookup failures the same way as
// ClassifyAuthError: only credential-class errors inflate media lockout.
func embyRespondAuthLookupError(c *gin.Context, err error, username string) {
	failure := common.ClassifyAuthError(err)
	if failure.CountAsAuthFailure {
		if username != "" {
			mediaAuthFailedFor(c, username)
		} else {
			mediaAuthFailed(c)
		}
	}
	switch {
	case failure.Code == 503:
		embyDatabaseBusy(c)
	case failure.Code >= 500:
		c.JSON(500, gin.H{"Error": failure.Message})
		c.Abort()
	default:
		embyUnauthorized(c)
	}
}

// embyUserGUID 返回给客户端的用户 ID（Emby 规范为 32 位 hex GUID）
func embyUserGUID(id uint) string {
	return embyGUID("user-" + strconv.FormatUint(uint64(id), 10))
}

// embyResolveUserID 兼容数字 ID 与 GUID 两种形式
func embyResolveUserID(idStr string) (uint, error) {
	if n, err := strconv.ParseUint(idStr, 10, 64); err == nil {
		return uint(n), nil
	}
	users, _, err := op.GetUsers(1, -1)
	if err != nil {
		return 0, err
	}
	for i := range users {
		if embyUserGUID(users[i].ID) == idStr {
			return users[i].ID, nil
		}
	}
	return 0, gorm.ErrRecordNotFound
}

// embyUserConfiguration Emby UserConfiguration 的默认值。
// 严格类型的客户端会直接读 Configuration 里的字段，缺键即 null，
// 所以这里按官方结构给全默认值，而不是空 map。
func embyUserConfiguration() map[string]any {
	return map[string]any{
		"AudioLanguagePreference":    "",
		"PlayDefaultAudioTrack":      true,
		"SubtitleLanguagePreference": "",
		"DisplayMissingEpisodes":     false,
		"GroupedFolders":             []string{},
		"SubtitleMode":               "Default",
		"DisplayCollectionsView":     false,
		"EnableLocalPassword":        false,
		"OrderedViews":               []string{},
		"LatestItemsExcludes":        []string{},
		"MyMediaExcludes":            []string{},
		"HidePlayedInLatest":         true,
		"RememberAudioSelections":    true,
		"RememberSubtitleSelections": true,
		"EnableNextEpisodeAutoPlay":  true,
	}
}

func embyUserDtoOf(u *model.User) *embyUserDto {
	// Emby 客户端的 PlayAccessValidation 会直接读取 Policy.EnableMediaPlayback，
	// 缺失即判定为禁止播放，并弹出 "Playback of this content is currently restricted"。
	// 这里按 Emby 的 UserPolicy 结构给全默认值，避免任何字段被读成 undefined。
	policy := map[string]any{
		"IsAdministrator":                 u.IsAdmin(),
		"IsDisabled":                      u.Disabled,
		"IsHidden":                        false,
		"EnableMediaPlayback":             true,
		"EnableAudioPlaybackTranscoding":  true,
		"EnableVideoPlaybackTranscoding":  true,
		"EnablePlaybackRemuxing":          true,
		"EnableContentDownloading":        true,
		"EnableSyncTranscoding":           true,
		"EnableSubtitleDownloading":       true,
		"EnableSubtitleManagement":        true,
		"EnableRemoteControlOfOtherUsers": false,
		"EnableSharedDeviceControl":       true,
		"EnableRemoteAccess":              true,
		"EnableLiveTvManagement":          false,
		"EnableLiveTvAccess":              false,
		"EnableAllChannels":               true,
		"EnableAllFolders":                true,
		"EnableAllDevices":                true,
		"ForceRemoteSourceTranscoding":    false,
		"EnabledFolders":                  []string{},
		"EnabledChannels":                 []string{},
		"EnabledDevices":                  []string{},
		"BlockedChannels":                 []string{},
		"BlockedMediaFolders":             []string{},
		"BlockedTags":                     []string{},
		"AllowedTags":                     []string{},
		"MaxParentalRating":               nil,
		"AuthenticationProviderId":        "Default",
		"PasswordResetProviderId":         "Default",
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")
	return &embyUserDto{
		Name:                      u.Username,
		ServerId:                  embyServerID(),
		ServerName:                "OpenList",
		Id:                        embyUserGUID(u.ID),
		HasPassword:               u.PwdHash != "",
		HasConfiguredPassword:     u.PwdHash != "",
		HasConfiguredEasyPassword: false,
		EnableAutoLogin:           false,
		Configuration:             embyUserConfiguration(),
		Policy:                    policy,
		LastLoginDate:             now,
		LastActivityDate:          now,
		IsAdministrator:           u.IsAdmin(),
		IsDisabled:                u.Disabled,
	}
}

// ==================== 内部工具 ====================

func embyPaging(c *gin.Context) (start, limit int) {
	start, _ = strconv.Atoi(c.DefaultQuery("StartIndex", "0"))
	limit, _ = strconv.Atoi(c.DefaultQuery("Limit", "100"))
	if start < 0 {
		start = 0
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	return
}

func embyBoolQuery(c *gin.Context, key string) bool {
	v := strings.ToLower(c.Query(key))
	return v == "true" || v == "1"
}

func embyIntQuery(c *gin.Context, key string) int {
	v, _ := strconv.Atoi(c.Query(key))
	return v
}

func embyHash(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// embyGUID 把内部可读 ID 映射为 32 位 hex GUID。
// embyGUID 用于用户 ID（Emby 规范为 32 位 hex GUID）。
// 注意：条目的 Item Id 不能用 GUID，见 embyNumericID。
func embyGUID(s string) string {
	sum := md5.Sum([]byte("openlist-emby-id:" + s))
	return hex.EncodeToString(sum[:])
}

// embyNumericID 生成稳定的十进制数字 ID，供条目（影片/剧集/专辑等）使用。
// Emby 真实服务器的 Item Id 就是数字字符串；Emby Theater 的原生
// LocalItemRepository 会把它当 long 解析（System.Number.ThrowFormatException），
// 传 GUID 或 mv-1 这类可读 ID 都会让客户端播放/取图直接抛异常。
func embyNumericID(s string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte("openlist-emby-item:" + s))
	// 取 47 位：既在 .NET long / JS 安全整数范围内，又足够大避免与真实 ID 混淆
	return strconv.FormatUint(h.Sum64()&0x7FFFFFFFFFFF, 10)
}

func embyImageTag(item *model.MediaItem) string {
	if strings.TrimSpace(item.Cover) == "" {
		return ""
	}
	return embyHash(item.Cover + item.UpdatedAt.UTC().String())
}

// embyBackdropTag 返回背景图 tag：优先 Backdrop，未刮削到背景图时回退封面，
// 保证客户端在重新刮削前也能拿到 BackdropImageTags。
func embyBackdropTag(item *model.MediaItem) string {
	src := strings.TrimSpace(item.Backdrop)
	if src == "" {
		src = strings.TrimSpace(item.Cover)
	}
	if src == "" {
		return ""
	}
	return embyHash(src + item.UpdatedAt.UTC().String())
}

// setEmbyItemImageTags 统一设置条目图片 tag：有封面时设置 Primary，有背景图
// （或封面回退）时设置 BackdropImageTags。
func setEmbyItemImageTags(e *embyItem, item *model.MediaItem) {
	if tag := embyImageTag(item); tag != "" {
		e.ImageTags["Primary"] = tag
	}
	if tag := embyBackdropTag(item); tag != "" {
		e.BackdropImageTags = []string{tag}
	}
}
