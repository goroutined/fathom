// Package snapshot 负责把仓库变成图，并管好两种快照。
//
// 工作区快照按内容指纹缓存：文件没变就直接读库，变了才重新索引。
// 提交快照按 commit 缓存：切基线时第一次要在临时 worktree 里索引，之后直接读库。
// 两种都落在用户缓存目录，和仓库解耦；页面上每次刷新都会走一遍这里，
// 所以「模型改了代码，刷新就能看到」不需要重启服务。
//
// 指纹和 commit 只说明「仓库是什么样」，不说明「插件怎么读它」。所以每份快照还记着
// 插件的规则版本（见 index.RuleVersioned）：插件改了规则，同一个仓库也是另一张图，
// 旧快照读不到，自动重新生成，用户不用清缓存。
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
	src   index.Source
	rules int // 插件的规则版本。建 Loader 时问一次，之后读写快照都带着它
	mu    sync.Mutex
}

// New 建一个用指定语言插件的加载器。
func New(src index.Source) *Loader { return &Loader{src: src, rules: index.RuleVersion(src)} }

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
	st, err := l.open(repo)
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

// StagedName 是暂存区在对比结果里的名字。
const StagedName = "暂存区"

// open 打开这个仓库的快照库，带上插件的规则版本。
func (l *Loader) open(repo string) (*store.Store, error) {
	return store.Open(repo, l.src.Lang(), l.rules)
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
	st, err := l.open(repo)
	if err != nil {
		return nil, "", err
	}
	defer st.Close()
	g, err := l.commitGraph(repo, hash, st)
	if err != nil {
		return nil, "", err
	}
	return g, hash, store.Touch(repo, g.Module)
}

// At 返回对比一端的图。ref 可以是分支、tag、提交，也可以是暂存区（git.IndexRef）。
// 页面、命令行都从这里拿目标版本的图，不用各自判断哪一种写法是暂存区。
func (l *Loader) At(repo, ref string) (*schema.Graph, error) {
	if git.IsStaging(repo, ref) {
		return l.Staged(repo)
	}
	g, _, err := l.AtRef(repo, ref)
	return g, err
}

// Staged 返回暂存区的图：HEAD 加上已经 git add 的改动，不含没 add 的新文件。
//
// 暂存区和最近一次提交一样时，它就是 HEAD 的图，直接用那份提交快照。
// 不一样时把暂存区导出到临时目录索引（见 git.ExportIndex），按「HEAD 加暂存区内容」的指纹存库：
// git add 以后指纹变了才重新索引，没动就是读库。用户的仓库一个字节都不写。
// 暂存区有没解决的冲突时导不出来，返回的就是这句人话。
func (l *Loader) Staged(repo string) (*schema.Graph, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	head, err := git.Resolve(repo, "HEAD")
	if err != nil {
		return nil, err
	}
	st, err := l.open(repo)
	if err != nil {
		return nil, err
	}
	defer st.Close()

	if same, err := git.StagedEmpty(repo); err == nil && same {
		g, err := l.commitGraph(repo, head, st)
		if err != nil {
			return nil, err
		}
		return g, store.Touch(repo, g.Module)
	}

	key, err := git.StagedKey(repo, head)
	if err != nil {
		return nil, err
	}
	if g, ok, _ := st.Load(store.KindStaged, key); ok {
		// 库里的 Root 是导出时的临时目录，对外一律报仓库本身
		g.Root = repo
		return g, store.Touch(repo, g.Module)
	}

	dir, cleanup, err := git.ExportIndex(repo)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	g, err := index.Build(context.Background(), l.src, dir)
	if err != nil {
		return nil, err
	}
	g.Root = repo
	if err := st.Save(store.KindStaged, key, g); err != nil {
		return nil, err
	}
	if err := st.KeepN(commitKeep, worktreeKeep); err != nil {
		return nil, err
	}
	return g, store.Touch(repo, g.Module)
}

// commitGraph 取某个提交的图：库里有就读，没有就在临时 worktree 里索引一份存库。
// 调用方负责给仓库加锁、开关库。
func (l *Loader) commitGraph(repo, hash string, st *store.Store) (*schema.Graph, error) {
	if g, ok, _ := st.Load(store.KindCommit, hash); ok {
		// 库里的 Root 是索引时的临时目录，对外一律报仓库本身
		g.Root = repo
		return g, nil
	}

	dir, cleanup, err := git.Checkout(repo, hash)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	g, err := index.Build(context.Background(), l.src, dir)
	if err != nil {
		return nil, err
	}
	g.Root = repo
	if err := st.Save(store.KindCommit, hash, g); err != nil {
		return nil, err
	}
	if err := st.KeepN(commitKeep, worktreeKeep); err != nil {
		return nil, err
	}
	return g, nil
}

// Fork 求两个版本对比的基线：拿分叉点，不拿 base 的 tip。
// 预判 PR 时 base 分支在分叉后往往又往前走了，直接比两个 tip，
// 会把 base 后来的改动算成本分支「删掉的」。返回分叉点的 hash 和给人看的标签。
// target 为空表示和工作区比，分叉点按 HEAD 算。
// base 或 target 是暂存区（git.IndexRef）时也按 HEAD 算：暂存区是 HEAD 加上 git add 的改动，不是另一个分支。
func Fork(repo, base, target string) (string, string, error) {
	baseStaged := git.IsStaging(repo, base)
	if git.IsStaging(repo, target) {
		target = "HEAD"
	}
	from := base
	if baseStaged {
		from = "HEAD"
	}
	if target == "" {
		target = "HEAD"
	}
	hash, err := git.MergeBase(repo, from, target)
	if err != nil {
		return "", "", err
	}
	if baseStaged {
		// 暂存区就是从 HEAD 出发的，不存在「分叉点」这一说
		return hash, StagedName, nil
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
