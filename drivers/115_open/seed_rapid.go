package _115_open

import (
	"context"
	"strings"

	sdk "github.com/OpenListTeam/115-sdk-go"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

// RapidHashAlgos returns the whole-file hash algorithms accepted by
// RapidUploadByHashes. 115's rapid upload is driven by the whole-file SHA1
// together with the SHA1 of the leading 128 KiB block.
func (d *Open115) RapidHashAlgos() []utils.HashType {
	return []utils.HashType{*utils.SHA1}
}

// RapidHashNeedsPieces reports that 115 does not rely on per-slice hashes.
func (d *Open115) RapidHashNeedsPieces() bool {
	return false
}

// RapidUploadByHashes attempts a hash-driven rapid upload into dstDir.
//
// This mirrors the rapid-upload branch of Put: 115 matches a file by the
// whole-file SHA1 (fileid) plus the SHA1 of the first 128 KiB (preid). A
// response status of 2 means the file already exists in the account's storage
// and has been linked into the target directory without transferring content.
//
// The leading-block SHA1 has to be computed from actual content, so req.Open
// must be available; without a content source rapid upload cannot proceed.
func (d *Open115) RapidUploadByHashes(ctx context.Context, dstDir model.Obj, req *driver.SeedRapidUploadRequest, overwrite bool) (model.Obj, error) {
	fullHash := strings.ToUpper(req.Whole.GetHash(utils.SHA1))
	if len(fullHash) != utils.SHA1.Width {
		return nil, errs.ErrUnavailableHash
	}
	if req.Open == nil {
		return nil, errs.ErrUnavailableHash
	}

	src, err := req.Open()
	if err != nil {
		return nil, err
	}
	defer src.Close()

	const preHashSize int64 = 128 * utils.KB
	hashSize := preHashSize
	if req.Size < preHashSize {
		hashSize = req.Size
	}
	prefix, err := src.RangeRead(http_range.Range{Start: 0, Length: hashSize})
	if err != nil {
		return nil, err
	}
	preHash, err := utils.HashReader(utils.SHA1, prefix)
	if err != nil {
		return nil, err
	}
	preHash = strings.ToUpper(preHash)

	if err := d.WaitLimit(ctx); err != nil {
		return nil, err
	}

	resp, err := d.client.UploadInit(ctx, &sdk.UploadInitReq{
		FileName: req.Name,
		FileSize: req.Size,
		Target:   dstDir.GetID(),
		FileID:   fullHash,
		PreID:    preHash,
	})
	if err != nil {
		return nil, err
	}
	if resp.Status != 2 {
		// The file is not present in the account, so no hash-only transfer is
		// possible. Callers are expected to fall back to a real upload.
		return nil, errs.ErrRapidUploadFailed
	}

	obj := &Obj{
		Fid:  resp.FileID,
		Fn:   req.Name,
		Fc:   "1",
		Sha1: fullHash,
		Pc:   resp.PickCode,
		FS:   req.Size,
	}
	return obj, nil
}
