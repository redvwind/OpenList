package handles

import (
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

// Views needs grouping keys and counts. Skip loading playback data and building
// episode, item ID and movie quality indexes for a fresh user scope.
func loadEmbyViewItems(user *model.User) ([]*embyItem, error) {
	enabled, err := enabledMediaTypes()
	if err != nil {
		return nil, err
	}
	lib := &embyLibrary{user: user, visibleVideoLibraries: map[string]bool{}}
	if enabled[model.MediaTypeVideo] {
		if _, err := lib.loadVideoLibraryDefinitions(); err != nil {
			return nil, err
		}
	}
	var types []model.MediaType
	for _, mt := range []model.MediaType{model.MediaTypeVideo, model.MediaTypeMusic} {
		if enabled[mt] {
			types = append(types, mt)
		}
	}
	items, err := db.ListEmbyViewCountItems(types)
	if err != nil {
		return nil, err
	}
	// Take the no-rules fast path only after loading the rows. On a lookup
	// error or with any configured rules, use the same ACL as normal browsing.
	hasMetas, metaErr := db.HasPathMetas()
	counts := map[string]int{}
	movies := map[string]struct{}{}
	series := map[string]struct{}{}
	albums := map[string]struct{}{}
	for i := range items {
		item := &items[i]
		path := MediaItemFilePath(item)
		if hasMetas || metaErr != nil {
			if !CanUserAccessPath(user, path) {
				continue
			}
		} else if !mediaPathWithinUserBase(user, utils.FixAndCleanPath(path)) {
			continue
		}
		if item.MediaType == model.MediaTypeMusic {
			albums[albumKeyOf(item)] = struct{}{}
			continue
		}
		id := lib.libraryOf(item)
		lib.visibleVideoLibraries[id] = true
		groups, key := movies, embyMovieVersionKey(item, id)
		if isEmbySeriesItem(item) {
			groups, key = series, lib.seriesKeyOf(item)
		}
		if _, seen := groups[key]; !seen {
			groups[key] = struct{}{}
			counts[id]++
		}
	}
	counts[embyLibMusic] = len(albums)
	lib.visibleMusicLibrary = len(albums) > 0
	if enabled[model.MediaTypeMusic] {
		if err := lib.loadMusicLibraryVisibility(); err != nil {
			return nil, err
		}
	}
	return lib.buildViewItems(counts, enabled[model.MediaTypeVideo], enabled[model.MediaTypeMusic]), nil
}
