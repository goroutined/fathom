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

// Architecture 返回带标注的架构骨架，和页面上画的同一份，用的是默认的分层规则（入口不固定在第 0 层）。
func Architecture(repo string, g *schema.Graph) *arch.Architecture {
	return ArchitectureWith(repo, g, arch.Options{})
}

// ArchitectureWith 按给定的开关算架构骨架，其余和 Architecture 一样，和页面走的是同一个 buildArch。
// 开关见 arch.Options，目前只有 PinEntries（旧排法：入口固定在第 0 层）；关着时算出来的和 Architecture 逐字节一样。
func ArchitectureWith(repo string, g *schema.Graph, opts arch.Options) *arch.Architecture {
	return buildArch(repo, g, 5, opts)
}

// ArchReport 是 arch 命令的 JSON 输出：骨架本身，加上每个包所在的层。
// 骨架结构里每个包自己的层号（PkgLayer）用的是依赖深度（0 是地基），和页面上的层号方向相反，数值也对不上；
// 这里统一成页面上的层号：一个模块只占一层，模块里的包都在这一层。
type ArchReport struct {
	*arch.Architecture
	Repo   string `json:"repo"`
	Lang   string `json:"lang"`
	Module string `json:"module,omitempty"` // 包路径里可以去掉这个前缀
	// Packages 是每个包所在的层号，也就是它所在模块的 band（一个模块只占一层）；
	// 孤岛包和从入口走不到的模块不在任何层，它们的包记成 -1
	Packages map[string]int `json:"packages"`
	// Stale 是标注文件里对不上任何模块或层的键；没有就不出现这个字段
	Stale []string `json:"stale,omitempty"`
}

// PackageBands 给每个包算出它在第几层，编号和分组上的 band 一致：0 是最靠入口的一层，数字越大越靠基础。
// 一个模块只占一层，模块里的包都在这一层，所以包的层号就是它所在模块的 band，不看包自己的层号（PkgLayer）。
// 孤岛包组和从入口走不到的模块不占层号，它们的包不在任何层，记成 -1，和组上的 band 一致。
// 被自定义分组点名的孤岛包不在这个组里，照常跟着它所在的分组。
func PackageBands(a *arch.Architecture) map[string]int {
	out := make(map[string]int, len(a.Package))
	for _, g := range a.Groups {
		band := g.Band
		// 孤岛包组和从入口走不到的模块不占层号
		if g.Island || g.Unreachable {
			band = -1
		}
		for _, p := range g.Packages {
			out[p] = band
		}
	}
	// 不在任何模块里的包（引擎不会这么给，手工拼的骨架里可能有）也就不在任何层
	for p := range a.Package {
		if _, ok := out[p]; !ok {
			out[p] = -1
		}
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
	// PinEntries 表示这份骨架是旧排法算出来的（入口固定在第 0 层，见 arch.Options），开头说明层号的那句话跟着变。
	// 它只影响这一句话，不算架构。
	PinEntries bool
}

// ArchitectureText 把架构骨架排成纯文本。
//
// 大模型看不了图，但读得了这个，就能回答「分几层、哪些模块在哪层、谁依赖谁、哪里有环」。
// 顺序和页面从上到下一致：层从入口到基础，模块按所在层。一个模块只占一层，模块里的包都算在模块那一层。
// 孤岛包（既不导入别的包、也没有别的包导入它的包）不占层号，不列在「第 N 层」下面：
// 分层模块列完以后单独一小节，开头的统计也分开数，免得读的人把它当成最底下的一层。
// 从入口走不到的模块也一样，单独一小节；循环模块照常列在它那一层，行尾带 [循环]。
// 模块之间互相导入、拆不开的环（ModuleCycles）单独列一小节，没有就不列。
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

	// 引擎给从入口走不到的模块的名字前面加了「未连到入口：」。单独成节时标题已经说明了，这里把前缀去掉。
	plain := func(g *arch.Group) string {
		if g.Display == "" {
			return g.Path
		}
		return strings.TrimPrefix(g.Display, arch.UnreachablePrefix)
	}

	// 从入口走不到的模块和孤岛包组都不占层号，不排进「第 N 层」的序列；分层模块列完以后各自单独一小节。
	// 孤岛包组最多一个，走不到的模块可以有多个。
	var island *arch.Group
	var lost []*arch.Group
	lostPkgs := map[string]bool{}
	groups := make([]arch.Group, 0, len(a.Groups))
	cycles := 0
	for i := range a.Groups {
		switch {
		case a.Groups[i].Island:
			island = &a.Groups[i]
		case a.Groups[i].Unreachable:
			lost = append(lost, &a.Groups[i])
			for _, p := range a.Groups[i].Packages {
				lostPkgs[p] = true
			}
		default:
			groups = append(groups, a.Groups[i])
			if a.Groups[i].Cycle {
				cycles++
			}
		}
	}
	sort.Slice(lost, func(i, j int) bool { return plain(lost[i]) < plain(lost[j]) })
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Band != groups[j].Band {
			return groups[i].Band < groups[j].Band
		}
		return name(groups[i].Path) < name(groups[j].Path)
	})
	bands := append([]arch.Band(nil), a.Bands...)
	sort.Slice(bands, func(i, j int) bool { return bands[i].Index < bands[j].Index })

	fmt.Fprintf(&b, "仓库 %s   语言 %s\n", opt.Repo, opt.Lang)
	// 层号怎么来的，两种排法只差第一句：默认时没人依赖的模块在第 0 层，旧排法（-pin-entries）入口固定在第 0 层。
	// 两句的后半截一样：一个模块只占一层，排在依赖它的模块的下一层
	first := "没人依赖它的模块在第 0 层"
	if opt.PinEntries {
		first = "入口固定在第 0 层"
	}
	how := "每个模块只占一层：" + first + "，其余排在依赖它的模块的下一层；数字越大越靠基础"
	if len(lost) > 0 {
		fmt.Fprintf(&b, "模块 %d，未连到入口 %d   层 %d（%s）\n", len(groups), len(lost), len(bands), how)
	} else {
		fmt.Fprintf(&b, "模块 %d   层 %d（%s）\n", len(groups), len(bands), how)
	}
	if cycles > 0 {
		fmt.Fprintf(&b, "其中循环模块 %d 个\n", cycles)
	}
	if island != nil {
		fmt.Fprintf(&b, "孤岛包 %d 个（不在任何层，不算在上面的模块数里）\n", len(island.Packages))
	}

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

	// 包列表：按路径排好、用「、」连起来；不带 -pkgs 时一个组最多列 8 个
	pkgList := func(g arch.Group) string {
		pkgs := make([]string, 0, len(g.Packages))
		for _, p := range g.Packages {
			pkgs = append(pkgs, rel(p))
		}
		sort.Strings(pkgs)
		if !opt.WithPackages && len(pkgs) > 8 {
			pkgs = append(pkgs[:8], fmt.Sprintf("…共 %d 个", len(g.Packages)))
		}
		return strings.Join(pkgs, "、")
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
		fmt.Fprintf(&b, "  第 %d 层  %s   包 %d   被依赖 %d   依赖 %d", g.Band, label, len(g.Packages), g.InDegree, g.OutDegree)
		if g.Cycle {
			b.WriteString("   [循环]")
		}
		b.WriteString("\n")
		if g.Role != "" {
			fmt.Fprintf(&b, "           角色：%s\n", g.Role)
		}
		if g.Note != "" {
			fmt.Fprintf(&b, "           备注：%s\n", g.Note)
		}
		if len(g.Packages) > 0 {
			fmt.Fprintf(&b, "           包：%s\n", pkgList(g))
		}
	}

	if cycles > 0 {
		b.WriteString("\n[循环] 行尾带这个标记的模块，里面的包跨目录互相依赖，拆不开。\n")
	}

	// 从入口走不到的模块单独一小节：没有层号，写出它导入了哪些模块，方便判断它是遗留代码还是漏接了。
	// 一个模块导入了哪些模块，按名字排好。
	importsOf := func(path string) []string {
		var out []string
		for _, e := range a.Edges {
			if e.From == path {
				out = append(out, name(e.To))
			}
		}
		sort.Strings(out)
		return out
	}
	if len(lost) > 0 {
		fmt.Fprintf(&b, "\n未连到入口（从任何入口都走不到）  模块 %d\n", len(lost))
		for _, g := range lost {
			label := plain(g)
			if g.Label != "" && g.Label != label {
				label = g.Label + "（" + label + "）"
			}
			fmt.Fprintf(&b, "  %s   包 %d", label, len(g.Packages))
			if imports := importsOf(g.Path); len(imports) > 0 {
				fmt.Fprintf(&b, "   导入 %s", strings.Join(imports, "、"))
			}
			b.WriteString("\n")
			if g.Role != "" {
				fmt.Fprintf(&b, "           角色：%s\n", g.Role)
			}
			if g.Note != "" {
				fmt.Fprintf(&b, "           备注：%s\n", g.Note)
			}
			if len(g.Packages) > 0 {
				fmt.Fprintf(&b, "           包：%s\n", pkgList(*g))
			}
		}
	}

	// 孤岛包单独一小节。它们没有层号，也没有任何依赖，所以不写「被依赖」「依赖」。
	if island != nil {
		title := "孤岛包"
		if island.Label != "" && island.Label != title {
			title = island.Label + "（孤岛包）"
		}
		fmt.Fprintf(&b, "\n%s（不在任何层：既不导入别的包，也没有别的包导入它）  包 %d\n", title, len(island.Packages))
		if island.Role != "" {
			fmt.Fprintf(&b, "           角色：%s\n", island.Role)
		}
		if island.Note != "" {
			fmt.Fprintf(&b, "           备注：%s\n", island.Note)
		}
		if len(island.Packages) > 0 {
			fmt.Fprintf(&b, "           包：%s\n", pkgList(*island))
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
	// 只为类型的导入单独标出来：算上下游和违规时不看它们，但读的人要知道这条边有多「虚」。
	typeOnly := func(e arch.Edge) string {
		if e.TypeCount > 0 {
			return fmt.Sprintf("（仅类型 %d）", e.TypeCount)
		}
		return ""
	}
	typeOnlyEdges := 0
	for _, e := range a.Edges {
		if e.TypeCount > 0 {
			typeOnlyEdges++
		}
	}

	seen := map[string]bool{}
	var mutualLines []string
	for _, e := range mutual {
		if seen[e.From+"|"+e.To] || seen[e.To+"|"+e.From] {
			continue
		}
		seen[e.From+"|"+e.To] = true
		mutualLines = append(mutualLines, fmt.Sprintf("  %s <-> %s   %d%s", name(e.From), name(e.To), e.Count, typeOnly(e)))
	}

	b.WriteString("\n依赖（箭头从使用方指向被使用方，数字是两边有导入关系的「包对」数：一个包导入另一个包算一对")
	if typeOnlyEdges > 0 {
		b.WriteString("；「仅类型 N」是只为类型导入的「包对」数，例如 TS 的 import type，运行时并不存在")
	}
	b.WriteString("）\n")
	if len(normal) == 0 {
		b.WriteString("  无\n")
	}
	for _, e := range normal {
		fmt.Fprintf(&b, "  %s -> %s   %d%s\n", name(e.From), name(e.To), e.Count, typeOnly(e))
	}
	if len(mutualLines) > 0 {
		b.WriteString("\n互相依赖（两块的职责没切开）\n")
		for _, l := range mutualLines {
			b.WriteString(l + "\n")
		}
	}
	if len(reversed) > 0 {
		b.WriteString("\n反向依赖（依赖指向了更靠入口的模块，或者同层的两个模块之间有依赖。能拆的都拆掉了，这里列的是拆不掉的；旧排法 pin=1 下导入入口模块的边不算）\n")
		for _, e := range reversed {
			fmt.Fprintf(&b, "  %s -> %s   %d%s\n", name(e.From), name(e.To), e.Count, typeOnly(e))
		}
	}

	b.WriteString("\n枢纽（被依赖最多的包）\n")
	if len(a.Hubs) == 0 {
		b.WriteString("  无\n")
	}
	bandOf := PackageBands(a)
	for _, h := range a.Hubs {
		if lostPkgs[h] {
			fmt.Fprintf(&b, "  %s（未连到入口）\n", rel(h))
			continue
		}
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

	// 模块图上的环：拆分以后还互相连成环的模块，比如互相导入的两个自定义分组。只在有的时候列出来，
	// 接在包的循环依赖后面，免得读的人以为上面那一节已经包了它。
	if len(a.ModuleCycles) > 0 {
		b.WriteString("\n模块之间的环（互相导入、拆不开）\n")
		for _, c := range a.ModuleCycles {
			names := make([]string, len(c))
			for i, p := range c {
				names[i] = name(p)
			}
			fmt.Fprintf(&b, "  %s\n", strings.Join(names, " <-> "))
		}
		b.WriteString("  环只影响排行：环里的模块排在同一层；依赖算不算违规照常判断。\n")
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
		// 先排有层号的（层号小的在前），再是从入口走不到的模块的包，孤岛包最后
		rank := func(p string) int {
			switch {
			case lostPkgs[p]:
				return 1
			case bandOf[p] < 0:
				return 2
			}
			return 0
		}
		sort.Slice(pkgs, func(i, j int) bool {
			if ri, rj := rank(pkgs[i]), rank(pkgs[j]); ri != rj {
				return ri < rj
			}
			if bandOf[pkgs[i]] != bandOf[pkgs[j]] {
				return bandOf[pkgs[i]] < bandOf[pkgs[j]]
			}
			return pkgs[i] < pkgs[j]
		})
		for _, p := range pkgs {
			switch rank(p) {
			case 1:
				fmt.Fprintf(&b, "  未连到入口  %s\n", rel(p))
			case 2:
				fmt.Fprintf(&b, "  不在任何层  %s\n", rel(p))
			default:
				fmt.Fprintf(&b, "  第 %d 层  %s\n", bandOf[p], rel(p))
			}
		}
	}
	return b.String()
}
