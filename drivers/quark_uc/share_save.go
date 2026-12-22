package quark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-resty/resty/v2"
)

// shareSavePollInterval 是转存任务轮询间隔（测试可调小）。
var shareSavePollInterval = 2 * time.Second

// ShareSave 把夸克/UC 分享转存到自己的网盘目录（targetFid 为目标目录 fid，
// 根目录为 "0"）。链路：share token -> share detail -> save -> poll task，
// 与 mediary-scout 已验证实现一致。返回转存的文件/目录名列表。
// targetFid 为空时夸克会把文件落到默认「来自：分享」目录而非目标目录，
// 因此空值直接报错，绝不静默转存。
func (d *QuarkOrUC) ShareSave(ctx context.Context, pwdID, passcode, targetFid string) ([]string, error) {
	if targetFid == "" {
		return nil, fmt.Errorf("share save: empty target fid")
	}
	// 1. share token
	var tokenResp struct {
		Data struct {
			Stoken string `json:"stoken"`
		} `json:"data"`
	}
	_, err := d.request("/share/sharepage/token", http.MethodPost, func(req *resty.Request) {
		req.SetBody(map[string]string{"pwd_id": pwdID, "passcode": passcode})
	}, &tokenResp)
	if err != nil {
		return nil, fmt.Errorf("share token: %w", err)
	}
	stoken := tokenResp.Data.Stoken
	if stoken == "" {
		return nil, fmt.Errorf("share token: empty stoken")
	}

	// 2. share detail（根目录条目）
	var detailResp struct {
		Data struct {
			List []struct {
				Fid           string `json:"fid"`
				FileName      string `json:"file_name"`
				ShareFidToken string `json:"share_fid_token"`
			} `json:"list"`
		} `json:"data"`
	}
	_, err = d.request("/share/sharepage/detail", http.MethodGet, func(req *resty.Request) {
		req.SetQueryParams(map[string]string{
			"pwd_id": pwdID, "stoken": stoken, "pdir_fid": "0",
			"_size": "100", "_fetch_total": "1",
		})
	}, &detailResp)
	if err != nil {
		return nil, fmt.Errorf("share detail: %w", err)
	}
	if len(detailResp.Data.List) == 0 {
		return nil, fmt.Errorf("share detail: empty share")
	}
	fidList := make([]string, 0, len(detailResp.Data.List))
	fidTokenList := make([]string, 0, len(detailResp.Data.List))
	names := make([]string, 0, len(detailResp.Data.List))
	for _, f := range detailResp.Data.List {
		fidList = append(fidList, f.Fid)
		fidTokenList = append(fidTokenList, f.ShareFidToken)
		names = append(names, f.FileName)
	}

	// 3. save
	var saveResp struct {
		Data struct {
			TaskID string `json:"task_id"`
		} `json:"data"`
	}
	_, err = d.request("/share/sharepage/save", http.MethodPost, func(req *resty.Request) {
		req.SetBody(map[string]interface{}{
			"fid_list":       fidList,
			"fid_token_list": fidTokenList,
			"to_pdir_fid":    targetFid,
			"pwd_id":         pwdID,
			"stoken":         stoken,
			"pdir_fid":       "0",
			"scene":          "link",
		})
	}, &saveResp)
	if err != nil {
		return nil, fmt.Errorf("share save: %w", err)
	}

	// 4. poll task
	taskID := saveResp.Data.TaskID
	done := taskID == ""
	for i := 0; i < 150 && !done; i++ {
		select {
		case <-ctx.Done():
			return names, ctx.Err()
		case <-time.After(shareSavePollInterval):
		}
		body, err := d.request("/task", http.MethodGet, func(req *resty.Request) {
			req.SetQueryParams(map[string]string{"task_id": taskID, "retry_index": "0"})
		}, nil)
		if err != nil {
			return names, fmt.Errorf("share save poll: %w", err)
		}
		var taskResp struct {
			Data struct {
				Status int `json:"status"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &taskResp); err != nil {
			return names, err
		}
		switch taskResp.Data.Status {
		case 2:
			done = true
		case 3:
			return names, fmt.Errorf("share save task failed: %s", string(body))
		}
	}
	if !done {
		return names, fmt.Errorf("share save task %s not done in time", taskID)
	}
	return names, nil
}
