package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/snapshot"
)

// exportedData 跑一次 view，把导出的页面里内嵌的数据读出来：页面打开时画的就是这一份。
func exportedData(t *testing.T, args ...string) map[string]any {
	t.Helper()
	out := filepath.Join(t.TempDir(), "map.html")
	runView(append([]string{"-out", out}, args...))
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	const openTag = `<script type="application/json" id="fathom-data">`
	i := strings.Index(string(data), openTag)
	if i < 0 {
		t.Fatal("导出的页面里没有内嵌的数据")
	}
	body := string(data)[i+len(openTag):]
	j := strings.Index(body, "</script>")
	if j < 0 {
		t.Fatal("导出的页面里内嵌的数据没有收尾")
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(body[:j]), &d); err != nil {
		t.Fatalf("内嵌的数据不是 JSON: %v", err)
	}
	return d
}

// changedPackages 列出有结构变化的包（去掉模块前缀），按名字排好序。
func changedPackages(d map[string]any) []string {
	df, _ := d["diff"].(map[string]any)
	pkgs, _ := df["Packages"].([]any)
	var out []string
	for _, p := range pkgs {
		m, _ := p.(map[string]any)
		for _, k := range []string{"Added", "Removed", "Modified", "NewImports", "GoneImports"} {
			if list, _ := m[k].([]any); len(list) > 0 {
				pkg, _ := m["Pkg"].(string)
				out = append(out, strings.TrimPrefix(pkg, diffModule+"/"))
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// changedFiles 列出文件级的变更（路径加状态），按路径排好序。
func changedFiles(d map[string]any) []string {
	cs, _ := d["changes"].([]any)
	var out []string
	for _, c := range cs {
		m, _ := c.(map[string]any)
		path, _ := m["path"].(string)
		status, _ := m["status"].(string)
		out = append(out, path+" "+status)
	}
	sort.Strings(out)
	return out
}

// view 的 -base、-target 和 serve、diff 走同一条解析：写成 index 就是暂存区。
// 已暂存的那份只看得到 git add 过的，未暂存的那份只看得到还没 add 的，文件级的变更也跟着两端走。
func TestViewComparesTheStagingArea(t *testing.T) {
	repo := newDiffRepo(t)
	write(t, repo.root, "s/s.go", "package s\n\nfunc Staged() {}\n")
	gitRun(t, repo.root, "add", "s/s.go")
	write(t, repo.root, "u/u.go", "package u\n\nfunc Unstaged() {}\n")

	cases := []struct {
		name  string
		args  []string
		end   string // diff 里标着「暂存区」的那一端
		pkgs  string
		files string
	}{
		{"已暂存", []string{"-target", "index"}, "Target", "s", "s/s.go A"},
		{"未暂存", []string{"-base", "index"}, "Base", "u", "u/u.go A"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := exportedData(t, append([]string{"-repo", repo.root}, c.args...)...)
			df, _ := d["diff"].(map[string]any)
			if got := df[c.end]; got != snapshot.StagedName {
				t.Errorf("对比的 %s 应该是 %q，实际 %v", c.end, snapshot.StagedName, got)
			}
			if got := strings.Join(changedPackages(d), ","); got != c.pkgs {
				t.Errorf("有结构变化的包得到 %q，想要 %q", got, c.pkgs)
			}
			if got := strings.Join(changedFiles(d), ";"); got != c.files {
				t.Errorf("文件级的变更得到 %q，想要 %q", got, c.files)
			}
		})
	}
}

// 哪一端建不起来，view 就报后端那句人话、以失败退出，不留下半截文件。
func TestViewReportsUnbuildableEnds(t *testing.T) {
	repo := newDiffRepo(t)
	out := filepath.Join(t.TempDir(), "map.html")
	code, _, errs := runCLI(t, t.TempDir(), "view", "-repo", repo.root, "-target", "nosuchbranch", "-out", out)
	if code != 1 || !strings.Contains(errs, "目标建不起来") {
		t.Errorf("应该退出码 1 并说明目标建不起来，实际 %d：\n%s", code, errs)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("失败时不该写出文件：%v", err)
	}
}
