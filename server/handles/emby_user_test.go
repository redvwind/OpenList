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
	if len(users) != 2 {
		t.Fatalf("hide=false returned %d users, want 2", len(users))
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
