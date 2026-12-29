package handles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	stdpath "path"
	"strings"
	"sync"
	"time"

	share115 "github.com/OpenListTeam/OpenList/v4/drivers/115_share"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	log "github.com/sirupsen/logrus"
)

const (
	// defaultEmbyLazyReceiveBase 是 lazy receive 默认落盘根目录，位于 115 挂载下。
	defaultEmbyLazyReceiveBase = "/115/_Inbox/lazy-receive"
	// embyLazyReceivePollInterval 与 embyLazyReceivePollTimeout 控制 115 落盘后的
	// 一致性轮询（最多约 60s，间隔 1s；每轮只列一次父目录）。
	embyLazyReceivePollInterval = 1000 * time.Millisecond
	embyLazyReceivePollTimeout  = 60 * time.Second
)

// embyLazyReceiveBase 返回当前配置的 lazy receive 落盘根目录（已规范化）。
func embyLazyReceiveBase() string {
	base := strings.TrimSpace(setting.GetStr(conf.MediaLazyReceiveBase, defaultEmbyLazyReceiveBase))
	if base == "" {
		base = defaultEmbyLazyReceiveBase
	}
	return utils.FixAndCleanPath(base)
}

// lazyReceiveFallbackBase 返回落盘失败时的兜底根目录：同一物理目录经
// 配置的 115 cookie ops 挂载访问（双挂载时 /115/... -> /115-ops/...）。
// cookie-only（ops 挂载即 /115）时兜底与主路径相同，返回空表示无兜底；
// 非 /115 前缀时同样无兜底。
func lazyReceiveFallbackBase(base string) string {
	base = utils.FixAndCleanPath(base)
	ops := media115OpsMountPath()
	if ops == "/115" {
		return ""
	}
	if base == "/115" {
		return ops
	}
	if strings.HasPrefix(base, "/115/") {
		return ops + strings.TrimPrefix(base, "/115")
	}
	return ""
}

// lazyReceiveDeps 是 lazy receive 核心逻辑的可注入依赖，便于单元测试。
type lazyReceiveDeps struct {
	getSource     func(ctx context.Context, rawPath string) (model.Obj, error)
	getExisting   func(ctx context.Context, path string) (model.Obj, error)
	makeDir       func(ctx context.Context, path string) error
	resolveTarget func(ctx context.Context, path string) (model.Obj, error)
	shareReceive  func(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error
	// listDir 强制刷新并列出父目录，用于大小写不敏感地确认落盘文件：
	// 115 转存会把源文件扩展名改小写（如 .MP4 -> .mp4），按源路径精确
	// 查找永远找不到已落盘文件。
	listDir func(ctx context.Context, path string) ([]model.Obj, error)
	// resolveParent 按 cid 缓存逐级解析/创建落盘父目录并返回其 cid，
	// 避免 op.Get/fs.MakeDir 按路径逐级列目录（每级一次 115 调用、
	// 1 rps 串行，深层目录首播要等数秒）。为空时回落旧路径。
	resolveParent func(ctx context.Context, parent string) (string, error)
	// listDirByCID 按父目录 cid 列目录确认落盘，不再按路径走一遍。
	listDirByCID func(ctx context.Context, cid string) ([]model.Obj, error)
	pollInterval time.Duration
	pollTimeout  time.Duration
	// base 为空时使用设置项 media_lazy_receive_base（默认 defaultEmbyLazyReceiveBase）。
	base string
}

// defaultLazyReceiveDeps 返回接入真实 fs / op / 115 ops 挂载的依赖实现。
func defaultLazyReceiveDeps() lazyReceiveDeps {
	return lazyReceiveDeps{
		getSource: func(ctx context.Context, rawPath string) (model.Obj, error) {
			return fs.Get(ctx, rawPath, &fs.GetArgs{NoLog: true})
		},
		getExisting: func(ctx context.Context, path string) (model.Obj, error) {
			return fs.Get(ctx, path, &fs.GetArgs{NoLog: true})
		},
		makeDir: func(ctx context.Context, path string) error {
			return fs.MakeDir(ctx, path)
		},
		resolveTarget: resolveShareSaveTarget,
		shareReceive: func(ctx context.Context, shareCode, receiveCode string, fileIDs []string, cid string) error {
			ops, err := media115OpsStorage()
			if err != nil {
				return err
			}
			return ops.ShareReceive(ctx, shareCode, receiveCode, fileIDs, cid)
		},
		listDir: func(ctx context.Context, path string) ([]model.Obj, error) {
			return fs.List(ctx, path, &fs.ListArgs{Refresh: true, NoLog: true})
		},
		resolveParent: resolveLazyParentCID,
		listDirByCID: func(ctx context.Context, cid string) ([]model.Obj, error) {
			ops, err := media115OpsStorage()
			if err != nil {
				return nil, err
			}
			return ops.List(ctx, &model.Object{ID: cid, IsFolder: true}, model.ListArgs{Refresh: true})
		},
		pollInterval: embyLazyReceivePollInterval,
		pollTimeout:  embyLazyReceivePollTimeout,
	}
}

// lazyReceiveTargetPath 根据落盘根目录、分享挂载路径、shareCode 与源文件虚拟路径
// 构造确定性落盘路径：
// <base>/<shareCode>/<源文件所在目录的哈希>/<文件名>。
// 不再镜像源目录结构：深层目录首播时逐级 resolve/mkdir 每级一次
// 115 调用（1 rps 串行），实测仅目录解析就占首播数秒、超过
// Filmly 起播超时。哈希目录一层搞定，同季各集共用同一落盘目录。
// 只做路径拼接与清理，不做 URL 编码，保留文件名中的特殊字符。
func lazyReceiveTargetPath(base, mountPath, shareCode, rawPath string) (string, error) {
	mount := utils.FixAndCleanPath(mountPath)
	raw := utils.FixAndCleanPath(rawPath)
	var rel string
	if mount == "/" {
		rel = strings.TrimPrefix(raw, "/")
	} else {
		if !strings.HasPrefix(raw, mount+"/") {
			return "", fmt.Errorf("path %q is not under share mount %q", rawPath, mountPath)
		}
		rel = strings.TrimPrefix(raw, mount+"/")
	}
	if rel == "" {
		return "", fmt.Errorf("empty relative path for %q", rawPath)
	}
	if shareCode == "" {
		return "", fmt.Errorf("empty share code")
	}
	sum := sha256.Sum256([]byte(stdpath.Dir(rel)))
	return stdpath.Join(utils.FixAndCleanPath(base), shareCode, hex.EncodeToString(sum[:8]), stdpath.Base(rel)), nil
}

// lazyReceiveFileReady 判断落盘文件是否可用：非目录且大小 > 0，或与源文件大小一致。
// srcSize < 0 表示尚未获取源文件大小，只按大小 > 0 判断。
func lazyReceiveFileReady(obj model.Obj, srcSize int64) bool {
	if obj == nil || obj.IsDir() {
		return false
	}
	if obj.GetSize() > 0 {
		return true
	}
	return srcSize >= 0 && obj.GetSize() == srcSize
}

// lazy 优先级：预取是推测性的，实播取流是明确意图。
// 实播到达时取消正在进行的预取 lazy，避免两者并发挤 115 的
// 1 rps 限速（实测预取 E01 与实播 E05 并发，解析耗时翻倍且
// 同目录 mkdir 竞态直接 502）。
const (
	lazyPriorityPrefetch = 1
	lazyPriorityStream   = 2
)

type lazyPriorityCtxKey struct{}

func withLazyPriority(ctx context.Context, priority int) context.Context {
	return context.WithValue(ctx, lazyPriorityCtxKey{}, priority)
}

func lazyPriorityOf(ctx context.Context) int {
	if v, ok := ctx.Value(lazyPriorityCtxKey{}).(int); ok {
		return v
	}
	return lazyPriorityStream
}

// lazyReceiveCall 表示一次进行中的 lazy receive 调用，供并发等待者复用结果。
type lazyReceiveCall struct {
	done     chan struct{}
	path     string
	obj      model.Obj
	err      error
	cancel   context.CancelFunc
	priority int
}

var lazyReceiveGroup = struct {
	mu    sync.Mutex
	calls map[string]*lazyReceiveCall
}{calls: make(map[string]*lazyReceiveCall)}

// lazyReceiveOnce 按 key 做进程内 singleflight：同一 key 同时只执行一次 fn，
// 等待者复用结果；调用结束后从 map 移除，失败不会被缓存，下次可重试。
func lazyReceiveOnce(ctx context.Context, key string, fn func(context.Context) (string, model.Obj, error)) (string, model.Obj, error) {
	priority := lazyPriorityOf(ctx)
	lazyReceiveGroup.mu.Lock()
	if call, ok := lazyReceiveGroup.calls[key]; ok {
		lazyReceiveGroup.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil && ctx.Err() == nil && priority > call.priority {
				// 加入的低优先级调用被取消（如预取被实播抢占）：
				// 以自身优先级重新发起，不把取消错误抛给实播。
				return lazyReceiveOnce(ctx, key, fn)
			}
			return call.path, call.obj, call.err
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}
	}
	// 高优先级（实播）取消低优先级（预取）的进行中调用，让出限速配额。
	for _, other := range lazyReceiveGroup.calls {
		if other.priority < priority && other.cancel != nil {
			other.cancel()
		}
	}
	callCtx, cancel := context.WithCancel(ctx)
	call := &lazyReceiveCall{done: make(chan struct{}), cancel: cancel, priority: priority}
	lazyReceiveGroup.calls[key] = call
	lazyReceiveGroup.mu.Unlock()

	path, obj, err := fn(callCtx)
	cancel()

	call.path, call.obj, call.err = path, obj, err
	lazyReceiveGroup.mu.Lock()
	delete(lazyReceiveGroup.calls, key)
	close(call.done)
	lazyReceiveGroup.mu.Unlock()
	return path, obj, err
}

// lazyReceiveFile 是 lazy receive 核心逻辑：检查目标是否已落盘，否则取源文件 ID，
// 经 115 ops 挂载原生转存单文件到确定性目标目录，并轮询确认落盘。
// 单次调用内不循环重试 receive；失败直接返回错误。
func lazyReceiveFile(ctx context.Context, rawPath, mountPath, shareCode, receiveCode string, deps lazyReceiveDeps) (string, error) {
	path, _, err := lazyReceiveFileWithObj(ctx, rawPath, mountPath, shareCode, receiveCode, deps)
	return path, err
}

// lazyReceiveFileWithObj 同 lazyReceiveFile，额外返回落盘文件对象：
// 调用方凭它直接向 115 驱动取直链，不再 fs.Link 按路径逐级列目录
// （op 目录缓存冷时每级一次 115 调用，实测取链再等数秒）。
func lazyReceiveFileWithObj(ctx context.Context, rawPath, mountPath, shareCode, receiveCode string, deps lazyReceiveDeps) (string, model.Obj, error) {
	base := deps.base
	if base == "" {
		base = embyLazyReceiveBase()
	}
	dstPath, err := lazyReceiveTargetPath(base, mountPath, shareCode, rawPath)
	if err != nil {
		return "", nil, fmt.Errorf("lazy receive: %w", err)
	}
	fileName := stdpath.Base(dstPath)
	key := shareCode + "|" + dstPath
	// 已落盘路径缓存：重复取流跳过逐次 115 存在性检查（1 rps 串行，
	// 冷缓存时单次检查可达数秒，足以触发客户端起播超时）。
	if landed, obj, ok := lazyLandedCacheGet(key); ok {
		return landed, obj, nil
	}
	path, obj, err := lazyReceiveOnce(ctx, key, func(ctx context.Context) (string, model.Obj, error) {
		path, obj, err := lazyReceiveAttempt(ctx, rawPath, dstPath, shareCode, receiveCode, fileName, deps)
		if err == nil {
			return path, obj, nil
		}
		// 主落盘根不可用时（如存储初始化失败，mkdir code: 0），
		// 经 ops 挂载的同一物理目录重试一次，避免分享条目整体 502。
		if fb := lazyReceiveFallbackBase(base); fb != "" && (strings.Contains(err.Error(), "mkdir") || strings.Contains(err.Error(), "resolve target")) {
			altPath, altErr := lazyReceiveTargetPath(fb, mountPath, shareCode, rawPath)
			if altErr == nil && altPath != dstPath {
				log.Warnf("[emby-lazy-receive] primary base failed, retry via ops mount")
				return lazyReceiveAttempt(ctx, rawPath, altPath, shareCode, receiveCode, fileName, deps)
			}
		}
		return "", nil, err
	})
	if err == nil {
		lazyLandedCachePut(key, path, obj)
	}
	return path, obj, err
}

// 落盘路径缓存（进程内，30 分钟）：落盘文件被外部删除时最迟半小时后
// 重新检查；期间取流直链失败会回落签名直链，与改动前行为一致。
const lazyLandedCacheTTL = 30 * time.Minute

var lazyLandedCache = struct {
	sync.Mutex
	entries map[string]struct {
		path   string
		obj    model.Obj
		expiry time.Time
	}
}{entries: make(map[string]struct {
	path   string
	obj    model.Obj
	expiry time.Time
})}

func lazyLandedCacheGet(key string) (string, model.Obj, bool) {
	lazyLandedCache.Lock()
	defer lazyLandedCache.Unlock()
	e, ok := lazyLandedCache.entries[key]
	if !ok || time.Now().After(e.expiry) {
		return "", nil, false
	}
	return e.path, e.obj, true
}

func lazyLandedCachePut(key, path string, obj model.Obj) {
	lazyLandedCache.Lock()
	defer lazyLandedCache.Unlock()
	if len(lazyLandedCache.entries) >= 4096 {
		now := time.Now()
		for k, e := range lazyLandedCache.entries {
			if now.After(e.expiry) {
				delete(lazyLandedCache.entries, k)
			}
		}
	}
	lazyLandedCache.entries[key] = struct {
		path   string
		obj    model.Obj
		expiry time.Time
	}{path, obj, time.Now().Add(lazyLandedCacheTTL)}
}

// 落盘父目录 cid 缓存（进程内 6 小时）：同一季后续集跳过 mkdir/resolve，
// 每集只剩 receive + 一次父目录确认两次 115 调用。
const lazyParentCIDTTL = 6 * time.Hour

var lazyParentCIDCache = struct {
	sync.Mutex
	entries map[string]struct {
		cid    string
		expiry time.Time
	}
}{entries: make(map[string]struct {
	cid    string
	expiry time.Time
})}

var lazyParentCIDLoadOnce sync.Once
var lazyParentCIDSaveTimer *time.Timer

// 祖先 cid 跨重启持久化：重启后首播否则要逐级列目录重建缓存
// （实测冷缓存解析 3.3s），cid 本身长期稳定，目录被删时
// receive 失败路径会清缓存并同步持久化。
func lazyParentCIDLoad() {
	raw := setting.GetStr(conf.MediaLazyCIDCache)
	if raw == "" {
		return
	}
	var entries map[string]string
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return
	}
	lazyParentCIDCache.Lock()
	defer lazyParentCIDCache.Unlock()
	for k, cid := range entries {
		if cid != "" {
			lazyParentCIDCache.entries[k] = struct {
				cid    string
				expiry time.Time
			}{cid, time.Now().Add(lazyParentCIDTTL)}
		}
	}
}

func lazyParentCIDPersistLocked() {
	if lazyParentCIDSaveTimer != nil {
		lazyParentCIDSaveTimer.Stop()
	}
	lazyParentCIDSaveTimer = time.AfterFunc(2*time.Second, func() {
		lazyParentCIDCache.Lock()
		entries := make(map[string]string, len(lazyParentCIDCache.entries))
		for k, e := range lazyParentCIDCache.entries {
			entries[k] = e.cid
		}
		lazyParentCIDCache.Unlock()
		data, err := json.Marshal(entries)
		if err != nil {
			return
		}
		// 直写 db 而非 op.SaveSettingItem：后者每次保存都
		// SettingCacheUpdate 清空全部 op 缓存（目录/直链/用户/设置），
		// cid 缓存一更新就把首播刚暖好的目录缓存打冷。此键唯一读者是
		// 启动后 lazyParentCIDLoad 一次性加载，无 hook、无需失效通知。
		_ = db.SaveSettingItem(&model.SettingItem{
			Key:   conf.MediaLazyCIDCache,
			Value: string(data),
			Type:  conf.TypeText,
			Group: model.SINGLE,
			Flag:  model.PRIVATE,
		})
	})
}

func lazyParentCIDGet(parent string) (string, bool) {
	lazyParentCIDLoadOnce.Do(lazyParentCIDLoad)
	lazyParentCIDCache.Lock()
	defer lazyParentCIDCache.Unlock()
	e, ok := lazyParentCIDCache.entries[parent]
	if !ok || time.Now().After(e.expiry) {
		return "", false
	}
	return e.cid, true
}

func lazyParentCIDPut(parent, cid string) {
	if cid == "" {
		return
	}
	lazyParentCIDCache.Lock()
	defer lazyParentCIDCache.Unlock()
	if len(lazyParentCIDCache.entries) >= 4096 {
		now := time.Now()
		for k, e := range lazyParentCIDCache.entries {
			if now.After(e.expiry) {
				delete(lazyParentCIDCache.entries, k)
			}
		}
	}
	lazyParentCIDCache.entries[parent] = struct {
		cid    string
		expiry time.Time
	}{cid, time.Now().Add(lazyParentCIDTTL)}
	lazyParentCIDPersistLocked()
}

func lazyParentCIDDelete(parent string) {
	lazyParentCIDCache.Lock()
	defer lazyParentCIDCache.Unlock()
	delete(lazyParentCIDCache.entries, parent)
	lazyParentCIDPersistLocked()
}

func lazyReceiveAttempt(ctx context.Context, rawPath, dstPath, shareCode, receiveCode, fileName string, deps lazyReceiveDeps) (string, model.Obj, error) {
	attemptStart := time.Now()
	log.Info("[emby-lazy-receive] start")
	parent := stdpath.Dir(dstPath)
	// 源文件 ID（分享挂载）与落盘父目录解析（cookie 挂载）走不同限速器，并行做。
	type srcResult struct {
		obj model.Obj
		err error
	}
	srcCh := make(chan srcResult, 1)
	go func() {
		obj, err := deps.getSource(ctx, rawPath)
		srcCh <- srcResult{obj, err}
	}()
	cid, cidCached := lazyParentCIDGet(parent)
	var cidErr error
	if !cidCached && deps.resolveParent != nil {
		if resolved, err := deps.resolveParent(ctx, parent); err == nil && resolved != "" {
			cid = resolved
			lazyParentCIDPut(parent, cid)
		} else if err != nil {
			cidErr = fmt.Errorf("lazy receive: resolve target dir %q: %w", parent, err)
		}
	} else if !cidCached {
		// 先 resolve：父目录已存在时一次调用拿到 cid；不存在才 mkdir 后再 resolve。
		// 不再预先 getExisting/列目录查已落盘——重复 receive 时 115 直接报错，
		// 随后一次父目录列表确认即可，首播少两次串行 115 调用。
		if target, err := deps.resolveTarget(ctx, parent); err == nil && target.GetID() != "" {
			cid = target.GetID()
		} else if err := deps.makeDir(ctx, parent); err != nil {
			cidErr = fmt.Errorf("lazy receive: mkdir %q: %w", parent, err)
		} else if target, err := deps.resolveTarget(ctx, parent); err != nil {
			cidErr = fmt.Errorf("lazy receive: resolve target dir %q: %w", parent, err)
		} else if target.GetID() == "" {
			cidErr = fmt.Errorf("lazy receive: resolve target dir %q: empty id", parent)
		} else {
			cid = target.GetID()
		}
		if cid != "" {
			lazyParentCIDPut(parent, cid)
		}
	}
	src := <-srcCh
	if src.err != nil {
		return "", nil, fmt.Errorf("lazy receive: get source %q: %w", rawPath, src.err)
	}
	srcObj := src.obj
	if srcObj == nil || srcObj.IsDir() {
		return "", nil, fmt.Errorf("lazy receive: source %q is not a file", rawPath)
	}
	if srcObj.GetID() == "" {
		return "", nil, fmt.Errorf("lazy receive: source %q has empty id", rawPath)
	}
	if cidErr != nil {
		return "", nil, cidErr
	}

	// resolve/source 阶段耗时单独记录：此前 start 日志打在 receive 前，
	// 目录解析占的数秒在日志里不可见，误判为转存本身慢。
	log.Infof("[emby-lazy-receive] resolved cost=%s", time.Since(attemptStart).Round(time.Millisecond))
	start := attemptStart
	fail := func(err error) (string, model.Obj, error) {
		log.Warnf("[emby-lazy-receive] failed cost=%s", time.Since(start).Round(time.Millisecond))
		return "", nil, err
	}
	if err := deps.shareReceive(ctx, shareCode, receiveCode, []string{srcObj.GetID()}, cid); err != nil {
		// 已落盘文件重复 receive 时 115 报错；落盘文件在则直接复用
		// （含扩展名被改小写的情况，大小写不敏感匹配）。
		if landed, obj := findLandedInParent(ctx, dstPath, cid, srcObj.GetSize(), deps); landed != "" {
			log.Infof("[emby-lazy-receive] success cost=%s", time.Since(start).Round(time.Millisecond))
			return landed, obj, nil
		}
		if cidCached {
			// 缓存 cid 可能已失效（目录被删）：清掉，下次重新解析。
			lazyParentCIDDelete(parent)
		}
		return fail(fmt.Errorf("lazy receive: receive share_code=%s file=%q: %w", shareCode, fileName, err))
	}
	landed, obj, err := waitForLazyReceiveFile(ctx, dstPath, cid, srcObj.GetSize(), deps)
	if err != nil {
		return fail(err)
	}
	log.Infof("[emby-lazy-receive] success cost=%s", time.Since(start).Round(time.Millisecond))
	return landed, obj, nil
}

// findLandedInParent 一次父目录列表（强制刷新）大小写不敏感地找已落盘文件，
// 返回实际路径。无 listDir 时回落精确 getExisting（单测注入路径）。
func findLandedInParent(ctx context.Context, dstPath, cid string, srcSize int64, deps lazyReceiveDeps) (string, model.Obj) {
	if cid != "" && deps.listDirByCID != nil {
		objs, err := deps.listDirByCID(ctx, cid)
		if err != nil {
			return "", nil
		}
		return matchLandedObj(objs, dstPath, srcSize)
	}
	if deps.listDir == nil {
		if obj, err := deps.getExisting(ctx, dstPath); err == nil && lazyReceiveFileReady(obj, srcSize) {
			return dstPath, obj
		}
		return "", nil
	}
	parent := stdpath.Dir(dstPath)
	objs, err := deps.listDir(ctx, parent)
	if err != nil {
		return "", nil
	}
	return matchLandedObj(objs, dstPath, srcSize)
}

func matchLandedObj(objs []model.Obj, dstPath string, srcSize int64) (string, model.Obj) {
	parent := stdpath.Dir(dstPath)
	var fallback string
	var fallbackObj model.Obj
	for _, obj := range objs {
		if obj == nil || !strings.EqualFold(obj.GetName(), stdpath.Base(dstPath)) {
			continue
		}
		if !lazyReceiveFileReady(obj, srcSize) {
			continue
		}
		if srcSize > 0 && obj.GetSize() == srcSize {
			return stdpath.Join(parent, obj.GetName()), obj
		}
		if fallback == "" {
			fallback = stdpath.Join(parent, obj.GetName())
			fallbackObj = obj
		}
	}
	return fallback, fallbackObj
}

// waitForLazyReceiveFile 轮询确认目标文件已落盘，返回实际落盘路径
// （115 可能把扩展名改小写，与 dstPath 大小写不同），尊重 ctx 取消与超时。
// 每轮只列一次父目录，不再 refresh+get+case 三连调用挤 1 rps 配额。
func waitForLazyReceiveFile(ctx context.Context, dstPath, cid string, srcSize int64, deps lazyReceiveDeps) (string, model.Obj, error) {
	timeout := deps.pollTimeout
	if timeout <= 0 {
		timeout = embyLazyReceivePollTimeout
	}
	interval := deps.pollInterval
	if interval <= 0 {
		interval = embyLazyReceivePollInterval
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if landed, obj := findLandedInParent(waitCtx, dstPath, cid, srcSize, deps); landed != "" {
			return landed, obj, nil
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return "", nil, fmt.Errorf("lazy receive: waiting for %q: %w", dstPath, ctx.Err())
			}
			return "", nil, fmt.Errorf("lazy receive: target %q not found within %s", dstPath, timeout)
		case <-ticker.C:
		}
	}
}

// resolveLazyParentCID 按祖先 cid 缓存逐级解析/创建落盘父目录：
// 缓存命中的祖先零调用，未命中的每级只列一次父目录（按 cid 直列，
// 不走 op.Get 的路径递归），缺失时按 cid 直接 mkdir。
// 此前 resolve+mkdir 按路径走，深层新目录要 5-6 次串行 115 调用。
func resolveLazyParentCID(ctx context.Context, parent string) (string, error) {
	ops, err := media115OpsStorage()
	if err != nil {
		return "", err
	}
	mount := media115OpsMountPath()
	parent = utils.FixAndCleanPath(parent)
	if parent != mount && !strings.HasPrefix(parent, mount+"/") {
		// 落盘根不在 ops 挂载下（如兜底挂载）：回落旧路径解析。
		target, err := resolveShareSaveTarget(ctx, parent)
		if err != nil {
			if mkErr := fs.MakeDir(ctx, parent); mkErr != nil {
				return "", mkErr
			}
			target, err = resolveShareSaveTarget(ctx, parent)
			if err != nil {
				return "", err
			}
		}
		return target.GetID(), nil
	}
	cid := ops.RootFolderID
	if cid == "" {
		cid = "0"
	}
	rel := strings.Trim(strings.TrimPrefix(parent, mount), "/")
	if rel == "" {
		return cid, nil
	}
	prefix := mount
	for _, comp := range strings.Split(rel, "/") {
		prefix = stdpath.Join(prefix, comp)
		if cached, ok := lazyParentCIDGet(prefix); ok {
			cid = cached
			continue
		}
		next, err := findOrMakeChildDir(ctx, ops, cid, comp)
		if err != nil {
			return "", err
		}
		cid = next
		lazyParentCIDPut(prefix, cid)
	}
	return cid, nil
}

type lazyDirLister interface {
	List(ctx context.Context, dir model.Obj, args model.ListArgs) ([]model.Obj, error)
	MakeDir(ctx context.Context, parentDir model.Obj, dirName string) (model.Obj, error)
}

// findChildDirID 在目录列表中找名为 name 的子目录 id，未找到返回空。
func findChildDirID(objs []model.Obj, name string) string {
	for _, obj := range objs {
		if obj != nil && obj.IsDir() && obj.GetName() == name && obj.GetID() != "" {
			return obj.GetID()
		}
	}
	return ""
}

func findOrMakeChildDir(ctx context.Context, ops lazyDirLister, parentCID, name string) (string, error) {
	parentObj := &model.Object{ID: parentCID, IsFolder: true}
	objs, err := ops.List(ctx, parentObj, model.ListArgs{Refresh: true})
	if err != nil {
		return "", err
	}
	if id := findChildDirID(objs, name); id != "" {
		return id, nil
	}
	created, err := ops.MakeDir(ctx, parentObj, name)
	if err != nil {
		// 并发 lazy 同建一目录时一方报错：复查父目录，已建好则复用。
		if objs, listErr := ops.List(ctx, parentObj, model.ListArgs{Refresh: true}); listErr == nil {
			if id := findChildDirID(objs, name); id != "" {
				return id, nil
			}
		}
		return "", err
	}
	if created != nil && created.GetID() != "" {
		return created.GetID(), nil
	}
	// 驱动 mkdir 后取新目录信息失败时返回 (nil, nil)：再列一次父目录确认。
	objs, err = ops.List(ctx, parentObj, model.ListArgs{Refresh: true})
	if err != nil {
		return "", err
	}
	if id := findChildDirID(objs, name); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("mkdir %q: created dir not found", name)
}

// getShareSourceByTraversal 按祖先 ID 缓存逐级列分享目录定位源文件：
// 此前 fs.Get 按路径递归，每级一次分享列表（1 rps 串行）；
// 祖先 ID 缓存后同剧后续集只列一集所在目录一次。
var shareSourceObjCache = struct {
	sync.Mutex
	entries map[string]struct {
		obj    model.Obj
		expiry time.Time
	}
}{entries: make(map[string]struct {
	obj    model.Obj
	expiry time.Time
})}

func getShareSourceByTraversal(ctx context.Context, share *share115.Pan115Share, mountPath, rawPath string) (model.Obj, error) {
	cacheKey := share.Addition.ShareCode + ":" + utils.FixAndCleanPath(rawPath)
	shareSourceObjCache.Lock()
	if e, ok := shareSourceObjCache.entries[cacheKey]; ok && time.Now().Before(e.expiry) {
		shareSourceObjCache.Unlock()
		return e.obj, nil
	}
	shareSourceObjCache.Unlock()
	mount := utils.FixAndCleanPath(mountPath)
	raw := utils.FixAndCleanPath(rawPath)
	if !strings.HasPrefix(raw, mount+"/") {
		return fs.Get(ctx, rawPath, &fs.GetArgs{NoLog: true})
	}
	rel := strings.TrimPrefix(raw, mount+"/")
	comps := strings.Split(rel, "/")
	id := share.RootFolderID
	prefix := mount
	for i, comp := range comps {
		last := i == len(comps)-1
		prefix = stdpath.Join(prefix, comp)
		cacheKey := "share-src:" + share.Addition.ShareCode + ":" + prefix
		if !last {
			if cached, ok := lazyParentCIDGet(cacheKey); ok {
				id = cached
				continue
			}
		}
		objs, err := share.List(ctx, &model.Object{ID: id, IsFolder: true}, model.ListArgs{Refresh: true})
		if err != nil {
			return nil, err
		}
		var found model.Obj
		for _, obj := range objs {
			if obj == nil {
				continue
			}
			if last && !obj.IsDir() && obj.GetID() != "" {
				// 同目录兄弟文件 ID 一并缓存：同季后续集源定位零调用。
				shareSourceObjCache.Lock()
				if len(shareSourceObjCache.entries) >= 8192 {
					shareSourceObjCache.entries = make(map[string]struct {
						obj    model.Obj
						expiry time.Time
					})
				}
				shareSourceObjCache.entries[share.Addition.ShareCode+":"+stdpath.Join(stdpath.Dir(raw), obj.GetName())] = struct {
					obj    model.Obj
					expiry time.Time
				}{obj, time.Now().Add(lazyParentCIDTTL)}
				shareSourceObjCache.Unlock()
			}
			if obj.GetName() == comp {
				found = obj
			}
		}
		if found == nil {
			return nil, fmt.Errorf("source %q not found in share", rawPath)
		}
		if last {
			return found, nil
		}
		if !found.IsDir() || found.GetID() == "" {
			return nil, fmt.Errorf("source %q: %q is not a directory", rawPath, comp)
		}
		id = found.GetID()
		lazyParentCIDPut(cacheKey, id)
	}
	return nil, fmt.Errorf("source %q not found in share", rawPath)
}

// ensureEmbyLazyReceiveWithObj 对 115 Share 挂载上的播放目标执行
// lazy receive，返回实际用于取流的落盘路径与落盘对象。
// 非 115 Share 存储由调用方判断，不走此函数。
func ensureEmbyLazyReceiveWithObj(ctx context.Context, rawPath string, share *share115.Pan115Share) (string, model.Obj, error) {
	if share == nil {
		return rawPath, nil, nil
	}
	mountPath := utils.GetActualMountPath(utils.FixAndCleanPath(share.GetStorage().MountPath))
	deps := defaultLazyReceiveDeps()
	deps.getSource = func(ctx context.Context, rawPath string) (model.Obj, error) {
		return getShareSourceByTraversal(ctx, share, mountPath, rawPath)
	}
	return lazyReceiveFileWithObj(ctx, rawPath, mountPath, share.Addition.ShareCode, share.Addition.ReceiveCode, deps)
}
