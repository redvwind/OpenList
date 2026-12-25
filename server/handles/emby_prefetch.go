package handles

import (
	"context"
	"net/http"
	stdpath "path"
	"strings"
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
// embyStream 直接命中缓存 302，省掉 1.2–2s 的 DownURL 请求。
//
// 约束（避免把预取变成批量请求网盘）：
//   - 只预取默认版本（多版本排序第一名，或客户端指定的 MediaSourceId）；
//   - 同一路径+UA 在缓存有效期内只预取一次（去重表）；
//   - 全局串行 + 最小间隔，队列满直接丢弃，绝不堆积；
//   - 115 Share 挂载不预取（不触发 lazy receive，与 PlaybackInfo 一致）；
//   - 代理型存储不预取（直链不走 302，预取无收益）。
const (
	embyPrefetchDedupeTTL  = 20 * time.Minute // 略短于 115 直链缓存 25 分钟
	embyPrefetchFailTTL    = 2 * time.Minute
	embyPrefetchMinGap     = 1100 * time.Millisecond // 115 驱动限速 1 次/秒
	embyPrefetchTimeout    = 20 * time.Second
	embyPrefetchMaxPending = 4
)

var (
	embyPrefetchSeen    sync.Map // key: path + "\x00" + UA -> 过期时间 (time.Time)
	embyPrefetchSlots   = make(chan struct{}, embyPrefetchMaxPending)
	embyPrefetchGapMu   sync.Mutex
	embyPrefetchLastRun time.Time
	// 可替换以便单测
	embyPrefetchLink = func(ctx context.Context, path string, args model.LinkArgs) error {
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

// embyDefaultPlayTarget 返回详情/PlaybackInfo 中客户端默认会播放的版本目标：
// 多版本电影取排序第一名（指定 MediaSourceId 时该版本置顶），其余即 target 本身。
func embyDefaultPlayTarget(lib *embyLibrary, id string, target *embyPlayTarget, requestedSourceID string) *embyPlayTarget {
	if lib != nil && target != nil && target.Episode == nil &&
		target.Item != nil && target.Item.MediaType != model.MediaTypeMusic &&
		strings.HasPrefix(lib.origID(id), "mv-") {
		if versions := lib.moviePlayVersions(target.Item.ID); len(versions) > 0 {
			ordered := orderEmbyPlayVersions(lib, versions, requestedSourceID)
			if len(ordered) > 0 && ordered[0].Target != nil {
				return ordered[0].Target
			}
		}
	}
	return target
}

// embyPrefetchDefaultLink 异步预取默认版本直链；任何不适合预取的情况直接跳过。
func embyPrefetchDefaultLink(c *gin.Context, lib *embyLibrary, id string, target *embyPlayTarget, requestedSourceID string) {
	def := embyDefaultPlayTarget(lib, id, target, requestedSourceID)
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

func embyPrefetchLinkAsync(path, ip string, header http.Header) {
	ua := header.Get("User-Agent")
	key := path + "\x00" + ua
	now := time.Now()
	if v, ok := embyPrefetchSeen.Load(key); ok {
		if exp, ok := v.(time.Time); ok && now.Before(exp) {
			return
		}
	}
	// 先占去重位再排队，避免详情+PlaybackInfo 连发重复预取
	embyPrefetchSeen.Store(key, now.Add(embyPrefetchDedupeTTL))
	select {
	case embyPrefetchSlots <- struct{}{}:
	default:
		// 队列满：丢弃本次预取（播放时走原有取链路径），并释放去重位允许稍后重试
		embyPrefetchSeen.Delete(key)
		return
	}
	go func() {
		defer func() { <-embyPrefetchSlots }()
		if err := embyPrefetchRun(path, ip, header); err != nil {
			embyPrefetchSeen.Store(key, time.Now().Add(embyPrefetchFailTTL))
			log.Debugf("emby prefetch link %s failed: %v", path, err)
		}
	}()
}

func embyPrefetchRun(path, ip string, header http.Header) error {
	// 分享挂载只支持列表、直链必失败，且预取不得触发 lazy receive
	if storage, _, err := op.GetStorageAndActualPath(path); err == nil {
		if _, isShare := storage.(*share115.Pan115Share); isShare {
			return nil
		}
		if common.ShouldProxy(storage, stdpath.Base(path)) {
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
	return embyPrefetchLink(ctx, path, model.LinkArgs{
		IP:       ip,
		Header:   header,
		Redirect: true,
	})
}
