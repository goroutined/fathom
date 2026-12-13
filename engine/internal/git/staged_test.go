package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stagedRepo 造三种未提交改动各一样的仓库：
// a.txt 只 git add；b.txt 只改不 add；c.txt 是新文件、不 add；d.txt 被 git rm。
func stagedRepo(t *testing.T) string {
	t.Helper()
	root := newRepo(t)
	write(t, root, "d.txt", "d\n")
	run(t, root, "add", "d.txt")
	run(t, root, "commit", "-q", "-m", "add d")

	write(t, root, "a.txt", "1\n2 staged\n3\n4\n") // +2 −1
	run(t, root, "add", "a.txt")
	write(t, root, "b.txt", "x\nunstaged\n") // +1
	write(t, root, "c.txt", "new\n")         // 未跟踪 +1
	run(t, root, "rm", "-q", "d.txt")        // −1，删除已经进了暂存区
	return root
}

// assertChanges 列一次改动并和期望的清单比。
func assertChanges(t *testing.T, root, base, target string, want []FileChange, what string) {
	t.Helper()
	got, err := Changes(root, base, target)
	if err != nil {
		t.Fatalf("%s：列改动失败: %v", what, err)
	}
	if len(got) != len(want) {
		t.Fatalf("%s：拿到 %d 个变更，期望 %d: %+v", what, len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s：第 %d 个拿到 %+v，期望 %+v", what, i, got[i], want[i])
		}
	}
}

// 三种「未提交」的对比在文件清单上必须分得开：已暂存、未暂存、全部。
func TestChangesWithStagedSide(t *testing.T) {
	root := stagedRepo(t)
	head, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	// 已暂存：最近一次提交 → 暂存区。只有 a.txt 和被 git rm 的 d.txt
	assertChanges(t, root, "", IndexRef, []FileChange{
		{Path: "a.txt", Status: "M", Add: 2, Del: 1},
		{Path: "d.txt", Status: "D", Add: 0, Del: 1},
	}, "已暂存")
	// 基线显式写成提交也一样
	assertChanges(t, root, head, IndexRef, []FileChange{
		{Path: "a.txt", Status: "M", Add: 2, Del: 1},
		{Path: "d.txt", Status: "D", Add: 0, Del: 1},
	}, "已暂存（基线写成提交）")

	// 未暂存：暂存区 → 工作区。b.txt、c.txt 算改动，a.txt 不算
	assertChanges(t, root, IndexRef, "", []FileChange{
		{Path: "b.txt", Status: "M", Add: 1, Del: 0},
		{Path: "c.txt", Status: "A", Add: 1, Del: 0},
	}, "未暂存")

	// 全部未提交：最近一次提交 → 工作区，四个都算
	assertChanges(t, root, "", "", []FileChange{
		{Path: "a.txt", Status: "M", Add: 2, Del: 1},
		{Path: "b.txt", Status: "M", Add: 1, Del: 0},
		{Path: "c.txt", Status: "A", Add: 1, Del: 0},
		{Path: "d.txt", Status: "D", Add: 0, Del: 1},
	}, "全部未提交")

	// 两端都是暂存区：没有改动
	assertChanges(t, root, IndexRef, IndexRef, nil, "两端都是暂存区")
}

// 单文件的差异也跟着两端走：到暂存区为止看不到没 add 的改动，从暂存区出发看不到已经 add 的。
func TestDiffWithStagedSide(t *testing.T) {
	root := stagedRepo(t)

	got, err := Diff(root, "", IndexRef, "a.txt")
	if err != nil || !strings.Contains(got, "+2 staged") || !strings.Contains(got, "+4") || !strings.Contains(got, "-2\n") {
		t.Errorf("已暂存：a.txt 的差异应该是 git add 过的内容，拿到 %q, err=%v", got, err)
	}
	got, err = Diff(root, "", IndexRef, "b.txt")
	if err != nil || got != "" {
		t.Errorf("已暂存：b.txt 没 add，到暂存区为止不该有差异，拿到 %q, err=%v", got, err)
	}
	got, err = Diff(root, "", IndexRef, "c.txt")
	if err != nil || got != "" {
		t.Errorf("已暂存：没 add 的新文件不在暂存区里，不该有差异，拿到 %q, err=%v", got, err)
	}

	got, err = Diff(root, IndexRef, "", "b.txt")
	if err != nil || !strings.Contains(got, "+unstaged") {
		t.Errorf("未暂存：b.txt 的差异应该是没 add 的那一行，拿到 %q, err=%v", got, err)
	}
	got, err = Diff(root, IndexRef, "", "a.txt")
	if err != nil || got != "" {
		t.Errorf("未暂存：a.txt 已经 add、之后没再改，从暂存区出发不该有差异，拿到 %q, err=%v", got, err)
	}
	got, err = Diff(root, IndexRef, "", "c.txt")
	if err != nil || !strings.Contains(got, "+new") {
		t.Errorf("未暂存：没 add 的新文件要合成一份全新增的差异，拿到 %q, err=%v", got, err)
	}

	got, err = Diff(root, IndexRef, IndexRef, "a.txt")
	if err != nil || got != "" {
		t.Errorf("两端都是暂存区不该有差异，拿到 %q, err=%v", got, err)
	}
}

// Show 写成暂存区时读的是 git add 过的版本，不是工作区的，也不是 HEAD 的。
func TestShowStaged(t *testing.T) {
	root := newRepo(t)
	write(t, root, "a.txt", "staged\n")
	run(t, root, "add", "a.txt")
	write(t, root, "a.txt", "unstaged\n")

	got, err := Show(root, IndexRef, "a.txt")
	if err != nil || string(got) != "staged\n" {
		t.Errorf("暂存区里的版本应该是 staged，拿到 %q, err=%v", got, err)
	}
	got, err = Show(root, "", "a.txt")
	if err != nil || string(got) != "1\n2\n3\n" {
		t.Errorf("ref 不写还是 HEAD 的版本，拿到 %q, err=%v", got, err)
	}

	// 没 add 的新文件不在暂存区里：读不到，要报错
	write(t, root, "c.txt", "new\n")
	if _, err := Show(root, IndexRef, "c.txt"); err == nil {
		t.Error("没 add 的新文件不在暂存区里，Show 应该报错")
	}
}

// index 是保留值，但仓库里真有一个叫 index 的分支或 tag 时，它就是那个引用。
func TestIsStaging(t *testing.T) {
	root := newRepo(t)
	if !IsStaging(root, IndexRef) {
		t.Fatal("没有同名引用时 index 应该是暂存区")
	}
	for _, side := range []string{"", "HEAD", "main", "HEAD~1"} {
		if IsStaging(root, side) {
			t.Errorf("%q 不是暂存区的写法", side)
		}
	}

	write(t, root, "a.txt", "on branch index\n")
	run(t, root, "commit", "-q", "-am", "to branch later")
	run(t, root, "branch", IndexRef, "HEAD~1")
	if IsStaging(root, IndexRef) {
		t.Fatal("有叫 index 的分支时应该按那个引用算")
	}
	// 这时对比的是最近一次提交和 index 分支，暂存区里有什么都不相干
	write(t, root, "a.txt", "staged\n")
	run(t, root, "add", "a.txt")
	// index 分支停在头上那个提交：a.txt 从一行变回原来的三行
	assertChanges(t, root, "", IndexRef, []FileChange{
		{Path: "a.txt", Status: "M", Add: 3, Del: 1},
	}, "index 是分支")

	run(t, root, "branch", "-D", IndexRef)
	run(t, root, "reset", "-q", "HEAD", "a.txt")
	run(t, root, "tag", IndexRef, "HEAD~1")
	if IsStaging(root, IndexRef) {
		t.Fatal("有叫 index 的 tag 时应该按那个引用算")
	}
}

// 暂存区的内容指纹跟着 git add 走：只改工作区不变，git add 以后变，HEAD 变了也变。
func TestStagedKeyFollowsGitAdd(t *testing.T) {
	root := newRepo(t)
	head, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if empty, err := StagedEmpty(root); err != nil || !empty {
		t.Fatalf("刚提交的仓库暂存区应该是空的: empty=%v err=%v", empty, err)
	}
	k0, err := StagedKey(root, head)
	if err != nil {
		t.Fatal(err)
	}

	write(t, root, "a.txt", "only in worktree\n")
	k1, err := StagedKey(root, head)
	if err != nil || k1 != k0 {
		t.Errorf("只改工作区、没 git add，暂存区没变，指纹不该变: %s → %s, err=%v", k0, k1, err)
	}

	run(t, root, "add", "a.txt")
	if empty, err := StagedEmpty(root); err != nil || empty {
		t.Errorf("git add 以后暂存区不该是空的: empty=%v err=%v", empty, err)
	}
	k2, err := StagedKey(root, head)
	if err != nil || k2 == k0 {
		t.Errorf("git add 以后指纹应该变: %s → %s, err=%v", k0, k2, err)
	}

	write(t, root, "c.txt", "another staged file\n")
	run(t, root, "add", "c.txt")
	k3, err := StagedKey(root, head)
	if err != nil || k3 == k2 {
		t.Errorf("再 git add 一个文件，指纹应该再变: %s → %s, err=%v", k2, k3, err)
	}

	// 提交以后 .git/index 往往一个字节都没变，变的只是 HEAD；暂存区和 HEAD 的关系变了，键也要变
	run(t, root, "commit", "-q", "-m", "second")
	head2, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	k4, err := StagedKey(root, head2)
	if err != nil || k4 == k3 {
		t.Errorf("提交以后 HEAD 变了，指纹应该变: %s → %s, err=%v", k3, k4, err)
	}
}

// ExportIndex 导出的是 HEAD 加上 git add 的改动，没有没 add 的新文件，也不动用户的仓库。
func TestExportIndex(t *testing.T) {
	root := newRepo(t)
	write(t, root, "a.txt", "staged\n")
	run(t, root, "add", "a.txt")
	write(t, root, "b.txt", "unstaged\n")
	write(t, root, "c.txt", "untracked\n")
	before, err := gitOut(root, "status", "--porcelain=v1", "-z")
	if err != nil {
		t.Fatal(err)
	}

	dir, cleanup, err := ExportIndex(root)
	if err != nil {
		t.Fatalf("导出暂存区失败: %v", err)
	}
	defer cleanup()

	for path, want := range map[string]string{"a.txt": "staged\n", "b.txt": "x\n"} {
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil || string(data) != want {
			t.Errorf("导出的 %s 应该是 %q，拿到 %q, err=%v", path, want, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "c.txt")); !os.IsNotExist(err) {
		t.Errorf("没 add 的新文件不该被导出: err=%v", err)
	}

	after, err := gitOut(root, "status", "--porcelain=v1", "-z")
	if err != nil || string(after) != string(before) {
		t.Errorf("导出不该动用户的仓库: 之前 %q，之后 %q, err=%v", before, after, err)
	}
}

// 暂存区有没解决的冲突时导不出来，报的是一句人话。
// checkout-index 遇到冲突不报错、却什么也不导出，所以不能只看它的退出码。
func TestExportIndexWithConflicts(t *testing.T) {
	root := newRepo(t)
	run(t, root, "checkout", "-q", "-b", "feat")
	write(t, root, "a.txt", "2\n")
	run(t, root, "commit", "-q", "-am", "feat")
	run(t, root, "checkout", "-q", "-")
	write(t, root, "a.txt", "3\n")
	run(t, root, "commit", "-q", "-am", "main")
	// merge 会因为冲突失败，这是要的结果，不走会 t.Fatal 的 run
	if err := exec.Command("git", "-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "feat").Run(); err == nil {
		t.Fatal("merge 应该冲突")
	}

	_, _, err := ExportIndex(root)
	if err == nil || !strings.Contains(err.Error(), "暂存区有未解决的冲突") {
		t.Fatalf("暂存区有冲突时应该报「暂存区有未解决的冲突」，拿到 %v", err)
	}
}
