package schema

import (
	"fmt"
	"strings"
)

// PackageDOT 输出包级依赖图。
//
// M0 阶段它是索引的调试器：把图画出来，人眼能看出聚类错没错、边漏没漏。
// 刻意只画包，因为符号级的图在这个规模下没法看。
func PackageDOT(g *Graph) string {
	var b strings.Builder
	b.WriteString("digraph fathom {\n")
	b.WriteString("  rankdir=LR;\n")
	b.WriteString("  node [shape=box, style=filled, fontname=\"Helvetica\", fontsize=10];\n")
	b.WriteString("  edge [color=\"#888888\"];\n")

	for _, n := range g.Nodes {
		if n.Kind != KindPackage {
			continue
		}
		label := n.Pkg
		if rest, ok := strings.CutPrefix(label, g.Module+"/"); ok && g.Module != "" {
			label = rest
		}
		if n.External {
			// 外部包画成虚线框，弱化视觉权重
			fmt.Fprintf(&b, "  %q [label=%q, style=\"dashed,filled\", fillcolor=\"#f2f2f2\"];\n", n.ID, label)
			continue
		}
		fmt.Fprintf(&b, "  %q [label=%q, fillcolor=\"#dae8fc\"];\n", n.ID, label)
	}

	b.WriteString("\n")
	for _, e := range g.Edges {
		if e.Kind != EdgeImports {
			continue
		}
		style := "solid"
		if strings.Contains(e.To, "/") && !strings.HasPrefix(e.To, g.Module) {
			style = "dashed"
		}
		fmt.Fprintf(&b, "  %q -> %q [style=%s];\n", e.From, e.To, style)
	}

	b.WriteString("}\n")
	return b.String()
}
