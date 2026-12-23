package handles

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"

	"github.com/gin-gonic/gin"
)

// 媒体库专用封面图标（深色背景 + 线条图标 + 库名，1280x720），
// 不使用库内条目海报，避免卡片封面随内容变化且与条目混淆。

//go:embed assets/lib-movie.png
var libCoverMovie []byte

//go:embed assets/lib-tv.png
var libCoverTV []byte

//go:embed assets/lib-anime.png
var libCoverAnime []byte

//go:embed assets/lib-variety.png
var libCoverVariety []byte

//go:embed assets/lib-music.png
var libCoverMusic []byte

var embyLibraryCovers = map[string][]byte{
	embyLibMovie:   libCoverMovie,
	embyLibTV:      libCoverTV,
	embyLibAnime:   libCoverAnime,
	embyLibVariety: libCoverVariety,
	embyLibMusic:   libCoverMusic,
}

// libraryCoverTag 图标内容哈希，作 ImageTags.Primary 与匿名取图校验。
func libraryCoverTag(libID string) string {
	data, ok := embyLibraryCovers[libID]
	if !ok {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func serveLibraryCover(c *gin.Context, libID string) bool {
	data, ok := embyLibraryCovers[libID]
	if !ok {
		return false
	}
	c.Header("Cache-Control", "public, max-age=86400")
	c.Data(http.StatusOK, "image/png", data)
	return true
}
