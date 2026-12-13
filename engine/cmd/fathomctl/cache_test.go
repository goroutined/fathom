package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/store"
	"github.com/goroutined/fathom/schema"
)

// cache list 要能看出每个库是哪一版规则生成的：语言插件改了规则以后，用户靠它确认
// 旧缓存已经换成了新的。库里没有快照时不写规则版本，因为无从说起。
func TestCacheListShowsRuleVersion(t *testing.T) {
	cache := t.TempDir()
	// 造缓存的这一半跑在测试进程里，缓存目录也要指过去，不碰用户自己的缓存
	t.Setenv("FATHOM_CACHE_DIR", cache)

	// 在缓存里造一个仓库的库：每一版规则各开一次库，存进几份快照。
	//
	// 先后必须写死，不能用 map：打开库时会删掉比当前规则版本旧的快照（见 store 的 pruneOlder），
	// 先写旧版再开新版，旧快照就没了。用 map 的话每次遍历的顺序不一样，这个测试就时过时不过。
	type version struct {
		rules int
		saves [][2]string
	}
	seed := func(name string, versions []version) {
		t.Helper()
		repo := filepath.Join(t.TempDir(), name)
		for _, v := range versions {
			s, err := store.Open(repo, "go", v.rules)
			if err != nil {
				t.Fatalf("打开 %s 的库失败: %v", name, err)
			}
			for _, k := range v.saves {
				if err := s.Save(k[0], k[1], &schema.Graph{Lang: "go", Root: repo}); err != nil {
					t.Fatalf("存快照失败: %v", err)
				}
			}
			s.Close()
		}
		if err := store.Touch(repo, "example.com/"+name); err != nil {
			t.Fatalf("登记 %s 失败: %v", name, err)
		}
	}
	seed("repo-current", []version{{rules: 3, saves: [][2]string{
		{store.KindCommit, "c1"}, {store.KindCommit, "c2"}, {store.KindWorktree, "w1"},
	}}})
	// 新旧两版并存：规则升过之后，旧版本的服务还在往同一个库里写。
	// 所以要先开新版本、再开旧版本，两版才都在库里；反过来（先旧后新）新版本一打开就把旧快照清掉了，
	// 那是升级以后的正常结果，另一条路见 store 的 TestOpenPrunesOlder
	seed("repo-mixed", []version{
		{rules: 4, saves: [][2]string{{store.KindCommit, "new"}}},
		{rules: 3, saves: [][2]string{{store.KindCommit, "old1"}, {store.KindCommit, "old2"}}},
	})
	seed("repo-empty", []version{{rules: 3}})

	code, out, errs := runCLI(t, cache, "cache", "list")
	if code != 0 || errs != "" {
		t.Fatalf("cache list 退出码 %d，标准错误 %q", code, errs)
	}
	lineOf := func(name string) string {
		t.Helper()
		i := strings.Index(out, name)
		if i < 0 {
			t.Fatalf("cache list 的输出里没有 %s:\n%s", name, out)
		}
		line := out[i:]
		if nl := strings.IndexByte(line, '\n'); nl >= 0 {
			line = line[:nl]
		}
		return line
	}
	for name, want := range map[string]string{
		"repo-current": "go 提交2 工作区1 规则3",
		"repo-mixed":   "go 提交3 工作区0 规则3,4",
		"repo-empty":   "go 提交0 工作区0",
	} {
		if line := lineOf(name); !strings.Contains(line, want) {
			t.Errorf("%s 这一行缺少 %q:\n%s", name, want, line)
		}
	}
	if line := lineOf("repo-empty"); strings.Contains(line, "规则") {
		t.Errorf("没有快照的库不该写规则版本:%s", line)
	}
}
