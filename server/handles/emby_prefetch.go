package handles

import (
	"context"
	"net/http"
	stdpath "path"
	"sync"
	"time"

	share115 "github.com/OpenListTeam/OpenList/v4/drivers/115_share"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// 起播预取：用户打开详情页 / 请求 PlaybackInfo 时，后台预取默认版本的
// 网盘直链进驱动缓存（115 Open 按 pickcode+UA 缓存 25 分钟），点播放时
// embyStream 直接命中缓存 302，省掉 DownURL 请求。
//
// 约束（避免把预取变成批量请求网盘）：
//   - 只预取默认版本（多版本排序第一名，或客户端指定的 MediaSourceId）；
//   - 同一路径+UA 在缓存有效期内只预取一次（去重表）；
//   - 全局串行 + 最小间隔，队列满直接丢弃，绝不堆积；
//   - 115 Share 挂载在详情/PlaybackInfo 阶段后台 lazy receive + 预取落盘直链，
//     避免首播取流同步等待落盘超过客户端超时（Filmly 约 10 秒报网络异常）；
//   - 代理型存储不预取（直链不走 302，预取无收益）。
const (
	embyPrefetchDedupeTTL  = 20 * time.Minute // 略短于 115 直链缓存 25 分钟
	embyPrefetchFailTTL    = 2 * time.Minute
	embyPrefetchMinGap     = 1100 * time.Millisecond // 115 驱动限速 1 次/秒
	embyPrefetchTimeout    = 60 * time.Second        // 含分享挂载 lazy receive 落盘等待
	embyPrefetchMaxPending = 4
	embyPrefetchMaxSeen    = 4096
)

var (
	embyPrefetchSeen    = prefetchCache{entries: make(map[string]time.Time)} // key: path + "\x00" + UA -> 过期时间 (time.Time)
	embyPrefetchSlots   = make(chan struct{}, embyPrefetchMaxPending)
	embyPrefetchGapMu   sync.Mutex
	embyPrefetchLastRun time.Time
	// 可替换以便单测
	embyPrefetchLazyReceive = ensureEmbyLazyReceive
	embyPrefetchLink        = func(ctx context.Context, path string, args model.LinkArgs) error {
		link, _, err := fs.Link(ctx, path, args)
		if err != nil {
			return err
		}
		if link != nil {
			defer link.Close()
		}
		return nil
	}
)

// embyPrefetchDefaultLink 异步预取默认版本直链；任何不适合预取的情况直接跳过。
func embyPrefetchDefaultLink(c *gin.Context, def *embyPlayTarget) {
	if def == nil || def.Item == nil || def.RawPath == "" {
		return
	}
	if def.Item.MediaType == model.MediaTypeMusic {
		return
	}
	if embyIsDiscImage(def.Name) {
		return // ISO 等原盘镜像客户端播不了，预取纯浪费网盘请求
	}
	ua := c.GetHeader("User-Agent")
	header := http.Header{}
	if ua != "" {
		header.Set("User-Agent", ua)
	}
	embyPrefetchLinkAsync(def.RawPath, c.ClientIP(), header)
}

type prefetchCache struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func (cache *prefetchCache) reserve(key string, now time.Time) bool {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if now.Before(cache.entries[key]) {
		return false
	}
	if len(cache.entries) >= embyPrefetchMaxSeen {
		for k, expiry := range cache.entries {
			if !now.Before(expiry) {
				delete(cache.entries, k)
			}
		}
		if len(cache.entries) >= embyPrefetchMaxSeen {
			for k := range cache.entries {
				delete(cache.entries, k)
				break
			}
		}
	}
	cache.entries[key] = now.Add(embyPrefetchDedupeTTL)
	return true
}

func (cache *prefetchCache) Delete(key string) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	delete(cache.entries, key)
}

func embyPrefetchLinkAsync(path, ip string, header http.Header) {
	ua := header.Get("User-Agent")
	key := path + "\x00" + ua
	// 队列满时不占去重位，也不触发清理。
	select {
	case embyPrefetchSlots <- struct{}{}:
	default:
		return
	}
	now := time.Now()
	if !embyPrefetchSeen.reserve(key, now) {
		<-embyPrefetchSlots
		return
	}
	go func() {
		defer func() { <-embyPrefetchSlots }()
		if err := embyPrefetchRun(path, ip, header); err != nil {
			embyPrefetchSeen.mu.Lock()
			if embyPrefetchSeen.entries[key] == now.Add(embyPrefetchDedupeTTL) {
				embyPrefetchSeen.entries[key] = time.Now().Add(embyPrefetchFailTTL)
			}
			embyPrefetchSeen.mu.Unlock()
			log.Debugf("emby prefetch link %s failed: %v", path, err)
		}
	}()
}

func embyPrefetchRun(path, ip string, header http.Header) error {
	var share *share115.Pan115Share
	if storage, _, err := op.GetStorageAndActualPath(path); err == nil {
		if sh, isShare := storage.(*share115.Pan115Share); isShare {
			share = sh
		} else if common.ShouldProxy(storage, stdpath.Base(path)) {
			return nil
		}
	}
	// 全局限速：预取串行且间隔不小于驱动限速，避免与正常播放抢配额
	embyPrefetchGapMu.Lock()
	wait := time.Until(embyPrefetchLastRun.Add(embyPrefetchMinGap))
	if wait > 0 {
		time.Sleep(wait)
	}
	embyPrefetchLastRun = time.Now()
	embyPrefetchGapMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), embyPrefetchTimeout)
	defer cancel()
	if share != nil {
		landed, err := embyPrefetchLazyReceive(ctx, path, share)
		if err != nil {
			return err
		}
		path = landed
	}
	return embyPrefetchLink(ctx, path, model.LinkArgs{
		IP:       ip,
		Header:   header,
		Redirect: true,
	})
}
