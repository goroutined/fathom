package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/diff"
	"github.com/goroutined/fathom/engine/internal/git"
)

// diffModule 是测试仓库的模块名，包路径都挂在它下面。
const diffModule = "example.com/difftest"

// diffRepo 是一个 main 和 feature 从同一提交分叉、之后各改了一点的仓库。
// 三个提交都记下来，断言「基线是分叉点而不是 tip」时要拿它们比。
type diffRepo struct {
	root       string
	fork       string // 两个分支的共同祖先
	mainTip    string
	featureTip string
}

// newDiffRepo 造测试仓库：先在 main 上提交一次，从那里开 feature 并提交一次，
// 再切回 main 提交一次，最后停在 feature 上。
func newDiffRepo(t *testing.T) *diffRepo {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FATHOM_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))

	write(t, root, "go.mod", "module "+diffModule+"\n\ngo 1.21\n")
	write(t, root, "a/a.go", "package a\n\nfunc Common() {}\n")
	gitRun(t, root, "init", "-q", "-b", "main")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-q", "-m", "init")
	fork := rev(t, root, "HEAD")

	gitRun(t, root, "checkout", "-q", "-b", "feature")
	write(t, root, "a/a.go", "package a\n\nfunc Common() {}\n\nfunc Feature() {}\n")
	gitRun(t, root, "commit", "-q", "-am", "feature")
	featureTip := rev(t, root, "HEAD")

	gitRun(t, root, "checkout", "-q", "main")
	write(t, root, "a/a.go", "package a\n\nfunc Common() {}\n\nfunc MainOnly() {}\n")
	gitRun(t, root, "commit", "-q", "-am", "main only")
	mainTip := rev(t, root, "HEAD")

	// 停在 feature：工作区相对它再改的东西，就是「和工作区比」要看到的
	gitRun(t, root, "checkout", "-q", "feature")
	return &diffRepo{root: root, fork: fork, mainTip: mainTip, featureTip: featureTip}
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitRun(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func rev(t *testing.T, root, ref string) string {
	t.Helper()
	h, err := git.Resolve(root, ref)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// pkgChange 取某个包的变化，没有就返回 nil。
func pkgChange(r *diff.Result, pkg string) *diff.PackageChange {
	for i := range r.Packages {
		if r.Packages[i].Pkg == pkg {
			return &r.Packages[i]
		}
	}
	return nil
}

// symbolNames 把一组节点变化读成排序后的符号名，方便整体比对。
func symbolNames(cs []diff.NodeChange) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Node.Name)
	}
	sort.Strings(out)
	return out
}

// 只带 -base：目标是工作区，不是把空字符串当成一个 ref 去解析。
func TestDiffBaseOnlyTargetsWorktree(t *testing.T) {
	repo := newDiffRepo(t)
	write(t, repo.root, "a/a.go", "package a\n\nfunc Common() {}\n\nfunc Feature() {}\n\nfunc WorktreeChange() {}\n")

	cmp, err := compareAt(repo.root, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	if cmp.TargetRef != "" {
		t.Errorf("只带 -base 时目标应该是工作区，拿到 ref %q", cmp.TargetRef)
	}
	if cmp.Diff.Target != "工作区" {
		t.Errorf("目标标签应该是工作区，拿到 %q", cmp.Diff.Target)
	}
	if want := "main · 分叉点 " + shortHash(repo.fork); cmp.Diff.Base != want {
		t.Errorf("基线标签应该是 %q，拿到 %q", want, cmp.Diff.Base)
	}
	if cmp.BaseRef != repo.fork {
		t.Errorf("基线应该是分叉点 %s，拿到 %s", shortHash(repo.fork), shortHash(cmp.BaseRef))
	}

	p := pkgChange(cmp.Diff, diffModule+"/a")
	if p == nil {
		t.Fatalf("没有包 %s/a 的变化", diffModule)
	}
	if got, want := symbolNames(p.Added), []string{"Feature", "WorktreeChange"}; !reflect.DeepEqual(got, want) {
		t.Errorf("新增符号应该是 %v，拿到 %v", want, got)
	}
	if got := symbolNames(p.Removed); len(got) != 0 {
		t.Errorf("不应该有删除的符号，拿到 %v", got)
	}
	for _, n := range cmp.Diff.Nodes {
		if n.Node.Name == "MainOnly" {
			t.Errorf("main 在分叉点之后才加的 MainOnly 不该出现在比较里: %+v", n)
		}
	}
}

// 两个都带：基线是分叉点，不是 main 的 tip，否则 main 后来的改动会被算成删除。
func TestDiffBothRefsUsesForkNotTip(t *testing.T) {
	repo := newDiffRepo(t)

	cmp, err := compareAt(repo.root, "main", "feature")
	if err != nil {
		t.Fatal(err)
	}
	if cmp.TargetRef != "feature" {
		t.Errorf("目标 ref 应该原样保留，拿到 %q", cmp.TargetRef)
	}
	if want := "main · 分叉点 " + shortHash(repo.fork); cmp.Diff.Base != want {
		t.Errorf("基线标签应该是 %q，拿到 %q", want, cmp.Diff.Base)
	}
	if cmp.Diff.Target != "feature" {
		t.Errorf("目标标签应该是 feature，拿到 %q", cmp.Diff.Target)
	}
	if cmp.BaseRef != repo.fork {
		t.Errorf("基线应该是分叉点 %s，拿到 %s", shortHash(repo.fork), shortHash(cmp.BaseRef))
	}

	p := pkgChange(cmp.Diff, diffModule+"/a")
	if p == nil {
		t.Fatalf("没有包 %s/a 的变化", diffModule)
	}
	if got, want := symbolNames(p.Added), []string{"Feature"}; !reflect.DeepEqual(got, want) {
		t.Errorf("新增符号应该是 %v，拿到 %v", want, got)
	}
	if got := symbolNames(p.Removed); len(got) != 0 {
		t.Errorf("拿 main 的 tip 当基线才会把 MainOnly 算成删除，拿到 %v", got)
	}
}

// 都不带：HEAD 对工作区，不再要求缓存里预先有一份 HEAD 的快照。
func TestDiffNoRefsComparesHeadToWorktree(t *testing.T) {
	repo := newDiffRepo(t)
	write(t, repo.root, "a/a.go", "package a\n\nfunc Common() {}\n\nfunc Feature() {}\n\nfunc WorktreeChange() {}\n")

	cmp, err := compareAt(repo.root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := "HEAD " + shortHash(repo.featureTip); cmp.Diff.Base != want {
		t.Errorf("基线标签应该是 %q，拿到 %q", want, cmp.Diff.Base)
	}
	if cmp.Diff.Target != "工作区" {
		t.Errorf("目标标签应该是工作区，拿到 %q", cmp.Diff.Target)
	}
	if cmp.BaseRef != repo.featureTip {
		t.Errorf("基线应该是 HEAD %s，拿到 %s", shortHash(repo.featureTip), shortHash(cmp.BaseRef))
	}

	p := pkgChange(cmp.Diff, diffModule+"/a")
	if p == nil {
		t.Fatalf("没有包 %s/a 的变化", diffModule)
	}
	if got, want := symbolNames(p.Added), []string{"WorktreeChange"}; !reflect.DeepEqual(got, want) {
		t.Errorf("新增符号应该是 %v，拿到 %v", want, got)
	}
}

// 基线不存在时给的是人话原因，不是 git 的原始报错。
func TestDiffBaselineErrorIsHumanReadable(t *testing.T) {
	repo := newDiffRepo(t)

	_, err := compareAt(repo.root, "no-such-branch", "")
	if err == nil {
		t.Fatal("基线不存在应该报错")
	}
	if !strings.Contains(err.Error(), "找不到这个版本") {
		t.Errorf("应该提示版本名可能写错了，拿到 %q", err)
	}
	if strings.Contains(err.Error(), "Not a valid object name") {
		t.Errorf("不该把 git 的原始报错直接给用户，拿到 %q", err)
	}
}

// 那个版本里没有 go.mod 时，原因要说成「是不是还没提交过代码」。
func TestDiffBaselineWithoutGoModIsExplained(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FATHOM_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))
	gitRun(t, root, "init", "-q", "-b", "main")
	write(t, root, "README.md", "还没有代码\n")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-q", "-m", "no code yet")
	write(t, root, "go.mod", "module "+diffModule+"\n\ngo 1.21\n")
	write(t, root, "a/a.go", "package a\n\nfunc Common() {}\n")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-q", "-m", "add code")

	_, err := compareAt(root, "HEAD~1", "")
	if err == nil {
		t.Fatal("基线版本没有 go.mod 应该报错")
	}
	if !strings.Contains(err.Error(), "那个版本里没有 go.mod") {
		t.Errorf("应该说明那个版本里没有 go.mod，拿到 %q", err)
	}
	if strings.Contains(err.Error(), "读取 go.mod 失败") {
		t.Errorf("不该把原始错误直接给用户，拿到 %q", err)
	}
}
