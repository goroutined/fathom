package diff

import (
	"testing"

	"github.com/goroutined/fathom/schema"
)

const pkg = "example.com/m/a"

func n(id string, kind schema.NodeKind, name string, exported bool, file string) schema.Node {
	return schema.Node{
		ID: id, Kind: kind, Name: name, Pkg: pkg, Exported: exported,
		Position: schema.Position{File: file, Line: 10, Column: 1},
	}
}

func e(from, to string, kind schema.EdgeKind) schema.Edge {
	return schema.Edge{From: from, To: to, Kind: kind, Count: 1}
}

// TestAddedRemoved 覆盖最基础的增删。
func TestAddedRemoved(t *testing.T) {
	base := &schema.Graph{
		Nodes: []schema.Node{n("func:"+pkg+".Old", schema.KindFunc, "Old", false, "a.go")},
	}
	target := &schema.Graph{
		Nodes: []schema.Node{n("func:"+pkg+".New", schema.KindFunc, "New", true, "a.go")},
	}

	r := Compare(base, target, "base", "target")
	if len(r.Nodes) != 2 {
		t.Fatalf("应有 2 个节点变化，得到 %d", len(r.Nodes))
	}

	var added, removed *NodeChange
	for i := range r.Nodes {
		switch r.Nodes[i].Change {
		case Added:
			added = &r.Nodes[i]
		case Removed:
			removed = &r.Nodes[i]
		}
	}
	if added == nil || added.Node.Name != "New" {
		t.Errorf("应识别出新增 New，得到 %+v", added)
	}
	if removed == nil || removed.Node.Name != "Old" {
		t.Errorf("应识别出删除 Old，得到 %+v", removed)
	}
}

// TestLineChangeIsNotReported 锁定「行号变化不算修改」这条。
// 改一行代码会让同文件后面所有符号行号都变，报出来全是噪声。
func TestLineChangeIsNotReported(t *testing.T) {
	before := n("func:"+pkg+".F", schema.KindFunc, "F", false, "a.go")
	after := before
	after.Position.Line = 999
	after.Position.Column = 42
	after.Position.Offset = 8888

	r := Compare(&schema.Graph{Nodes: []schema.Node{before}},
		&schema.Graph{Nodes: []schema.Node{after}}, "base", "target")
	if !r.Empty() {
		t.Errorf("纯行号变化不应报告，得到 %+v", r.Nodes)
	}
}

// TestFileMoveIsReported 锁定「换文件算修改」。
func TestFileMoveIsReported(t *testing.T) {
	before := n("func:"+pkg+".F", schema.KindFunc, "F", false, "a.go")
	after := before
	after.Position.File = "b.go"

	r := Compare(&schema.Graph{Nodes: []schema.Node{before}},
		&schema.Graph{Nodes: []schema.Node{after}}, "base", "target")
	if len(r.Nodes) != 1 || r.Nodes[0].Change != Modified {
		t.Fatalf("应报一个修改，得到 %+v", r.Nodes)
	}
	if len(r.Nodes[0].Changed) != 1 || r.Nodes[0].Changed[0] != "file" {
		t.Errorf("变化字段应为 [file]，得到 %v", r.Nodes[0].Changed)
	}
}

// TestExportedChange 锁定导出属性变化，它决定影响面是否有界。
func TestExportedChange(t *testing.T) {
	before := n("func:"+pkg+".F", schema.KindFunc, "F", false, "a.go")
	after := before
	after.Exported = true

	r := Compare(&schema.Graph{Nodes: []schema.Node{before}},
		&schema.Graph{Nodes: []schema.Node{after}}, "base", "target")
	if len(r.Nodes) != 1 || r.Nodes[0].Changed[0] != "exported" {
		t.Fatalf("应报导出属性变化，得到 %+v", r.Nodes)
	}
	if !r.Packages[0].ExportedChanged {
		t.Error("包应标记为导出面变更")
	}
}

// TestEdgeCountChangeIsNotReported 锁定「调用次数变化不算变化」。
func TestEdgeCountChangeIsNotReported(t *testing.T) {
	f, g := "func:"+pkg+".F", "func:"+pkg+".G"
	base := &schema.Graph{
		Nodes: []schema.Node{n(f, schema.KindFunc, "F", false, "a.go"), n(g, schema.KindFunc, "G", false, "a.go")},
		Edges: []schema.Edge{{From: f, To: g, Kind: schema.EdgeCalls, Count: 1}},
	}
	target := &schema.Graph{
		Nodes: base.Nodes,
		Edges: []schema.Edge{{From: f, To: g, Kind: schema.EdgeCalls, Count: 5}},
	}

	r := Compare(base, target, "base", "target")
	if !r.Empty() {
		t.Errorf("调用次数变化不应报告，得到 %+v", r.Edges)
	}
}

// TestNewImport 锁定新增包依赖要挂到发起方那个包上。
func TestNewImport(t *testing.T) {
	pa, pb := "package:"+pkg, "package:example.com/m/b"
	base := &schema.Graph{Nodes: []schema.Node{
		{ID: pa, Kind: schema.KindPackage, Pkg: pkg},
		{ID: pb, Kind: schema.KindPackage, Pkg: "example.com/m/b", External: false},
	}}
	target := &schema.Graph{
		Nodes: base.Nodes,
		Edges: []schema.Edge{{From: pa, To: pb, Kind: schema.EdgeImports, Count: 1}},
	}

	r := Compare(base, target, "base", "target")
	if len(r.Edges) != 1 || r.Edges[0].Change != Added {
		t.Fatalf("应报一条新增边，得到 %+v", r.Edges)
	}
	if len(r.Packages) != 1 || len(r.Packages[0].NewImports) != 1 {
		t.Fatalf("新增依赖应挂到包上，得到 %+v", r.Packages)
	}
	if got := r.Packages[0].NewImports[0]; got != "example.com/m/b" {
		t.Errorf("依赖目标应为 example.com/m/b，得到 %s", got)
	}
}

// TestOrphan 锁定零引用判定：新增符号在图里没有任何 calls 或 references 入边。
func TestOrphan(t *testing.T) {
	used := n("func:"+pkg+".Used", schema.KindFunc, "Used", false, "a.go")
	unused := n("func:"+pkg+".Unused", schema.KindFunc, "Unused", false, "a.go")
	target := &schema.Graph{
		Nodes: []schema.Node{used, unused},
		Edges: []schema.Edge{
			{From: "func:" + pkg + ".caller", To: used.ID, Kind: schema.EdgeCalls, Count: 1},
		},
	}

	r := Compare(&schema.Graph{}, target, "base", "target")
	if len(r.Packages) != 1 {
		t.Fatalf("应有一个包，得到 %d", len(r.Packages))
	}
	if len(r.Packages[0].Orphans) != 1 || r.Packages[0].Orphans[0] != unused.ID {
		t.Errorf("应识别出 Unused 零引用，得到 %v", r.Packages[0].Orphans)
	}
}

// TestMethodContainDoesNotCountAsReference 保证「被类型包含」不算引用。
func TestMethodContainDoesNotCountAsReference(t *testing.T) {
	ty := n("type:"+pkg+".T", schema.KindType, "T", false, "a.go")
	m := n("method:"+pkg+".T.M", schema.KindMethod, "M", false, "a.go")
	m.Recv = "T"
	target := &schema.Graph{
		Nodes: []schema.Node{ty, m},
		Edges: []schema.Edge{
			{From: ty.ID, To: m.ID, Kind: schema.EdgeContains, Count: 1},
		},
	}

	r := Compare(&schema.Graph{}, target, "base", "target")
	var orphans []string
	for _, p := range r.Packages {
		orphans = append(orphans, p.Orphans...)
	}
	found := false
	for _, id := range orphans {
		if id == m.ID {
			found = true
		}
	}
	if !found {
		t.Error("方法被类型包含不算引用，M 应该被判为零引用")
	}
}

// TestEmptyDiff 锁定两张一样的图不产生任何变化。
func TestEmptyDiff(t *testing.T) {
	g := &schema.Graph{
		Nodes: []schema.Node{n("func:"+pkg+".F", schema.KindFunc, "F", false, "a.go")},
		Edges: []schema.Edge{},
	}
	r := Compare(g, g, "base", "target")
	if !r.Empty() {
		t.Errorf("相同快照应无变化，得到 %+v", r.Nodes)
	}
	if got := Render(r); got == "" {
		t.Error("渲染结果不应为空")
	}
}
