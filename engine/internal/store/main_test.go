package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"
	"time"
)

// 测试不许碰用户真实的缓存目录。
//
// 不带 FATHOM_CACHE_DIR 直接跑 go test 时，测试里建的临时仓库会被写进 ~/Library/Caches/fathom
// 和「最近打开」列表：页面的仓库下拉、首页的最近打开都会冒出一堆临时目录，谁跑一次全量测试就多几条。
// 会碰到缓存的几个包（store、snapshot、index、server、fathomctl）的 TestMain 都是这一段。
// 测试文件没法跨包共用，只能各放一份，改的时候五处一起改。
//
// 两道防线：
//
//  1. 没设 FATHOM_CACHE_DIR 就设成一个临时目录，跑完删掉。显式设了的照旧，CI 和 Agent 都是指定了的。
//  2. 启动时记下用户真实缓存目录的样子，退出前比一次（见 seeUserCache）。它守的是有人绕过环境变量、
//     直接往默认目录里写的情况：多一个文件、多一条「最近打开」都会让这次 go test 失败，并说出是哪一条。

func TestMain(m *testing.M) {
	before := seeUserCache()
	cleanup := useTempCacheIfUnset()
	code := m.Run()
	cleanup()
	if changes := cacheChanges(before, seeUserCache()); len(changes) > 0 {
		fmt.Fprintln(os.Stderr, "测试跑完，用户真实的缓存目录变了。要么有测试绕过了 FATHOM_CACHE_DIR、直接往默认目录里写，要么正好有人在用地图服务打开了别的仓库：")
		for _, c := range changes {
			fmt.Fprintln(os.Stderr, "   ", c)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

// useTempCacheIfUnset 在 FATHOM_CACHE_DIR 没设的时候把它指到一个临时目录，返回清理函数。
func useTempCacheIfUnset() (cleanup func()) {
	if os.Getenv("FATHOM_CACHE_DIR") != "" {
		return func() {}
	}
	dir, err := os.MkdirTemp("", "fathom-test-cache-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "建测试用的缓存目录失败:", err)
		os.Exit(1)
	}
	os.Setenv("FATHOM_CACHE_DIR", dir)
	return func() { _ = os.RemoveAll(dir) }
}

// userCache 是用户真实缓存目录某一刻的样子。
type userCache struct {
	dir     string    // 默认的缓存目录：不考虑 FATHOM_CACHE_DIR 时的那一个
	exists  bool      // 这个目录在不在
	modTime time.Time // repos.json 的修改时间
	lines   []string  // 「最近打开」里的每一条，和目录下的每个文件、子目录
}

// seeUserCache 记下用户真实缓存目录现在的样子。
//
// 判据只看条目，不看 LastUsed 和修改时间：正在用的地图服务每打开一次仓库都会重写它们，
// 拿修改时间当判据会把用户自己的操作算到测试头上。修改时间另留着，只为在条目没变时提一句。
func seeUserCache() userCache {
	u := userCache{dir: defaultCacheDir()}
	if u.dir == "" {
		return u
	}
	des, err := os.ReadDir(u.dir)
	if err != nil {
		return u
	}
	u.exists = true
	for _, de := range des {
		u.lines = append(u.lines, "缓存目录里的 "+de.Name())
		if de.Name() != reposFile {
			continue
		}
		if info, err := de.Info(); err == nil {
			u.modTime = info.ModTime()
		}
		var repos map[string]struct{ Path string }
		if b, err := os.ReadFile(filepath.Join(u.dir, de.Name())); err == nil && json.Unmarshal(b, &repos) == nil {
			for _, r := range repos {
				u.lines = append(u.lines, "最近打开里的 "+r.Path)
			}
		}
	}
	sort.Strings(u.lines)
	return u
}

// defaultCacheDir 是不考虑 FATHOM_CACHE_DIR 时的缓存目录，也就是用户真实的那个。
func defaultCacheDir() string {
	set := os.Getenv("FATHOM_CACHE_DIR")
	os.Unsetenv("FATHOM_CACHE_DIR")
	dir, err := CacheDir()
	os.Setenv("FATHOM_CACHE_DIR", set)
	if err != nil {
		return ""
	}
	return dir
}

// cacheChanges 列出用户真实缓存目录前后不一样的地方。
func cacheChanges(before, after userCache) []string {
	var out []string
	switch {
	case !before.exists && after.exists:
		out = append(out, "缓存目录 "+before.dir+" 原来不存在，被建出来了")
	case before.exists && !after.exists:
		out = append(out, "缓存目录 "+before.dir+" 被删掉了")
	case !before.exists:
		return nil
	}
	for _, l := range after.lines {
		if !slices.Contains(before.lines, l) {
			out = append(out, "多了："+l)
		}
	}
	for _, l := range before.lines {
		if !slices.Contains(after.lines, l) {
			out = append(out, "少了："+l)
		}
	}
	if len(out) == 0 && !before.modTime.Equal(after.modTime) {
		fmt.Fprintf(os.Stderr, "提示：%s 在测试期间被重写过，条目没变。正在用的地图服务每打开一次仓库都会重写它。\n",
			filepath.Join(before.dir, reposFile))
	}
	return out
}
