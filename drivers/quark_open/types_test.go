package quark_open

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

func TestFileToObjContentHashProbe(t *testing.T) {
	const contentHash = "0123456789abcdef0123456789abcdef01234567"
	obj := fileToObj(File{Fid: "1", FileName: "a.mkv", FileType: "1", ContentHash: contentHash})
	if got := obj.GetHash().GetHash(utils.SHA1); got != "" {
		t.Fatalf("content_hash must never be exposed as SHA1, got %q", got)
	}
	if got := obj.GetHash().GetHash(utils.QuarkContentHash); got != contentHash {
		t.Fatalf("quark_content_hash = %q, want %q", got, contentHash)
	}
}

func TestFileToObjEmptyContentHash(t *testing.T) {
	obj := fileToObj(File{Fid: "1", FileName: "a.mkv", FileType: "1"})
	if got := obj.GetHash().GetHash(utils.SHA1); got != "" {
		t.Fatalf("SHA1 = %q, want empty", got)
	}
	if got := obj.GetHash().GetHash(utils.QuarkContentHash); got != "" {
		t.Fatalf("quark_content_hash = %q, want empty", got)
	}
}
