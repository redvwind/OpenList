package handles

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type bench50SQL struct {
	logger.Interface
	count atomic.Int64
}

func (l *bench50SQL) Trace(_ context.Context, _ time.Time, _ func() (string, int64), _ error) {
	l.count.Add(1)
}

func seedEmby50K(t *testing.T) {
	if err := db.SaveMediaConfig(&model.MediaConfig{MediaType: model.MediaTypeVideo, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	path := model.MediaScanPath{MediaType: model.MediaTypeVideo, Name: "Video", Path: "/Video"}
	if err := db.CreateMediaScanPath(&path); err != nil {
		t.Fatal(err)
	}
	const art = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	var episodes []model.EpisodeInfo
	for i := 1; i <= 6; i++ {
		episodes = append(episodes, model.EpisodeInfo{Index: i, FileName: fmt.Sprintf("S01E%02d.mkv", i)})
	}
	raw, err := json.Marshal(episodes)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	err = db.GetDb().Transaction(func(tx *gorm.DB) error {
		// Keep both bind counts and the live seed buffer small.
		for start := 0; start < 50000; start += 500 {
			rows := make([]model.MediaItem, 0, 500)
			var states []model.MediaSubtitleState
			for i := start; i < start+500; i++ {
				title, height := i, 1080
				if i < 8000 {
					title = i / 2
					if i%2 == 0 {
						height = 2160
					}
				}
				name := fmt.Sprintf("Film %05d", title*7919%50000)
				it := model.MediaItem{
					CreatedAt: stamp, UpdatedAt: stamp, ScanPathID: path.ID, FolderPath: path.Path,
					MediaType: model.MediaTypeVideo, VideoType: "movie", ScrapedName: name,
					FileName: fmt.Sprintf("%s.%dp.mkv", name, height), ExternalID: fmt.Sprintf("tmdb:%d", title+1),
					Cover: art, Backdrop: art, Genre: []string{"Drama", "Comedy", "Action", "History"}[title%4],
					ManualTags: "Classic", ReleaseDate: fmt.Sprintf("%d-01-01", 1990+title%35),
					MediaInfo: fmt.Sprintf(`{"container":"mkv","duration":5400,"streams":[{"type":"Video","codec":"hevc","height":%d},{"type":"Audio","codec":"aac"}]}`, height),
				}
				if i >= 48000 {
					it.VideoType = "tv"
					it.IsFolder = true
					it.Season = 1
					it.Episodes = string(raw)
					it.ScrapedName = fmt.Sprintf("Show %05d", i)
					it.FileName = it.ScrapedName
				} else if title%5 == 0 {
					p := MediaItemFilePath(&it)
					states = append(states, model.MediaSubtitleState{CreatedAt: stamp, UpdatedAt: stamp, VideoPath: p, PathHash: model.SubtitlePathHash(p), State: "external", Source: "sidecar", CheckedAt: stamp})
					if i < 2 {
						// Suppress asynchronous link prefetch against nonexistent storage.
						key := p + "\x00bench50k"
						embyPrefetchSeen.Store(key, time.Now().Add(time.Hour))
						t.Cleanup(func() { embyPrefetchSeen.Delete(key) })
						processExternalSubtitleCache.set(p, matchExternalSubtitles(it.FileName, []string{strings.TrimSuffix(it.FileName, ".mkv") + ".en.srt"}))
					}
				}
				rows = append(rows, it)
			}
			if err := tx.CreateInBatches(rows, 20).Error; err != nil {
				return err
			}
			if len(states) > 0 {
				if err := tx.CreateInBatches(states, 100).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func bench50Heap() float64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapAlloc) / (1 << 20)
}

// OPENLIST_BENCH50K=1 go test ./server/handles -run '^TestEmbyBench50K$' -count=1 -v
func TestEmbyBench50K(t *testing.T) {
	if os.Getenv("OPENLIST_BENCH50K") != "1" {
		t.Skip("opt-in 50k library")
	}
	_, user := setupEmbySecurityTest(t)
	database := db.GetDb()
	old := database.Logger
	counter := &bench50SQL{Interface: old}
	database.Logger = counter
	cache := processExternalSubtitleCache
	processExternalSubtitleCache = newExternalSubtitleCache(time.Hour)
	t.Cleanup(func() {
		resetEmbySnapshots()
		database.Logger = old
		processExternalSubtitleCache = cache
	})
	resetEmbySnapshots()
	start := time.Now()
	seedEmby50K(t)
	seed := time.Since(start)
	base := bench50Heap()
	t.Logf("seed=%v baseline=%.2f MiB", seed, base)
	for _, n := range []int{1, 8} {
		resetEmbySnapshots()
		runtime.GC()
		counter.count.Store(0)
		start = time.Now()
		var lib *embyLibrary
		for i := 0; i < n; i++ {
			u := &model.User{ID: user.ID + uint(i), Role: model.GENERAL, BasePath: "/"}
			lib = loadEmbyLibraryCached(u)
			if len(lib.videos) != 50000 || len(lib.movieGroups()) != 44000 || len(lib.seriesList()) != 2000 {
				t.Fatalf("unexpected snapshot: videos=%d groups=%d series=%d", len(lib.videos), len(lib.movieGroups()), len(lib.seriesList()))
			}
		}
		cold := time.Since(start)
		sql := counter.count.Load()
		heap := bench50Heap()
		if len(embySnapshots.entries) != n || len(lib.episodesOf(lib.seriesList()[0].Key, 0)) != 6 {
			t.Fatal("unexpected scope or episode count")
		}
		t.Logf("scopes=%d cold=%v SQL=%d heap=%.2f MiB delta=%.2f MiB", n, cold, sql, heap, heap-base)
		bench50Requests(t, lib)
		t.Logf("scopes=%d warmed heap=%.2f MiB", n, bench50Heap())
	}
}

func bench50Requests(t *testing.T, lib *embyLibrary) {
	u := lib.user
	id := lib.guid("mv-1")
	list := func(c *gin.Context, _ *model.User) { embyItemList(c, loadEmbyLibrary(u), "root") }
	playback := func(c *gin.Context, _ *model.User) { embyPlaybackInfo(c, loadEmbyLibrary(u), id) }
	for _, tc := range []struct {
		name, url string
		run       func(*gin.Context, *model.User)
	}{
		{"list", "/Items?Recursive=true&SortBy=SortName&Limit=50", list},
		{"search", "/Search/Hints?SearchTerm=Film%2001", embySearchHints},
		{"facets", "/Items/Filters", embyFiltersEndpoint},
		{"filtered", "/Items?Recursive=true&Genres=Drama&Years=2000&Limit=50", list},
		{"playback", "/Items/" + id + "/PlaybackInfo", playback},
	} {
		var samples []time.Duration
		var first time.Duration
		const runs = 40
		for i := 0; i <= runs; i++ {
			c, w := newEmbyTestContext("GET", tc.url, "", "192.0.2.1:1234")
			c.Request.Header.Set("User-Agent", "bench50k")
			start := time.Now()
			tc.run(c, u)
			elapsed := time.Since(start)
			if w.Code != 200 {
				t.Fatalf("%s status %d", tc.name, w.Code)
			}
			if i == 0 {
				first = elapsed
				var body struct {
					TotalRecordCount int
					Genres           []string
					MediaSources     []embyMediaSource
				}
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				switch tc.name {
				case "list":
					if body.TotalRecordCount != 46000 {
						t.Fatal(body.TotalRecordCount)
					}
				case "search":
					if body.TotalRecordCount != 50 {
						t.Fatal(body.TotalRecordCount)
					}
				case "filtered":
					if body.TotalRecordCount == 0 {
						t.Fatal("empty filter")
					}
				case "facets":
					if len(body.Genres) != 4 {
						t.Fatal(body.Genres)
					}
				case "playback":
					if len(body.MediaSources) != 2 {
						t.Fatal("missing versions")
					}
					for _, src := range body.MediaSources {
						if !slices.ContainsFunc(src.MediaStreams, func(s embyMediaStream) bool { return s.Type == "Subtitle" && s.IsExternal }) {
							t.Fatal("missing sidecar")
						}
					}
				}
			} else {
				samples = append(samples, elapsed)
			}
		}
		slices.Sort(samples)
		t.Logf("%s first=%v p50=%v p95=%v", tc.name, first, samples[runs/2-1], samples[runs*95/100-1])
	}
}
