package handles

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	_115 "github.com/OpenListTeam/OpenList/v4/drivers/115"
	"github.com/OpenListTeam/OpenList/v4/drivers/115_open"
	"github.com/OpenListTeam/OpenList/v4/drivers/quark_uc"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/guardedhttp"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	driver115 "github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/gin-gonic/gin"
)

const defaultMedia115OpsMount = "/115-ops"

// media115OpsMountPath 返回配置的 115 cookie 挂载路径（规范化 VFS 路径）。
func media115OpsMountPath() string {
	mount := strings.TrimSpace(setting.GetStr(conf.Media115OpsMount, defaultMedia115OpsMount))
	if mount == "" {
		mount = defaultMedia115OpsMount
	}
	return utils.FixAndCleanPath(mount)
}

// media115OpsStorage 取得 115 cookie 挂载对应的 115 Cloud 驱动实例。
func media115OpsStorage() (*_115.Pan115, error) {
	mount := media115OpsMountPath()
	storage, err := op.GetStorageByMountPath(mount)
	if err != nil {
		return nil, err
	}
	ops, ok := storage.(*_115.Pan115)
	if !ok {
		return nil, fmt.Errorf("%s storage is not 115 Cloud driver", mount)
	}
	return ops, nil
}

type shareSaveReq struct {
	Type       string `json:"type"` // 115 | quark
	URL        string `json:"url"`
	Password   string `json:"password"`
	TargetPath string `json:"target_path"` // 如 /115/_Inbox 或 /quark/...
}

var (
	re115Share   = regexp.MustCompile(`115(?:cdn)?\.com/s/([0-9a-zA-Z]+)`)
	reQuarkShare = regexp.MustCompile(`pan\.quark\.cn/s/([0-9a-zA-Z]+)`)
)

// ShareSave 管理员接口：把 115/夸克分享转存到自己网盘。
// 115 优先走配置的 115 cookie 挂载（media_115_ops_mount，默认 /115-ops）的原生
// share/receive（零流量、无二次校验），无该挂载时回退 SHA1 秒传；夸克走原生 save 转存。
func ShareSave(c *gin.Context) {
	var req shareSaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	ctx := c.Request.Context()
	if err := checkShareSaveTargetPath(req.Type, req.TargetPath); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	target, err := resolveShareSaveTarget(ctx, req.TargetPath)
	if err != nil {
		common.ErrorResp(c, fmt.Errorf("target_path: %w", err), 400)
		return
	}
	switch req.Type {
	case "115":
		m := re115Share.FindStringSubmatch(req.URL)
		if m == nil {
			common.ErrorResp(c, fmt.Errorf("invalid 115 share url"), 400)
			return
		}
		pass := req.Password
		if pass == "" {
			if u, err := url.Parse(req.URL); err == nil {
				pass = u.Query().Get("password")
			}
		}
		saved, failed, err := receive115Share(ctx, m[1], pass, req.TargetPath, target.GetID())
		if err != nil {
			// 原生转存不可用（无 115 ops 挂载等）时回退 SHA1 秒传；
			// 已部分转存成功则不回退，避免重复。
			if len(saved) > 0 {
				common.SuccessResp(c, gin.H{"saved": saved, "failed": append(failed, err.Error())})
				return
			}
			receiveErr := err
			saved, failed, err = save115Share(ctx, m[1], pass, req.TargetPath, target.GetID())
			failed = append([]string{"native receive: " + receiveErr.Error()}, failed...)
		}
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		common.SuccessResp(c, gin.H{"saved": saved, "failed": failed})
	case "quark":
		m := reQuarkShare.FindStringSubmatch(req.URL)
		if m == nil {
			common.ErrorResp(c, fmt.Errorf("invalid quark share url"), 400)
			return
		}
		pass := req.Password
		if pass == "" {
			if u, err := url.Parse(req.URL); err == nil {
				pass = u.Query().Get("pwd")
			}
		}
		storage, err := op.GetStorageByMountPath("/quark")
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		q, ok := storage.(*quark.QuarkOrUC)
		if !ok {
			common.ErrorResp(c, fmt.Errorf("/quark storage is not quark driver"), 500)
			return
		}
		names, err := q.ShareSave(ctx, m[1], pass, target.GetID())
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		common.SuccessResp(c, gin.H{"saved": names})
	default:
		common.ErrorResp(c, fmt.Errorf("type must be 115 or quark"), 400)
	}
}

// checkShareSaveTargetPath 校验 target_path 落在与 type 对应的挂载下，
// 避免把另一网盘的目录 id 当作本网盘 fid 传给转存接口。
func checkShareSaveTargetPath(typ, targetPath string) error {
	p := utils.FixAndCleanPath(targetPath)
	switch typ {
	case "quark":
		if p == "/quark" || strings.HasPrefix(p, "/quark/") {
			return nil
		}
	case "115":
		opsMount := media115OpsMountPath()
		if p == "/115" || strings.HasPrefix(p, "/115/") ||
			p == opsMount || strings.HasPrefix(p, opsMount+"/") {
			return nil
		}
	default:
		return fmt.Errorf("type must be 115 or quark")
	}
	return fmt.Errorf("target_path %q is not under the %s mount", targetPath, typ)
}

// resolveShareSaveTarget 解析 target_path 为带真实 id 的目录对象。
// 必须排除 Temp 对象：op.MakeDir 会把一个 id 为空的 Temp 占位对象写入
// 父目录缓存，普通 fs.Get 会直接返回它，拿到的空 id 传给转存接口后
// 夸克会落到默认「来自：分享」目录、115 会落到默认位置，表现为
// target_path 被忽略。excludeTemp=true 会在命中 Temp 时刷新父目录列表，
// 拿到服务端真实 fid；解析后仍为空 id 则直接报错，绝不静默转存。
func resolveShareSaveTarget(ctx context.Context, targetPath string) (model.Obj, error) {
	storage, actualPath, err := op.GetStorageAndActualPath(utils.FixAndCleanPath(targetPath))
	if err != nil {
		return nil, err
	}
	target, err := op.Get(ctx, storage, actualPath, true)
	if err != nil {
		return nil, err
	}
	if !target.IsDir() {
		return nil, fmt.Errorf("target_path is not a directory")
	}
	if target.GetID() == "" {
		return nil, fmt.Errorf("target_path resolved to empty id")
	}
	return target, nil
}

// receive115Share 用配置的 115 cookie 挂载原生转存分享顶层条目到目标目录。
// 顶层目录整目录转存，115 服务端保留内部结构；先分页列出顶层条目名用于回报结果。
func receive115Share(ctx context.Context, shareCode, receiveCode, targetPath, targetID string) (saved, failed []string, err error) {
	ops, err := media115OpsStorage()
	if err != nil {
		return nil, nil, err
	}
	client := driver115.New()
	var names []string
	offset := 0
	for {
		resp, err := client.GetShareSnap(shareCode, receiveCode, "",
			driver115.QueryLimit(1000), driver115.QueryOffset(offset))
		if err != nil {
			return saved, failed, err
		}
		for _, f := range resp.Data.List {
			names = append(names, f.FileName)
		}
		offset += len(resp.Data.List)
		if offset >= int(resp.Data.Count) || len(resp.Data.List) == 0 {
			break
		}
	}
	if len(names) == 0 {
		return nil, nil, fmt.Errorf("share is empty")
	}
	// 整分享转存（不带 file_id）；names 仅用于确认非空并回报转存条目。
	if err := ops.ShareReceive(ctx, shareCode, receiveCode, nil, targetID); err != nil {
		return saved, failed, fmt.Errorf("share/receive: %w", err)
	}
	for _, n := range names {
		saved = append(saved, strings.TrimSuffix(targetPath, "/")+"/"+n)
	}
	return saved, failed, nil
}

// save115Share 递归列分享文件，逐个 SHA1 秒传到目标目录（重建子目录）。
// PreID（前 128K 的 SHA1）未知，先用空值尝试；若 115 要求二次校验
// （status 6/7/8），按 SignCheck 范围从分享直链 Range 读取内容算 SHA1 重试。
func save115Share(ctx context.Context, shareCode, receiveCode, targetPath, targetID string) (saved, failed []string, err error) {
	storage, err := op.GetStorageByMountPath("/115")
	if err != nil {
		return nil, nil, err
	}
	d115, ok := storage.(*_115_open.Open115)
	if !ok {
		return nil, nil, fmt.Errorf("/115 storage is not 115 Open driver")
	}
	client := driver115.New()
	var walk func(dirID, dstPath, dstID string) error
	walk = func(dirID, dstPath, dstID string) error {
		offset := 0
		for {
			resp, err := client.GetShareSnap(shareCode, receiveCode, dirID,
				driver115.QueryLimit(1000), driver115.QueryOffset(offset))
			if err != nil {
				return err
			}
			for _, f := range resp.Data.List {
				if f.IsFile == 0 {
					subPath := dstPath + "/" + f.FileName
					if err := fs.MakeDir(ctx, subPath); err != nil {
						failed = append(failed, subPath+": mkdir "+err.Error())
						continue
					}
					sub, err := resolveShareSaveTarget(ctx, subPath)
					if err != nil {
						failed = append(failed, subPath+": "+err.Error())
						continue
					}
					if err := walk(string(f.CategoryID), subPath, sub.GetID()); err != nil {
						return err
					}
					continue
				}
				res, err := d115.RapidSave(ctx, dstID, f.FileName, int64(f.Size), f.Sha1, "", "", "")
				if err == nil && res.Status != 2 && (res.Status == 6 || res.Status == 7 || res.Status == 8) {
					signVal, serr := shareSignVal(ctx, client, shareCode, receiveCode, f.FileID, res.SignCheck)
					if serr == nil {
						res, err = d115.RapidSave(ctx, dstID, f.FileName, int64(f.Size), f.Sha1, "", res.SignKey, signVal)
					} else {
						err = fmt.Errorf("rapid status %d signcheck %s: %w", res.Status, res.SignCheck, serr)
					}
				}
				if err != nil {
					failed = append(failed, f.FileName+": "+err.Error())
				} else if res.Status == 2 {
					saved = append(saved, dstPath+"/"+f.FileName)
				} else {
					failed = append(failed, fmt.Sprintf("%s: rapid status %d", f.FileName, res.Status))
				}
			}
			offset += len(resp.Data.List)
			if offset >= int(resp.Data.Count) || len(resp.Data.List) == 0 {
				break
			}
		}
		return nil
	}
	err = walk("", strings.TrimSuffix(targetPath, "/"), targetID)
	return saved, failed, err
}

// shareSignVal 从分享直链 Range 读取 SignCheck 范围并算 SHA1。
func shareSignVal(ctx context.Context, client *driver115.Pan115Client, shareCode, receiveCode, fileID, signCheck string) (string, error) {
	info, err := client.DownloadByShareCode(shareCode, receiveCode, fileID)
	if err != nil {
		return "", err
	}
	return readShareProof(ctx, info.URL.URL, signCheck)
}

var shareProofClient = guardedhttp.NewClient(0, nil)

func readShareProof(ctx context.Context, url, signCheck string) (string, error) {
	first, last, ok := strings.Cut(signCheck, "-")
	start, e1 := strconv.ParseUint(first, 10, 63)
	end, e2 := strconv.ParseUint(last, 10, 63)
	if !ok || e1 != nil || e2 != nil || end < start || end-start > math.MaxInt64-2 {
		return "", fmt.Errorf("bad sign_check %q", signCheck)
	}
	size := int64(end-start) + 1
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Range", "bytes="+signCheck)
	resp, err := shareProofClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return "", fmt.Errorf("range request: %s", resp.Status)
	}
	interval, total, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
	length, parseErr := strconv.ParseUint(total, 10, 64)
	if !ok || !strings.EqualFold(interval, "bytes "+signCheck) || (total != "*" && (parseErr != nil || length <= end)) {
		return "", fmt.Errorf("invalid Content-Range for %s", signCheck)
	}
	// 多读一个字节以检测超长响应。
	body := &io.LimitedReader{R: resp.Body, N: size + 1}
	proof, err := utils.HashReader(utils.SHA1, body)
	if err != nil {
		return "", err
	}
	if body.N != 1 {
		return "", fmt.Errorf("range length mismatch: got %d, want %d", size+1-body.N, size)
	}
	return proof, nil
}
