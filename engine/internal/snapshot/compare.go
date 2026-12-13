package snapshot

import (
	"errors"
	"strings"

	"github.com/goroutined/fathom/engine/internal/diff"
	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/schema"
)

// Comparison 是一次对比准备好的全部东西：地图用的图、结构层面的变化、两端的标签，
// 以及哪个版本没建起来。页面和命令行共用这一份逻辑，否则同一个 base/target
// 会在两边算出两个结果。
type Comparison struct {
	// Graph 是地图用的图：指定了目标就是目标版本的图，没指定就是工作区。
	// 目标建不起来时仍然是工作区的图，页面照常显示，只是没有对比。
	Graph *schema.Graph
	// Diff 是结构层面的比较；基线或目标建不起来时为空。
	Diff *diff.Result
	// BaseRef 是基线解析出的 commit，页面用它读旧版本的文件。空表示基线没建起来。
	// 基线是暂存区时就是 git.IndexRef，页面照这个读暂存区里的版本。
	BaseRef string
	// TargetRef 是目标的 ref，空表示和工作区比。
	TargetRef string
	// BaselineError 和 CompareError 非空表示对应版本没建起来，值是给人看的原因；
	// 页面把它写进 Options，命令行直接报给用户。
	BaselineError string
	CompareError  string
	// IsRepo 表示这个目录是不是 git 仓库。
	IsRepo bool

	// BaselineErr 和 TargetErr 是人话背后的原始错误，给服务端写日志用。
	// 命令行只输出人话，不把 git 的原始报错甩给用户。
	BaselineErr error
	TargetErr   error
}

// Compare 按 base、target 两端把图准备好并比较，target 为空就是和工作区比。
// base、target 都可以写 git.IndexRef，表示暂存区（已经 git add、还没提交的内容）：
// target 是它是「将要提交的和最近一次提交比」，base 是它是「工作区和暂存区比」。
//
// 基线取分叉点（见 Fork）而不是 base 的 tip。任何一个版本建不起来都不算失败，
// 原因写进返回值：地图和符号都还在，只是少一层对比。只有工作区的图都建不起来才返回 error。
// 调用方负责给仓库加锁（同一个仓库同时只索引一次）。
func (l *Loader) Compare(repo, base, target string) (*Comparison, error) {
	// 地图永远先拿工作区的图垫底：哪个版本建不起来，页面照样能看，只是没有对比
	wt, err := l.Worktree(repo, false)
	if err != nil {
		return nil, err
	}
	c := &Comparison{Graph: wt.Graph, IsRepo: wt.Info.IsRepo}
	if !c.IsRepo {
		// 暂存区只有 git 仓库才有。对比的两端写了它，要说明白，不能悄悄当成没有对比
		if target == git.IndexRef {
			c.CompareError = "这个目录不是 git 仓库，没有暂存区，没法和暂存区比"
		}
		if base == git.IndexRef {
			c.BaselineError = "这个目录不是 git 仓库，没有暂存区，没法拿它当基线"
		}
		return c, nil
	}

	targetLabel := "工作区"
	if target != "" && c.IsRepo {
		targetLabel = target
		// 预判 PR：目标版本在临时 worktree 里索引，不碰工作区；目标是暂存区时导出暂存区来索引
		tg, err := l.At(repo, target)
		if err != nil {
			c.CompareError = "目标建不起来：" + versionWhy(err)
			c.TargetErr = err
		} else {
			c.Graph = tg
			c.TargetRef = target
			if git.IsStaging(repo, target) {
				targetLabel = StagedName
			}
		}
	}
	if c.IsRepo && (target == "" || c.TargetRef != "") {
		if git.IsStaging(repo, base) {
			// 基线是暂存区：后面和工作区（或别的版本）比，就是还没提交的那部分改动
			bg, err := l.Staged(repo)
			if err != nil {
				c.BaselineError = "基线建不起来：" + versionWhy(err)
				c.BaselineErr = err
			} else {
				c.Diff = diff.Compare(bg, c.Graph, StagedName, targetLabel)
				c.BaseRef = git.IndexRef
			}
			return c, nil
		}
		fork, label, err := Fork(repo, base, target)
		if err != nil {
			c.BaselineError = "基线建不起来：" + versionWhy(err)
			c.BaselineErr = err
		} else if baseGraph, _, err := l.AtRef(repo, fork); err != nil {
			// 基线建不起来不该挡住页面：仓库还没提交过、或者那个版本缺 go.mod 都会走到这里
			c.BaselineError = "基线建不起来：" + versionWhy(err)
			c.BaselineErr = err
		} else {
			c.Diff = diff.Compare(baseGraph, c.Graph, label, targetLabel)
			c.BaseRef = fork
		}
	}
	return c, nil
}

// versionWhy 把某个版本索引失败的原因写成人话。最常见的一种：仓库还没提交过代码，
// 那个版本里连 go.mod 都没有。
//
// 名字写错的事不在这里认 git 的原话（各个版本说法不一样）：git.Resolve 和 git.MergeBase
// 报的是 git.UnknownRefError，认类型就行。
func versionWhy(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "go.mod") {
		return "那个版本里没有 go.mod，是不是还没提交过代码？"
	}
	var unknown *git.UnknownRefError
	if errors.As(err, &unknown) {
		return "找不到这个版本，" + err.Error()
	}
	// merge-base 自己求不出来（比如两个版本没有共同的提交）。这句里的 merge-base 是我们自己包装的文字，不是 git 的原话
	if strings.Contains(msg, "merge-base") {
		return "找不到这个版本，分支、tag 或提交名是不是写错了？"
	}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	return msg
}
