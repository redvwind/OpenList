package quark

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-resty/resty/v2"
)

// shareSavePollInterval 是转存任务轮询间隔（测试可调小）。
var shareSavePollInterval = 2 * time.Second

// IncompleteShareSaveError 表示无法确认全部根目录条目已转存。
type IncompleteShareSaveError struct{ Reason string }

func (e *IncompleteShareSaveError) Error() string { return "share save incomplete: " + e.Reason }

type shareSaveResult struct {
	TaskID    string `json:"task_id"`
	Status    int    `json:"status"`
	SaveCount *int   `json:"save_count"`
	SaveAs    struct {
		TopFIDs []string `json:"save_as_top_fids"`
	} `json:"save_as"`
}

func (r shareSaveResult) verify(total int) error {
	ids := r.SaveAs.TopFIDs
	if r.SaveCount == nil && ids == nil {
		return &IncompleteShareSaveError{"missing saved count"}
	}
	if r.SaveCount != nil && *r.SaveCount != total {
		return &IncompleteShareSaveError{fmt.Sprintf("saved %d of %d", *r.SaveCount, total)}
	}
	if ids != nil {
		seen := make(map[string]bool, len(ids))
		for _, id := range ids {
			if id != "" {
				seen[id] = true
			}
		}
		if len(ids) != total || len(seen) != total {
			return &IncompleteShareSaveError{fmt.Sprintf("saved %d distinct roots, expected %d", len(seen), total)}
		}
	}
	return nil
}

// ShareSave 把夸克/UC 分享转存到自己的网盘目录（targetFid 为目标目录 fid，
// 根目录为 "0"）。链路：share token -> share detail -> save -> poll task，
// 返回转存的文件/目录名列表。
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
		req.SetContext(ctx).SetBody(map[string]string{"pwd_id": pwdID, "passcode": passcode})
	}, &tokenResp)
	if err != nil {
		return nil, fmt.Errorf("share token: %w", err)
	}
	stoken := tokenResp.Data.Stoken
	if stoken == "" {
		return nil, fmt.Errorf("share token: empty stoken")
	}

	// 2. share detail（根目录条目）
	var fidList, fidTokenList, names []string
	seen := make(map[string]bool)
	total := -1
	for page := 1; ; page++ {
		var detailResp struct {
			Resp
			Metadata struct {
				Total *int `json:"_total"`
			} `json:"metadata"`
			Data struct {
				List []struct {
					Fid           string `json:"fid"`
					FileName      string `json:"file_name"`
					ShareFidToken string `json:"share_fid_token"`
				} `json:"list"`
			} `json:"data"`
		}
		_, err = d.request("/share/sharepage/detail", http.MethodGet, func(req *resty.Request) {
			req.SetContext(ctx).SetQueryParams(map[string]string{
				"pwd_id": pwdID, "stoken": stoken, "pdir_fid": "0",
				"_page": strconv.Itoa(page), "_size": "100", "_fetch_total": "1",
			})
		}, &detailResp)
		if err != nil {
			return nil, fmt.Errorf("share detail: %w", err)
		}
		if detailResp.Code != 0 || detailResp.Status >= 400 {
			return nil, fmt.Errorf("share detail: %s", detailResp.Message)
		}
		pageTotal := detailResp.Metadata.Total
		if pageTotal == nil || *pageTotal < 0 || (page > 1 && total != *pageTotal) {
			return nil, &IncompleteShareSaveError{"missing or inconsistent share total"}
		}
		total = *pageTotal
		if total == 0 && len(detailResp.Data.List) == 0 {
			return nil, fmt.Errorf("share detail: empty share")
		}
		if len(detailResp.Data.List) == 0 || len(fidList)+len(detailResp.Data.List) > total {
			return nil, &IncompleteShareSaveError{fmt.Sprintf("unexpected page %d for total %d", page, total)}
		}
		for _, f := range detailResp.Data.List {
			if f.Fid == "" || seen[f.Fid] {
				return nil, &IncompleteShareSaveError{fmt.Sprintf("missing or repeated fid on page %d", page)}
			}
			seen[f.Fid] = true
			fidList = append(fidList, f.Fid)
			fidTokenList = append(fidTokenList, f.ShareFidToken)
			names = append(names, f.FileName)
		}

		if len(fidList) == total {
			break
		}
	}
	// 3. save
	var saveResp struct {
		Resp
		Data shareSaveResult `json:"data"`
	}
	_, err = d.request("/share/sharepage/save", http.MethodPost, func(req *resty.Request) {
		req.SetContext(ctx).SetBody(map[string]interface{}{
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

	if saveResp.Code != 0 || saveResp.Status >= 400 || saveResp.Data.Status == 3 {
		return nil, fmt.Errorf("share save failed: %s", saveResp.Message)
	}
	// 无 task_id 时仅接受明确返回全部根条目转存数量的同步结果，不能仅凭请求成功判断。
	taskID := saveResp.Data.TaskID
	if taskID == "" {
		if saveResp.Data.Status != 0 && saveResp.Data.Status != 2 {
			return nil, &IncompleteShareSaveError{"nonterminal status without task id"}
		}
		if err := saveResp.Data.verify(total); err != nil {
			return nil, err
		}
		return names, nil
	}
	// 4. poll task
	for i := 0; i < 150; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(shareSavePollInterval):
		}
		var taskResp struct {
			Resp
			Data shareSaveResult `json:"data"`
		}
		_, err := d.request("/task", http.MethodGet, func(req *resty.Request) {
			req.SetContext(ctx).SetQueryParams(map[string]string{"task_id": taskID, "retry_index": "0"})
		}, &taskResp)
		if err != nil {
			return nil, fmt.Errorf("share save poll: %w", err)
		}
		if taskResp.Code != 0 || taskResp.Status >= 400 || taskResp.Data.Status == 3 {
			return nil, fmt.Errorf("share save task failed: %s", taskResp.Message)
		}
		if taskResp.Data.Status == 2 {
			if err := taskResp.Data.verify(total); err != nil {
				return nil, err
			}
			return names, nil
		}
	}
	return nil, &IncompleteShareSaveError{"task not done in time"}
}
