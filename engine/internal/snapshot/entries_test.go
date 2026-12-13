package snapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goroutined/fathom/engine/internal/view"
	"github.com/goroutined/fathom/schema"
)

// entryPlugin 产出的图带着入口声明和库入口声明，还有一条只为了类型的导入边。
// cli 和 web 是入口，都导入 app，app 导入 core；legacy 没人导入、它导入 app；
// sdk 是库对外的入口，它导入 core，从 cli、web 都走不到它；web 另有一条只为了类型的边指向 util。
type entryPlugin struct{ calls *int32 }

func (p *entryPlugin) Lang() string { return "x" }

func (p *entryPlugin) Index(context.Context, string) (*schema.Graph, error) {
	atomic.AddInt32(p.calls, 1)
	return entryGraph(), nil
}

func entryGraph() *schema.Graph {
	const m = "example.com/m"
	pkg := func(name string) string { return "package:" + m + "/" + name }
	node := func(name string) schema.Node {
		return schema.Node{
			ID: pkg(name), Kind: schema.KindPackage, Name: name, Pkg: m + "/" + name,
			Group: []string{name}, Position: schema.Position{File: name},
		}
	}
	g := &schema.Graph{
		Lang: "x", Module: m,
		Nodes: []schema.Node{node("cli"), node("web"), node("app"), node("core"), node("util"), node("legacy"), node("sdk")},
		Edges: []schema.Edge{
			{From: pkg("cli"), To: pkg("app"), Kind: schema.EdgeImports, Count: 2},
			{From: pkg("web"), To: pkg("app"), Kind: schema.EdgeImports, Count: 1},
			{From: pkg("app"), To: pkg("core"), Kind: schema.EdgeImports, Count: 3},
			{From: pkg("legacy"), To: pkg("app"), Kind: schema.EdgeImports, Count: 1},
			{From: pkg("sdk"), To: pkg("core"), Kind: schema.EdgeImports, Count: 1},
			{From: pkg("web"), To: pkg("util"), Kind: schema.EdgeImports, Count: 1, TypeOnly: true},
		},
		// 两组的顺序都故意和节点表的顺序不同：要按写进去的顺序读出来
		Entries:    []string{pkg("web"), pkg("cli")},
		LibEntries: []string{pkg("sdk"), pkg("core")},
	}
	// 和真插件一样把节点和边排好序再交出来：库里读出来的图一定是排过序的，
	// 不排序的话，「冷和热逐字节一样」比的是排序，不是存读
	slices.SortFunc(g.Nodes, func(a, b schema.Node) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(g.Edges, func(a, b schema.Edge) int {
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		if c := strings.Compare(a.To, b.To); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		return boolCompare(a.TypeOnly, b.TypeOnly)
	})
	return g
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// cloneGraph 复制一张图，切片也各复制一份：架构计算拿着原图怎么折腾，都比不到彼此。
func cloneGraph(g *schema.Graph) *schema.Graph {
	c := *g
	c.Nodes = slices.Clone(g.Nodes)
	c.Edges = slices.Clone(g.Edges)
	c.Entries = slices.Clone(g.Entries)
	c.LibEntries = slices.Clone(g.LibEntries)
	return &c
}

// archOutputs 和 fathomctl arch 走同一套（view.Architecture 再排成文本和 JSON），
// 返回带 -pkgs 的文本和 -json 的输出。
func archOutputs(repo string, g *schema.Graph) (text string, report []byte) {
	a := view.Architecture(repo, g)
	stale := view.StaleAnnotations(repo, a)
	text = view.ArchitectureText(a, view.ArchTextOptions{
		Repo: repo, Lang: g.Lang, Module: g.Module, WithPackages: true, Stale: stale,
	})
	report, _ = json.MarshalIndent(view.ArchReport{
		Architecture: a, Packages: view.PackageBands(a), Repo: repo, Lang: g.Lang, Module: g.Module, Stale: stale,
	}, "", "  ")
	return text, report
}

func typeOnlyEdges(g *schema.Graph) int {
	n := 0
	for _, e := range g.Edges {
		if e.TypeOnly {
			n++
		}
	}
	return n
}

// 冷索引和读缓存算出来的架构必须一字不差。
//
// 入口包（Graph.Entries）要跟着快照一起存下来：以前库里只存节点和边，读缓存时入口是空的，
// 分层退回「没人导入的算入口」，同一个仓库两次 arch 的结果对不上。
// 库入口包（Graph.LibEntries）和只为了类型的导入边（TypeOnly）在两条路上也要一致。
//
// 写这个测试时引擎还不读 LibEntries，所以「arch 输出相等」对库入口包没有分辨力，
// 守着它的是上面「整张图逐字节一样」。等引擎把库入口包也当根以后，图里的 sdk 会从「走不到」
// 变成「走得到」，arch 这一段的比对对库入口包也才有分辨力。
func TestArchTextSameColdAndCached(t *testing.T) {
	repo := newRepo(t)
	ld := New(&entryPlugin{calls: new(int32)})

	cold, err := ld.Worktree(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	hot, err := ld.Worktree(repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if cold.Source != "重新索引" || hot.Source != "缓存命中" {
		t.Fatalf("应该先冷索引再读缓存: 第一次 %q，第二次 %q", cold.Source, hot.Source)
	}
	if !reflect.DeepEqual(hot.Graph.Entries, entryGraph().Entries) {
		t.Fatalf("读缓存时入口包丢了或者顺序变了: 得到 %q，应为 %q", hot.Graph.Entries, entryGraph().Entries)
	}
	if !reflect.DeepEqual(hot.Graph.LibEntries, entryGraph().LibEntries) {
		t.Fatalf("读缓存时库入口包丢了或者顺序变了: 得到 %q，应为 %q", hot.Graph.LibEntries, entryGraph().LibEntries)
	}

	// 整张图逐字节一样（先比，免得后面的架构计算动到图）
	coldJSON, _ := json.Marshal(cold.Graph)
	hotJSON, _ := json.Marshal(hot.Graph)
	if !bytes.Equal(coldJSON, hotJSON) {
		t.Errorf("冷索引和读缓存的整张图不逐字节一样:\n 冷 %s\n 热 %s", coldJSON, hotJSON)
	}

	coldText, coldReport := archOutputs(repo, cloneGraph(cold.Graph))
	hotText, hotReport := archOutputs(repo, cloneGraph(hot.Graph))
	if coldText != hotText {
		t.Errorf("arch 的文本输出冷和热不一样:\n--- 冷 ---\n%s\n--- 热 ---\n%s", coldText, hotText)
	}
	if !bytes.Equal(coldReport, hotReport) {
		t.Errorf("arch -json 的输出冷和热不一样:\n--- 冷 ---\n%s\n--- 热 ---\n%s", coldReport, hotReport)
	}

	// 守住测试本身：这张图声明的入口确实会改变输出，不然上面相等说明不了入口被存下来了
	noEntries := cloneGraph(cold.Graph)
	noEntries.Entries = nil
	if other, _ := archOutputs(repo, noEntries); other == coldText {
		t.Fatal("这张图有没有入口声明，arch 的输出都一样，测试说明不了入口包被存下来了；换一张图")
	}

	// 只为了类型的导入边在两条路上都是那一条
	if n := typeOnlyEdges(cold.Graph); n != 1 {
		t.Fatalf("构造的图应该有 1 条仅类型的边，得到 %d", n)
	}
	if n := typeOnlyEdges(hot.Graph); n != 1 {
		t.Errorf("读缓存时仅类型的边应该是 1 条，得到 %d", n)
	}
}
