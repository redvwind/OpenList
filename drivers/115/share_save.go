package _115

import (
	"context"
	"fmt"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/pkg/utils"

	driver115 "github.com/SheltonZhu/115driver/pkg/driver"
)

const apiShareReceive = "https://115cdn.com/webapi/share/receive"

// ShareReceive 原生转存：fileIDs 为空时整分享转存（不带 file_id）；非空时只转存指定 fid。115 服务端保留内部结构。
// 需要登录态 cookie（本驱动即 cookie 挂载，如 /115-ops 等专用挂载），
// 零流量，不走 SHA1 秒传，也就没有二次校验问题。
func (d *Pan115) ShareReceive(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error {
	if cid == "" {
		// 空 cid 会让 115 落到默认位置而非目标目录，绝不静默转存。
		return fmt.Errorf("share receive: empty target cid")
	}
	if err := d.WaitLimit(ctx); err != nil {
		return err
	}
	result := driver115.BasicResp{}
	form := map[string]string{
		"share_code":   shareCode,
		"receive_code": receiveCode,
		"cid":          cid,
	}
	if len(fileIDs) > 0 {
		form["file_id"] = strings.Join(fileIDs, ",")
	}
	req := d.client.NewRequest().
		SetContext(ctx).
		SetFormData(form).
		SetHeader("referer", driver115.BuildShareReferer(shareCode, receiveCode)).
		SetHeader("Origin", "https://115.com").
		ForceContentType("application/json;charset=UTF-8").
		SetResult(&result)
	resp, err := req.Post(apiShareReceive)
	return driver115.CheckErr(err, &result, resp)
}

// RapidSaveBySHA1 用已知整文件 SHA1 秒传到目标目录（不上传内容）。
// proof 在 115 要求二次校验时按 signCheck 范围返回该段内容的 SHA1。
// 返回 matched=false 表示未命中（需真实上传，本接口不做）。
func (d *Pan115) RapidSaveBySHA1(ctx context.Context, dirID, name string, size int64, sha1 string, proof func(signCheck string) (string, error)) (bool, error) {
	if dirID == "" {
		return false, fmt.Errorf("rapid save: empty target dir id")
	}
	sha1 = strings.ToUpper(strings.TrimSpace(sha1))
	if len(sha1) != utils.SHA1.Width {
		return false, fmt.Errorf("rapid save: bad sha1 %q", sha1)
	}
	if err := d.WaitLimit(ctx); err != nil {
		return false, err
	}
	// token/signature 需要 client.UserID/Userkey，先取上传信息填充。
	if ok, err := d.client.UploadAvailable(); err != nil || !ok {
		return false, err
	}
	resp, err := d.rapidUploadProof(size, name, dirID, "", sha1, proof)
	if err != nil {
		return false, err
	}
	return resp.Ok()
}
