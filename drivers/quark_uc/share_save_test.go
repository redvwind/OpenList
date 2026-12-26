package quark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/go-resty/resty/v2"
)

// TestShareSavePollDone 回归：转存任务 poll 到 status==2 且根条目数匹配后必须返回成功，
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
			"metadata": map[string]int{"_total": 1},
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
			"data": map[string]any{"status": 2, "save_as": map[string]any{"save_as_top_fids": []string{"dest"}}},
		})
	})
	d := shareTestDriver(t, mux)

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
	d := shareTestDriver(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))

	if _, err := d.ShareSave(context.Background(), "pwd1", "", ""); err == nil {
		t.Fatal("ShareSave with empty target fid must error")
	}
	if called {
		t.Fatal("ShareSave with empty target fid must not call the API")
	}
}

func TestShareSaveCompleteness(t *testing.T) {
	old := shareSavePollInterval
	shareSavePollInterval = time.Millisecond
	defer func() { shareSavePollInterval = old }()
	for _, tc := range []struct {
		name                     string
		total                    int
		result                   string
		wantSave, ok, incomplete bool
	}{
		{"empty", 0, "", false, false, false},
		{"sync", 100, `{"save_count":100}`, true, true, false},
		{"two pages", 101, `{"save_count":101}`, true, true, false},
		{"repeat", 200, "", false, false, true},
		{"missing total", 1, "", false, false, true},
		{"early empty", 101, "", false, false, true},
		{"no confirmation", 1, "{}", true, false, true},
		{"partial", 2, `{"save_count":1}`, true, false, true},
		{"pending without task", 1, `{"status":1,"save_count":1}`, true, false, true},
		{"task partial", 2, `{"task_id":"job"}`, true, false, true},
		{"task failure", 1, `{"task_id":"job"}`, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := false
			d := shareTestDriver(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/share/sharepage/token":
					fmt.Fprint(w, `{"data":{"stoken":"st"}}`)
				case "/share/sharepage/detail":
					page, _ := strconv.Atoi(r.URL.Query().Get("_page"))
					if page < 1 || page > 2 {
						t.Errorf("page %d", page)
						http.Error(w, "bad page", 400)
						return
					}
					if tc.name == "missing total" {
						fmt.Fprint(w, "{}")
						return
					}
					start := (page - 1) * 100
					if tc.name == "repeat" {
						start = 0
					}
					if tc.name == "early empty" && page == 2 {
						start = tc.total
					}
					var list []map[string]string
					for i := start; i < min(start+100, tc.total); i++ {
						id := strconv.Itoa(i)
						list = append(list, map[string]string{"fid": id, "file_name": id, "share_fid_token": "t" + id})
					}
					json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]int{"_total": tc.total}, "data": map[string]any{"list": list}})
				case "/share/sharepage/save":
					saved = true
					var body struct {
						IDs    []string `json:"fid_list"`
						Tokens []string `json:"fid_token_list"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.IDs) != tc.total || len(body.Tokens) != tc.total {
						t.Error("incomplete submission")
						return
					}
					for i, id := range body.IDs {
						if id != strconv.Itoa(i) || body.Tokens[i] != "t"+id {
							t.Error("wrong id/token")
						}
					}
					fmt.Fprintf(w, `{"status":200,"data":%s}`, tc.result)
				case "/task":
					if tc.name == "task partial" {
						fmt.Fprint(w, `{"data":{"status":2,"save_count":1}}`)
						return
					}
					fmt.Fprint(w, `{"data":{"status":3}}`)
				default:
					t.Error(r.URL.Path)
				}
			}))
			names, err := d.ShareSave(context.Background(), "pwd", "", "0")
			var incomplete *IncompleteShareSaveError
			if saved != tc.wantSave || (err == nil) != tc.ok || errors.As(err, &incomplete) != tc.incomplete || tc.ok && len(names) != tc.total {
				t.Fatalf("submitted=%v names=%d err=%v", saved, len(names), err)
			}
		})
	}
}

type shareTransport struct{ http.Handler }

func (tr shareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	tr.ServeHTTP(w, req)
	return w.Result(), nil
}

func shareTestDriver(t *testing.T, h http.Handler) *QuarkOrUC {
	t.Helper()
	old := base.RestyClient
	base.RestyClient = resty.New().SetTransport(shareTransport{h})
	t.Cleanup(func() { base.RestyClient = old })
	return &QuarkOrUC{conf: Conf{api: "https://example.invalid"}}
}
