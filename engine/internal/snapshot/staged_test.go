package snapshot

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goroutined/fathom/engine/internal/diff"
	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/engine/internal/store"
	"github.com/goroutined/fathom/schema"
)

// dirPlugin 把目录下的每个文件记成一个包节点。图跟着目录内容走，才看得出暂存区、工作区、提交的区别。
// 点开头的文件不算：关联的工作区里 .git 是个文件，它不是源码。
type dirPlugin struct{ calls *int32 }

func (p *dirPlugin) Lang() string { return "files" }

func (p *dirPlugin) Index(_ context.Context, root string) (*schema.Graph, error) {
	atomic.AddInt32(p.calls, 1)
	des, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	g := &schema.Graph{Lang: "files", Root: root, Module: "example.com/files"}
	for _, de := range des {
		if de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		g.Nodes = append(g.Nodes, schema.Node{
			ID: "file:" + de.Name(), Kind: schema.KindPackage, Name: de.Name(), Pkg: de.Name(),
			Position: schema.Position{File: de.Name()},
		})
	}
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID })
	return g, nil
}

// gitDo 在测试仓库里跑一条 git 命令。
func gitDo(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func putFile(t *testing.T, root, rel, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// filesOf 把图里的文件名按顺序读出来。
func filesOf(g *schema.Graph) []string {
	out := make([]string, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		out = append(out, n.Name)
	}
	return out
}

// addedNames 是结构对比里新增的文件名，排好序。
func addedNames(r *diff.Result) []string {
	var out []string
	for _, nc := range r.Nodes {
		if nc.Change == diff.Added {
			out = append(out, nc.Node.Name)
		}
	}
	sort.Strings(out)
	return out
}

// stagedSnapshots 数库里暂存区快照有几份。
func stagedSnapshots(t *testing.T, repo string) int {
	t.Helper()
	dir, err := store.RepoDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	return store.SnapshotsAt(filepath.Join(dir, "files.db")).Staged
}

// 暂存区的图：git add 过的内容进图，没 add 的不进；暂存区没动就是读库，git add 以后才重新索引。
func TestStagedGraph(t *testing.T) {
	repo := newRepo(t) // a.txt 已经提交
	p := &dirPlugin{calls: new(int32)}
	ld := New(p)
	putFile(t, repo, "staged.txt", "staged\n")
	gitDo(t, repo, "add", "staged.txt")
	putFile(t, repo, "wt.txt", "not added\n")

	g, err := ld.Staged(repo)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := filesOf(g), []string{"a.txt", "staged.txt"}; !reflect.DeepEqual(got, want) || g.Root != repo || atomic.LoadInt32(p.calls) != 1 {
		t.Fatalf("暂存区应该是 HEAD 加上 git add 的文件: 图 %v（应为 %v），Root %q（应为 %q），索引 %d 次", got, want, g.Root, repo, *p.calls)
	}

	// 暂存区没动：读库，整张图逐字节一样
	again, err := ld.Staged(repo)
	if err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(p.calls) != 1 || !sameJSON(t, g, again) {
		t.Errorf("暂存区没动应该直接读库: 索引 %d 次（应为 1），两次的图逐字节相等=%v", *p.calls, sameJSON(t, g, again))
	}

	// 只改工作区、不 git add：暂存区没变，还是读库
	putFile(t, repo, "wt.txt", "changed but not added\n")
	if _, err := ld.Staged(repo); err != nil || atomic.LoadInt32(p.calls) != 1 {
		t.Errorf("只改工作区不该让暂存区重新索引: 索引 %d 次（应为 1），err=%v", *p.calls, err)
	}

	// git add 以后：暂存区变了，重新索引，图里多出这个文件
	gitDo(t, repo, "add", "wt.txt")
	g, err = ld.Staged(repo)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := filesOf(g), []string{"a.txt", "staged.txt", "wt.txt"}; !reflect.DeepEqual(got, want) || atomic.LoadInt32(p.calls) != 2 {
		t.Fatalf("git add 以后暂存区的图应该变: 图 %v（应为 %v），索引 %d 次（应为 2）", got, want, *p.calls)
	}
	if n := stagedSnapshots(t, repo); n != 2 {
		t.Errorf("两次不同的暂存区各存一份快照: %d 份（应为 2）", n)
	}

	// 全部提交以后暂存区和最近一次提交一样：直接用 HEAD 的提交快照，不再按暂存区存
	gitDo(t, repo, "commit", "-q", "-m", "everything")
	g, err = ld.Staged(repo)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := filesOf(g), []string{"a.txt", "staged.txt", "wt.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("提交以后暂存区的图还是这三个文件: %v（应为 %v）", got, want)
	}
	if n := stagedSnapshots(t, repo); n != 2 {
		t.Errorf("暂存区和 HEAD 一样时不该再存暂存区快照: %d 份（应为 2）", n)
	}
	commit, _, err := ld.AtRef(repo, "HEAD")
	if err != nil || !reflect.DeepEqual(filesOf(commit), filesOf(g)) {
		t.Errorf("暂存区和 HEAD 一样时，两张图应该相同: %v / %v, err=%v", filesOf(commit), filesOf(g), err)
	}
	calls := atomic.LoadInt32(p.calls)
	if _, err := ld.Staged(repo); err != nil || atomic.LoadInt32(p.calls) != calls {
		t.Errorf("HEAD 的快照有了以后，暂存区应该读库: 索引 %d 次（应为 %d），err=%v", *p.calls, calls, err)
	}
}

// sameJSON 报告两张图序列化以后是否一字节不差。
func sameJSON(t *testing.T, a, b *schema.Graph) bool {
	t.Helper()
	x, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(x) == string(y)
}

// 三种「未提交」的对比靠暂存区分开：已暂存、未暂存、全部。
func TestCompareWithStagedSides(t *testing.T) {
	repo := newRepo(t)
	ld := New(&dirPlugin{calls: new(int32)})
	head, err := git.Resolve(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, repo, "staged.txt", "staged\n")
	gitDo(t, repo, "add", "staged.txt")
	putFile(t, repo, "wt.txt", "not added\n")

	// 已暂存：最近一次提交 → 暂存区
	c, err := ld.Compare(repo, "", git.IndexRef)
	if err != nil {
		t.Fatal(err)
	}
	if c.CompareError != "" || c.BaselineError != "" || c.TargetRef != git.IndexRef || c.BaseRef != head {
		t.Fatalf("已暂存：两端都应该建起来: 目标错误 %q，基线错误 %q，目标 %q，基线 %q", c.CompareError, c.BaselineError, c.TargetRef, c.BaseRef)
	}
	if got := addedNames(c.Diff); !reflect.DeepEqual(got, []string{"staged.txt"}) {
		t.Errorf("已暂存：只该多了 git add 的那个文件，拿到 %v", got)
	}
	if c.Diff.Target != StagedName || c.Diff.Base != "HEAD "+head[:8] {
		t.Errorf("已暂存：对比的两端应该写成「HEAD → 暂存区」，拿到 %q → %q", c.Diff.Base, c.Diff.Target)
	}

	// 未暂存：暂存区 → 工作区
	c, err = ld.Compare(repo, git.IndexRef, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.CompareError != "" || c.BaselineError != "" || c.BaseRef != git.IndexRef || c.TargetRef != "" {
		t.Fatalf("未暂存：两端都应该建起来: 目标错误 %q，基线错误 %q，目标 %q，基线 %q", c.CompareError, c.BaselineError, c.TargetRef, c.BaseRef)
	}
	if got := addedNames(c.Diff); !reflect.DeepEqual(got, []string{"wt.txt"}) {
		t.Errorf("未暂存：只该多了没 add 的那个文件，拿到 %v", got)
	}
	if c.Diff.Base != StagedName || c.Diff.Target != "工作区" {
		t.Errorf("未暂存：对比的两端应该写成「暂存区 → 工作区」，拿到 %q → %q", c.Diff.Base, c.Diff.Target)
	}

	// 全部未提交：最近一次提交 → 工作区，和没有暂存区这回事时一样
	c, err = ld.Compare(repo, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := addedNames(c.Diff); !reflect.DeepEqual(got, []string{"staged.txt", "wt.txt"}) || c.BaseRef != head || c.TargetRef != "" {
		t.Errorf("全部未提交：两个文件都该算改动: %v，基线 %q，目标 %q", got, c.BaseRef, c.TargetRef)
	}

	// 两端都是暂存区：没有改动
	c, err = ld.Compare(repo, git.IndexRef, git.IndexRef)
	if err != nil {
		t.Fatal(err)
	}
	if c.Diff == nil || !c.Diff.Empty() || c.BaseRef != git.IndexRef || c.TargetRef != git.IndexRef {
		t.Errorf("两端都是暂存区应该没有改动: %+v，基线 %q，目标 %q", c.Diff, c.BaseRef, c.TargetRef)
	}
}

// Fork 遇到暂存区按 HEAD 算：暂存区是 HEAD 加上 git add 的改动，不是另一个分支。
func TestForkWithStagedSide(t *testing.T) {
	repo := newRepo(t)
	head, err := git.Resolve(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if hash, label, err := Fork(repo, git.IndexRef, ""); err != nil || hash != head || label != StagedName {
		t.Errorf("基线是暂存区：应该按 HEAD 算、叫「暂存区」，拿到 %q %q %v", hash, label, err)
	}
	if hash, label, err := Fork(repo, "", git.IndexRef); err != nil || hash != head || label != "HEAD "+head[:8] {
		t.Errorf("目标是暂存区：分叉点应该按 HEAD 算，拿到 %q %q %v", hash, label, err)
	}
}

// 暂存区有没解决的冲突时建不起来，原因是一句人话；两头哪头是暂存区就报在哪头。
func TestCompareStagedWithConflicts(t *testing.T) {
	repo := newRepo(t)
	gitDo(t, repo, "checkout", "-q", "-b", "feat")
	putFile(t, repo, "a.txt", "feat\n")
	gitDo(t, repo, "commit", "-q", "-am", "feat")
	gitDo(t, repo, "checkout", "-q", "-")
	putFile(t, repo, "a.txt", "main\n")
	gitDo(t, repo, "commit", "-q", "-am", "main")
	// merge 会冲突，这是要的结果
	_ = exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "feat").Run()

	ld := New(&dirPlugin{calls: new(int32)})
	c, err := ld.Compare(repo, "", git.IndexRef)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.CompareError, "暂存区有未解决的冲突，没法对比") || c.TargetErr == nil {
		t.Errorf("目标是暂存区：应该报暂存区有冲突，拿到 %q", c.CompareError)
	}
	c, err = ld.Compare(repo, git.IndexRef, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.BaselineError, "暂存区有未解决的冲突，没法对比") || c.BaselineErr == nil {
		t.Errorf("基线是暂存区：应该报暂存区有冲突，拿到 %q", c.BaselineError)
	}
}

// 不是 git 仓库时没有暂存区：要说明白，不能悄悄当成没有对比。
func TestCompareStagedOutsideGit(t *testing.T) {
	repo := t.TempDir()
	ld := New(&dirPlugin{calls: new(int32)})

	c, err := ld.Compare(repo, "", git.IndexRef)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.CompareError, "不是 git 仓库，没有暂存区") || c.TargetRef != "" {
		t.Errorf("目标是暂存区：应该说明这个目录不是 git 仓库，拿到 %q", c.CompareError)
	}
	c, err = ld.Compare(repo, git.IndexRef, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.BaselineError, "不是 git 仓库，没有暂存区") || c.BaseRef != "" {
		t.Errorf("基线是暂存区：应该说明这个目录不是 git 仓库，拿到 %q", c.BaselineError)
	}
	// 没写暂存区的对比照旧
	c, err = ld.Compare(repo, "", "")
	if err != nil || c.CompareError != "" || c.BaselineError != "" {
		t.Errorf("不是 git 仓库的默认对比不该受影响: %v，%q，%q", err, c.CompareError, c.BaselineError)
	}
}

// 仓库里真有一个叫 index 的分支时，index 指的是那个分支，不是暂存区。
func TestIndexRefIsBranchWhenItExists(t *testing.T) {
	repo := newRepo(t)
	putFile(t, repo, "staged.txt", "staged\n")
	gitDo(t, repo, "add", "staged.txt")
	gitDo(t, repo, "commit", "-q", "-m", "second")
	gitDo(t, repo, "branch", git.IndexRef, "HEAD~1")

	ld := New(&dirPlugin{calls: new(int32)})
	c, err := ld.Compare(repo, "", git.IndexRef)
	if err != nil {
		t.Fatal(err)
	}
	// 目标是 index 分支：图里只有 a.txt；暂存区里有什么不相干
	if c.CompareError != "" || c.TargetRef != git.IndexRef || !reflect.DeepEqual(filesOf(c.Graph), []string{"a.txt"}) {
		t.Errorf("有叫 index 的分支时应该按那个分支算: 错误 %q，目标 %q，图 %v", c.CompareError, c.TargetRef, filesOf(c.Graph))
	}
	if got := addedNames(c.Diff); len(got) != 0 {
		t.Errorf("基线是这个提交自己的分叉点，不该有新增: %v", got)
	}
	if n := stagedSnapshots(t, repo); n != 0 {
		t.Errorf("不该存暂存区快照: %d 份", n)
	}
}
