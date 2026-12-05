// Package diff 比较两个快照的图，产出结构层面的变化。
//
// 定位：只陈述事实，不做判断。它回答「这次改动在图上落在哪、波及多大」，
// 不回答「这个改动对不对」。判定类的检查以后作为可选层叠加。
//
// 刻意不报告的东西：
//   - 行号和列号的变化。改一行代码会让同文件后面所有符号的行号都变，
//     报出来全是噪声。只有符号换文件才算「位置变了」。
//   - 边的调用次数变化。从 1 次变成 5 次对 review 没有帮助。
//   - 文件节点。新增一个文件如果里面有符号，符号本身就说明了问题；
//     如果里面没符号，那它也不构成结构变化。
package diff

import (
	"reflect"
	"sort"
	"strings"

	"github.com/goroutined/fathom/schema"
)

// ChangeKind 是变化的种类。
type ChangeKind string

const (
	Added    ChangeKind = "added"
	Removed  ChangeKind = "removed"
	Modified ChangeKind = "modified"
)

// NodeChange 是一个节点的变化。
type NodeChange struct {
	Node   schema.Node
	Change ChangeKind
	// Changed 是 Modified 时具体变了哪些字段，取值 exported / file / recv / attrs。
	Changed []string
	// Before 仅 Modified 时有值。
	Before *schema.Node
}

// EdgeChange 是一条边的变化。
type EdgeChange struct {
	Edge   schema.Edge
	Change ChangeKind
}

// PackageChange 是按包聚合后的变化，地图上的一个「亮起来的区域」。
type PackageChange struct {
	Pkg string

	Added    []NodeChange
	Removed  []NodeChange
	Modified []NodeChange

	// NewImports 和 GoneImports 是这个包新增或失去的包依赖。
	NewImports  []string
	GoneImports []string

	// ExportedChanged 表示导出面变了：有导出符号增删，或者导出属性变化。
	// 这意味着影响面不再局限于本包。
	ExportedChanged bool

	// Orphans 是新增但在图里没有任何调用或引用的符号。
	// 这是事实陈述，不是评价——它可能是有意的预留。
	Orphans []string
}

// Result 是一次比较的完整结果。
type Result struct {
	Base   string
	Target string

	Nodes    []NodeChange
	Edges    []EdgeChange
	Packages []PackageChange
}

// Empty 表示两个快照在结构上没有差别。
func (r *Result) Empty() bool {
	return len(r.Nodes) == 0 && len(r.Edges) == 0
}

// Compare 比较 base 和 target 两张图。
func Compare(base, target *schema.Graph, baseLabel, targetLabel string) *Result {
	r := &Result{Base: baseLabel, Target: targetLabel}

	bn := nodeIndex(base)
	tn := nodeIndex(target)

	// 节点：以 target 为主遍历，保证输出顺序稳定
	for _, n := range target.Nodes {
		if n.Kind == schema.KindFile {
			continue
		}
		before, ok := bn[n.ID]
		if !ok {
			r.Nodes = append(r.Nodes, NodeChange{Node: n, Change: Added})
			continue
		}
		if changed := diffNode(before, n); len(changed) > 0 {
			b := before
			r.Nodes = append(r.Nodes, NodeChange{
				Node: n, Change: Modified, Changed: changed, Before: &b,
			})
		}
	}
	for _, n := range base.Nodes {
		if n.Kind == schema.KindFile {
			continue
		}
		if _, ok := tn[n.ID]; !ok {
			r.Nodes = append(r.Nodes, NodeChange{Node: n, Change: Removed})
		}
	}

	// 边：只报增删，不报次数变化
	be := edgeIndex(base)
	te := edgeIndex(target)
	for _, e := range target.Edges {
		if _, ok := be[keyOf(e)]; !ok {
			r.Edges = append(r.Edges, EdgeChange{Edge: e, Change: Added})
		}
	}
	for _, e := range base.Edges {
		if _, ok := te[keyOf(e)]; !ok {
			r.Edges = append(r.Edges, EdgeChange{Edge: e, Change: Removed})
		}
	}

	r.Packages = aggregate(r, target)
	return r
}

// diffNode 比较同一个节点的两个版本，返回变化的字段名。
//
// Kind、Name、Pkg 不参与比较——它们是身份的一部分，变了就是另一个节点了。
func diffNode(a, b schema.Node) []string {
	var changed []string
	if a.Exported != b.Exported {
		changed = append(changed, "exported")
	}
	// 只比文件，不比行号列号：改一行代码会让同文件后面所有符号的行号都变
	if a.Position.File != b.Position.File {
		changed = append(changed, "file")
	}
	if a.Recv != b.Recv {
		changed = append(changed, "recv")
	}
	if !reflect.DeepEqual(a.Attrs, b.Attrs) {
		changed = append(changed, "attrs")
	}
	return changed
}

func nodeIndex(g *schema.Graph) map[string]schema.Node {
	m := make(map[string]schema.Node, len(g.Nodes))
	for _, n := range g.Nodes {
		m[n.ID] = n
	}
	return m
}

type edgeKey struct {
	from, to string
	kind     schema.EdgeKind
}

func keyOf(e schema.Edge) edgeKey {
	return edgeKey{from: e.From, to: e.To, kind: e.Kind}
}

func edgeIndex(g *schema.Graph) map[edgeKey]struct{} {
	m := make(map[edgeKey]struct{}, len(g.Edges))
	for _, e := range g.Edges {
		m[keyOf(e)] = struct{}{}
	}
	return m
}

// aggregate 把节点变化和 import 边变化归到各自的包上。
func aggregate(r *Result, target *schema.Graph) []PackageChange {
	byPkg := map[string]*PackageChange{}
	get := func(pkg string) *PackageChange {
		if pkg == "" {
			pkg = "(未归类)"
		}
		p, ok := byPkg[pkg]
		if !ok {
			p = &PackageChange{Pkg: pkg}
			byPkg[pkg] = p
		}
		return p
	}

	// 入边数：用来判断新增符号是不是零引用。
	// 只数 calls 和 references，contains 不算——方法总被它的类型包含。
	inbound := map[string]int{}
	for _, e := range target.Edges {
		if e.Kind == schema.EdgeCalls || e.Kind == schema.EdgeReferences {
			inbound[e.To]++
		}
	}

	for _, nc := range r.Nodes {
		p := get(nc.Node.Pkg)
		switch nc.Change {
		case Added:
			p.Added = append(p.Added, nc)
		case Removed:
			p.Removed = append(p.Removed, nc)
		case Modified:
			p.Modified = append(p.Modified, nc)
		}

		if nc.Node.Exported {
			if nc.Change == Added || nc.Change == Removed {
				p.ExportedChanged = true
			}
		}
		for _, f := range nc.Changed {
			if f == "exported" {
				p.ExportedChanged = true
			}
		}

		// 导出符号是给别人用的，没人调用很正常；只有未导出的才算零引用
		if nc.Change == Added && isSymbol(nc.Node.Kind) && !nc.Node.Exported && inbound[nc.Node.ID] == 0 {
			p.Orphans = append(p.Orphans, nc.Node.ID)
		}
	}

	for _, ec := range r.Edges {
		if ec.Edge.Kind != schema.EdgeImports {
			continue
		}
		p := get(pkgPath(ec.Edge.From))
		to := pkgPath(ec.Edge.To)
		if ec.Change == Added {
			p.NewImports = append(p.NewImports, to)
		} else {
			p.GoneImports = append(p.GoneImports, to)
		}
	}

	out := make([]PackageChange, 0, len(byPkg))
	for _, p := range byPkg {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pkg < out[j].Pkg })
	return out
}

// isSymbol 判断这个节点是不是「有实现的符号」，文件和包不算。
func isSymbol(k schema.NodeKind) bool {
	return k == schema.KindFunc || k == schema.KindMethod || k == schema.KindType
}

// pkgPath 从节点 ID 里剥掉 "package:" 前缀。
func pkgPath(id string) string {
	return strings.TrimPrefix(id, "package:")
}
