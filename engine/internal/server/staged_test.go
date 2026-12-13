package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/engine/internal/index"
	"github.com/goroutined/fathom/engine/internal/view"
	"github.com/goroutined/fathom/schema"
)

// dirPlugin 把目录下的每个文件记成一个包节点，图跟着目录内容走：
// 暂存区里只有 git add 过的文件，工作区里才是全部文件，这样才看得出对比的两端各是哪一份。
// 点开头的文件不算：关联的工作区里 .git 是个文件，它不是源码。
type dirPlugin struct{}

func (dirPlugin) Lang() string { return "files" }

func (dirPlugin) Index(_ context.Context, root string) (*schema.Graph, error) {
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

// fileServer 建一个用 dirPlugin 的服务，缓存指到临时目录。
func fileServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("FATHOM_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))
	pick := func(string) (index.Source, error) { return dirPlugin{}, nil }
	return New(pick)
}

// gitRepo 建一个提交过 a.txt 的仓库。
func gitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	gitDo(t, root, "init", "-q")
	putFile(t, root, "a.txt", "a\n")
	gitDo(t, root, "add", "a.txt")
	gitDo(t, root, "commit", "-q", "-m", "init")
	return root
}

// pageData 取页面里内嵌的数据：对比的两端、文件清单、这句「谁跟谁比」都在里面。
func pageData(t *testing.T, s *Server, repo, query string) view.Data {
	t.Helper()
	body := get(t, s, "/?repo="+url.QueryEscape(repo)+query).Body.String()
	const openTag = "<script type=\"application/json\" id=\"fathom-data\">"
	i := strings.Index(body, openTag)
	if i < 0 {
		t.Fatal("页面里没有内嵌的数据")
	}
	data := body[i+len(openTag):]
	j := strings.Index(data, "</script>")
	if j < 0 {
		t.Fatal("页面里内嵌的数据没有收尾")
	}
	var d view.Data
	if err := json.Unmarshal([]byte(data[:j]), &d); err != nil {
		t.Fatalf("页面里内嵌的数据解析不了: %v", err)
	}
	return d
}

// changePaths 是页面里文件清单上的路径，按顺序。
func changePaths(cs []view.Change) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Path)
	}
	return out
}

// packageNames 是地图上有哪些包（这里每个文件是一个包）。
func packageNames(ps []view.Package) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

// hasRef 报告候选里有没有某个引用。
func hasRef(entries []view.RefEntry, ref string) bool {
	for _, e := range entries {
		if e.Ref == ref {
			return true
		}
	}
	return false
}

const stagedOption = "暂存区 · 已 git add 的改动"

// 基线和目标两个下拉都多一项「暂存区」；不是 git 仓库时没有这一项。
func TestRefEntriesListStaged(t *testing.T) {
	root := gitRepo(t)
	for name, entries := range map[string][]view.RefEntry{
		"基线（目标是工作区）":  baseEntries(root, ""),
		"基线（目标是别的版本）": baseEntries(root, "HEAD"),
		"目标":          targetEntries(root),
	} {
		found := false
		for _, e := range entries {
			if e.Ref == git.IndexRef {
				found = true
				if e.Label != stagedOption {
					t.Errorf("%s：暂存区那一项的说明应该是 %q，拿到 %q", name, stagedOption, e.Label)
				}
			}
		}
		if !found {
			t.Errorf("%s的候选里缺少暂存区: %+v", name, entries)
		}
	}

	non := t.TempDir()
	for name, entries := range map[string][]view.RefEntry{"基线": baseEntries(non, ""), "目标": targetEntries(non)} {
		if hasRef(entries, git.IndexRef) {
			t.Errorf("不是 git 仓库时%s不该有暂存区: %+v", name, entries)
		}
	}
}

// compareText 把三种「未提交」分开说：已暂存、未暂存、全部。
func TestCompareTextWithStaged(t *testing.T) {
	root := gitRepo(t)
	head, err := git.Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commit := "最近一次提交（" + head[:8] + "）"
	const staged = "暂存区（已经 git add、还没提交的内容）"
	cases := map[string]struct{ base, target, text string }{
		"已暂存":     {"", git.IndexRef, "比较：" + commit + " → " + staged},
		"未暂存":     {git.IndexRef, "", "比较：" + staged + " → 工作区（还没 git add 的改动，含新文件）"},
		"两端都是暂存区": {git.IndexRef, git.IndexRef, "比较：" + staged + " → " + staged},
	}
	for name, c := range cases {
		// 页面传进来的第四个参数是 BaseRef；基线是暂存区时它就是 index
		got := compareText(root, c.base, c.target, git.IndexRef, true)
		if got.Text != c.text || got.Tip == "" {
			t.Errorf("%s：%q（提示 %q），应为 %q", name, got.Text, got.Tip, c.text)
		}
	}
	// 不带暂存区的对比一字不变
	branch := currentBranch(root)
	if branch == "" {
		branch = "HEAD"
	}
	if got := compareText(root, "", "", head, true); got.Text != "比较："+commit+" → 工作区（当前在 "+branch+"）" {
		t.Errorf("默认的对比不该受影响，拿到 %q", got.Text)
	}
}

// 三种模式走一遍服务端：页面内嵌的文件清单和地图、文件接口、差异接口、/api/arch 都认 index。
func TestStagedSidesThroughServer(t *testing.T) {
	root := gitRepo(t)
	s := fileServer(t)
	head, err := git.Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, root, "staged.txt", "staged\n")
	gitDo(t, root, "add", "staged.txt")
	putFile(t, root, "wt.txt", "not added\n")
	query := "repo=" + url.QueryEscape(root)

	// 已暂存：最近一次提交 → 暂存区
	d := pageData(t, s, root, "&target="+git.IndexRef)
	if d.TargetRef != git.IndexRef || d.BaseRef != head || d.CompareError != "" {
		t.Errorf("已暂存：目标 %q，基线 %q，目标错误 %q", d.TargetRef, d.BaseRef, d.CompareError)
	}
	if got := changePaths(d.Changes); strings.Join(got, ",") != "staged.txt" {
		t.Errorf("已暂存的文件清单只有 git add 的那个文件，拿到 %v", got)
	}
	if got := packageNames(d.Packages); strings.Join(got, ",") != "a.txt,staged.txt" {
		t.Errorf("已暂存的地图是暂存区的图：拿到 %v", got)
	}

	// 未暂存：暂存区 → 工作区
	d = pageData(t, s, root, "&base="+git.IndexRef)
	if d.TargetRef != "" || d.BaseRef != git.IndexRef || d.BaselineError != "" {
		t.Errorf("未暂存：目标 %q，基线 %q，基线错误 %q", d.TargetRef, d.BaseRef, d.BaselineError)
	}
	if got := changePaths(d.Changes); strings.Join(got, ",") != "wt.txt" {
		t.Errorf("未暂存的文件清单是没 add 的文件和新文件，拿到 %v", got)
	}
	if got := packageNames(d.Packages); strings.Join(got, ",") != "a.txt,staged.txt,wt.txt" {
		t.Errorf("未暂存的地图是工作区的图：拿到 %v", got)
	}

	// 全部未提交
	d = pageData(t, s, root, "")
	if got := changePaths(d.Changes); strings.Join(got, ",") != "staged.txt,wt.txt" || d.BaseRef != head {
		t.Errorf("全部未提交的文件清单两个都有，拿到 %v，基线 %q", got, d.BaseRef)
	}

	// 文件接口：ref 写暂存区，读到的是 git add 过的版本；没 add 的文件不在暂存区里
	if got := get(t, s, "/api/file?"+query+"&ref="+git.IndexRef+"&path=staged.txt").Body.String(); got != "staged\n" {
		t.Errorf("暂存区里的 staged.txt 应该是 git add 的内容，拿到 %q", got)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/file?"+query+"&ref="+git.IndexRef+"&path=wt.txt", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("没 add 的文件不在暂存区里，应该读不到，状态 %d", rec.Code)
	}
	// 页面读目标版本的文件时不带 ref、只带 target
	if got := get(t, s, "/api/file?"+query+"&target="+git.IndexRef+"&path=a.txt").Body.String(); got != "a\n" {
		t.Errorf("target 写暂存区时读到的是暂存区里的版本，拿到 %q", got)
	}

	// 差异接口
	if got := get(t, s, "/api/diff?"+query+"&target="+git.IndexRef+"&path=staged.txt").Body.String(); !strings.Contains(got, "+staged") {
		t.Errorf("到暂存区为止的差异里应该有 git add 的那一行，拿到 %q", got)
	}
	if got := get(t, s, "/api/diff?"+query+"&base="+git.IndexRef+"&path=wt.txt").Body.String(); !strings.Contains(got, "+not added") {
		t.Errorf("从暂存区出发的差异里应该有没 add 的那一行，拿到 %q", got)
	}

	// /api/arch 也认 index
	getArch(t, s, root, "&target="+git.IndexRef)
}

// 暂存区建不起来时页面照常打开，原因写在数据里：有冲突、不是 git 仓库两种。
func TestStagedErrorsThroughServer(t *testing.T) {
	s := fileServer(t)

	non := t.TempDir()
	putFile(t, non, "x.txt", "x\n")
	for query, field := range map[string]string{"&target=" + git.IndexRef: "目标", "&base=" + git.IndexRef: "基线"} {
		d := pageData(t, s, non, query)
		got := d.CompareError
		if field == "基线" {
			got = d.BaselineError
		}
		if !strings.Contains(got, "不是 git 仓库，没有暂存区") {
			t.Errorf("不是 git 仓库时%s该说明没有暂存区，拿到 %q", field, got)
		}
		if hasRef(d.Targets, git.IndexRef) {
			t.Errorf("不是 git 仓库时目标下拉不该有暂存区: %+v", d.Targets)
		}
	}

	root := gitRepo(t)
	gitDo(t, root, "checkout", "-q", "-b", "feat")
	putFile(t, root, "a.txt", "feat\n")
	gitDo(t, root, "commit", "-q", "-am", "feat")
	gitDo(t, root, "checkout", "-q", "-")
	putFile(t, root, "a.txt", "main\n")
	gitDo(t, root, "commit", "-q", "-am", "main")
	_ = exec.Command("git", "-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "feat").Run()

	d := pageData(t, s, root, "&target="+git.IndexRef)
	if !strings.Contains(d.CompareError, "暂存区有未解决的冲突，没法对比") {
		t.Errorf("目标是暂存区：应该说明暂存区有冲突，拿到 %q", d.CompareError)
	}
	d = pageData(t, s, root, "&base="+git.IndexRef)
	if !strings.Contains(d.BaselineError, "暂存区有未解决的冲突，没法对比") {
		t.Errorf("基线是暂存区：应该说明暂存区有冲突，拿到 %q", d.BaselineError)
	}
}
