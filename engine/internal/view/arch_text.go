package view

// 架构骨架的两种输出：给人和大模型读的文本，给程序读的 JSON。
// 页面上画的是同一份骨架；这里只是把它排成不依赖浏览器的样子，给命令行用。

import (
	"fmt"
	"sort"
	"strings"

	"github.com/goroutined/fathom/engine/internal/arch"
	"github.com/goroutined/fathom/schema"
)

// Architecture 返回带标注的架构骨架，和页面上画的同一份。
// 分层规则用默认的。
func Architecture(repo string, g *schema.Graph) *arch.Architecture {
	return ArchitectureWith(repo, g, arch.LayerFromBase)
}

// ArchitectureWith 和 Architecture 一样，只是可以指定分层规则。
func ArchitectureWith(repo string, g *schema.Graph, mode arch.LayerMode) *arch.Architecture {
	return buildArch(repo, g, 5, mode)
}

// ArchReport 是 arch 命令的 JSON 输出：骨架本身，加上每个包所在的层。
// 骨架结构里「包 → 层」是内部字段，而且用的是依赖深度（0 是地基），和页面上的层号（0 是入口）相反；
// 这里统一成页面上的层号。
type ArchReport struct {
	*arch.Architecture
	Repo   string `json:"repo"`
	Lang   string `json:"lang"`
	Module string `json:"module,omitempty"` // 包路径里可以去掉这个前缀
	// Packages 是每个包所在的层号，和 groups 里的 band 同一套
	Packages map[string]int `json:"packages"`
	// Stale 是标注文件里对不上任何模块或层的键；没有就不出现这个字段
	Stale []string `json:"stale,omitempty"`
}

// PackageBands 给每个包算出它在第几层，编号和分组上的 band 一致：0 是入口，数字越大越靠基础。
func PackageBands(a *arch.Architecture) map[string]int {
	seen := map[int]bool{}
	for _, g := range a.Groups {
		seen[g.Median] = true
	}
	layers := make([]int, 0, len(seen))
	for l := range seen {
		layers = append(layers, l)
	}
	sort.Ints(layers)
	remap := make(map[int]int, len(layers))
	for i, l := range layers {
		remap[l] = len(layers) - 1 - i
	}
	out := make(map[string]int, len(a.Package))
	for p, depth := range a.Package {
		out[p] = remap[depth]
	}
	return out
}

// ArchTextOptions 是文本输出需要的几样上下文。
type ArchTextOptions struct {
	Repo         string   // 仓库路径，写在开头
	Lang         string   // 语言
	Module       string   // 主模块名；包路径显示时去掉它，和页面一致
	WithPackages bool     // 列出每个模块的全部包，以及每个包所在的层
	Stale        []string // 标注文件里对不上任何模块或层的键
}

// ArchitectureText 把架构骨架排成纯文本。
//
// 大模型看不了图，但读得了这个，就能回答「分几层、哪些模块在哪层、谁依赖谁、哪里有环」。
// 顺序和页面从上到下一致：层从入口到基础，模块按所在层。
func ArchitectureText(a *arch.Architecture, opt ArchTextOptions) string {
	var b strings.Builder
	// 页面也是这样显示包的：去掉主模块前缀
	rel := func(pkg string) string {
		if opt.Module != "" && strings.HasPrefix(pkg, opt.Module+"/") {
			return pkg[len(opt.Module)+1:]
		}
		return pkg
	}
	name := func(path string) string {
		for _, g := range a.Groups {
			if g.Path == path {
				if g.Display != "" {
					return g.Display
				}
				return g.Path
			}
		}
		return path
	}

	groups := append([]arch.Group(nil), a.Groups...)
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Band != groups[j].Band {
			return groups[i].Band < groups[j].Band
		}
		return name(groups[i].Path) < name(groups[j].Path)
	})
	bands := append([]arch.Band(nil), a.Bands...)
	sort.Slice(bands, func(i, j int) bool { return bands[i].Index < bands[j].Index })

	fmt.Fprintf(&b, "仓库 %s   语言 %s\n", opt.Repo, opt.Lang)
	fmt.Fprintf(&b, "模块 %d   层 %d（第 0 层是入口，数字越大越靠基础）\n", len(groups), len(bands))

	// 分层：只列起了名字的层。一个都没起就提示去哪里起，不刷一屏「未命名」。
	b.WriteString("\n分层\n")
	labeled := 0
	for _, bd := range bands {
		if bd.Label != "" {
			labeled++
			fmt.Fprintf(&b, "  第 %d 层  %s\n", bd.Index, bd.Label)
		}
	}
	if labeled == 0 {
		b.WriteString("  各层还没有命名；在仓库的 .fathom/architecture.yaml 里用 bands 按层号起名\n")
	}

	b.WriteString("\n模块\n")
	for _, g := range groups {
		label := name(g.Path)
		if g.Manual {
			label += "（自定义分组）"
		}
		if g.Label != "" && g.Label != label {
			label = g.Label + "（" + label + "）"
		}
		fmt.Fprintf(&b, "  第 %d 层  %s   包 %d   被依赖 %d   依赖 %d\n", g.Band, label, len(g.Packages), g.InDegree, g.OutDegree)
		if g.Role != "" {
			fmt.Fprintf(&b, "           角色：%s\n", g.Role)
		}
		if g.Note != "" {
			fmt.Fprintf(&b, "           备注：%s\n", g.Note)
		}
		if len(g.Packages) > 0 {
			pkgs := make([]string, 0, len(g.Packages))
			for _, p := range g.Packages {
				pkgs = append(pkgs, rel(p))
			}
			sort.Strings(pkgs)
			if !opt.WithPackages && len(pkgs) > 8 {
				pkgs = append(pkgs[:8], fmt.Sprintf("…共 %d 个", len(g.Packages)))
			}
			fmt.Fprintf(&b, "           包：%s\n", strings.Join(pkgs, "、"))
		}
	}

	// 依赖分三类列出。互相依赖的两条边合并成一行。
	var normal, reversed, mutual []arch.Edge
	for _, e := range a.Edges {
		switch {
		case e.Mutual:
			mutual = append(mutual, e)
		case e.Violation:
			reversed = append(reversed, e)
		default:
			normal = append(normal, e)
		}
	}
	seen := map[string]bool{}
	var mutualLines []string
	for _, e := range mutual {
		if seen[e.From+"|"+e.To] || seen[e.To+"|"+e.From] {
			continue
		}
		seen[e.From+"|"+e.To] = true
		mutualLines = append(mutualLines, fmt.Sprintf("  %s <-> %s   %d", name(e.From), name(e.To), e.Count))
	}

	b.WriteString("\n依赖（箭头从使用方指向被使用方，数字是两边有导入关系的「包对」数：一个包导入另一个包算一对）\n")
	if len(normal) == 0 {
		b.WriteString("  无\n")
	}
	for _, e := range normal {
		fmt.Fprintf(&b, "  %s -> %s   %d\n", name(e.From), name(e.To), e.Count)
	}
	if len(mutualLines) > 0 {
		b.WriteString("\n互相依赖（两块的职责没切开）\n")
		for _, l := range mutualLines {
			b.WriteString(l + "\n")
		}
	}
	if len(reversed) > 0 {
		b.WriteString("\n反向依赖（底层反过来依赖了更靠入口的模块；同层互相引用不算）\n")
		for _, e := range reversed {
			fmt.Fprintf(&b, "  %s -> %s   %d\n", name(e.From), name(e.To), e.Count)
		}
	}

	b.WriteString("\n枢纽（被依赖最多的包）\n")
	if len(a.Hubs) == 0 {
		b.WriteString("  无\n")
	}
	bandOf := PackageBands(a)
	for _, h := range a.Hubs {
		fmt.Fprintf(&b, "  %s（第 %d 层）\n", rel(h), bandOf[h])
	}

	b.WriteString("\n循环依赖\n")
	if len(a.Cycles) == 0 {
		b.WriteString("  无\n")
	}
	for _, c := range a.Cycles {
		relCycle := make([]string, len(c))
		for i, p := range c {
			relCycle[i] = rel(p)
		}
		fmt.Fprintf(&b, "  %s\n", strings.Join(relCycle, " -> "))
	}

	if len(opt.Stale) > 0 {
		fmt.Fprintf(&b, "\n标注提醒\n  .fathom/architecture.yaml 里有 %d 个名字对不上任何模块或层：%s\n", len(opt.Stale), strings.Join(opt.Stale, "、"))
		b.WriteString("  代码变了拆法可能跟着变；现在的键以 fathomctl arch -json 的 groups[].path 和 bands[].index 为准\n")
	}

	// 自定义分组里没生效的包：仓库里已经没有它，或者它被写进了另一个分组
	var splitLines []string
	for _, s := range a.Splits {
		if len(s.Missing) == 0 {
			continue
		}
		gone := make([]string, 0, len(s.Missing))
		for _, p := range s.Missing {
			gone = append(gone, rel(p))
		}
		if len(s.Packages) == 0 {
			splitLines = append(splitLines, fmt.Sprintf("  %s：列的包都不在了，图上没有它；不打算重建就把这个分组删掉", s.Name))
		} else {
			splitLines = append(splitLines, fmt.Sprintf("  %s：%d 个包没生效（%s）", s.Name, len(gone), strings.Join(gone, "、")))
		}
	}
	if len(splitLines) > 0 {
		b.WriteString("\n自定义分组提醒\n")
		for _, l := range splitLines {
			b.WriteString(l + "\n")
		}
		b.WriteString("  没生效的包是仓库里已经没有的（删除、改名、挪走），或者被写进了排在前面的另一个分组；在 .fathom/architecture.yaml 的 splits 里改\n")
	}

	if opt.WithPackages {
		b.WriteString("\n包所在的层\n")
		pkgs := make([]string, 0, len(bandOf))
		for p := range bandOf {
			pkgs = append(pkgs, p)
		}
		sort.Slice(pkgs, func(i, j int) bool {
			if bandOf[pkgs[i]] != bandOf[pkgs[j]] {
				return bandOf[pkgs[i]] < bandOf[pkgs[j]]
			}
			return pkgs[i] < pkgs[j]
		})
		for _, p := range pkgs {
			fmt.Fprintf(&b, "  第 %d 层  %s\n", bandOf[p], rel(p))
		}
	}
	return b.String()
}
