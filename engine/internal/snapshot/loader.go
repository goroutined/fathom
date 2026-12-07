// Package snapshot 负责把仓库变成图，并管好两种快照。
//
// 工作区快照按内容指纹缓存：文件没变就直接读库，变了才重新索引。
// 提交快照按 commit 缓存：切基线时第一次要在临时 worktree 里索引，之后直接读库。
// 两种都落在用户缓存目录，和仓库解耦；页面上每次刷新都会走一遍这里，
// 所以「模型改了代码，刷新就能看到」不需要重启服务。
package snapshot

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/engine/internal/index"
	"github.com/goroutined/fathom/engine/internal/store"
	"github.com/goroutined/fathom/schema"
)

// 快照保留数。提交快照是各个基线，切来切去都会用到，留多一点；
// 工作区快照只对当前指纹有意义，留两份够回退。
const (
	commitKeep   = 8
	worktreeKeep = 2
)

// Loader 加载一个仓库的图。同一个 Loader 一次只索引一个仓库：
// 索引是 CPU 密集的，并行只会互相拖慢，还会让同一份快照写两遍。
type Loader struct {
	src index.Source
	mu  sync.Mutex
}

// New 建一个用指定语言插件的加载器。
func New(src index.Source) *Loader { return &Loader{src: src} }

// Result 是一次工作区加载的结果和它的来路，诊断输出用。
type Result struct {
	Graph   *schema.Graph
	Info    git.Info
	Source  string        // 「缓存命中」或「重新索引」
	Elapsed time.Duration // 读库或索引的耗时
	SaveDur time.Duration // 写库的耗时
}

// Worktree 返回工作区的图。命中指纹缓存直接读库，否则索引并保存。
// force 为 true 时忽略缓存。
func (l *Loader) Worktree(repo string, force bool) (*Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	res := &Result{Info: git.Inspect(repo)}
	st, err := store.Open(repo, l.src.Lang())
	if err != nil {
		return nil, err
	}
	defer st.Close()

	kind, key := snapshotKey(res.Info)
	if !force && kind != "" {
		start := time.Now()
		cached, ok, err := st.Load(kind, key)
		if err != nil {
			return nil, err
		}
		if ok {
			res.Graph, res.Source, res.Elapsed = cached, "缓存命中", time.Since(start)
			return res, store.Touch(repo, cached.Module)
		}
	}

	start := time.Now()
	g, err := index.Build(context.Background(), l.src, repo)
	if err != nil {
		return nil, err
	}
	res.Graph, res.Source, res.Elapsed = g, "重新索引", time.Since(start)

	if kind != "" {
		s := time.Now()
		if err := st.Save(kind, key, g); err != nil {
			return nil, err
		}
		if err := st.KeepN(commitKeep, worktreeKeep); err != nil {
			return nil, err
		}
		res.SaveDur = time.Since(s)
	}
	return res, store.Touch(repo, g.Module)
}

// AtRef 返回某个 ref（分支、tag、commit 都行）当时的图，顺带给出解析后的 commit。
// 按 commit 缓存：第一次在临时 worktree 里索引并存库，之后直接读。
func (l *Loader) AtRef(repo, ref string) (*schema.Graph, string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	hash, err := git.Resolve(repo, ref)
	if err != nil {
		return nil, "", err
	}
	st, err := store.Open(repo, l.src.Lang())
	if err != nil {
		return nil, "", err
	}
	defer st.Close()

	if g, ok, _ := st.Load(store.KindCommit, hash); ok {
		// 库里的 Root 是索引时的临时目录，对外一律报仓库本身
		g.Root = repo
		return g, hash, store.Touch(repo, g.Module)
	}

	dir, cleanup, err := git.Checkout(repo, hash)
	if err != nil {
		return nil, "", err
	}
	defer cleanup()

	g, err := index.Build(context.Background(), l.src, dir)
	if err != nil {
		return nil, "", err
	}
	g.Root = repo
	if err := st.Save(store.KindCommit, hash, g); err != nil {
		return nil, "", err
	}
	if err := st.KeepN(commitKeep, worktreeKeep); err != nil {
		return nil, "", err
	}
	return g, hash, store.Touch(repo, g.Module)
}

// Fork 求两个版本对比的基线：拿分叉点，不拿 base 的 tip。
// 预判 PR 时 base 分支在分叉后往往又往前走了，直接比两个 tip，
// 会把 base 后来的改动算成本分支「删掉的」。返回分叉点的 hash 和给人看的标签。
// target 为空表示和工作区比，分叉点按 HEAD 算。
func Fork(repo, base, target string) (string, string, error) {
	if target == "" {
		target = "HEAD"
	}
	hash, err := git.MergeBase(repo, base, target)
	if err != nil {
		return "", "", err
	}
	name := base
	// 首页手选的提交是 40 位哈希，标签里用前 8 位
	if len(name) == 40 {
		name = name[:8]
	}
	if name == "" {
		// 没指定基线就是 HEAD 对工作区，不存在「分叉点」这一说
		return hash, "HEAD " + shortHash(hash), nil
	}
	return hash, fmt.Sprintf("%s · 分叉点 %s", name, shortHash(hash)), nil
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// snapshotKey 决定工作区的图该存成哪种快照。
// 工作区干净时它就等于 HEAD 这个提交，存成 commit，下次当基线用；
// 有改动时存成 worktree，键是内容指纹，文件一变就失效。
// 不是 git 仓库就什么都不存。
func snapshotKey(info git.Info) (kind, key string) {
	if !info.IsRepo {
		return "", ""
	}
	// 看的是「索引眼里的干净」：只有 .fathom/ 下的标注文件变了，也直接复用 HEAD 的那份快照
	if info.SnapshotClean {
		return store.KindCommit, info.Head
	}
	return store.KindWorktree, info.SnapshotKey
}
