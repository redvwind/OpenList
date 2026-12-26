package handles

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// /Users/Public 与登录接口必须返回同一种 UserDto 结构：
// 严格类型的 Emby 客户端会把 Policy / Configuration 直接强转成 Map，
// 缺字段就会抛 null 异常并中断渲染（issue #3301）。
func TestEmbyUserDtoHasPolicyAndConfiguration(t *testing.T) {
	u := &model.User{Username: "alice", PwdHash: "x"}
	dto := embyUserDtoOf(u)

	if dto.Policy == nil {
		t.Fatal("Policy 不能为空：客户端会读 EnableMediaPlayback")
	}
	if dto.Policy["EnableMediaPlayback"] != true {
		t.Fatalf("EnableMediaPlayback = %v, want true", dto.Policy["EnableMediaPlayback"])
	}
	if dto.Configuration == nil {
		t.Fatal("Configuration 不能为空：客户端会直接读字段")
	}
	if dto.Configuration["PlayDefaultAudioTrack"] != true {
		t.Fatalf("Configuration 缺少默认值: %+v", dto.Configuration)
	}
	// 不设音频语言偏好：默认音轨由文件 default 决定，不强行选 chi 等语言
	if dto.Configuration["AudioLanguagePreference"] != "" {
		t.Fatalf("AudioLanguagePreference = %v, want empty", dto.Configuration["AudioLanguagePreference"])
	}
	if dto.Id == "" || dto.ServerId == "" {
		t.Fatal("Id / ServerId 不能为空")
	}
	if !dto.HasPassword {
		t.Fatal("HasPassword 应反映 PwdHash 是否为空")
	}
}

func setupEmbySecurityTest(t *testing.T) (*model.User, *model.User) {
	t.Helper()
	database, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	oldConf := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	db.Init(database)
	op.Cache.ClearAll()

	admin := &model.User{Username: "admin", Role: model.ADMIN}
	admin.SetPassword("adminpass")
	if err := db.CreateUser(admin); err != nil {
		t.Fatal(err)
	}
	user := &model.User{Username: "alice", Role: model.GENERAL}
	user.SetPassword("userpass")
	if err := db.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conf.Conf = oldConf
		op.Cache.ClearAll()
	})
	return admin, user
}

func setEmbySecuritySetting(key, value string) {
	op.Cache.SetSetting(key, &model.SettingItem{Key: key, Value: value})
}

func newEmbyTestContext(method, target, body, remoteAddr string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remoteAddr
	c.Request = req
	return c, w
}

func TestEmbyPublicUsersHideSetting(t *testing.T) {
	setupEmbySecurityTest(t)

	setEmbySecuritySetting(conf.MediaEmbyHidePublicUsers, "false")
	c, w := newEmbyTestContext(http.MethodGet, "/Users/Public", "", "192.0.2.10:1234")
	embyPublicUsers(c)
	if w.Code != 200 {
		t.Fatalf("hide=false status = %d, want 200", w.Code)
	}
	var users []*embyUserDto
	if err := json.Unmarshal(w.Body.Bytes(), &users); err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Name != "alice" {
		t.Fatalf("unexpected public list: %s", w.Body.String())
	}

	setEmbySecuritySetting(conf.MediaEmbyHidePublicUsers, "true")
	c, w = newEmbyTestContext(http.MethodGet, "/Users/Public", "", "192.0.2.11:1234")
	embyPublicUsers(c)
	if w.Code != 200 {
		t.Fatalf("hide=true status = %d, want 200", w.Code)
	}
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("hide=true body = %q, want []", w.Body.String())
	}
}

func TestEmbyDisableAdminLogin(t *testing.T) {
	admin, user := setupEmbySecurityTest(t)
	setEmbySecuritySetting(conf.MediaEmbyDisableAdminLogin, "true")

	// AuthenticateByName: admin 被拒，并计入失败锁定
	c, w := newEmbyTestContext(http.MethodPost, "/Users/AuthenticateByName",
		`{"Username":"admin","Pw":"adminpass"}`, "192.0.2.20:1234")
	embyAuthenticateByName(c)
	if w.Code != 401 {
		t.Fatalf("admin AuthenticateByName status = %d, want 401", w.Code)
	}
	if count, ok := model.LoginCache.Get(mediaAuthUserKey("admin")); !ok || count == 0 {
		t.Fatalf("admin failure not counted in login cache")
	}

	// AuthenticateByID: admin 被拒
	adminID := strconv.FormatUint(uint64(admin.ID), 10)
	c, w = newEmbyTestContext(http.MethodPost, "/Users/"+adminID+"/Authenticate",
		`{"Pw":"adminpass"}`, "192.0.2.21:1234")
	embyAuthenticateByID(c, adminID)
	if w.Code != 401 {
		t.Fatalf("admin AuthenticateByID status = %d, want 401", w.Code)
	}

	// 普通用户不受影响
	c, w = newEmbyTestContext(http.MethodPost, "/Users/AuthenticateByName",
		`{"Username":"alice","Pw":"userpass"}`, "192.0.2.22:1234")
	embyAuthenticateByName(c)
	if w.Code != 200 {
		t.Fatalf("normal user AuthenticateByName status = %d, want 200, body=%s", w.Code, w.Body.String())
	}

	// 已有设备令牌的 admin 也应被拒绝
	adminToken := "admin-device-token"
	if err := db.CreateEmbyDevice(&model.EmbyDevice{
		UserID:     admin.ID,
		DeviceID:   "dev-admin",
		TokenHash:  media.HashToken(adminToken),
		LastSeenAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	c, _ = newEmbyTestContext(http.MethodGet, "/Users/Me", "", "192.0.2.23:1234")
	c.Request.Header.Set("X-Emby-Token", adminToken)
	if _, ok := embyAuth(c); ok {
		t.Fatal("admin device token should be rejected when disable_admin_login=true")
	}

	// admin 应用密钥也应被拒绝
	adminKey, err := media.NewAppKeyPlain()
	if err != nil {
		t.Fatal(err)
	}
	secret, err := media.EncryptAppKey(adminKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateMediaAppKey(&model.MediaAppKey{
		UserID: admin.ID,
		Prefix: media.AppKeyPrefix(adminKey),
		Secret: secret,
	}); err != nil {
		t.Fatal(err)
	}
	c, _ = newEmbyTestContext(http.MethodGet, "/Users/Me", "", "192.0.2.24:1234")
	c.Request.Header.Set("X-Emby-Token", adminKey)
	if _, ok := embyAuth(c); ok {
		t.Fatal("admin app key should be rejected when disable_admin_login=true")
	}

	// 普通用户的设备令牌仍可用
	userToken := "user-device-token"
	if err := db.CreateEmbyDevice(&model.EmbyDevice{
		UserID:     user.ID,
		DeviceID:   "dev-user",
		TokenHash:  media.HashToken(userToken),
		LastSeenAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	c, _ = newEmbyTestContext(http.MethodGet, "/Users/Me", "", "192.0.2.25:1234")
	c.Request.Header.Set("X-Emby-Token", userToken)
	got, ok := embyAuth(c)
	if !ok || got.ID != user.ID {
		t.Fatalf("normal user device token should still be accepted, ok=%v", ok)
	}

	// 关闭设置后 admin 恢复可登录
	setEmbySecuritySetting(conf.MediaEmbyDisableAdminLogin, "false")
	c, w = newEmbyTestContext(http.MethodPost, "/Users/AuthenticateByName",
		`{"Username":"admin","Pw":"adminpass"}`, "192.0.2.26:1234")
	embyAuthenticateByName(c)
	if w.Code != 200 {
		t.Fatalf("admin login with setting off status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
}

// Emby 官方客户端的 Authorization scheme 是 `Emby`（Jellyfin 用 `MediaBrowser`），
// 两者都必须能取到 Token，其它 scheme（如 Bearer）不能被误认。
func TestEmbyAuthorizationSchemes(t *testing.T) {
	_, user := setupEmbySecurityTest(t)

	const token = "moonfin-device-token"
	if err := db.CreateEmbyDevice(&model.EmbyDevice{
		UserID:     user.ID,
		DeviceID:   "moonfin-device",
		TokenHash:  media.HashToken(token),
		LastSeenAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		header string
		want   string
	}{
		{
			name:   "emby scheme",
			header: `Emby Client="Moonfin", Device="Android", DeviceId="moonfin-device", Version="3.1.1", Token="` + token + `"`,
			want:   token,
		},
		{
			name:   "mediabrowser scheme",
			header: `MediaBrowser Client="Jellyfin", Device="Pixel", DeviceId="jf-device", Version="10.9.0", Token="` + token + `"`,
			want:   token,
		},
		{
			name:   "scheme is case insensitive",
			header: `eMbY Token="` + token + `"`,
			want:   token,
		},
		{
			name:   "bearer is not accepted",
			header: `Bearer ` + token,
			want:   "",
		},
		{
			name:   "unknown scheme is not accepted",
			header: `X-Token Token="` + token + `"`,
			want:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newEmbyTestContext(http.MethodGet, "/Users/Me", "", "192.0.2.40:1234")
			c.Request.Header.Set("Authorization", tt.header)
			if got := embyRequestToken(c); got != tt.want {
				t.Fatalf("embyRequestToken = %q, want %q", got, tt.want)
			}
			got, ok := embyAuth(c)
			if tt.want == "" {
				if ok {
					t.Fatalf("embyAuth accepted unsupported Authorization %q", tt.header)
				}
				return
			}
			if !ok || got.ID != user.ID {
				t.Fatalf("embyAuth ok=%v, want user %d", ok, user.ID)
			}
		})
	}
}

// 客户端把设备信息放在 Authorization: Emby ... 里时，
// X-Emby-Authorization 缺失也要能记录到设备上。
func TestEmbyCompleteAuthDeviceInfoFallback(t *testing.T) {
	_, user := setupEmbySecurityTest(t)

	c, w := newEmbyTestContext(http.MethodPost, "/Users/AuthenticateByName",
		`{"Username":"alice","Pw":"userpass"}`, "192.0.2.50:1234")
	c.Request.Header.Set("Authorization",
		`Emby Client="Moonfin", Device="Android", DeviceId="moonfin-device", Version="3.1.1"`)
	embyAuthenticateByName(c)
	if w.Code != 200 {
		t.Fatalf("AuthenticateByName status = %d, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		AccessToken string
		ServerId    string
		SessionInfo *struct {
			Id         string
			UserId     string
			Client     string
			DeviceId   string
			PlayState  map[string]any
			Capability map[string]any `json:"Capabilities"`
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.AccessToken == "" {
		t.Fatal("missing AccessToken")
	}
	// 真实 Emby 的 AuthenticationResult 固定含 SessionInfo，
	// 缺失会让严格解析的客户端（如网易爆米花）把登录当连接错误。
	if resp.SessionInfo == nil || resp.SessionInfo.Id == "" ||
		resp.SessionInfo.UserId == "" || resp.SessionInfo.Client != "Moonfin" ||
		resp.SessionInfo.DeviceId != "moonfin-device" ||
		resp.SessionInfo.PlayState == nil || resp.SessionInfo.Capability == nil {
		t.Fatalf("missing/incomplete SessionInfo: %s", w.Body.String())
	}
	dev, err := db.GetEmbyDeviceByTokenHash(media.HashToken(resp.AccessToken))
	if err != nil {
		t.Fatal(err)
	}
	if dev.UserID != user.ID {
		t.Fatalf("device UserID = %d, want %d", dev.UserID, user.ID)
	}
	if dev.DeviceID != "moonfin-device" || dev.DeviceName != "Android" ||
		dev.Client != "Moonfin" || dev.Version != "3.1.1" {
		t.Fatalf("device info not parsed from Authorization: %+v", dev)
	}

	// X-Emby-Authorization 存在时仍优先使用
	c, w = newEmbyTestContext(http.MethodPost, "/Users/AuthenticateByName",
		`{"Username":"alice","Pw":"userpass"}`, "192.0.2.51:1234")
	c.Request.Header.Set("X-Emby-Authorization",
		`MediaBrowser Client="Jellyfin", Device="Pixel", DeviceId="jf-device", Version="10.9.0"`)
	c.Request.Header.Set("Authorization",
		`Emby Client="Moonfin", Device="Android", DeviceId="moonfin-device", Version="3.1.1"`)
	embyAuthenticateByName(c)
	if w.Code != 200 {
		t.Fatalf("AuthenticateByName status = %d, body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	dev, err = db.GetEmbyDeviceByTokenHash(media.HashToken(resp.AccessToken))
	if err != nil {
		t.Fatal(err)
	}
	if dev.DeviceID != "jf-device" || dev.Client != "Jellyfin" {
		t.Fatalf("X-Emby-Authorization should take priority: %+v", dev)
	}

	// 网易爆米花 Filmly 把设备信息放在独立 X-Emby-* 头/query 里
	c, w = newEmbyTestContext(http.MethodPost,
		"/Users/AuthenticateByName?X-Emby-Client=Filmly+Android",
		`{"Username":"alice","Pw":"userpass"}`, "192.0.2.52:1234")
	c.Request.Header.Set("X-Emby-Device-Name", "Pixel")
	c.Request.Header.Set("X-Emby-Device-Id", "filmly-device")
	c.Request.Header.Set("X-Emby-Client-Version", "2.12.16")
	embyAuthenticateByName(c)
	if w.Code != 200 {
		t.Fatalf("AuthenticateByName status = %d, body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	dev, err = db.GetEmbyDeviceByTokenHash(media.HashToken(resp.AccessToken))
	if err != nil {
		t.Fatal(err)
	}
	if dev.DeviceID != "filmly-device" || dev.DeviceName != "Pixel" ||
		dev.Client != "Filmly Android" || dev.Version != "2.12.16" {
		t.Fatalf("device info not parsed from X-Emby-* headers: %+v", dev)
	}
}

func TestEmbyUserAccess(t *testing.T) {
	admin, user := setupEmbySecurityTest(t)
	for current, count := range map[*model.User]int{admin: 2, user: 1} {
		c, w := newEmbyTestContext("GET", "/Users/Query", "", "")
		embyQueryUsers(c, current)
		var result struct {
			Items            []embyUserDto
			TotalRecordCount int
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != count || result.TotalRecordCount != count || (count == 1 && result.Items[0].Name != user.Username) {
			t.Fatalf("query as %s: %s", current.Username, w.Body.String())
		}
	}
	for _, tc := range []struct {
		current *model.User
		id      string
		status  int
	}{
		{user, "me", 200},
		{user, embyUserGUID(user.ID), 200},
		{user, embyUserGUID(admin.ID), 404},
		{user, strconv.Itoa(int(admin.ID)), 404},
		{admin, embyUserGUID(user.ID), 200},
	} {
		c, w := newEmbyTestContext("GET", "/Users/"+tc.id, "", "")
		embyGetUser(c, tc.id, tc.current)
		if w.Code != tc.status {
			t.Errorf("%s fetching %s: %d", tc.current.Username, tc.id, w.Code)
		}
	}
}

func TestEmbyLibraryRefreshAdminOnly(t *testing.T) {
	admin, user := setupEmbySecurityTest(t)
	before := embyRefreshTimer
	defer func() {
		if embyRefreshTimer != before {
			embyRefreshTimer.Stop()
			embyRefreshTimer = before
		}
	}()
	c, _ := newEmbyTestContext("POST", "/Library/Refresh", "", "")
	embyLibraryRefresh(c, user)
	if c.Writer.Status() != 403 || embyRefreshTimer != before {
		t.Fatal("non-admin must not schedule a scan")
	}
	c, _ = newEmbyTestContext("POST", "/Library/Refresh", "", "")
	embyLibraryRefresh(c, admin)
	if c.Writer.Status() != 204 || embyRefreshTimer == before {
		t.Fatal("admin refresh not scheduled")
	}
}
