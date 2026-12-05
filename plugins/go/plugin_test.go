package goplugin

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/goroutined/fathom/schema"
)

const testModule = "example.com/demo"

// writeModule 在临时目录里造一个最小 Go 模块。
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module " + testModule + "\n\ngo 1.21\n"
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

func build(t *testing.T, dir string) (*schema.Graph, map[string]schema.Node) {
	t.Helper()
	g, err := New().Index(context.Background(), dir)
	if err != nil {
		t.Fatalf("索引失败: %v", err)
	}
	nodes := make(map[string]schema.Node, len(g.Nodes))
	for _, n := range g.Nodes {
		nodes[n.ID] = n
	}
	return g, nodes
}

func hasEdge(g *schema.Graph, from, to string, kind schema.EdgeKind) bool {
	for _, e := range g.Edges {
		if e.From == from && e.To == to && e.Kind == kind {
			return true
		}
	}
	return false
}

func TestIndexBasics(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"a/a.go": `package a

type Store interface {
	Get(key string) (string, error)
}

type service struct {
	store Store
}

func New(s Store) *service {
	svc := &service{store: s}
	_, _ = svc.Get("boot")
	return svc
}

func (s *service) Get(key string) (string, error) {
	return s.store.Get(key)
}
`,
		"b/b.go": `package b

import "example.com/demo/a"

type Holder struct{ S a.Store }

func Use(s a.Store) *Holder {
	return &Holder{S: s}
}
`,
	})

	g, nodes := build(t, dir)

	wantIDs := []string{
		"package:" + testModule + "/a",
		"package:" + testModule + "/b",
		"type:" + testModule + "/a.Store",
		"type:" + testModule + "/a.service",
		"type:" + testModule + "/b.Holder",
		"func:" + testModule + "/a.New",
		"method:" + testModule + "/a.service.Get",
		"method:" + testModule + "/a.Store.Get", // 接口方法也是符号
		"func:" + testModule + "/b.Use",
	}
	for _, id := range wantIDs {
		if _, ok := nodes[id]; !ok {
			t.Errorf("缺少节点 %s", id)
		}
	}

	if !hasEdge(g, "package:"+testModule+"/b", "package:"+testModule+"/a", schema.EdgeImports) {
		t.Error("缺少 b → a 的 import 边")
	}
	if !hasEdge(g, "func:"+testModule+"/a.New", "method:"+testModule+"/a.service.Get", schema.EdgeCalls) {
		t.Error("缺少调用边")
	}
	// 接口调用落在接口方法的声明上，不猜测具体实现
	if !hasEdge(g, "method:"+testModule+"/a.service.Get", "method:"+testModule+"/a.Store.Get", schema.EdgeCalls) {
		t.Error("接口调用应该落到接口方法声明上")
	}
	// 接口方法挂在接口类型下
	if !hasEdge(g, "type:"+testModule+"/a.Store", "method:"+testModule+"/a.Store.Get", schema.EdgeContains) {
		t.Error("接口方法应该挂在接口类型下")
	}
	// 类型引用
	if !hasEdge(g, "type:"+testModule+"/b.Holder", "type:"+testModule+"/a.Store", schema.EdgeReferences) {
		t.Error("结构体字段类型应该产生引用边")
	}
}

// TestIdentityIgnoresFilePath 锁定身份规则里最关键的一条：
// 同包内把函数挪到另一个文件，图的节点集合不应该有任何变化。
func TestIdentityIgnoresFilePath(t *testing.T) {
	before := writeModule(t, map[string]string{
		"a/a.go": "package a\n\nfunc One() {}\n",
		"a/b.go": "package a\n\nfunc Two() {}\n",
	})
	after := writeModule(t, map[string]string{
		"a/a.go": "package a\n\nfunc One() {}\n\nfunc Two() {}\n",
	})

	_, n1 := build(t, before)
	_, n2 := build(t, after)

	// 只比较符号节点。文件节点本来就应该随布局变化，那不是身份问题。
	ids1 := make([]string, 0, len(n1))
	for id, n := range n1 {
		if n.Kind != schema.KindFile {
			ids1 = append(ids1, id)
		}
	}
	ids2 := make([]string, 0, len(n2))
	for id, n := range n2 {
		if n.Kind != schema.KindFile {
			ids2 = append(ids2, id)
		}
	}
	sort.Strings(ids1)
	sort.Strings(ids2)

	if len(ids1) != len(ids2) {
		t.Fatalf("挪动函数后节点数变了: %d → %d", len(ids1), len(ids2))
	}
	for i := range ids1 {
		if ids1[i] != ids2[i] {
			t.Errorf("节点集合不一致: %s vs %s", ids1[i], ids2[i])
		}
	}
}

// TestEdgesNeverDangle 保证不会产出指向不存在节点的边。
func TestEdgesNeverDangle(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"a/a.go": `package a

import "context"

type T struct{ ctx context.Context }

func (t *T) Go(ctx context.Context) { _ = ctx }
`,
	})
	g, nodes := build(t, dir)
	for _, e := range g.Edges {
		if _, ok := nodes[e.From]; !ok {
			t.Errorf("边的起点不存在: %s", e.From)
		}
		if _, ok := nodes[e.To]; !ok {
			t.Errorf("边的终点不存在: %s", e.To)
		}
	}
}
