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
//   - 115 Share 挂载只在明确播放意图（剧集页 Episodes/NextUp、PlaybackInfo）
//     后台 lazy receive + 预取落盘直链；详情批量拉取不触发转存，避免
//     Filmly 浏览时几十个详情把 115 的 1 rps 配额挤爆、真播放排队超时；
//   - 预取单 worker 串行 + 优先级队列：高优先级（播放意图）插队到
//     排队中的低优先级之前，并取消正在执行的低优先级（详情批量拉取
//     会连发几十个低优先级预取，逐个取链挤占 115 的 1 rps 限速，
//     真播放的 lazy receive 只能排在它们后面）；排队中的低优先级
//     只保留最新一个，旧的直接丢弃；绝不并发轰 115；
//   - 代理型存储不预取（直链不走 302，预取无收益）。
const (
	embyPrefetchDedupeTTL  = 20 * time.Minute // 略短于 115 直链缓存 25 分钟
	embyPrefetchFailTTL    = 2 * time.Minute
	embyPrefetchMinGap     = 1100 * time.Millisecond // 115 驱动限速 1 次/秒
	embyPrefetchTimeout    = 60 * time.Second        // 含分享挂载 lazy receive 落盘等待
	embyPrefetchMaxPending = 8
	embyPrefetchMaxSeen    = 4096
)

// 预取优先级：详情浏览为低（分享挂载直接跳过），剧集页/PlaybackInfo 为高。
const (
	embyPrefetchPriorityLow = iota
	embyPrefetchPriorityHigh
)

type embyPrefetchJob struct {
	path     string
	ip       string
	header   http.Header
	key      string
	reserved time.Time
	priority int
	seq      uint64
	// delayed 为剧集页推测性预取（首集）：延迟启动，给用户选集留窗口；
	// 期间明确播放意图（PlaybackInfo/取流）到达则直接丢弃，
	// 不与实播抢 115 限速。实测预取首集与实播其他集并发是首播慢主因。
	delayed   bool
	notBefore time.Time
}

var (
	embyPrefetchSeen    = prefetchCache{entries: make(map[string]time.Time)} // key: path + "\x00" + UA -> 过期时间 (time.Time)
	embyPrefetchGapMu   sync.Mutex
	embyPrefetchLastRun time.Time
	embyPrefetchQueueMu sync.Mutex
	embyPrefetchQueue   []embyPrefetchJob
	embyPrefetchWake    = make(chan struct{}, 1)
	embyPrefetchSeq     uint64
	embyPrefetchOnce    sync.Once
	// 正在执行的任务（供高优先级取消低优先级），由 embyPrefetchQueueMu 保护
	embyPrefetchRunningCancel   context.CancelFunc
	embyPrefetchRunningPriority int
	embyPrefetchRunningPath     string
	// 可替换以便单测
	embyPrefetchLazyReceive = ensureEmbyLazyReceiveWithObj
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
func embyPrefetchDefaultLink(c *gin.Context, def *embyPlayTarget, priority int) {
	embyPrefetchDefaultLinkDelayed(c, def, priority, 0)
}

func embyPrefetchDefaultLinkDelayed(c *gin.Context, def *embyPlayTarget, priority int, delay time.Duration) {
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
	embyPrefetchLinkAsyncDelayed(def.RawPath, c.ClientIP(), header, priority, delay)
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

func embyPrefetchLinkAsync(path, ip string, header http.Header, priority int) {
	embyPrefetchLinkAsyncDelayed(path, ip, header, priority, 0)
}

func embyPrefetchLinkAsyncDelayed(path, ip string, header http.Header, priority int, delay time.Duration) {
	// 分享挂载的低优先级（详情批量拉取）不预取：转存要占 115 配额，
	// 浏览几十个条目就会把真播放的 lazy receive 挤到客户端超时之后。
	if priority < embyPrefetchPriorityHigh {
		if storage, _, err := op.GetStorageAndActualPath(path); err == nil {
			if _, isShare := storage.(*share115.Pan115Share); isShare {
				return
			}
		}
	}
	ua := header.Get("User-Agent")
	key := path + "\x00" + ua
	now := time.Now()
	if !embyPrefetchSeen.reserve(key, now) {
		return
	}
	embyPrefetchQueueMu.Lock()
	if priority < embyPrefetchPriorityHigh {
		// 浏览批量拉详情时低优先级连发：只保留最新一个排队，
		// 旧的逐个取链只会挤占 115 限速、拖慢真播放。
		embyPrefetchDropQueuedLocked(func(job embyPrefetchJob) bool {
			return job.priority < embyPrefetchPriorityHigh
		})
	} else {
		if delay == 0 {
			// 明确播放意图到达：丢弃排队中的推测性延迟预取。
			embyPrefetchDropDelayedExceptLocked(path)
		}
		if embyPrefetchRunningCancel != nil &&
			(embyPrefetchRunningPriority < embyPrefetchPriorityHigh || embyPrefetchRunningPath != path) {
			// 高优先级（明确播放意图）到达：取消正在执行的低优先级预取，
			// 或目标已变的推测性预取（如剧集页预取首集、用户改播其他集），
			// 立刻让出 worker 与 115 限速配额，不等它取链/转存完成。
			embyPrefetchRunningCancel()
		}
	}
	if len(embyPrefetchQueue) >= embyPrefetchMaxPending {
		// 队列满：高优先级顶掉最旧的低优先级，低优先级直接丢弃。
		dropped := false
		if priority >= embyPrefetchPriorityHigh {
			for i, job := range embyPrefetchQueue {
				if job.priority < embyPrefetchPriorityHigh {
					embyPrefetchSeen.Delete(job.key)
					embyPrefetchQueue = append(embyPrefetchQueue[:i], embyPrefetchQueue[i+1:]...)
					dropped = true
					break
				}
			}
		}
		if !dropped {
			embyPrefetchQueueMu.Unlock()
			embyPrefetchSeen.Delete(key)
			return
		}
	}
	embyPrefetchSeq++
	embyPrefetchQueue = append(embyPrefetchQueue, embyPrefetchJob{
		path: path, ip: ip, header: header, key: key,
		reserved: now, priority: priority, seq: embyPrefetchSeq,
		delayed: delay > 0, notBefore: now.Add(delay),
	})
	embyPrefetchQueueMu.Unlock()
	embyPrefetchOnce.Do(func() { go embyPrefetchWorker() })
	select {
	case embyPrefetchWake <- struct{}{}:
	default:
	}
}

// embyPrefetchWorker 单 worker 串行执行预取：115 限速 1 rps，
// 并发预取只会互相排队拖长每个 lazy receive；高优先级先于排队中的低优先级。
func embyPrefetchWorker() {
	for {
		embyPrefetchQueueMu.Lock()
		if len(embyPrefetchQueue) == 0 {
			embyPrefetchQueueMu.Unlock()
			<-embyPrefetchWake
			continue
		}
		now := time.Now()
		best := -1
		var earliest time.Time
		for i, job := range embyPrefetchQueue {
			if job.notBefore.After(now) {
				if earliest.IsZero() || job.notBefore.Before(earliest) {
					earliest = job.notBefore
				}
				continue
			}
			if best < 0 || job.priority > embyPrefetchQueue[best].priority ||
				(job.priority == embyPrefetchQueue[best].priority && job.seq < embyPrefetchQueue[best].seq) {
				best = i
			}
		}
		if best < 0 {
			embyPrefetchQueueMu.Unlock()
			select {
			case <-embyPrefetchWake:
			case <-time.After(time.Until(earliest)):
			}
			continue
		}
		job := embyPrefetchQueue[best]
		embyPrefetchQueue = append(embyPrefetchQueue[:best], embyPrefetchQueue[best+1:]...)
		ctx, cancel := context.WithCancel(context.Background())
		embyPrefetchRunningCancel = cancel
		embyPrefetchRunningPriority = job.priority
		embyPrefetchRunningPath = job.path
		embyPrefetchQueueMu.Unlock()
		err := embyPrefetchRun(ctx, job)
		// 必须在 cancel() 前判断是否被抢占取消：cancel 后 ctx.Err()
		// 恒非空，失败冷却分支永远走不到（普通失败也会释放去重位，
		// 详情连发时反复重试失败的预取、挤占 115 限速）。
		cancelled := ctx.Err() != nil
		embyPrefetchQueueMu.Lock()
		embyPrefetchRunningCancel = nil
		embyPrefetchRunningPath = ""
		embyPrefetchQueueMu.Unlock()
		cancel()
		if err != nil {
			embyPrefetchFinishFailed(job, cancelled)
			log.Debugf("emby prefetch link %s failed: %v", job.path, err)
		}
	}
}

// embyPrefetchFinishFailed 处理预取失败后的去重位：被高优先级取消则
// 释放（下次打开详情可重新预取）；普通失败缩短为失败冷却，避免连发重试。
func embyPrefetchFinishFailed(job embyPrefetchJob, cancelled bool) {
	if cancelled {
		embyPrefetchSeen.Delete(job.key)
		return
	}
	embyPrefetchSeen.mu.Lock()
	defer embyPrefetchSeen.mu.Unlock()
	if embyPrefetchSeen.entries[job.key] == job.reserved.Add(embyPrefetchDedupeTTL) {
		embyPrefetchSeen.entries[job.key] = time.Now().Add(embyPrefetchFailTTL)
	}
}

func embyPrefetchRun(parent context.Context, job embyPrefetchJob) error {
	path, ip, header := job.path, job.ip, job.header
	var share *share115.Pan115Share
	if storage, _, err := op.GetStorageAndActualPath(path); err == nil {
		if sh, isShare := storage.(*share115.Pan115Share); isShare {
			share = sh
		} else if common.ShouldProxy(storage, stdpath.Base(path)) {
			return nil
		}
	}
	// 低优先级预取串行且间隔不小于驱动限速，避免与正常播放抢配额；
	// 高优先级是明确播放意图，驱动自身的 1 rps 限速已足够，
	// 再叠一层人为间隔只会把 lazy receive 推过客户端起播超时。
	if job.priority < embyPrefetchPriorityHigh {
		embyPrefetchGapMu.Lock()
		wait := time.Until(embyPrefetchLastRun.Add(embyPrefetchMinGap))
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-parent.Done():
				embyPrefetchGapMu.Unlock()
				return parent.Err()
			}
		}
		embyPrefetchLastRun = time.Now()
		embyPrefetchGapMu.Unlock()
	}

	ctx, cancel := context.WithTimeout(parent, embyPrefetchTimeout)
	defer cancel()
	if share != nil {
		landed, obj, err := embyPrefetchLazyReceive(withLazyPriority(ctx, lazyPriorityPrefetch), path, share)
		if err != nil {
			return err
		}
		path = landed
		if obj != nil {
			// 凭落盘对象直接取链，跳过 fs.Link 按路径逐级列目录。
			if ops, err := media115OpsStorage(); err == nil {
				link, err := ops.Link(ctx, obj, model.LinkArgs{IP: ip, Header: header, Redirect: true})
				if err == nil {
					if link != nil {
						defer link.Close()
					}
					return nil
				}
			}
		}
	}
	return embyPrefetchLink(ctx, path, model.LinkArgs{
		IP:       ip,
		Header:   header,
		Redirect: true,
	})
}

// embyPrefetchDropQueuedLocked 丢弃排队中满足 drop 的任务并释放其
// 去重位，幸存者保持原序。调用方必须持有 embyPrefetchQueueMu。
func embyPrefetchDropQueuedLocked(drop func(embyPrefetchJob) bool) {
	kept := embyPrefetchQueue[:0]
	for _, job := range embyPrefetchQueue {
		if drop(job) {
			embyPrefetchSeen.Delete(job.key)
			continue
		}
		kept = append(kept, job)
	}
	embyPrefetchQueue = kept
}

// embyPrefetchDropDelayedExceptLocked 丢弃排队中的推测性延迟预取，
// 目标集本身（exceptPath）保留：同集预取与实播共用 singleflight。
// 按路径匹配不分 UA。调用方必须持有 embyPrefetchQueueMu。
func embyPrefetchDropDelayedExceptLocked(exceptPath string) {
	embyPrefetchDropQueuedLocked(func(job embyPrefetchJob) bool {
		return job.delayed && job.path != exceptPath
	})
}

// embyPrefetchCancelSpeculative 实播取流前调用：丢弃排队中的推测性
// 延迟预取并取消正在执行的预取，让 115 限速全给实播 lazy/取链。
func embyPrefetchCancelSpeculative(exceptPath string) {
	embyPrefetchQueueMu.Lock()
	defer embyPrefetchQueueMu.Unlock()
	embyPrefetchDropDelayedExceptLocked(exceptPath)
	// 同集预取正在转存时取流会加入同一 singleflight，取消它等于取消实播。
	if embyPrefetchRunningCancel != nil && embyPrefetchRunningPath != exceptPath {
		embyPrefetchRunningCancel()
	}
}
