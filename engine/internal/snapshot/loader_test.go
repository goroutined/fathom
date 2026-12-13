package snapshot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goroutined/fathom/engine/internal/store"
	"github.com/goroutined/fathom/schema"
)

// plainPlugin 是最小的语言插件：不报规则版本，图里只有一个包节点，名字取自 mark。
// calls 数它被叫了几次，命中缓存时不会加。
type plainPlugin struct {
	lang  string
	mark  string
	calls *int32
}

func (p *plainPlugin) Lang() string { return p.lang }

func (p *plainPlugin) Index(context.Context, string) (*schema.Graph, error) {
	atomic.AddInt32(p.calls, 1)
	pkg := "example.com/m/" + p.mark
	return &schema.Graph{
		Lang:   p.lang,
		Module: "example.com/m",
		Nodes:  []schema.Node{{ID: "package:" + pkg, Kind: schema.KindPackage, Name: p.mark, Pkg: pkg}},
	}, nil
}

// versionedPlugin 在 plainPlugin 之外多报一个规则版本。
type versionedPlugin struct {
	plainPlugin
	version int
}

func (p *versionedPlugin) RuleVersion() int { return p.version }

// newRepo 造一个提交过一次的 git 仓库。缓存指到临时目录，不碰用户自己的缓存。
func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git，建不了测试仓库")
	}
	t.Setenv("FATHOM_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	return root
}

// packageNames 把图里的包名按顺序读出来，用来确认读到的是哪一版规则产出的图。
func packageNames(g *schema.Graph) []string {
	out := make([]string, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		if n.Kind == schema.KindPackage {
			out = append(out, n.Name)
		}
	}
	return out
}

// 规则版本没变时第二次直接读缓存，不再索引；读到的还是第一次那张图。
func TestWorktreeCacheHitWhenRulesUnchanged(t *testing.T) {
	repo := newRepo(t)
	var calls int32
	plain := &plainPlugin{lang: "x", mark: "same", calls: &calls}

	res, err := New(plain).Worktree(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "重新索引" || atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("第一次应该索引一次: 来源 %q，索引次数 %d", res.Source, calls)
	}
	res, err = New(plain).Worktree(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "缓存命中" || atomic.LoadInt32(&calls) != 1 {
		t.Errorf("规则没变，第二次应该读缓存: 来源 %q，索引次数 %d", res.Source, calls)
	}

	// 没报规则版本的插件和报了 0 的是同一版，共用同一份缓存
	v0 := &versionedPlugin{plainPlugin: plainPlugin{lang: "x", mark: "v0", calls: &calls}, version: 0}
	res, err = New(v0).Worktree(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "缓存命中" || atomic.LoadInt32(&calls) != 1 {
		t.Errorf("规则 0 应该命中规则 0 的缓存: 来源 %q，索引次数 %d", res.Source, calls)
	}
	if got := packageNames(res.Graph); len(got) != 1 || got[0] != "same" {
		t.Errorf("读到的应该是缓存里那张图（包 same），得到 %v", got)
	}
}

// 规则版本变了：工作区快照和提交快照一起作废、重新索引。
// 旧版规则存的提交快照不能再被当成基线读出来，否则拿它和新图比，到处都是假改动。
func TestRulesChangeInvalidatesSnapshots(t *testing.T) {
	repo := newRepo(t)
	var calls int32
	// 工作区留一处未提交的改动：工作区快照按指纹存，HEAD 的快照按 commit 存，两份的键不同
	if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plain := &plainPlugin{lang: "x", mark: "old", calls: &calls}

	if _, err := New(plain).Worktree(repo, false); err != nil {
		t.Fatal(err)
	}
	// 基线第一次要在临时 worktree 里索引，之后直接读库
	_, head, err := New(plain).AtRef(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(plain).AtRef(repo, "HEAD"); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Fatalf("规则 0 时应该一共索引两次（工作区一次、HEAD 一次）: %d", n)
	}

	// 规则升到 1，图也跟着变
	v1 := &versionedPlugin{plainPlugin: plainPlugin{lang: "x", mark: "new", calls: &calls}, version: 1}
	res, err := New(v1).Worktree(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "重新索引" || atomic.LoadInt32(&calls) != 3 {
		t.Errorf("规则变了，工作区的图应该重新索引: 来源 %q，索引次数 %d", res.Source, calls)
	}
	if got := packageNames(res.Graph); len(got) != 1 || got[0] != "new" {
		t.Errorf("工作区的图应该是新规则产出的（包 new），得到 %v", got)
	}

	g, hash, err := New(v1).AtRef(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if hash != head || atomic.LoadInt32(&calls) != 4 {
		t.Errorf("规则变了，HEAD 的快照应该重新建: commit %.8s（应为 %.8s），索引次数 %d（应为 4）", hash, head, calls)
	}
	if got := packageNames(g); len(got) != 1 || got[0] != "new" {
		t.Errorf("HEAD 的图应该是新规则产出的（包 new），得到 %v", got)
	}
	if _, _, err := New(v1).AtRef(repo, "HEAD"); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&calls); n != 4 {
		t.Errorf("新快照存下来之后，第二次读 HEAD 不该再索引: 索引次数 %d", n)
	}

	// 规则 0 的两份已经从库里删掉，只剩规则 1 的两份
	st, err := store.Open(repo, "x", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n, err := st.Count(); err != nil || n != 2 {
		t.Errorf("库里应该只剩规则 1 的工作区和 HEAD 两份快照: n=%d err=%v", n, err)
	}
}
