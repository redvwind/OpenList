package _115_open

import (
	"context"
	"fmt"
	"strings"

	sdk "github.com/OpenListTeam/115-sdk-go"
)

// RapidSaveResult 秒传初始化结果。
type RapidSaveResult struct {
	Status    int
	SignKey   string
	SignCheck string
}

// RapidSave 用已知 SHA1 向 115 发起秒传初始化（不上传任何内容）。
// Status==2 表示秒传命中、文件已落盘；6/7/8 表示需要二次校验
// （调用方按 SignCheck 范围取内容算 SHA1 后带 SignKey/SignVal 重试）；
// 其他状态表示未命中（需要真实上传，本接口不做）。
func (d *Open115) RapidSave(ctx context.Context, dirID, name string, size int64, sha1, preID, signKey, signVal string) (*RapidSaveResult, error) {
	if dirID == "" {
		return nil, fmt.Errorf("rapid save: empty target dir id")
	}
	if err := d.WaitLimit(ctx); err != nil {
		return nil, err
	}
	resp, err := d.client.UploadInit(ctx, &sdk.UploadInitReq{
		FileName: name,
		FileSize: size,
		Target:   dirID,
		FileID:   strings.ToUpper(sha1),
		PreID:    strings.ToUpper(preID),
		SignKey:  signKey,
		SignVal:  strings.ToUpper(signVal),
	})
	if err != nil {
		return nil, err
	}
	return &RapidSaveResult{Status: resp.Status, SignKey: resp.SignKey, SignCheck: resp.SignCheck}, nil
}
