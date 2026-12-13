package treelang

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var tsLike = map[string]bool{".ts": true, ".js": true}

// 不在 git 仓库里的目录只靠名字规则：点开头的目录和 skipDir 跳过，别的都在。
func TestWalkFilesByName(t *testing.T) {
	if underGit(os.TempDir()) {
		t.Skip("临时目录本身在 git 仓库里，忽略规则会生效，测不了纯名字规则")
	}
	dir := writeTree(t, map[string]string{
		"src/a.ts":          "export const a = 1;",
		".hidden/b.ts":      "export const b = 1;",
		"node_modules/c.js": "export const c = 1;",
		"release/x.js":      "export const x = 1;", // 没进版本库不等于产物：不在 git 仓库里就不猜
	})
	got, err := WalkFiles(dir, tsLike, map[string]bool{"node_modules": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{"release/x.js", "src/a.ts"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("走出来的文件不对: %v，应为 %v", got, want)
	}
}

// 被 git 忽略的目录整棵不进：打包产物目录名字五花八门，靠 .gitignore 认。
// 已经进了版本库的目录不受影响，哪怕它的名字和被忽略的目录一样（有的仓库 scripts/release 是发版脚本）。
func TestWalkFilesSkipsGitIgnoredDirs(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("没装 git")
	}
	dir := writeTree(t, map[string]string{
		"src/a.ts":                                    "export const a = 1;",
		"scripts/release/publish.ts":                  "export const p = 1;",
		"dist-electron/main/index.js":                 "export const m = 1;",
		"release/win-unpacked/resources/app/index.js": "export const r = 1;",
	})
	run := func(args ...string) {
		t.Helper()
		args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)
		if out, err := exec.Command(git, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	run("add", "src/a.ts", "scripts/release/publish.ts")
	run("commit", "-qm", "init")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("dist-electron/\nrelease/\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := WalkFiles(dir, tsLike, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{"scripts/release/publish.ts", "src/a.ts"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("走出来的文件不对: %v，应为 %v", got, want)
	}
}

// git 不可用或者目录不是仓库时，WalkFiles 不报错，只是不再有忽略规则。
func TestWalkFilesGitFailureIsHarmless(t *testing.T) {
	dir := writeTree(t, map[string]string{"src/a.ts": "export const a = 1;"})
	// 往上找不到 .git 时不会去起 git；这里只保证普通目录照常能走
	got, err := WalkFiles(dir, tsLike, nil, nil)
	if err != nil || len(got) != 1 || got[0] != "src/a.ts" {
		t.Errorf("普通目录走出来的文件不对: %v %v", got, err)
	}
}

func TestHasNotProductDir(t *testing.T) {
	for _, p := range []string{"examples/a", "a/benchmarks/b", "a/b/__fixtures__/c", "fixtures"} {
		if !HasNotProductDir(p) {
			t.Errorf("%s 里有不是产品的目录，应该认出来", p)
		}
	}
	for _, p := range []string{"src/a", "a/tests/b", "a/testutil", "exampleship/app"} {
		if HasNotProductDir(p) {
			t.Errorf("%s 不该被当成不是产品的目录", p)
		}
	}
}

func TestTestAttrs(t *testing.T) {
	if TestAttrs()[AttrTest] != "true" {
		t.Errorf("测试文件的标记应该是 %s=true，实际 %v", AttrTest, TestAttrs())
	}
}
