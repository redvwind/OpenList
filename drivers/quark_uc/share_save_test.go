package quark

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/go-resty/resty/v2"
)

func init() {
	if base.RestyClient == nil {
		base.RestyClient = resty.New()
	}
}

// TestShareSavePollDone 回归：转存任务 poll 到 status==2 后必须返回成功，
// 不能再报 "not done in time" 假错误；且 save 请求必须带上目标目录 fid。
func TestShareSavePollDone(t *testing.T) {
	old := shareSavePollInterval
	shareSavePollInterval = time.Millisecond
	defer func() { shareSavePollInterval = old }()

	var gotToPdirFid string
	mux := http.NewServeMux()
	mux.HandleFunc("/share/sharepage/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 200, "code": 0,
			"data": map[string]any{"stoken": "st"},
		})
	})
	mux.HandleFunc("/share/sharepage/detail", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 200, "code": 0,
			"data": map[string]any{"list": []map[string]any{
				{"fid": "f1", "file_name": "movie.mkv", "share_fid_token": "tok1"},
			}},
		})
	})
	mux.HandleFunc("/share/sharepage/save", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotToPdirFid, _ = body["to_pdir_fid"].(string)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 200, "code": 0,
			"data": map[string]any{"task_id": "task1"},
		})
	})
	mux.HandleFunc("/task", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 200, "code": 0,
			"data": map[string]any{"status": 2},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	d := &QuarkOrUC{conf: Conf{api: srv.URL, referer: "https://pan.quark.cn", pr: "ucpro"}}
	names, err := d.ShareSave(context.Background(), "pwd1", "", "target-fid-123")
	if err != nil {
		t.Fatalf("ShareSave returned error after task done: %v", err)
	}
	if len(names) != 1 || names[0] != "movie.mkv" {
		t.Fatalf("unexpected names: %v", names)
	}
	if gotToPdirFid != "target-fid-123" {
		t.Fatalf("to_pdir_fid = %q, want target-fid-123", gotToPdirFid)
	}
}

// TestShareSaveEmptyTargetFid 回归：空 target fid 必须在发请求前报错，
// 不能让夸克把文件落到默认「来自：分享」目录。
func TestShareSaveEmptyTargetFid(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	d := &QuarkOrUC{conf: Conf{api: srv.URL, referer: "https://pan.quark.cn", pr: "ucpro"}}
	if _, err := d.ShareSave(context.Background(), "pwd1", "", ""); err == nil {
		t.Fatal("ShareSave with empty target fid must error")
	}
	if called {
		t.Fatal("ShareSave with empty target fid must not call the API")
	}
}
