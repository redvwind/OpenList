package scraper

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestApplyTMDBDetailLanguageAndRegionMetadata(t *testing.T) {
	detail := &tmdbMovieDetail{
		ID:               42,
		Title:            "测试剧",
		OriginalLanguage: "zh",
		OriginCountry:    []string{"cn", "hk"},
		SpokenLanguages: []struct {
			EnglishName string `json:"english_name"`
			ISO639_1    string `json:"iso_639_1"`
			Name        string `json:"name"`
		}{
			{EnglishName: "Mandarin", ISO639_1: "zh", Name: "普通话"},
			{EnglishName: "Cantonese", ISO639_1: "zh", Name: "粤语"},
			{EnglishName: "English", ISO639_1: "en", Name: "英语"},
		},
	}
	item := &model.MediaItem{FileName: "测试剧.S01.mkv", VideoType: "tv"}
	applyTMDBDetailMetadata(item, detail, "tv", detail.ID)
	if item.OriginalLanguage != "zh" {
		t.Errorf("OriginalLanguage = %q, want zh", item.OriginalLanguage)
	}
	if item.OriginCountries != "CN,HK" {
		t.Errorf("OriginCountries = %q, want CN,HK", item.OriginCountries)
	}
	if item.SpokenLanguages != "cmn,yue,en" {
		t.Errorf("SpokenLanguages = %q, want cmn,yue,en", item.SpokenLanguages)
	}

	movie := &tmdbMovieDetail{
		ID:               7,
		Title:            "Movie",
		OriginalLanguage: "ja",
		ProductionCountries: []struct {
			ISO3166_1 string `json:"iso_3166_1"`
			Name      string `json:"name"`
		}{{ISO3166_1: "jp", Name: "Japan"}, {ISO3166_1: "US", Name: "United States"}},
	}
	movieItem := &model.MediaItem{FileName: "Movie.mkv"}
	applyTMDBDetailMetadata(movieItem, movie, "movie", movie.ID)
	if movieItem.OriginalLanguage != "ja" || movieItem.OriginCountries != "JP,US" {
		t.Errorf("movie metadata = %q / %q", movieItem.OriginalLanguage, movieItem.OriginCountries)
	}
	if movieItem.ExternalID != "tmdb:7" {
		t.Errorf("ExternalID = %q, want tmdb:7", movieItem.ExternalID)
	}
	if id, ok := ParseTMDBExternalID("tmdb:123"); !ok || id != 123 {
		t.Errorf("ParseTMDBExternalID = (%d,%v), want (123,true)", id, ok)
	}
	if _, ok := ParseTMDBExternalID("discogs:1"); ok {
		t.Error("discogs id should not parse as TMDB id")
	}
}
