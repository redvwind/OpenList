package handles

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"
	"strings"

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

//go:embed assets/lib-manju.png
var libCoverManju []byte

var embyLibraryCoverAssets = map[string][]byte{
	"movie":   libCoverMovie,
	"tv":      libCoverTV,
	"anime":   libCoverAnime,
	"variety": libCoverVariety,
	"music":   libCoverMusic,
	"manju":   libCoverManju,
}

var embyLibraryCovers = map[string][]byte{
	embyLibMovie:   libCoverMovie,
	embyLibTV:      libCoverTV,
	embyLibAnime:   libCoverAnime,
	embyLibVariety: libCoverVariety,
	embyLibMusic:   libCoverMusic,
}

func hashLibraryCoverData(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func isLibraryCoverURL(cover string) bool {
	lower := strings.ToLower(strings.TrimSpace(cover))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func videoLibraryCoverValue(def embyVideoLibraryDef) string {
	if cover := strings.TrimSpace(def.Cover); cover != "" {
		return cover
	}
	if def.CollectionType == "movies" {
		return "movie"
	}
	return "tv"
}

func libraryCoverAssetTag(key string) string {
	if data, ok := embyLibraryCoverAssets[key]; ok {
		return hashLibraryCoverData(data)
	}
	return ""
}

func videoLibraryCoverTag(def embyVideoLibraryDef) string {
	cover := videoLibraryCoverValue(def)
	if isLibraryCoverURL(cover) {
		return hashLibraryCoverData([]byte(cover))
	}
	return libraryCoverAssetTag(cover)
}

// libraryCoverTag 图标内容哈希，作 ImageTags.Primary 与匿名取图校验。
func libraryCoverTag(libID string) string {
	libID = strings.TrimSpace(libID)
	if libID == "" {
		return ""
	}
	if def, ok := legacyVideoLibraryDefByID(libID); ok {
		return videoLibraryCoverTag(def)
	}
	if libID == embyLibMusic {
		return libraryCoverAssetTag("music")
	}
	if tag := libraryCoverAssetTag(libID); tag != "" {
		return tag
	}
	if strings.HasPrefix(libID, "lib-custom-") {
		if def, ok := embyImageLibraryDefByID(libID); ok {
			return videoLibraryCoverTag(def)
		}
	}
	return ""
}

func writeLibraryCoverData(c *gin.Context, data []byte) {
	c.Header("Cache-Control", "public, max-age=86400")
	c.Data(http.StatusOK, "image/png", data)
}

func serveLibraryCoverValue(c *gin.Context, cover, collectionType string) bool {
	if strings.TrimSpace(cover) == "" {
		if collectionType == "movies" {
			cover = "movie"
		} else {
			cover = "tv"
		}
	}
	if isLibraryCoverURL(cover) {
		c.Redirect(http.StatusFound, cover)
		return true
	}
	data, ok := embyLibraryCoverAssets[cover]
	if !ok {
		return false
	}
	writeLibraryCoverData(c, data)
	return true
}

func serveVideoLibraryCover(c *gin.Context, def embyVideoLibraryDef) bool {
	return serveLibraryCoverValue(c, videoLibraryCoverValue(def), def.CollectionType)
}

func serveLibraryCover(c *gin.Context, libID string) bool {
	libID = strings.TrimSpace(libID)
	if libID == "" {
		return false
	}
	if _, ok := legacyVideoLibraryDefByID(libID); ok {
		def, ok := embyImageLibraryDefByID(libID)
		if !ok {
			def, _ = legacyVideoLibraryDefByID(libID)
		}
		return serveVideoLibraryCover(c, def)
	}
	if libID == embyLibMusic {
		return serveLibraryCoverValue(c, "music", "")
	}
	if _, ok := embyLibraryCoverAssets[libID]; ok {
		return serveLibraryCoverValue(c, libID, "")
	}
	if strings.HasPrefix(libID, "lib-custom-") {
		if def, ok := embyImageLibraryDefByID(libID); ok {
			return serveVideoLibraryCover(c, def)
		}
	}
	return false
}
