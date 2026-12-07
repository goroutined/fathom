// Package arch 从图里算出架构骨架：分层、分组、枢纽、环。
//
// 定位是「事实层」——只做确定性计算，不做任何判断。
// 分层是精确的，分组是启发式的但可复现，环是精确的。
// 语义（这一层叫什么、这个模块是干什么的）不在这里，在标注覆盖层。
//
// 分层规则：没有内部依赖的包是第 0 层，其余是 1 + max(依赖的层)。
// 所以层号越大越靠近入口，层号越小越靠近基础。
package arch

import (
	"sort"
	"strconv"
	"strings"

	"github.com/goroutined/fathom/schema"
)

// Group 是一组包，按插件给的分组路径聚合而来。
type Group struct {
	Path      string   `json:"path"`
	Name      string   `json:"name"`
	Packages  []string `json:"packages"`
	Min       int      `json:"min"`
	Max       int      `json:"max"`
	Median    int      `json:"median"`
	Band      int      `json:"band"`
	InDegree  int      `json:"inDegree"`
	OutDegree int      `json:"outDegree"`

	// Display 是给人看的名字。
	// 普通组是相对路径；拆出来的组单包用包名，多包用「父组#序号」。
	Display string `json:"display,omitempty"`

	// synthetic 表示这个组是拆分出来的，不是原始目录组。
	// 拆分出来的组不再参与后续拆分，否则会拆出 app→app→app→tool 这种链。
	Synthetic bool `json:"-"`

	// 标注字段，由覆盖层填，不参与计算
	Label string `json:"label,omitempty"`
	Role  string `json:"role,omitempty"`
	Note  string `json:"note,omitempty"`
}

// Band 是一条横向层带，由若干相邻的层压成。
type Band struct {
	Index int    `json:"index"`
	Label string `json:"label,omitempty"`
}

// Edge 是分组之间的聚合依赖。
type Edge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"`
	// Violation 表示方向反了：依赖指向了更靠入口的模块。
	// 依赖方向本该是从入口流向基础，反过来就是分层问题；同层互相引用不算。
	Violation bool `json:"violation,omitempty"`
	// Mutual 表示两个模块互相依赖。这是比单向反向更严重的问题，
	// 说明这两块的职责没切开。
	Mutual bool `json:"mutual,omitempty"`
}

// Architecture 是一次架构推导的完整结果。
type Architecture struct {
	Bands   []Band         `json:"bands"`
	Groups  []Group        `json:"groups"`
	Edges   []Edge         `json:"edges"`
	Hubs    []string       `json:"hubs"`
	Cycles  [][]string     `json:"cycles"`
	Package map[string]int `json:"-"` // 包路径 -> 层号
}

// Build 从图里推导架构。bandCount 是把多少层压成多少条带。
func Build(g *schema.Graph, bandCount int) *Architecture {
	if bandCount < 1 {
		bandCount = 1
	}

	var pkgs []schema.Node
	for _, n := range g.Nodes {
		if n.Kind == schema.KindPackage && !n.External {
			pkgs = append(pkgs, n)
		}
	}
	byPath := make(map[string]schema.Node, len(pkgs))
	for _, p := range pkgs {
		byPath[p.Pkg] = p
	}

	deps := make(map[string][]string, len(pkgs))
	inDeg := make(map[string]int, len(pkgs))
	outDeg := make(map[string]int, len(pkgs))
	for _, e := range g.Edges {
		if e.Kind != schema.EdgeImports {
			continue
		}
		from, ok1 := cutPrefix(e.From, "package:")
		to, ok2 := cutPrefix(e.To, "package:")
		if !ok1 || !ok2 {
			continue
		}
		if _, ok := byPath[from]; !ok {
			continue
		}
		if _, ok := byPath[to]; !ok {
			continue
		}
		deps[from] = append(deps[from], to)
		inDeg[to]++
		outDeg[from]++
	}

	layer := make(map[string]int, len(pkgs))
	for _, p := range pkgs {
		computeLayer(p.Pkg, deps, layer)
	}

	paths := make(map[string][]schema.Node, len(pkgs))
	for _, p := range pkgs {
		paths[groupKeyOf(p.Group)] = append(paths[groupKeyOf(p.Group)], p)
	}
	// 只有一个包的组，键和名字直接用包自己的路径。groupKeyOf 只取前两段，
	// plugins/internal/treelang 会变成 plugins/internal，图上显示的是「internal」，包名 treelang 反而看不见了。
	// 单包组叫包名，也和后面拆分出来的单包组（internal/app/session）一个规矩
	for k, list := range paths {
		if len(list) != 1 {
			continue
		}
		full := strings.Join(list[0].Group, "/")
		if full != "" && full != k {
			paths[full] = list
			delete(paths, k)
		}
	}

	groups := make([]Group, 0, len(paths))
	for path, list := range paths {
		gr := Group{Path: path, Name: lastSegment(path), Display: path}
		for i, p := range list {
			gr.Packages = append(gr.Packages, p.Pkg)
			l := layer[p.Pkg]
			gr.InDegree += inDeg[p.Pkg]
			gr.OutDegree += outDeg[p.Pkg]
			if i == 0 {
				gr.Min, gr.Max = l, l
			} else {
				if l < gr.Min {
					gr.Min = l
				}
				if l > gr.Max {
					gr.Max = l
				}
			}
		}
		gr.Median = medianLayer(list, layer)
		groups = append(groups, gr)
	}

	groups = mergeSingletons(groups, layer)
	groups = splitWideGroups(groups, layer)
	groups = splitReverseDeps(groups, deps, layer)
	groups = renumberSynthetic(groups)

	// 拆出来的组是从父组复制来的，被依赖数和依赖数还是父组总数的副本；
	// 按组里实际的包重算一遍，不然每一片显示的都是整个父组的数。
	for i := range groups {
		groups[i].InDegree, groups[i].OutDegree = 0, 0
		for _, p := range groups[i].Packages {
			groups[i].InDegree += inDeg[p]
			groups[i].OutDegree += outDeg[p]
		}
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Median != groups[j].Median {
			return groups[i].Median < groups[j].Median
		}
		return groups[i].Path < groups[j].Path
	})

	assignBands(groups)

	maxBand := 0
	for _, g := range groups {
		if g.Band > maxBand {
			maxBand = g.Band
		}
	}
	bandCount = maxBand + 1

	type pkgDeg struct {
		path string
		deg  int
	}
	var degs []pkgDeg
	for _, p := range pkgs {
		degs = append(degs, pkgDeg{p.Pkg, inDeg[p.Pkg]})
	}
	sort.Slice(degs, func(i, j int) bool {
		if degs[i].deg != degs[j].deg {
			return degs[i].deg > degs[j].deg
		}
		return degs[i].path < degs[j].path
	})
	hubs := make([]string, 0, 8)
	for i := 0; i < len(degs) && i < 8; i++ {
		if degs[i].deg == 0 {
			break
		}
		hubs = append(hubs, degs[i].path)
	}

	bands := make([]Band, bandCount)
	for i := range bands {
		bands[i] = Band{Index: i}
	}

	return &Architecture{
		Bands:   bands,
		Groups:  groups,
		Edges:   groupEdges(groups, deps),
		Hubs:    hubs,
		Cycles:  findCycles(pkgs, deps),
		Package: layer,
	}
}

// groupEdges 把包级依赖聚合成组级依赖。
func groupEdges(groups []Group, deps map[string][]string) []Edge {
	pathOf := make(map[string]string)
	for _, g := range groups {
		for _, p := range g.Packages {
			pathOf[p] = g.Path
		}
	}
	bandOf := make(map[string]int)
	for _, g := range groups {
		bandOf[g.Path] = g.Band
	}

	type key struct{ from, to string }
	agg := map[key]int{}
	for from, list := range deps {
		gf, ok := pathOf[from]
		if !ok {
			continue
		}
		for _, to := range list {
			gt, ok := pathOf[to]
			if !ok || gf == gt {
				continue
			}
			agg[key{gf, gt}]++
		}
	}

	out := make([]Edge, 0, len(agg))
	for k, count := range agg {
		out = append(out, Edge{
			From:  k.from,
			To:    k.to,
			Count: count,
			// 带号是「上面小、下面大」，所以正常依赖是 from < to。
			// 反过来（指向更上面）才是违规；同层是横向协作，不算。
			Violation: bandOf[k.from] > bandOf[k.to],
		})
	}
	// 标出互相依赖的模块对
	type pair struct{ a, b string }
	has := map[pair]bool{}
	for _, e := range out {
		has[pair{e.From, e.To}] = true
	}
	for i := range out {
		if has[pair{out[i].To, out[i].From}] {
			out[i].Mutual = true
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out
}

// computeLayer 算一个包的层号。有环时退化成 0，不会死循环。
func computeLayer(p string, deps map[string][]string, layer map[string]int) int {
	if l, ok := layer[p]; ok {
		return l
	}
	layer[p] = 0
	max := 0
	for _, d := range deps[p] {
		if l := computeLayer(d, deps, layer) + 1; l > max {
			max = l
		}
	}
	layer[p] = max
	return max
}

// groupKeyOf 取分组键：取分组路径的前两段。
// 取两段是因为再深就散了，再浅就把不相干的包并到一起。
func groupKeyOf(group []string) string {
	if len(group) == 0 {
		return "(未分组)"
	}
	k := 2
	if len(group) < k {
		k = len(group)
	}
	return strings.Join(group[:k], "/")
}

// mergeSingletons 把只有一个包、且父组存在的组并进父组。
// 不然 internal/app 这一层会跟它的子包分成两个组，看不出是一个东西。
func mergeSingletons(groups []Group, layer map[string]int) []Group {
	byPath := make(map[string]int, len(groups))
	for i, g := range groups {
		byPath[g.Path] = i
	}

	merged := make([]Group, 0, len(groups))
	for _, g := range groups {
		if len(g.Packages) != 1 {
			merged = append(merged, g)
			continue
		}
		parent := parentOf(g.Path)
		if _, ok := byPath[parent]; !ok || parent == g.Path {
			merged = append(merged, g)
			continue
		}
		target := byPath[parent]
		groups[target].Packages = append(groups[target].Packages, g.Packages...)
		if g.Min < groups[target].Min {
			groups[target].Min = g.Min
		}
		if g.Max > groups[target].Max {
			groups[target].Max = g.Max
		}
	}
	// 并完之后中位层要重算，不然分组定位还是老的
	for i := range merged {
		ls := make([]int, 0, len(merged[i].Packages))
		for _, p := range merged[i].Packages {
			ls = append(ls, layer[p])
		}
		sort.Ints(ls)
		merged[i].Median = ls[len(ls)/2]
	}
	return merged
}

// spanThreshold 是跨度拆分的阈值：一个组横跨超过这么多层，就按层拆开。
//
// 这是启发式的，不是普适规则。2 是实测的折中：再小会把 internal/domain
// 这种只有三层的组也拆散，再大就放过了 internal/server 那种跨十层的。
// 换个语言或代码库，这个值可能要调。
const spanThreshold = 2

// splitWideGroups 把跨度超过阈值的组按层拆开。
//
// 典型例子是 internal/server：openapi 在第 0 层（纯类型），
// hertzserver 在第 10 层（HTTP 服务）。硬并成一组，中位层会落到第 10 层，
// 图上就和 cmd/server 平级了，看起来像同层互相引用。
// 拆开之后各归各的层，上下关系才对。
//
// 不限包数。之前有个「只拆包少的组」的门槛，但那会让大组里的异质包被藏起来，
// 违反了「有互引就拆」的原则。包多只是拆出来的组多，不是不拆的理由。
func splitWideGroups(groups []Group, layer map[string]int) []Group {
	out := make([]Group, 0, len(groups)+4)
	for _, g := range groups {
		if g.Max-g.Min <= spanThreshold {
			out = append(out, g)
			continue
		}
		byLayer := map[int][]string{}
		for _, p := range g.Packages {
			byLayer[layer[p]] = append(byLayer[layer[p]], p)
		}
		for l, pkgs := range byLayer {
			sort.Strings(pkgs)
			out = append(out, Group{
				Path:      g.Path + "#" + strconv.Itoa(len(out)),
				Name:      g.Path,
				Packages:  pkgs,
				Min:       l,
				Max:       l,
				Median:    l,
				InDegree:  g.InDegree,
				OutDegree: g.OutDegree,
				Synthetic: true,
			})
		}
	}
	return out
}

// splitReverseDeps 处理互引：两边都拆。
//
// 只拆一边是不够的。app ⇄ tool 时：
//   - tool 里有一撮包依赖 app（sessionstatus、skill_list…），它们层号比兄弟高
//   - app 里也有一撮包被 tool 依赖（session、permission、question…），它们层号比兄弟低
//
// 两边都拆开之后，边就变成 tool#1 → app#1 → tool#2，方向全程一致。
//
// 拆出来的组按「父组#序号」命名。有标注再换成人话。
func splitReverseDeps(groups []Group, deps map[string][]string, layer map[string]int) []Group {
	type pair struct{ a, b string }

	// 多轮迭代。拆完一轮可能冒出新的互引对（tool#1 → app 仍然向上），
	// 继续拆直到没有互引。
	// 上限只是防死循环的保险，正常情况下一两轮就收敛了。
	const maxIter = 6

	for iter := 0; iter < maxIter; iter++ {
		grpOf := make(map[string]string)
		for _, g := range groups {
			for _, p := range g.Packages {
				grpOf[p] = g.Path
			}
		}

		edges := map[[2]string]bool{}
		for _, g := range groups {
			for _, p := range g.Packages {
				for _, q := range deps[p] {
					if gq, ok := grpOf[q]; ok && gq != g.Path {
						edges[[2]string{g.Path, gq}] = true
					}
				}
			}
		}

		var pairs []pair
		seen := map[pair]bool{}
		for e := range edges {
			if !edges[[2]string{e[1], e[0]}] {
				continue
			}
			pr := pair{e[0], e[1]}
			rev := pair{e[1], e[0]}
			if seen[pr] || seen[rev] {
				continue
			}
			seen[pr] = true
			pairs = append(pairs, pr)
		}
		if len(pairs) == 0 {
			return groups
		}

		for _, pr := range pairs {
			groups = extractImporters(groups, pr.a, pr.b, deps, layer)
			groups = extractImporters(groups, pr.b, pr.a, deps, layer)
		}
	}
	return groups
}

// extractImporters 把 src 组里「依赖 target 组」的包拆成一个新组。
func extractImporters(groups []Group, src, target string, deps map[string][]string, layer map[string]int) []Group {
	tgt := map[string]bool{}
	for _, g := range groups {
		if g.Path == target {
			for _, p := range g.Packages {
				tgt[p] = true
			}
		}
	}
	if len(tgt) == 0 {
		return groups
	}

	var keep, move []string
	for _, g := range groups {
		if g.Path != src {
			continue
		}
		for _, p := range g.Packages {
			hit := false
			for _, q := range deps[p] {
				if tgt[q] {
					hit = true
					break
				}
			}
			if hit {
				move = append(move, p)
			} else {
				keep = append(keep, p)
			}
		}
	}
	// 全都依赖就不拆，拆了等于没拆
	if len(move) == 0 || len(keep) == 0 {
		return groups
	}

	// 新组名拍平：不管拆了几轮，都挂在最初的目录下面，编号接着往下排。
	// 不拍平会出现 app#1#1#1 这种名字，看不出层级也读不出来。
	root := src
	if i := strings.IndexByte(src, '#'); i >= 0 {
		root = src[:i]
	}
	n := 1
	for _, g := range groups {
		if strings.HasPrefix(g.Path, root+"#") {
			if k, err := strconv.Atoi(strings.TrimPrefix(g.Path, root+"#")); err == nil && k >= n {
				n = k + 1
			}
		}
	}
	display := root + "#" + strconv.Itoa(n)
	if len(move) == 1 {
		// 只有一个包就直接叫包名，比「#3」好认
		display = root + "/" + lastSegment(move[0])
	}

	out := make([]Group, 0, len(groups)+1)
	for _, g := range groups {
		if g.Path != src {
			out = append(out, g)
			continue
		}
		g.Packages = keep
		g.Min, g.Max = layerRange(keep, layer)
		g.Median = medianOf(keep, layer)
		out = append(out, g)
	}
	sort.Strings(move)
	minL, maxL := layerRange(move, layer)
	out = append(out, Group{
		Path:      root + "#" + strconv.Itoa(n),
		Name:      display,
		Display:   display,
		Packages:  move,
		Min:       minL,
		Max:       maxL,
		Median:    medianOf(move, layer),
		Synthetic: true,
	})
	return out
}

// renumberSynthetic 按层号给拆出来的组重新编号。
//
// 拆分是按发现顺序编号的，会出现「#1 在第 4 层、#2 在第 1 层」这种乱序。
// 按层号重排之后，#1 永远在 #2 下面，名字和位置一致。
func renumberSynthetic(groups []Group) []Group {
	type item struct{ idx, layer int }
	byRoot := map[string][]item{}
	for i, g := range groups {
		if !g.Synthetic {
			continue
		}
		root := g.Path
		if j := strings.IndexByte(g.Path, '#'); j >= 0 {
			root = g.Path[:j]
		} else if j := strings.LastIndexByte(g.Path, '/'); j >= 0 {
			root = g.Path[:j]
		}
		byRoot[root] = append(byRoot[root], item{idx: i, layer: g.Median})
	}

	for root, items := range byRoot {
		sort.Slice(items, func(a, b int) bool {
			if items[a].layer != items[b].layer {
				return items[a].layer < items[b].layer
			}
			return items[a].idx < items[b].idx
		})
		// 只有拆成多包的组才占编号，单包用包名，不然会出现 #1 #3 #5 这种空档
		n := 0
		for _, it := range items {
			g := &groups[it.idx]
			if len(g.Packages) == 1 {
				g.Path = root + "/" + lastSegment(g.Packages[0])
				g.Display = g.Path
				g.Name = lastSegment(g.Packages[0])
				continue
			}
			n++
			g.Path = root + "#" + strconv.Itoa(n)
			g.Display = g.Path
			g.Name = g.Display
		}
	}
	return groups
}

func layerRange(pkgs []string, layer map[string]int) (int, int) {
	if len(pkgs) == 0 {
		return 0, 0
	}
	min, max := 1<<30, 0
	for _, p := range pkgs {
		l := layer[p]
		if l < min {
			min = l
		}
		if l > max {
			max = l
		}
	}
	return min, max
}

func medianOf(pkgs []string, layer map[string]int) int {
	if len(pkgs) == 0 {
		return 0
	}
	ls := make([]int, 0, len(pkgs))
	for _, p := range pkgs {
		ls = append(ls, layer[p])
	}
	sort.Ints(ls)
	return ls[len(ls)/2]
}

func parentOf(path string) string {
	if i := strings.LastIndexByte(path, '/'); i > 0 {
		return path[:i]
	}
	return path
}

func lastSegment(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func medianLayer(list []schema.Node, layer map[string]int) int {
	if len(list) == 0 {
		return 0
	}
	ls := make([]int, 0, len(list))
	for _, p := range list {
		ls = append(ls, layer[p.Pkg])
	}
	sort.Ints(ls)
	return ls[len(ls)/2]
}

// assignBands 让带号等于层号。
//
// 之前是按组数等分，结果会把相邻的层压进同一条带，于是出现
// 「cmd/server 和 internal/server 同层互相引用」这种假象——
// 它们其实差一层，只是被压到一起了。带号跟层号走，上下关系才是真的。
func assignBands(groups []Group) {
	// 带号跟层号走，但中间的空层要压掉。
	// 不压的话 12 层里有 5 层是空的，图会被拉得很长。
	seen := map[int]bool{}
	for _, g := range groups {
		seen[g.Median] = true
	}
	layers := make([]int, 0, len(seen))
	for l := range seen {
		layers = append(layers, l)
	}
	sort.Ints(layers)

	// 带号从上往下数：最上面的带是第 0 层。
	// 架构图是给人从上往下读的，「第 0 层」出现在最下面反直觉。
	// 注意这跟「依赖深度」是反的：依赖深度 0 是地基，带号 0 是入口。
	remap := make(map[int]int, len(layers))
	for i, l := range layers {
		remap[l] = len(layers) - 1 - i
	}
	for i := range groups {
		groups[i].Band = remap[groups[i].Median]
	}
}

func findCycles(pkgs []schema.Node, deps map[string][]string) [][]string {
	index := 0
	stack := []string{}
	onStack := map[string]bool{}
	idx := map[string]int{}
	low := map[string]int{}
	// 初始化成空切片，nil 会被序列化成 null，前端取 length 会炸
	out := [][]string{}

	var strong func(v string)
	strong = func(v string) {
		idx[v] = index
		low[v] = index
		index++
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range deps[v] {
			if _, seen := idx[w]; !seen {
				strong(w)
				if low[w] < low[v] {
					low[v] = low[w]
				}
			} else if onStack[w] && idx[w] < low[v] {
				low[v] = idx[w]
			}
		}

		if low[v] == idx[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) > 1 {
				sort.Strings(comp)
				out = append(out, comp)
			}
		}
	}

	for _, p := range pkgs {
		if _, seen := idx[p.Pkg]; !seen {
			strong(p.Pkg)
		}
	}
	return out
}

func cutPrefix(s, prefix string) (string, bool) {
	if len(s) > len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):], true
	}
	return s, false
}
