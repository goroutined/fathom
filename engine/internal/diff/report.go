package diff

import (
	"fmt"
	"sort"
	"strings"
)

// Render 把比较结果渲染成人能扫读的文本。
//
// 排序是刻意的：先按包名，包内先增删改、再依赖、最后零引用。
// 这样人从上往下读，先看到「动了什么」，再看到「波及多大」。
func Render(r *Result) string {
	var b strings.Builder

	fmt.Fprintf(&b, "对比   %s → %s\n", r.Base, r.Target)
	if r.Empty() {
		b.WriteString("结果   无结构变化\n")
		return b.String()
	}

	pkgs := 0
	for _, p := range r.Packages {
		if len(p.Added)+len(p.Removed)+len(p.Modified)+len(p.NewImports)+len(p.GoneImports) > 0 {
			pkgs++
		}
	}
	fmt.Fprintf(&b, "范围   %d 个包 / %d 个符号 / %d 条边\n\n", pkgs, len(r.Nodes), len(r.Edges))

	for _, p := range r.Packages {
		if len(p.Added)+len(p.Removed)+len(p.Modified)+len(p.NewImports)+len(p.GoneImports) == 0 {
			continue
		}

		marks := []string{}
		if p.ExportedChanged {
			marks = append(marks, "导出面变更")
		}
		if len(marks) > 0 {
			fmt.Fprintf(&b, "%s   [%s]\n", p.Pkg, strings.Join(marks, "、"))
		} else {
			fmt.Fprintf(&b, "%s\n", p.Pkg)
		}

		for _, group := range [][]NodeChange{p.Added, p.Removed, p.Modified} {
			for _, nc := range group {
				b.WriteString(renderNode(nc))
			}
		}

		for _, imp := range p.NewImports {
			fmt.Fprintf(&b, "  +  import   %s\n", imp)
		}
		for _, imp := range p.GoneImports {
			fmt.Fprintf(&b, "  -  import   %s\n", imp)
		}

		for _, id := range p.Orphans {
			fmt.Fprintf(&b, "  !  %-8s %s   零引用\n", kindOfID(id), displayName(p, id))
		}

		b.WriteString("\n")
	}

	b.WriteString("图例   + 新增    - 删除    ~ 修改    ! 新增但零引用\n")
	return b.String()
}

func renderNode(nc NodeChange) string {
	mark := map[ChangeKind]string{Added: "+", Removed: "-", Modified: "~"}[nc.Change]

	name := nc.Node.Name
	if nc.Node.Recv != "" {
		name = nc.Node.Recv + "." + name
	}

	notes := []string{}
	if nc.Node.Exported {
		notes = append(notes, "导出")
	}
	if nc.Change == Modified {
		for _, f := range nc.Changed {
			switch f {
			case "exported":
				notes = append(notes, "导出属性变化")
			case "file":
				notes = append(notes, "移到 "+nc.Node.Position.File)
			case "recv":
				notes = append(notes, "接收者变化")
			case "attrs":
				notes = append(notes, "属性变化")
			}
		}
	}

	note := ""
	if len(notes) > 0 {
		note = "   " + strings.Join(notes, "、")
	}
	return fmt.Sprintf("  %s  %-8s %-30s%s\n", mark, nc.Node.Kind, name, note)
}

// kindOfID 从 ID 前缀取节点种类。
func kindOfID(id string) string {
	if i := strings.IndexByte(id, ':'); i > 0 {
		return id[:i]
	}
	return "?"
}

// shortName 取 ID 最后一段，够用来指认符号。
func shortName(id string) string {
	if i := strings.LastIndexByte(id, '.'); i >= 0 {
		return id[i+1:]
	}
	return id
}

// displayName 把零引用的符号名补全接收者，否则方法名会丢掉归属。
func displayName(p PackageChange, id string) string {
	for _, group := range [][]NodeChange{p.Added, p.Removed, p.Modified} {
		for _, nc := range group {
			if nc.Node.ID == id {
				if nc.Node.Recv != "" {
					return nc.Node.Recv + "." + nc.Node.Name
				}
				return nc.Node.Name
			}
		}
	}
	return shortName(id)
}

// SortForJSON 给 JSON 输出用，保证同一份结果序列化出来字节一致。
func (r *Result) SortForJSON() {
	sort.Slice(r.Nodes, func(i, j int) bool {
		if r.Nodes[i].Node.ID != r.Nodes[j].Node.ID {
			return r.Nodes[i].Node.ID < r.Nodes[j].Node.ID
		}
		return r.Nodes[i].Change < r.Nodes[j].Change
	})
	sort.Slice(r.Edges, func(i, j int) bool {
		a, b := r.Edges[i].Edge, r.Edges[j].Edge
		if a.From != b.From {
			return a.From < b.From
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Kind < b.Kind
	})
}
