package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newRepo 建一个带一次提交的临时仓库，返回根目录。
func newRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	git("init", "-q")
	write(t, root, "a.txt", "1\n2\n3\n")
	write(t, root, "b.txt", "x\n")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	return root
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 工作区模式下三种改动都要被看到：修改、删除、未跟踪的新文件。
// 未跟踪那个最关键，git diff 本身不显示它。
func TestChangesWorkingTree(t *testing.T) {
	root := newRepo(t)
	write(t, root, "a.txt", "1\n2 changed\n3\n4\n") // +2 −1
	_ = os.Remove(filepath.Join(root, "b.txt"))     // −1
	write(t, root, "c.txt", "new\n")                // 未跟踪 +1

	got, err := Changes(root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []FileChange{
		{Path: "a.txt", Status: "M", Add: 2, Del: 1},
		{Path: "b.txt", Status: "D", Add: 0, Del: 1},
		{Path: "c.txt", Status: "A", Add: 1, Del: 0},
	}
	if len(got) != len(want) {
		t.Fatalf("拿到 %d 个变更，期望 %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 个: 拿到 %+v，期望 %+v", i, got[i], want[i])
		}
	}
}

// 两个 ref 对比时不含未跟踪文件，因为它们还没进任何一个版本。
// 标注文件变了不算源码变了：工作区快照的键要忽略 .fathom/ 下的改动。
// 不然每在页面上改一次名字，整个仓库都要重新索引一遍（实测一次 1 秒）。
func TestInspectIgnoresFathomDirForSnapshot(t *testing.T) {
	root := newRepo(t)
	clean := Inspect(root)
	if !clean.Clean || !clean.SnapshotClean {
		t.Fatalf("刚提交的仓库应该既是干净的、索引上也是干净的：%+v", clean)
	}

	if err := os.MkdirAll(filepath.Join(root, ".fathom"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".fathom/architecture.yaml", "groups: {}\n")
	onlyAnno := Inspect(root)
	if onlyAnno.Clean {
		t.Fatalf("有未跟踪的标注文件，git 眼里工作区是脏的")
	}
	if !onlyAnno.SnapshotClean || onlyAnno.SnapshotKey != onlyAnno.Head {
		t.Fatalf("只改了 .fathom/ 下的文件，索引快照应该照旧用 HEAD 的那份：%+v", onlyAnno)
	}

	write(t, root, "a.txt", "1\n2 changed\n3\n")
	dirty := Inspect(root)
	if dirty.SnapshotClean || dirty.SnapshotKey == dirty.Head {
		t.Fatalf("源码变了，快照键必须变：%+v", dirty)
	}
	// 再动一次标注文件：源码没变，键不该变
	before := dirty.SnapshotKey
	write(t, root, ".fathom/architecture.yaml", "groups: {}\nbands: {}\n")
	if again := Inspect(root); again.SnapshotKey != before {
		t.Fatalf("只改标注文件不该改快照键：%s → %s", before, again.SnapshotKey)
	}
}

func TestChangesBetweenRefs(t *testing.T) {
	root := newRepo(t)
	base, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.txt", "1\n2\n3\n4\n")
	run(t, root, "commit", "-q", "-am", "second")
	write(t, root, "c.txt", "untracked\n")

	got, err := Changes(root, base, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "a.txt" || got[0].Status != "M" || got[0].Add != 1 {
		t.Fatalf("只该有 a.txt 的 1 行新增，拿到 %+v", got)
	}
}

// 未跟踪的新文件没有 git diff，要合成一份，否则点开是空的。
func TestDiffUntrackedFile(t *testing.T) {
	root := newRepo(t)
	write(t, root, "c.txt", "hello\n")

	got, err := Diff(root, "", "", "c.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "c.txt") || !strings.Contains(got, "+hello") {
		t.Fatalf("合成的新文件 diff 不对:\n%s", got)
	}

	// 没改动的已跟踪文件应该是空 diff，不是报错
	got, err = Diff(root, "", "", "a.txt")
	if err != nil || got != "" {
		t.Fatalf("没改动的文件应该是空 diff，拿到 %q, err=%v", got, err)
	}
}

// diff 的方向必须是从 base 到 target：新增行带 +，删除行带 −。
func TestDiffDirection(t *testing.T) {
	root := newRepo(t)
	base, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.txt", "1\n2\n3\n4\n")
	got, err := Diff(root, base, "", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") {
			t.Fatalf("方向反了：原文件只加了一行，不该有删除行 %q\n%s", l, got)
		}
	}
	if !strings.Contains(got, "\n+4\n") {
		t.Fatalf("缺少新增的 4 这一行：\n%s", got)
	}
}

// Show 读的是某个版本的内容，工作区改了也不影响。
func TestShowReadsRefVersion(t *testing.T) {
	root := newRepo(t)
	write(t, root, "a.txt", "changed\n")

	got, err := Show(root, "", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "1\n2\n3\n" {
		t.Fatalf("应该读到 HEAD 的版本，拿到 %q", got)
	}
}

// 当前检出的分支要认得出来，名字里不能带换行：页头的下拉靠它。
func TestBranches(t *testing.T) {
	root := newRepo(t)
	run(t, root, "branch", "feat/x")
	bs, err := Branches(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != 2 {
		t.Fatalf("应该有两个分支，拿到 %+v", bs)
	}
	cur := 0
	for _, b := range bs {
		if strings.ContainsAny(b.Name, " \n\t") {
			t.Errorf("分支名里混进了空白: %q", b.Name)
		}
		if b.Current {
			cur++
		}
	}
	if cur != 1 {
		t.Fatalf("应该恰好有一个当前分支，拿到 %+v", bs)
	}
}

func run(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
