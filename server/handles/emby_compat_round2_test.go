package handles

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
)

func TestEmbyCredentialVariants(t *testing.T) {
	for _, tc := range []struct{ query, header, value, want string }{
		{"aPiKeY=A", "", "", "A"},
		{"X-MediaBrowser-Token=A&api_key=A", "", "", "A"},
		{"api_key=A&api_key=B", "", "", ""},
		{"X-Emby-Token=A&ApiKey=B", "", "", ""},
		{"", "X-MediaBrowser-Authorization", `MediaBrowser Token="A"`, "A"},
		{"", "Authorization", `Emby Token="A", Token="B"`, ""},
		{"", "X-MediaBrowser-Token", "A", "A"},
	} {
		c, _ := newEmbyTestContext("GET", "/?"+tc.query, "", "")
		if tc.header != "" {
			c.Request.Header.Set(tc.header, tc.value)
		}
		if tok, present := embyRequestCredential(c); !present || tok != tc.want {
			t.Errorf("%+v got %q present=%v", tc, tok, present)
		}
	}
}

func TestEmbyOptionalCredentialRequiredWhenPresent(t *testing.T) {
	setupEmbySecurityTest(t)
	for _, suffix := range []string{"?api_key=invalid", "?api_key=", "?ApiKey=A&api_key=B"} {
		c, w := newEmbyTestContext("GET", "/"+suffix, "", "")
		if user, ok := embyAuthOptional(c); ok || user != nil || w.Code != 401 {
			t.Errorf("%s accepted=%v status=%d", suffix, ok, w.Code)
		}
	}
	c, _ := newEmbyTestContext("GET", "/", "", "")
	if user, ok := embyAuthOptional(c); !ok || user != nil {
		t.Fatal("missing credential should allow anonymous handling")
	}
}

func TestEmbyResponseArrays(t *testing.T) {
	for key, value := range map[string]any{"Items": embyQueryResult{}, "Subviews": embyItem{}} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields[key]) != "[]" {
			t.Errorf("%s = %s", key, fields[key])
		}
	}
}

func TestEmbyRouteMethods(t *testing.T) {
	_, user := setupEmbySecurityTest(t)
	setEmbySecuritySetting(conf.MediaEnabled, "true")
	setEmbySecuritySetting(conf.MediaEmbyEnabled, "true")
	if err := db.CreateEmbyDevice(&model.EmbyDevice{UserID: user.ID, DeviceID: "test", TokenHash: media.HashToken("test")}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Any("/@emby/*path", EmbyAPI)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"POST", "/Sessions/Capabilities", 204},
		{"POST", "/emby/Sessions/Capabilities/Full/", 204},
		{"HEAD", "/System/Ping", 200},
		{"HEAD", "/Items/Counts", 200},
		{"GET", "/Items/Counts", 200},
		{"OPTIONS", "/", 204},
		{"GET", "/Users/Me/PlayedItems/mv-1", 404},
		{"HEAD", "/Users/Me/FavoriteItems/mv-1", 404},
		{"GET", "/Sessions/Playing/Progress", 404},
	} {
		req := httptest.NewRequest(tc.method, "/@emby"+tc.path, nil)
		req.Header.Set("X-Emby-Token", "test")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.status || ((tc.method == "HEAD" || tc.status == 204) && w.Body.Len() != 0) {
			t.Errorf("%+v got %d with %d bytes", tc, w.Code, w.Body.Len())
		}
	}
}

func TestEmbySourceEstimates(t *testing.T) {
	c, _ := newEmbyTestContext("GET", "/", "", "")
	target := &embyPlayTarget{Item: &model.MediaItem{MediaType: model.MediaTypeVideo}, Name: "movie.mkv", Container: "mkv", Size: 101600000}
	src := buildEmbyMediaSource(c, "movie", target, false)
	if src.Size != target.Size || src.Bitrate != 8128000 || src.RunTimeTicks != embyTicks(100) {
		t.Errorf("video metrics %d %d %d", src.Size, src.Bitrate, src.RunTimeTicks)
	}
	target.Size = 0
	target.Duration = 100
	src = buildEmbyMediaSource(c, "movie", target, false)
	if src.Size != 0 || src.RunTimeTicks != embyTicks(100) {
		t.Fatal("unknown size or measured duration changed")
	}
	target.Item = &model.MediaItem{MediaType: model.MediaTypeMusic, Lyrics: "[00:01]line"}
	target.Duration = 0
	target.Size = 2400000
	target.Container = "mp3"
	target.MediaInfo = `{"streams":[{"type":"Audio","codec":"mp3"}]}`
	src = buildEmbyMediaSource(c, "song", target, false)
	if src.Bitrate <= 0 || src.RunTimeTicks <= 0 || len(src.MediaStreams) != 2 || src.DefaultSubtitleStreamIndex == nil || *src.DefaultSubtitleStreamIndex != 1 || src.MediaStreams[1].Type != "Subtitle" {
		t.Fatalf("audio source %+v", src)
	}
}
