package handles

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/media/scraper"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
)

func TestBackfillMediaItemConcurrentChanges(t *testing.T) {
	for _, action := range []string{"edit", "delete", "backdrop", "rematch"} {
		t.Run(action, func(t *testing.T) {
			database := setupMediaReviewTest(t)
			item := model.MediaItem{MediaType: model.MediaTypeVideo, FileName: "film.mkv", VideoType: "movie", ExternalID: "tmdb:42"}
			if action == "backdrop" {
				item.OriginalLanguage = "en"
				item.SpokenLanguages = "en"
				item.OriginCountries = "US"
			}
			if err := database.Create(&item).Error; err != nil {
				t.Fatal(err)
			}
			rows, err := db.ListMediaBackfillCandidates(model.MediaTypeVideo)
			if err != nil || len(rows) != 1 || rows[0].ID != item.ID {
				t.Fatalf("candidates=%v err=%v", rows, err)
			}
			mediaSetTransport(t, mediaTestTransport(func(req *http.Request) (*http.Response, error) {
				var err error
				switch action {
				case "edit":
					err = database.Model(&item).Updates(map[string]any{"original_language": "fr", "plot": "manual"}).Error
				case "delete":
					err = database.Delete(&item).Error
				case "rematch":
					err = database.Model(&item).Update("external_id", "tmdb:43").Error
				}
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				w.WriteString(`{"id":42,"title":"Remote","overview":"Remote","original_language":"de","backdrop_path":"/bg.jpg"}`)
				return w.Result(), nil
			}))
			if err := backfillMediaItem(scraper.NewTMDBScraper("test", "https://example.invalid"), item.ID); err != nil {
				t.Fatal(err)
			}
			got, err := db.GetMediaItemByID(item.ID)
			if action == "delete" {
				if err != gorm.ErrRecordNotFound {
					t.Fatalf("deleted row: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if action == "rematch" {
				if got.ExternalID != "tmdb:43" || got.Backdrop != "" {
					t.Fatal("stale match")
				}
				return
			}
			if action == "edit" && (got.Plot != "manual" || got.OriginalLanguage != "fr") {
				t.Fatal("manual edit lost")
			}
			if !strings.HasSuffix(got.Backdrop, "/bg.jpg") || got.ScrapedName != "" || got.ScrapedAt != nil {
				t.Fatalf("unexpected merge: %+v", got)
			}
		})
	}
}
