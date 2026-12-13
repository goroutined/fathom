package goplugin

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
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

// TestTestsAreFilesOfTestedPackage 锁定测试代码的规矩：_test.go 只建文件节点、带上 test 标记，
// 挂在它所在的包下；测试里的 import 不产生包依赖，测试里的函数不建符号。
func TestTestsAreFilesOfTestedPackage(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"a/a.go":      "package a\n\nfunc One() {}\n",
		"a/a_test.go": "package a\n\nimport (\n\t\"testing\"\n\n\t\"example.com/demo/b\"\n)\n\nfunc TestOne(t *testing.T) { b.Two(); _ = One() }\n",
		// 外部测试包（xxx_test）一样算这个包的测试
		"a/external_test.go": "package a_test\n\nimport \"example.com/demo/a\"\n\nfunc TestExternal() { a.One() }\n",
		"b/b.go":             "package b\n\nfunc Two() {}\n",
	})
	g, nodes := build(t, dir)

	a := "package:" + testModule + "/a"
	for _, f := range []string{"a/a_test.go", "a/external_test.go"} {
		n, ok := nodes["file:"+f]
		if !ok {
			t.Fatalf("测试文件 %s 应该作为文件节点挂在包 %s 下", f, a)
		}
		if n.Pkg != testModule+"/a" || n.Attrs["test"] != "true" {
			t.Errorf("测试文件 %s 的归属或标记不对: %+v", f, n)
		}
		if !hasEdge(g, a, "file:"+f, schema.EdgeContains) {
			t.Errorf("缺少 包 → 测试文件 的包含边: %s", f)
		}
	}
	// 测试里的导入不产生依赖：a 的测试 import 了 b，图上不能有 a → b
	if hasEdge(g, a, "package:"+testModule+"/b", schema.EdgeImports) {
		t.Error("测试文件里的 import 不该产生包依赖")
	}
	if hasEdge(g, a, "package:testing", schema.EdgeImports) {
		t.Error("测试文件里的 import 不该产生对 testing 的依赖")
	}
	// 测试里的函数不建符号
	if _, ok := nodes["func:"+testModule+"/a.TestOne"]; ok {
		t.Error("测试函数不该建符号")
	}
	if _, ok := nodes["func:"+testModule+"/a.TestExternal"]; ok {
		t.Error("外部测试包里的函数不该建符号")
	}
	// 实现文件不带标记
	if n := nodes["file:a/a.go"]; n.Attrs != nil {
		t.Errorf("实现文件不该带属性: %+v", n)
	}
}

// TestNotProductDirsLeftOut 锁定「不是产品的目录不进地图」：示例、基准、固定数据整棵不进，
// 主代码对它们的依赖跟着消失；模块路径自己带 example 这种段不受影响。
func TestNotProductDirsLeftOut(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"root.go":                "package demo\n\nfunc Root() {}\n",
		"a/a.go":                 "package a\n\nimport \"example.com/demo/fixtures/seed\"\n\nfunc One() { seed.Load() }\n",
		"examples/hello/main.go": "package main\n\nimport \"example.com/demo/a\"\n\nfunc main() { a.One() }\n",
		"benchmarks/b/b.go":      "package b\n\nimport \"example.com/demo/a\"\n\nfunc Run() { a.One() }\n",
		"fixtures/seed/seed.go":  "package seed\n\nfunc Load() {}\n",
	})
	g, nodes := build(t, dir)

	for _, id := range []string{
		"package:example.com/demo",
		"package:" + testModule + "/a",
	} {
		if _, ok := nodes[id]; !ok {
			t.Errorf("缺少节点 %s", id)
		}
	}
	for _, id := range []string{
		"package:" + testModule + "/examples/hello",
		"package:" + testModule + "/benchmarks/b",
		"package:" + testModule + "/fixtures/seed",
		"file:examples/hello/main.go",
		"file:benchmarks/b/b.go",
		"file:fixtures/seed/seed.go",
		"func:" + testModule + "/benchmarks/b.Run",
	} {
		if _, ok := nodes[id]; ok {
			t.Errorf("不是产品的目录不该进地图: %s", id)
		}
	}
	if hasEdge(g, "package:"+testModule+"/a", "package:"+testModule+"/fixtures/seed", schema.EdgeImports) {
		t.Error("指向不进地图的目录的依赖不该留着")
	}
	for _, e := range g.Edges {
		if _, ok := nodes[e.To]; !ok {
			t.Errorf("边的终点不存在: %s", e.To)
		}
	}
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

// 下面两个接口和引擎里的方法集一样。插件不许 import 引擎，所以就地声明：方法同名、签名相同，内核那边就认。
// 插件在内核眼里是 source 这个类型，可选能力要靠类型断言拿，所以这里也从 source 断言，不从 *Plugin 断言。
type source interface {
	Index(ctx context.Context, root string) (*schema.Graph, error)
	Lang() string
}

// ruleVersioned 对应 engine/internal/index 里的 RuleVersioned。
type ruleVersioned interface{ RuleVersion() int }

// TestRuleVersion 锁定插件报了规则版本：快照库只认同一个版本下生成的快照，不报的话旧缓存永远不会作废。
func TestRuleVersion(t *testing.T) {
	var src source = New()
	v, ok := src.(ruleVersioned)
	if !ok {
		t.Fatal("插件没有实现 RuleVersion")
	}
	if v.RuleVersion() != 2 {
		t.Errorf("规则版本应该是 2（测试只建文件节点、排除目录、package main 报成入口），实际 %d", v.RuleVersion())
	}
}

// TestEntries 锁定入口的报法：package main 所在的包，按路径排序；不进地图的目录里的 main 包不算。
func TestEntries(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"cmd/b/main.go":          "package main\n\nimport \"example.com/demo/lib\"\n\nfunc main() { lib.Use() }\n",
		"cmd/b/main_test.go":     "package main\n\nfunc TestMain(m *testing.M) {}\n",
		"cmd/a/main.go":          "package main\n\nfunc main() {}\n",
		"lib/lib.go":             "package lib\n\nfunc Use() {}\n",
		"examples/hello/main.go": "package main\n\nfunc main() {}\n",
	})
	g, _ := build(t, dir)
	want := []string{"package:" + testModule + "/cmd/a", "package:" + testModule + "/cmd/b"}
	if !reflect.DeepEqual(g.Entries, want) {
		t.Errorf("入口不对: %v，应为 %v", g.Entries, want)
	}
}

// 没有 package main 时留空，引擎会退回「没人导入的算入口」。
func TestEntriesNone(t *testing.T) {
	g, _ := build(t, writeModule(t, map[string]string{"lib/lib.go": "package lib\n"}))
	if g.Entries != nil {
		t.Errorf("没有 package main 时不该报入口: %v", g.Entries)
	}
}
