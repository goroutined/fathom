// Package arch 从图里算出架构骨架：分层、分组、枢纽、环。
//
// 定位是「事实层」——只做确定性计算，不做任何判断。
// 分层是精确的，分组是启发式的但可复现，环是精确的。
// 语义（这一层叫什么、这个模块是干什么的）不在这里，在标注覆盖层。
//
// 有两套数，读的时候不要混：
//   - 包的层号（PkgLayer）从入口往下数：一个单元的层号是 1 + max(导入它的那些单元的层)，没有单元导入它的在第 0 层（最上面）。
//     入口默认是「没有上游的单元」（没人依赖它），插件声明了入口（Graph.Entries，程序入口；Graph.LibEntries，库入口）就以声明为准。
//     声明了入口时含入口的单元也照这条规则排，不固定在第 0 层：被别的单元用到的入口排在用它的人下面；
//     要旧排法（入口固定在第 0 层）用 Options.PinEntries。
//   - 图上的行（Group 的 Band）由模块图算：没有上游的模块在第 0 行，其余是 1 + max(导入它的那些模块的行)。
//     一个模块只占一行，和它的包散在哪几层无关；有依赖的两个模块一定是上下游（见 rankRows）。
//
// 既没上游也没下游的是孤岛包，全部并成一个不占层号的组（见 Island）。所以看图时从上往下大体就是从入口到基础。
//
// 包的层号原来是「从基础往上数」（层号 = 往下依赖多深），入口排在哪里取决于它的依赖链有多长，
// 依赖得浅的入口会被排到中间去；换掉它是为了只留一套规则，入口之间也不挤在同一条带上。
// 行原来跟着模块里离入口最远的那个包走（模块的锚点有几种就有几行）：一个公共模块的包散在十几层，
// 别的模块只要有一个包和它一样深就和它并排；换成按模块图排行以后，行数就是模块图上最长的一条链。
//
// 分层、拆分、算上下游和违规只看运行时的导入边（见 schema.Edge 的 TypeOnly），并且在单元之间进行：
// 互相离不开的包（强连通分量）当成一个整体，不会被拆到两个模块里。
//
// 结果只取决于图里有哪些包、哪些依赖，不取决于它们的先后：同一份图算多少次、节点和边怎么排，
// 都是同一个结果。拆分的先后（先拆哪一对、同层的片怎么编号）按包路径定，不跟着遍历顺序走。
package arch

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/goroutined/fathom/schema"
)

// Group 是图上的一个模块：一组包。多数按插件给的分组路径（目录）聚合而来，
// 自定义分组是人列出来的，一对一合并出来的模块是两个模块并成的。
type Group struct {
	Path     string   `json:"path"`
	Name     string   `json:"name"`
	Packages []string `json:"packages"`
	Min      int      `json:"min"`
	Max      int      `json:"max"`
	Median   int      `json:"median"`
	// Band 是模块在图上的那一行：没有上游的模块在第 0 行，其余是 1 加上上游模块里最大的行号（见 rankRows）。
	// min、max、median 是包的层号，是另一套数；孤岛包组和从入口走不到的模块不占行，记成 -1。
	Band      int `json:"band"`
	InDegree  int `json:"inDegree"`
	OutDegree int `json:"outDegree"`

	// Display 是给人看的名字。
	// 普通组是相对路径；拆出来的组单包用包名，多包用「父组#序号」。
	Display string `json:"display,omitempty"`

	// synthetic 表示这个组是拆分出来的，不是原始目录组。
	// 拆分出来的组不再参与后续拆分，否则会拆出 app→app→app→tool 这种链。
	Synthetic bool `json:"-"`
	// Manual 表示这个组是人在标注文件里定的自定义分组：包是明确列出来的，不从属于哪个目录。
	// 自动拆分不动它。
	Manual bool `json:"manual,omitempty"`
	// Island 表示这个组是孤岛包：仓库里既不导入别人、也没人导入它的包，全部并在这一个组里。
	// 留在目录模块里的话，模块的最小层就是 -1，整个模块被拖到最底下，看着像地基，其实只是里面有个没人用的包。
	// 它不占层号（Min、Max、Median、Band 都是 -1），不参与分层、排序和自动拆分，也没有任何边；
	// 路径固定是 IslandPath，排在 Groups 的最后一个，由页面固定摆放。
	Island bool `json:"island,omitempty"`
	// Cycle 表示这个模块里有跨目录的环：里面的包互相离不开，又不在同一条目录链上。
	// 它正常排行，永远不拆，内部的边不算违规。路径是「(循环)」加它所有包的最近公共目录（见 cycleModules）。
	// 一对一合并出来的模块只要有一边是循环模块，也算循环模块。
	Cycle bool `json:"cycle,omitempty"`
	// Unreachable 表示插件声明了入口，而这个模块里的包从任何根（程序入口、库入口）都走不到（只看运行时的导入）。
	// 它不占层号也不占行（Min、Max、Median、Band 都是 -1），不参与分层、拆分和一对一合并。路径还是目录路径，名字前面带「未连到入口：」。
	Unreachable bool `json:"unreachable,omitempty"`

	// 标注字段，由覆盖层填，不参与计算
	Label string `json:"label,omitempty"`
	Role  string `json:"role,omitempty"`
	Note  string `json:"note,omitempty"`
}

// Band 是图上的一行，从上往下数：第 0 行最靠入口，数字越大越靠基础。一行就是一行，不压层。
// 一行上有哪几个模块由 rankRows 定：没有上游的模块在第 0 行，其余是 1 加上上游模块里最大的行号。
type Band struct {
	Index int `json:"index"`
	// Label 是这条带的名字，标注里给的。
	Label string `json:"label,omitempty"`
}

// Edge 是分组之间的聚合依赖。
type Edge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"`
	// TypeCount 是这些「包对」里只为类型导入的数量（schema.Edge 的 TypeOnly）：算上下游和违规时不看它们。
	TypeCount int `json:"typeCount,omitempty"`
	// Violation 表示这条依赖不是从上面的行指向下面的行。
	// 有依赖关系的两个模块必须是上下游。行是按模块图排的（见 rankRows），能拆的也都拆过了，照理每条边都往下指；
	// 留下来的是两种：环按家拆开时拿掉的那个方向（见 carveComponents），和模块图上的环——拆分以后还互相连成环的模块，
	// 比如互相导入的两个自定义分组。
	// 旧排法（入口固定在第 0 行，见 Options.PinEntries）下导入入口模块的边不算违规（见 intoEntryIsFine）；默认和别的边一样管。
	Violation bool `json:"violation,omitempty"`
	// Mutual 表示两个模块互相依赖。这是比单向反向更严重的问题，
	// 说明这两块的职责没切开。
	Mutual bool `json:"mutual,omitempty"`
}

// Architecture 是一次架构推导的完整结果。
type Architecture struct {
	// Bands 是图上的行，从上往下一条一行，下标就是行号（见 rankRows）。只留一行时也是一条。
	Bands  []Band     `json:"bands"`
	Groups []Group    `json:"groups"`
	Edges  []Edge     `json:"edges"`
	Hubs   []string   `json:"hubs"`
	Cycles [][]string `json:"cycles"`
	// ModuleCycles 是模块图上的环：拆分以后互相还连成环的模块（见 rankRows），没有就不出现这个字段。
	// 每个环里的模块路径排好，环之间也按路径排好。环里的模块同行，它们之间的边都标成违规。
	ModuleCycles [][]string `json:"moduleCycles,omitempty"`
	// Entries 是插件声明的入口包里对得上图、引擎也当成入口用的那些包的 ID（声明见 schema.Graph 的 Entries），去重、按包路径排好。
	// 页面靠它在图上标出哪些模块是入口：这里的包都在占层的模块里（入口自己一定走得到；孤岛包不当入口，见 Island）。
	// 没声明入口、或者声明的都对不上时没有这个字段。
	Entries []string `json:"entries,omitempty"`
	// LibEntries 是库对外的入口包，规矩和 Entries 一样（声明见 schema.Graph 的 LibEntries）。
	// 库入口和程序入口一样是根：从它走得到的单元都算连得到；它和程序入口只在「分开报」上不一样，层号是同一条规则。
	LibEntries []string       `json:"libEntries,omitempty"`
	Package    map[string]int `json:"-"` // 包路径 -> 层号
	// Splits 是每个自定义分组套用之后的状态，包括一个包都没生效、没进图的那些。
	Splits []SplitState `json:"splits,omitempty"`
	// PkgLayer 是每个包的层号，数值越大越靠近入口。模块视图的中间一列按它给包分层、画组内的上下游：
	// 一个模块只有一个框，但它的包可能散在好几层，那个框在哪一行由模块图定（见 rankRows），和包的层号是两套数。
	// 孤岛包和从入口走不到的包没有层号，记成 -1。
	PkgLayer map[string]int `json:"pkgLayers,omitempty"`
}

// Options 是 Build 的开关。零值就是默认行为。
type Options struct {
	// PinEntries 是旧排法：含入口的单元固定在第 0 层，图上含入口的模块固定在第 0 行。
	// 导入入口模块的边不算往上指、不算同层引用，不拆、不违规（见 intoEntryIsFine）。
	//
	// 默认是 false，入口不固定、照普通规则排：有单元导入它，它就是 1 加上导入它的那些单元里最大的层号，没有单元导入的入口才在最上面；
	// 导入入口模块的边也照普通规则管（同层的拆、往上指的拆、拆不掉的算违规）。
	// 从入口走不走得到和这个开关无关，仍然从所有入口出发算。
	PinEntries bool
}

// Build 从图里推导架构，用的是默认的开关。
// bandCount 是早期的参数（把多少层压成多少条带）；现在一行就是一行，不压层，传什么都可以。
// splits 是人在标注文件里定的自定义分组，没有就传 nil。
// 同一份图每次算出的结果完全一样，和节点、边在图里的先后无关。
func Build(g *schema.Graph, bandCount int, splits []Split) *Architecture {
	return BuildWith(g, bandCount, splits, Options{})
}

// BuildWith 和 Build 一样，只是开关由调用方给，见 Options。
func BuildWith(g *schema.Graph, bandCount int, splits []Split, opts Options) *Architecture {
	return build(g, splits, opts, true)
}

// build 是 BuildWith 本身。merge 关掉一对一合并（见 mergePairs）：只给测拆分规则的测试用——
// 那些测试的图故意画成一条链，合并会把链上的模块并成一个，拆出来的片就看不见了。
func build(g *schema.Graph, splits []Split, opts Options, merge bool) *Architecture {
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

	// 包之间的导入分两种。运行时真会走到的进 deps：分层、拆分、算上下游和违规只看它。
	// 只为类型的进 typeDeps：编译以后就不在了，只在模块之间的聚合边上记一笔（typeCount）。
	deps := make(map[string][]string, len(pkgs))
	typeDeps := make(map[string][]string)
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
		if e.TypeOnly {
			typeDeps[from] = append(typeDeps[from], to)
			continue
		}
		deps[from] = append(deps[from], to)
		inDeg[to]++
		outDeg[from]++
	}
	// 每个包的依赖按目标路径排。后面有「沿着依赖找第一条往上指的边」这种取决于先后的地方（见 splitUpward）。
	for _, list := range deps {
		sort.Strings(list)
	}
	for _, list := range typeDeps {
		sort.Strings(list)
	}

	// 运行时的依赖图上互相离不开的包是一个单元，分层和拆分都把它当成一个整体。
	// 单元默认是一个强连通分量；一个分量里混了几个「家」时按家拆开，见 carveComponents
	island := islandsOf(pkgs, deps, typeDeps)
	entrySet := resolveDeclared(g.Entries, pkgs, byPath)
	libSet := resolveDeclared(g.LibEntries, pkgs, byPath)
	// 根是程序入口加上库入口：走不走得到、认家时指哪个方向、旧排法下谁固定在第 0 层，都按根算
	roots := entrySet
	if len(libSet) > 0 {
		roots = make(map[string]bool, len(entrySet)+len(libSet))
		for p := range entrySet {
			roots[p] = true
		}
		for p := range libSet {
			roots[p] = true
		}
	}
	entries := entryIDs(entrySet, island, byPath)
	libEntries := entryIDs(libSet, island, byPath)
	reachPkg := reachableFrom(roots, deps)
	names := make([]string, 0, len(pkgs))
	for _, p := range pkgs {
		names = append(names, p.Pkg)
	}
	comps := stronglyConnected(names, deps)
	// 每个包的目录和模块键先算好：认家、找最浅的包要反复比目录，不在比较里一次次地查
	dirs, keys := dirsOf(pkgs), keysOf(pkgs)
	units, family, dropped := carveComponents(comps, deps, dirs, roots, reachPkg)
	unitOf := make(map[string]int, len(pkgs))
	for i, u := range units {
		for _, p := range u {
			unitOf[p] = i
		}
	}
	// 被拿掉的跨家边不参与分层和拆分，只在模块之间的聚合边上记成违规
	layerDeps := removeEdges(deps, dropped)
	layer, unreachable, entryPkg := unitLayers(pkgs, byPath, layerDeps, units, unitOf, island, roots, reachPkg, opts.PinEntries)
	// 自定义分组点名了的包以自定义分组为准，所以先定下来，再决定每个单元剩下的包归哪儿
	taken, splitStates := planSplits(splits, byPath)
	home := placeUnits(units, family, taken, dirs, keys)
	for i, u := range units {
		if unreachable[u[0]] {
			// 走不到的环照常按目录组成模块，不单独成模块
			home[i] = placement{}
		}
	}
	ownPkgs := make([][]string, len(units))

	// 按模块键分堆。普通的包按自己所在的目录；「一个目录和它自己的子孙目录」的单元，目录正好是一个目录模块时就并进去，
	// 目录更深时自己成一个模块（见 placeUnits）；跨目录的环自己成模块（见 cycleModules），不在这里。
	// 从入口走不到的包单独分一堆，照常按目录组成模块（环也不并），只是不参与分层和拆分
	paths := make(map[string][]schema.Node, len(pkgs))
	var lostPaths map[string][]schema.Node
	for _, p := range pkgs {
		if unreachable[p.Pkg] {
			if lostPaths == nil {
				lostPaths = make(map[string][]schema.Node)
			}
			lostPaths[groupKeyOf(p.Group)] = append(lostPaths[groupKeyOf(p.Group)], p)
			continue
		}
		h := home[unitOf[p.Pkg]]
		if h.cycle {
			continue
		}
		if h.own {
			ownPkgs[unitOf[p.Pkg]] = append(ownPkgs[unitOf[p.Pkg]], p.Pkg)
			continue
		}
		key := groupKeyOf(p.Group)
		if h.key != "" {
			key = h.key
		}
		paths[key] = append(paths[key], p)
	}

	groups := mergeSingletons(dirGroups(paths, layer, inDeg, outDeg), layer)
	lost := mergeSingletons(dirGroups(lostPaths, layer, inDeg, outDeg), layer)
	// 从入口走不到的模块也要扣掉自定义分组点名了的包，只是不加自定义分组（它们在能走到的那些模块后面统一加）
	lost = carveSplits(lost, taken, nil, layer)
	own := ownModules(home, ownPkgs, layer, inDeg, outDeg, dirs)
	ring := cycleModules(home, layer, inDeg, outDeg, byPath)
	// 两个模块不能是同一个路径：自己成模块的单元和循环模块占着它们的目录，目录模块撞上了就在后面加一撇
	groups = append(keepPaths(own, ring, groups), own...)
	groups = append(groups, ring...)
	groups = carveSplits(groups, taken, splitStates, layer)
	groups = carveIslands(groups, layer, island)
	groups = splitReverseDeps(groups, layerDeps, layer, byPath, unitOf, entryPkg, opts.PinEntries)
	groups = splitUpward(groups, layerDeps, layer, byPath, unitOf, entryPkg, opts.PinEntries)
	groups = renumberSynthetic(groups, byPath)
	// 一对一合并排在所有拆分之后、聚合边之前：合并出来的模块不再拆，模块之间的边按合并以后的模块聚合
	var modGraph moduleGraph
	if merge {
		// 并掉的位置先留一个空模块：模块图里的下标要一直有效，排行要用它
		groups, modGraph = mergePairs(groups, layerDeps, dropped, layer)
	} else {
		modGraph = moduleGraphOf(groups, layerDeps)
	}
	// 从入口走不到的模块不参与拆分，接在后面
	groups = append(groups, markUnreachable(lost, groups)...)

	// 拆出来的组是从父组复制来的，被依赖数和依赖数还是父组总数的副本；
	// 按组里实际的包重算一遍，不然每一片显示的都是整个父组的数。
	for i := range groups {
		groups[i].InDegree, groups[i].OutDegree = 0, 0
		for _, p := range groups[i].Packages {
			groups[i].InDegree += inDeg[p]
			groups[i].OutDegree += outDeg[p]
		}
	}

	// 自定义分组的来源要在所有分组都定型之后算：来源指的是「剩下的包现在在哪个模块里」
	splitStates = withOrigins(splitStates, groups, byPath)
	// 模块都定型了（一对一合并也做完了），模块之间的边只和包有关，聚合一次就够；排行不改模块里有哪些包，判违规直接按行号比
	modAgg := aggregateEdges(groups, deps, typeDeps, dropped)

	// 行由模块图算：没有上游的模块在第 0 行，其余是 1 加上上游模块里最大的行号。只改模块所在的行，
	// 模块的 min、max、median 还是它的包的层号
	rows, modCycles := rankRows(groups, modGraph, entryPkg, opts.PinEntries)
	if merge {
		// 一对一合并时并掉的位置留的是空模块，排完行压掉
		alive := groups[:0]
		for _, g := range groups {
			if g.Path != "" {
				alive = append(alive, g)
			}
		}
		groups = alive
	}

	sort.Slice(groups, func(i, j int) bool {
		// 分层的模块在前，按行、按路径；从入口走不到的接着；孤岛包组最后。后两类不占行号，不参与排序
		if ri, rj := groupRank(groups[i]), groupRank(groups[j]); ri != rj {
			return ri < rj
		}
		if groups[i].Band != groups[j].Band {
			return groups[i].Band < groups[j].Band
		}
		return groups[i].Path < groups[j].Path
	})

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

	// 一行一条带
	bands := make([]Band, rows)
	for i := range bands {
		bands[i] = Band{Index: i}
	}

	return &Architecture{
		Bands:        bands,
		Groups:       groups,
		Edges:        modAgg.judge(groups, entryPkg, opts.PinEntries),
		Hubs:         hubs,
		Cycles:       cyclesOf(comps),
		ModuleCycles: modCycles,
		Entries:      entries,
		LibEntries:   libEntries,
		Package:      layer,
		PkgLayer:     layer,
		Splits:       splitStates,
	}
}

// dirGroups 把按模块键分好的包变成模块。
//
// 只有一个包的组，键和名字直接用包自己的路径。groupKeyOf 只取前两段，
// plugins/internal/treelang 会变成 plugins/internal，图上显示的是「internal」，包名 treelang 反而看不见了。
// 单包组叫包名，也和后面拆分出来的单包组（internal/app/session）一个规矩。
//
// 组按路径排、组里的包按包路径排。后面的拆分都是「先找到谁先拆」，而 map 的遍历顺序每次都不一样，
// 不排的话同一份图每次拆出来的片和编号都会变。
func dirGroups(paths map[string][]schema.Node, layer map[string]int, inDeg, outDeg map[string]int) []Group {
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

	keys := make([]string, 0, len(paths))
	for k := range paths {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	groups := make([]Group, 0, len(keys))
	for _, path := range keys {
		list := paths[path]
		slices.SortFunc(list, func(a, b schema.Node) int { return strings.Compare(a.Pkg, b.Pkg) })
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
	return groups
}

// groupRank 是模块在 Groups 里的先后：分层的在前，从入口走不到的接着，孤岛包组最后。
func groupRank(g Group) int {
	switch {
	case g.Island:
		return 2
	case g.Unreachable:
		return 1
	}
	return 0
}

// CyclePathPrefix 是循环模块路径的前缀，后面接它所有包的最近公共目录。
const CyclePathPrefix = "(循环)"

// minCyclePiece 是跨目录的环按家拆开以后，每一块至少要有这么多包才值得拆，而且这样的块要有两块。
// 拆出来全是小片的话，片之间的边拆不掉，只会留下一堆红虚线：实测一个 TS 仓库里 23 个包的环拆成 10 个模块、7 条违规，
// 其实是同一个应用的内部分工，整组当一个循环模块更清楚。
const minCyclePiece = 5

// UnreachablePrefix 加在从入口走不到的模块的名字前面。
// UnreachableSuffix 加在它的路径后面，只在这个目录里还有走得到的包、原路径被占着的时候用，两个模块不能是同一个路径。
const (
	UnreachablePrefix = "未连到入口："
	UnreachableSuffix = "(未连到入口)"
)

// cycleModules 给每个跨目录的环建一个模块。它正常占层，永远不拆；同一个模块里的边不进 edges，所以它内部的边不算违规。
//
// 路径是「(循环)」加它所有包的最近公共目录，名字是「循环：」加这个目录；都只取决于包的集合，同一份图算出来是定的。
// 目录之间公共不出来的才退回去：路径改成加按路径排第一个包的目录，名字列前三个包所在的目录名，多了写「等 N 个」。
func cycleModules(home []placement, layer map[string]int, inDeg, outDeg map[string]int, byPath map[string]schema.Node) []Group {
	var out []Group
	for _, h := range home {
		if !h.cycle {
			continue
		}
		dirs := make([]string, 0, len(h.pkgs))
		gr := Group{Cycle: true}
		for _, p := range h.pkgs {
			dirs = append(dirs, dirName(p, byPath))
			gr.Packages = append(gr.Packages, p)
			gr.InDegree += inDeg[p]
			gr.OutDegree += outDeg[p]
		}
		// 名字是它所有包的最近公共目录，又稳又好找；公共不出来的（包之间连目录前缀都没有）才去列目录名
		if dir := commonDir(h.pkgs, byPath); dir != "" {
			gr.Path = CyclePathPrefix + dir
			gr.Name = "循环：" + dir
		} else {
			gr.Path = CyclePathPrefix + dirOfPkg(h.pkgs[0], byPath)
			gr.Name = cycleName(dirs)
		}
		gr.Display = gr.Name
		gr.Min, gr.Max = layerRange(h.pkgs, layer)
		gr.Median = medianOf(h.pkgs, layer)
		out = append(out, gr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// markUnreachable 给从入口走不到的模块做记号：带 unreachable，名字前面加「未连到入口：」。
// 层号本来就是 -1（这些包没有层号），路径照原来的目录路径，标注里的键还能用。
// 同一个目录里还有走得到的包时，那个模块占着这个路径，走不到的这个在后面加「(未连到入口)」：两个模块不能是同一个路径。
func markUnreachable(lost []Group, groups []Group) []Group {
	if len(lost) == 0 {
		return lost
	}
	used := make(map[string]bool, len(groups)+len(lost))
	for _, g := range groups {
		used[g.Path] = true
	}
	for i := range lost {
		g := &lost[i]
		g.Unreachable = true
		g.Name = UnreachablePrefix + g.Name
		g.Display = UnreachablePrefix + g.Display
		path := g.Path
		if used[path] {
			path += UnreachableSuffix
		}
		for used[path] {
			path += "'"
		}
		used[path] = true
		g.Path = path
	}
	return lost
}

// Split 是人在标注文件里定的一个自定义分组：一组明确列出来的包，不从属于哪个目录。
type Split struct {
	Name     string
	Packages []string
}

// SplitState 是一个自定义分组套用之后的状态。
type SplitState struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Packages 是现在在组里的包。
	Packages []string `json:"packages"`
	// Missing 是列了但没生效的包：仓库里已经没有它（删除、改名、挪走），
	// 或者它被写在了排在前面的另一个分组里。页面据此提醒人把它移除。
	Missing []string `json:"missing,omitempty"`
	// Origins 是这个分组的「来源」：它的包原来所在的模块（模块路径）。
	// 自定义分组是凭空建的，看图的人会丢掉「这些包是从哪儿抽出来的」，页面选中它时用点线连到来源。
	Origins []string `json:"origins,omitempty"`
}

// SplitPath 是自定义分组的模块路径：名字前面加 #。
//
// 目录模块的路径是目录，自动拆出来的片是「目录#编号」，自定义分组没有目录，就是「#名字」，三种不会撞。
// 标注文件里用它当键存这个分组的职责和备注（annotate.SplitKey 是同一个写法）。
func SplitPath(name string) string { return "#" + name }

// planSplits 套用自定义分组的第一步：定下每个分组拿到哪些包，返回被拿走的包和每个分组的状态。
//
// 一个包都没生效的分组不进图（没有包就没有层，画不出来），但仍然出现在状态里，页面据此提醒。
// 分组按名字排序后依次套用，同一个包被写进两个分组时归排在前的那个，结果不取决于标注文件里键的先后。
// 没有自定义分组时返回的两个都是 nil。
func planSplits(splits []Split, byPath map[string]schema.Node) (map[string]bool, []SplitState) {
	if len(splits) == 0 {
		return nil, nil
	}
	ordered := append([]Split(nil), splits...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Name < ordered[j].Name })

	taken := make(map[string]bool)
	states := make([]SplitState, 0, len(ordered))
	for _, s := range ordered {
		st := SplitState{Name: s.Name, Path: SplitPath(s.Name)}
		seen := make(map[string]bool)
		for _, p := range s.Packages {
			if seen[p] {
				continue // 同一个分组里写了两遍，只算一次
			}
			if _, ok := byPath[p]; !ok || taken[p] {
				st.Missing = append(st.Missing, p)
				continue
			}
			seen[p] = true
			taken[p] = true
			st.Packages = append(st.Packages, p)
		}
		if len(st.Packages) > 0 {
			sort.Strings(st.Packages)
		}
		// 没有包的分组，包列表给空数组而不是 null：页面和读 JSON 的程序直接取长度就行
		if st.Packages == nil {
			st.Packages = []string{}
		}
		states = append(states, st)
	}
	return taken, states
}

// carveSplits 是第二步：把自定义分组拿走的包从各自所在的模块里抠出来，再把自定义分组加进来。
//
// 排在自动拆分之前，所以自动拆分看到的就是「剩下的包」，不需要事后再去动它拆出来的片；
// 新来的包不在任何列表里，照常走自动拆分，不会自己钻进自定义分组。
// 被抠空的模块去掉；被抠走包的模块重算层范围和中位层，后面自动拆分按新的范围判断。
// 目录模块被抠得只剩一个包时沿用目录名（单包目录组改用包自己的路径那一步发生在建模块的时候）。
func carveSplits(groups []Group, taken map[string]bool, states []SplitState, layer map[string]int) []Group {
	if taken == nil {
		return groups
	}
	out := make([]Group, 0, len(groups)+len(states))
	for _, g := range groups {
		keep := slices.DeleteFunc(slices.Clone(g.Packages), func(p string) bool { return taken[p] })
		if len(keep) == 0 {
			continue
		}
		if len(keep) != len(g.Packages) {
			g.Packages = keep
			g.Min, g.Max = layerRange(keep, layer)
			g.Median = medianOf(keep, layer)
		}
		out = append(out, g)
	}
	for _, st := range states {
		if len(st.Packages) == 0 {
			continue
		}
		minL, maxL := layerRange(st.Packages, layer)
		out = append(out, Group{
			Path: st.Path, Name: st.Name, Display: st.Name, Packages: st.Packages,
			Min: minL, Max: maxL, Median: medianOf(st.Packages, layer),
			Manual: true,
		})
	}
	return out
}

// IslandPath 是孤岛包组的路径，IslandName 是它显示的名字。
// 路径带括号，和目录路径、自定义分组的「#名字」、拆出来的片的「目录#序号」都不会撞。
const (
	IslandPath = "(孤岛包)"
	IslandName = "孤岛包"
)

// carveIslands 把孤岛包从各自的目录模块里拿出来，全部并成一个组。
//
// 孤岛包是既不导入别人、也没人导入它的包（见 unitLayers），层号是 -1。按目录留在模块里有两个坏处：
// 模块的最小层跟着变成 -1，整个模块被拖到最底下，看着像地基；一个目录里只有孤岛包时，它自己占一层，层上却什么线都没有。
// 并成一个组、不占层号，页面上固定摆放（见 Group 的 Island）。
//
// 排在套用自定义分组之后：自定义分组点名了某个孤岛包，就以自定义分组为准，那个包不进来。
// 拿走以后重算模块的层范围，后面的自动拆分按新的范围判断。
func carveIslands(groups []Group, layer map[string]int, island map[string]bool) []Group {
	var islands []string
	out := make([]Group, 0, len(groups)+1)
	for _, g := range groups {
		if g.Manual {
			out = append(out, g)
			continue
		}
		keep := make([]string, 0, len(g.Packages))
		for _, p := range g.Packages {
			if island[p] {
				islands = append(islands, p)
				continue
			}
			keep = append(keep, p)
		}
		if len(keep) == len(g.Packages) {
			out = append(out, g)
			continue
		}
		// 整个模块都是孤岛包，模块跟着消失
		if len(keep) == 0 {
			continue
		}
		g.Packages = keep
		g.Min, g.Max = layerRange(keep, layer)
		g.Median = medianOf(keep, layer)
		out = append(out, g)
	}
	if len(islands) == 0 {
		return out
	}
	sort.Strings(islands)
	return append(out, Group{
		Path: IslandPath, Name: IslandName, Display: IslandName, Packages: islands,
		Min: -1, Max: -1, Median: -1,
		Island: true,
	})
}

// withOrigins 给每个自定义分组算出「来源」：它的包原来所属的目录模块，现在在图上是哪个框。
//
// 目录模块用 groupKeyOf（分组路径的前两段），和自动分组一个口径。一个目录模块可能被自动拆成好几片，
// 每一片都连一根线会糊成一团（实测一个分组连出 14 根），所以每个来源只连一根：连到剩下的包最多的那一片，
// 也就是那个目录现在的主体。整个目录模块的包都进了自定义分组的，图上已经没有它，就不连；
// 剩下的包都在孤岛包组或者从入口走不到的模块里的也不连，那些模块不占层号，没有可以落线的位置。
func withOrigins(states []SplitState, groups []Group, byPath map[string]schema.Node) []SplitState {
	if len(states) == 0 {
		return states
	}
	// 自动分出来的每个模块里，各个目录模块各有几个包
	perRoot := make(map[string]map[string]int)
	for _, g := range groups {
		if g.Manual || g.Island || g.Unreachable {
			continue
		}
		roots := make(map[string]int)
		for _, p := range g.Packages {
			if n, ok := byPath[p]; ok {
				roots[groupKeyOf(n.Group)]++
			}
		}
		perRoot[g.Path] = roots
	}
	for i := range states {
		roots := make(map[string]bool)
		for _, p := range states[i].Packages {
			if n, ok := byPath[p]; ok {
				roots[groupKeyOf(n.Group)] = true
			}
		}
		for root := range roots {
			best, bestN := "", 0
			for path, rc := range perRoot {
				if n := rc[root]; n > bestN || (n == bestN && n > 0 && path < best) {
					best, bestN = path, n
				}
			}
			if bestN > 0 {
				states[i].Origins = append(states[i].Origins, best)
			}
		}
		sort.Strings(states[i].Origins)
	}
	return states
}

// intoEntryIsFine 报告「一个模块导入入口模块」这条边要不要按「必须上下游」的规矩管：只有旧排法不管。
//
// 旧排法下入口单元的层号固定是 0。入口模块同时被别的模块用到，说明共享代码放在了入口里；
// 入口固定在最上面，导入它的模块不可能排到它上面，拆也没有用。所以导入入口模块的边既不算往上指、也不算同层引用，
// 不触发拆分，也不算违规，图上照常画。两个入口模块之间的引用也在其中。
//
// 默认入口不固定，入口能排到下面去，拆是有用的，所以这些边照普通规则管。
func intoEntryIsFine(targetIsEntry, pin bool) bool { return targetIsEntry && pin }

// entryIDs 给出对外报的入口（见 Architecture 的 Entries、LibEntries）：插件声明、对得上图、引擎也当成根用的那些包的 ID。
// 孤岛包不当入口（见 unitLayers），所以不算；入口可能按 ID 声明一次、按包路径又声明一次，按包去重。
func entryIDs(entrySet, island map[string]bool, byPath map[string]schema.Node) []string {
	paths := make([]string, 0, len(entrySet))
	for p := range entrySet {
		if !island[p] {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	sort.Strings(paths)
	ids := make([]string, len(paths))
	for i, p := range paths {
		ids[i] = byPath[p].ID
	}
	return ids
}

// modEdges 是聚合到模块以后的边，还没判违规。
//
// count 是两个模块之间有运行时导入关系的「包对」数，typeCount 是其中只为类型的「包对」数（见 schema.Edge 的 TypeOnly）；
// forced 是环按家拆开时拿掉的那个方向的边（见 carveComponents）：它们照常画、照常计数，但一定标成违规。
//
// 聚合只和包有关、和行号无关，所以算一次就够：排行（见 rankRows）不改模块里有哪些包，判违规时直接按行号比。
type modEdges struct {
	count  map[[2]string][2]int
	forced map[[2]string]bool
}

// aggregateEdges 把包级依赖聚合成模块级依赖。
func aggregateEdges(groups []Group, deps, typeDeps map[string][]string, dropped map[string][]string) modEdges {
	pathOf := make(map[string]string)
	for _, g := range groups {
		for _, p := range g.Packages {
			pathOf[p] = g.Path
		}
	}
	m := modEdges{count: map[[2]string][2]int{}, forced: map[[2]string]bool{}}
	for _, pair := range []struct {
		deps  map[string][]string
		types bool
	}{{deps, false}, {typeDeps, true}} {
		for from, list := range pair.deps {
			gf, ok := pathOf[from]
			if !ok {
				continue
			}
			for _, to := range list {
				gt, ok := pathOf[to]
				if !ok || gf == gt {
					continue
				}
				a := m.count[[2]string{gf, gt}]
				if pair.types {
					a[1]++
				} else {
					a[0]++
				}
				m.count[[2]string{gf, gt}] = a
			}
		}
	}
	for from, list := range dropped {
		gf, ok := pathOf[from]
		if !ok {
			continue
		}
		for _, to := range list {
			gt, ok := pathOf[to]
			if !ok || gf == gt {
				continue
			}
			// 这些边本来就在 deps 里数过了，这里只做标记
			m.forced[[2]string{gf, gt}] = true
		}
	}
	return m
}

// judge 按模块现在的行号判违规。
// 上下游和违规只看运行时的边：只有仅类型的导入时两个模块之间也有边，但它不算上下游，也不会违规。
// 旧排法下导入入口模块的边也不违规，见 intoEntryIsFine。
func (m modEdges) judge(groups []Group, entryPkg map[string]bool, pin bool) []Edge {
	bandOf := make(map[string]int)
	layered := make(map[string]bool, len(groups))
	entryMod := make(map[string]bool, len(groups))
	for _, g := range groups {
		for _, p := range g.Packages {
			if entryPkg[p] {
				entryMod[g.Path] = true
			}
		}
		bandOf[g.Path] = g.Band
		// 孤岛包组和从入口走不到的模块不占层号，它们的边不判违规
		layered[g.Path] = !g.Island && !g.Unreachable
	}

	out := make([]Edge, 0, len(m.count))
	for k, a := range m.count {
		// 行号是「上面小、下面大」，所以正常依赖是 from < to。
		// 有依赖关系的模块必须是上下游：反过来（指向更上面）和同行都是违规。
		// 行是按模块图排的，照理每条边都往下指；这里留下的是环按家拆开时拿掉的方向，和模块图上的环。
		violation := a[0] > 0 && layered[k[0]] && layered[k[1]] &&
			!intoEntryIsFine(entryMod[k[1]], pin) && bandOf[k[0]] >= bandOf[k[1]]
		out = append(out, Edge{
			From:      k[0],
			To:        k[1],
			Count:     a[0],
			TypeCount: a[1],
			Violation: violation || m.forced[k],
		})
	}
	// 标出互相依赖的模块对：两个方向都有运行时的导入才算，两条都标。
	// 一个方向只有仅类型的导入时不算互引（它不算上下游），两条都不标
	type pair struct{ a, b string }
	has := map[pair]bool{}
	for _, e := range out {
		if e.Count > 0 {
			has[pair{e.From, e.To}] = true
		}
	}
	for i := range out {
		if out[i].Count > 0 && has[pair{out[i].To, out[i].From}] {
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

// placement 是一个单元的归处：
//   - own：自己成一个模块，路径是它的目录（root 的目录）；
//   - key：并进模块键是 key 的那个目录模块；
//   - cycle：循环模块，pkgs 是模块里的包。
//
// 只有一个包的单元都不是，照普通的包走。
type placement struct {
	cycle bool
	pkgs  []string // cycle 时是这个模块里的包，按路径排好
	own   bool
	root  string // own、key 时最浅的那个包
	key   string // key 时并进哪个目录模块
}

// placeUnits 定下每个单元归哪儿，先扣掉自定义分组点名了的包（自定义分组优先）：
//   - 剩下的还是「一个目录和它自己的子孙目录」（见 isOneFamily）：它的目录正好是一个目录模块（模块键就是这个目录）时并进去，
//     目录比模块键深时自己成一个模块，路径就是那个目录；
//   - 剩下不止一个包、又不是一个目录和它的子孙目录：跨目录的环，自己成一个带 cycle 的模块，永远不拆；
//   - 剩下单个包或者全被拿走：照普通的包走。
//
// family 是 carveComponents 认定的结果：这个单元是不是一个目录和它的子孙目录。没有自定义分组时直接用它，不用再认一遍。
func placeUnits(units [][]string, family []bool, taken map[string]bool, dirs map[string]dirInfo, keys map[string]string) []placement {
	out := make([]placement, len(units))
	for i, pkgs := range units {
		if len(pkgs) < 2 {
			continue
		}
		remaining := pkgs
		one := family[i]
		if len(taken) > 0 {
			remaining = slices.DeleteFunc(slices.Clone(pkgs), func(p string) bool { return taken[p] })
			one, _ = isOneFamily(remaining, dirs)
		}
		if len(remaining) < 2 {
			continue
		}
		if !one {
			out[i] = placement{cycle: true, pkgs: remaining}
			continue
		}
		root := shallowest(remaining, dirs)
		if dirs[root].path == keys[root] {
			out[i] = placement{root: root, key: keys[root]}
		} else {
			out[i] = placement{own: true, root: root}
		}
	}
	return out
}

// dirInfo 是一个包的目录和它有几层，认家、比深浅用的就是这两样。
type dirInfo struct {
	path  string
	depth int
}

// shallowest 给出一组包里目录最浅的那个（一样浅按目录、再按包路径）。
func shallowest(pkgs []string, dirs map[string]dirInfo) string {
	root := pkgs[0]
	for _, p := range pkgs[1:] {
		if shallower(p, root, dirs) {
			root = p
		}
	}
	return root
}

// shallower 报告 a 的目录是不是比 b 的浅（一样浅按目录、再按包路径）。
func shallower(a, b string, dirs map[string]dirInfo) bool {
	da, db := dirs[a], dirs[b]
	if da.depth != db.depth {
		return da.depth < db.depth
	}
	if da.path != db.path {
		return da.path < db.path
	}
	return a < b
}

// ownModules 给每个自己成模块的单元建模块：路径是它的目录，包是单元里的全部。
func ownModules(home []placement, ownPkgs [][]string, layer map[string]int, inDeg, outDeg map[string]int, dirs map[string]dirInfo) []Group {
	var out []Group
	for i, h := range home {
		if !h.own {
			continue
		}
		pkgs := slices.Clone(ownPkgs[i])
		sort.Strings(pkgs)
		path := dirs[h.root].path
		gr := Group{Path: path, Name: lastSegment(path), Display: path, Packages: pkgs}
		gr.Min, gr.Max = layerRange(pkgs, layer)
		gr.Median = medianOf(pkgs, layer)
		for _, p := range pkgs {
			gr.InDegree += inDeg[p]
			gr.OutDegree += outDeg[p]
		}
		out = append(out, gr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// keepPaths 保证两个模块不是同一个路径。自己成模块的单元和循环模块先占住自己的路径
// （重名时后来的在后面加一撇），目录模块里有和它们同名的也加一撇。
// 循环模块的显示名是「循环：a、b」，和路径无关，重名时只改路径。
func keepPaths(own, ring, dirGroups []Group) []Group {
	used := make(map[string]bool, len(own)+len(ring)+len(dirGroups))
	for _, list := range [][]Group{own, ring} {
		for i := range list {
			path := list[i].Path
			for used[path] {
				path += "'"
			}
			list[i].Path = path
			if !list[i].Cycle {
				list[i].Display = path
			}
			used[path] = true
		}
	}
	for i := range dirGroups {
		path := dirGroups[i].Path
		for used[path] {
			path += "'"
		}
		if path != dirGroups[i].Path {
			dirGroups[i].Path = path
			dirGroups[i].Display = path
		}
		used[path] = true
	}
	return dirGroups
}

// dirUnder 报告 anc 是不是 dir 的上级目录（或者就是它自己）。
func dirUnder(anc, dir string) bool {
	return anc != "" && (anc == dir || strings.HasPrefix(dir, anc+"/"))
}

// isOneFamily 报告一组包是不是「一个目录和它自己的子孙目录」：最浅的那个包的目录，是其余每个包的目录，
// 或者是它们的祖先目录。是的话顺便给出最浅的那个包。单个包也算。
// 一条父子链（a、a/b、a/b/c）是它的特例；一个目录带几个子目录（src、src/drivers、src/state）也是；同一个目录下的包也是。
func isOneFamily(pkgs []string, dirs map[string]dirInfo) (bool, string) {
	if len(pkgs) == 0 {
		return false, ""
	}
	root := shallowest(pkgs, dirs)
	d := dirs[root].path
	for _, p := range pkgs {
		if !dirUnder(d, dirs[p].path) {
			return false, ""
		}
	}
	return true, root
}

// splitFamilies 把一个分量按「家」分开：两个包在分量里有某个包的目录同时是它们两个的祖先（或者就是它自己），它们就是一家人。
//
// 一家人一定是「某个包和它子孙目录下的包」，所以从最浅的包开始，它和它子孙目录下的包是一家；拿走以后再从剩下的里找最浅的。
// 返回的每一家按包路径排好，家之间按最浅的那个包排好（浅的在前）。
func splitFamilies(pkgs []string, dirs map[string]dirInfo) (families [][]string, roots []string) {
	rest := slices.Clone(pkgs)
	for len(rest) > 0 {
		root := shallowest(rest, dirs)
		d := dirs[root].path
		fam := make([]string, 0, len(rest))
		keep := make([]string, 0, len(rest))
		for _, p := range rest {
			if dirUnder(d, dirs[p].path) {
				fam = append(fam, p)
			} else {
				keep = append(keep, p)
			}
		}
		sort.Strings(fam)
		families = append(families, fam)
		roots = append(roots, root)
		rest = keep
	}
	return families, roots
}

// stronglyConnected 在依赖图上算强连通分量：分量里的包沿着导入关系互相走得到，谁也离不开谁。
// 只看这次给进来的包（deps 里指向别的包的边不算）。
// 返回的每个分量内部按包路径排好，分量之间按第一个包的路径排好，所以同一份图的分量编号是定的。
func stronglyConnected(names []string, deps map[string][]string) [][]string {
	id := make(map[string]int, len(names))
	list := make([]string, 0, len(names))
	for _, p := range names {
		if _, ok := id[p]; ok {
			continue
		}
		id[p] = len(list)
		list = append(list, p)
	}
	adj := make([][]int32, len(list))
	for i, p := range list {
		for _, q := range deps[p] {
			if j, ok := id[q]; ok {
				adj[i] = append(adj[i], int32(j))
			}
		}
	}
	return tarjan(list, adj)
}

// tarjan 是强连通分量的算法本身：list 是包，adj 是下标邻接表。
func tarjan(list []string, adj [][]int32) [][]string {
	n := len(list)
	idx := make([]int32, n)
	for i := range idx {
		idx[i] = -1
	}
	low := make([]int32, n)
	onStack := make([]bool, n)
	stack := make([]int32, 0, n)
	out := [][]string{}
	counter := int32(0)

	var strong func(v int32)
	strong = func(v int32) {
		idx[v] = counter
		low[v] = counter
		counter++
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if idx[w] < 0 {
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
				comp = append(comp, list[w])
				if w == v {
					break
				}
			}
			sort.Strings(comp)
			out = append(out, comp)
		}
	}

	for i := int32(0); i < int32(n); i++ {
		if idx[i] < 0 {
			strong(i)
		}
	}
	slices.SortFunc(out, func(a, b []string) int { return slices.Compare(a, b) })
	return out
}

// carveComponents 把每个强连通分量整理成单元：
//   - 整个分量是「一个目录和它自己的子孙目录」：一个单元；
//   - 分量里混了几个家：先拿掉跨家的边，在剩下的边上算强连通分量，每一份都是「一个目录和它自己的子孙目录」时各自成一个单元；
//     但拆开以后没有两块各不少于 minCyclePiece 个包的，不拆，整个分量照旧是一个单元（之后成为循环模块，不拆）；
//     跨家的边两个方向都有的只留一个方向：条数多的那个；一样多时含根的那一家指出去；两家都不含根就按路径排序取前者指出去。
//     另一个方向的边拿掉、标成违规（见 modEdges 的 judge）。只留一个方向以后跨家还有环，或者有一份不是一个目录和它的子孙目录，
//     整个分量照旧是一个单元（之后成为循环模块，不拆）；
//   - 从入口走不到的分量不拆，它们照常按目录组成模块。
//
// 返回单元（每个单元里的包按路径排好，单元之间也按路径排好）、每个单元是不是一个目录和它的子孙目录、被拿掉的边。
func carveComponents(comps [][]string, deps map[string][]string, dirs map[string]dirInfo, entry, reach map[string]bool) (units [][]string, family []bool, dropped map[string][]string) {
	units = make([][]string, 0, len(comps))
	family = make([]bool, 0, len(comps))
	dropped = make(map[string][]string)
	for _, comp := range comps {
		pieces, fams, cut, ok := carveComponent(comp, deps, dirs, entry, reach)
		if !ok {
			one, _ := isOneFamily(comp, dirs)
			units = append(units, comp)
			family = append(family, one)
			continue
		}
		units = append(units, pieces...)
		family = append(family, fams...)
		for from, list := range cut {
			dropped[from] = append(dropped[from], list...)
		}
	}
	for _, list := range dropped {
		sort.Strings(list)
	}
	// 单元和 family 是平行数组，一起按单元排
	order := make([]int, len(units))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return slices.Compare(units[a], units[b]) })
	units = pick(units, order)
	family = pick(family, order)
	return units, family, dropped
}

func pick[T any](list []T, order []int) []T {
	out := make([]T, len(order))
	for i, j := range order {
		out[i] = list[j]
	}
	return out
}

// carveComponent 处理一个强连通分量，规则见 carveComponents。ok 为假表示整个分量照旧是一个单元。
func carveComponent(comp []string, deps map[string][]string, dirs map[string]dirInfo, entry, reach map[string]bool) (units [][]string, family []bool, cut map[string][]string, ok bool) {
	one, _ := isOneFamily(comp, dirs)
	if len(comp) < 2 || one {
		return [][]string{comp}, []bool{one}, nil, true
	}
	if reach != nil && !reach[comp[0]] {
		return [][]string{comp}, []bool{false}, nil, true
	}
	families, roots := splitFamilies(comp, dirs)
	// 包在分量里的下标，和它属于哪一家。分量里的边只认下标，查一次表就够
	ix := make(map[string]int, len(comp))
	byIx := make([]string, len(comp))
	fam := make([]int32, len(comp))
	for i, f := range families {
		for _, p := range f {
			ix[p] = len(ix)
			byIx[ix[p]] = p
			fam[ix[p]] = int32(i)
		}
	}
	edges := make([][2]int32, 0, len(comp))
	for _, p := range comp {
		for _, q := range deps[p] {
			if j, ok := ix[q]; ok {
				edges = append(edges, [2]int32{int32(ix[p]), int32(j)})
			}
		}
	}

	// 分量里的跨家边按「哪两家、哪个方向」归堆；家里的边留下算强连通分量
	type cross struct{ ab, ba [][2]string }
	crosses := map[[2]int]*cross{}
	intra := make([][]int32, len(comp))
	for _, e := range edges {
		a, b := int(fam[e[0]]), int(fam[e[1]])
		if a == b {
			intra[e[0]] = append(intra[e[0]], e[1])
			continue
		}
		pr := [2]int{a, b}
		if a > b {
			pr = [2]int{b, a}
		}
		c := crosses[pr]
		if c == nil {
			c = &cross{}
			crosses[pr] = c
		}
		if a < b {
			c.ab = append(c.ab, [2]string{byIx[e[0]], byIx[e[1]]})
		} else {
			c.ba = append(c.ba, [2]string{byIx[e[0]], byIx[e[1]]})
		}
	}

	// 拿掉跨家的边以后，每一份都得是「一个目录和它自己的子孙目录」
	pieces := tarjan(byIx, intra)
	fams := make([]bool, len(pieces))
	for i, pc := range pieces {
		if fams[i], _ = isOneFamily(pc, dirs); !fams[i] {
			return nil, nil, nil, false
		}
	}
	// 拆开以后没有两块各不少于 minCyclePiece 个包：不拆，整组照旧是一个循环模块（内部和跨家的边都不算违规）
	big := 0
	for _, pc := range pieces {
		if len(pc) >= minCyclePiece {
			big++
		}
	}
	if big < 2 {
		return nil, nil, nil, false
	}

	// 两个方向都有的只留一个方向
	hasEntry := func(f int) bool {
		for _, p := range families[f] {
			if entry[p] {
				return true
			}
		}
		return false
	}
	adj := make([][]int, len(families))
	cut = make(map[string][]string)
	for pr, c := range crosses {
		a, b := pr[0], pr[1]
		keepAB := true
		switch {
		case len(c.ab) == 0:
			keepAB = false
		case len(c.ba) == 0:
		case len(c.ab) != len(c.ba):
			keepAB = len(c.ab) > len(c.ba)
		case hasEntry(a) != hasEntry(b):
			keepAB = hasEntry(a)
		default:
			// 一样多，都有入口或者都没有：路径排在前面的那一家指出去
			keepAB = dirs[roots[a]].path < dirs[roots[b]].path
		}
		var drop [][2]string
		if keepAB {
			adj[a] = append(adj[a], b)
			drop = c.ba
		} else {
			adj[b] = append(adj[b], a)
			drop = c.ab
		}
		for _, e := range drop {
			cut[e[0]] = append(cut[e[0]], e[1])
		}
	}
	// 只留一个方向以后跨家还有环：整个分量照旧是一个单元
	if hasCycle(adj) {
		return nil, nil, nil, false
	}
	return pieces, fams, cut, true
}

// hasCycle 报告邻接表有没有环。
func hasCycle(adj [][]int) bool {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make([]int8, len(adj))
	var visit func(u int) bool
	visit = func(u int) bool {
		color[u] = gray
		for _, v := range adj[u] {
			switch color[v] {
			case gray:
				return true
			case white:
				if visit(v) {
					return true
				}
			}
		}
		color[u] = black
		return false
	}
	for u := range adj {
		if color[u] == white && visit(u) {
			return true
		}
	}
	return false
}

// removeEdges 从依赖表里去掉一些边，返回新的表（原表不动）。
func removeEdges(deps, dropped map[string][]string) map[string][]string {
	if len(dropped) == 0 {
		return deps
	}
	out := make(map[string][]string, len(deps))
	for from, list := range deps {
		drop, ok := dropped[from]
		if !ok {
			out[from] = list
			continue
		}
		keep := slices.DeleteFunc(slices.Clone(list), func(to string) bool { return slices.Contains(drop, to) })
		if len(keep) > 0 {
			out[from] = keep
		}
	}
	return out
}

// resolveDeclared 把插件声明的入口（程序入口 Graph.Entries、库入口 Graph.LibEntries）解析成包：按节点 ID 找，写成了包路径的也认。
// 没有声明的、或者一个都对不上，返回 nil。
func resolveDeclared(ids []string, pkgs []schema.Node, byPath map[string]schema.Node) map[string]bool {
	if len(ids) == 0 {
		return nil
	}
	byID := make(map[string]string, len(pkgs))
	for _, p := range pkgs {
		byID[p.ID] = p.Pkg
	}
	var set map[string]bool
	for _, id := range ids {
		p, ok := byID[id]
		if !ok {
			if _, ok := byPath[id]; !ok {
				continue
			}
			p = id
		}
		if set == nil {
			set = make(map[string]bool)
		}
		set[p] = true
	}
	return set
}

// reachableFrom 在运行时的导入边上从根（程序入口、库入口）出发走一遍，返回走得到的包。没有根返回 nil。
func reachableFrom(entry map[string]bool, deps map[string][]string) map[string]bool {
	if entry == nil {
		return nil
	}
	seen := make(map[string]bool, len(entry))
	stack := make([]string, 0, len(entry))
	for p := range entry {
		if !seen[p] {
			seen[p] = true
			stack = append(stack, p)
		}
	}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, q := range deps[p] {
			if !seen[q] {
				seen[q] = true
				stack = append(stack, q)
			}
		}
	}
	return seen
}

// islandsOf 找出孤岛包：既不导入别人、也没人导入它的包（仅类型的导入也算导入）。
func islandsOf(pkgs []schema.Node, deps, typeDeps map[string][]string) map[string]bool {
	imported := make(map[string]bool, len(pkgs))
	for _, list := range deps {
		for _, to := range list {
			imported[to] = true
		}
	}
	for _, list := range typeDeps {
		for _, to := range list {
			imported[to] = true
		}
	}
	island := make(map[string]bool)
	for _, p := range pkgs {
		if len(deps[p.Pkg]) == 0 && len(typeDeps[p.Pkg]) == 0 && !imported[p.Pkg] {
			island[p.Pkg] = true
		}
	}
	return island
}

// dirsOf 给每个包算出目录（见 dirOf），没有目录信息的用包路径。keysOf 给每个包算出它所在的目录模块的键（见 groupKeyOf）。
// 认家、找最浅的包要反复比目录，先算好，不在比较里一次次地查。
func dirsOf(pkgs []schema.Node) map[string]dirInfo {
	dirs := make(map[string]dirInfo, len(pkgs))
	for _, p := range pkgs {
		d := dirOf(p)
		if d == "" {
			d = p.Pkg
		}
		dirs[p.Pkg] = dirInfo{path: d, depth: strings.Count(d, "/")}
	}
	return dirs
}

func keysOf(pkgs []schema.Node) map[string]string {
	keys := make(map[string]string, len(pkgs))
	for _, p := range pkgs {
		keys[p.Pkg] = groupKeyOf(p.Group)
	}
	return keys
}

// dirOf 是一个包节点的目录。包节点的 Position 按约定写的就是目录（见 schema.Node）。
// 不用 Group：它只是分组用的，TS 的子包整个子包只有一个分组，看不出目录的上下级。
func dirOf(n schema.Node) string {
	if n.Position.File != "" {
		return filepath.ToSlash(n.Position.File)
	}
	return strings.Join(n.Group, "/")
}

// dirOfPkg 是一个包的目录，没有目录信息的就用包路径。
func dirOfPkg(p string, byPath map[string]schema.Node) string {
	if d := dirOf(byPath[p]); d != "" {
		return d
	}
	return p
}

// dirName 是一个包所在目录的最后一段，给循环模块起名字用；没有目录的包用包名。
func dirName(p string, byPath map[string]schema.Node) string {
	return lastSegment(dirOfPkg(p, byPath))
}

// cycleName 是循环模块显示的名字：「循环：」加前三个包所在的目录名，多了写「等 N 个」。
// commonDir 是一组包的目录里最近的公共目录：按目录段求公共前缀。目录信息是包路径的那些（插件没给目录）求出来的是包路径的公共前缀，
// 也照样当目录用。什么都公共不出来返回空串。
func commonDir(pkgs []string, byPath map[string]schema.Node) string {
	if len(pkgs) == 0 {
		return ""
	}
	segs := strings.Split(dirOfPkg(pkgs[0], byPath), "/")
	for _, p := range pkgs[1:] {
		other := strings.Split(dirOfPkg(p, byPath), "/")
		n := 0
		for n < len(segs) && n < len(other) && segs[n] == other[n] {
			n++
		}
		segs = segs[:n]
		if len(segs) == 0 {
			return ""
		}
	}
	if len(segs) == 1 && segs[0] == "" {
		return ""
	}
	return strings.Join(segs, "/")
}

func cycleName(dirs []string) string {
	const shown = 3
	if len(dirs) > shown {
		return "循环：" + strings.Join(dirs[:shown], "、") + fmt.Sprintf(" 等 %d 个", len(dirs))
	}
	return "循环：" + strings.Join(dirs, "、")
}

// unitLayers 算每个包的层号，顺带定下哪些包从入口走不到、哪些包在入口单元里。层号在单元之间的图上算，单元里的包用同一个层号。
//
// 插件声明了根（程序入口 Graph.Entries、库入口 Graph.LibEntries，至少有一个对得上仓库里的包）时，从根往下数：
// 没有单元导入的单元在最上面（高度 0），其余是 1 加上「导入它的那些单元里最高的高度」，只算从根走得到的单元。
// 走不到的单元不占层号（-1），它们之间照常按目录组成模块，只是不参与分层和拆分。含根的单元也照这条规则算，孤岛包里的根不算根。
// pin 为真时是旧排法：含入口包的单元固定在最上面（高度 0）。
// 从入口走不走得到和 pin 无关，仍然按声明的入口算。
// 含入口包的单元里的包另记一份（entryPkg）：旧排法下，导入入口模块的边不算往上指、不算同层引用、不拆、不违规。
// 没声明入口时退回老规矩：没有上游的单元在最上面，谁都走不到的不单独区分（只有环才会造成，照样按这个规矩算）。
//
// 高度是「往上被依赖多深」。输出沿用层号的约定：数值越大越靠近入口（maxH 减去高度）。
// 运行时的边上和谁都没关系的单个包不算入口，放到最底下（-1）。
// 孤岛包是既不导入别人、也没人导入它的包（见 islandsOf），层号 -1，单独成组，不算「走不到」。
//
// 单元之间的图上没有环（环都收进单元里了），高度是精确的；「正在算的先记 0」只是防死循环的保险。
// 出发点和上游仍然都按路径排，结果不跟着遍历顺序走。
//
// deps 是拿掉了违规方向以后的依赖（见 carveComponents）；reach 是在完整的运行时图上从入口走得到的包，
// 两边口径不同是有意的：被拿掉的方向是运行时真会走的，它连着的包不能因此算成走不到。
func unitLayers(pkgs []schema.Node, byPath map[string]schema.Node, deps map[string][]string, units [][]string, unitOf map[string]int, island, entrySet, reach map[string]bool, pin bool) (layer map[string]int, unreachable, entryPkg map[string]bool) {
	// 单元之间的依赖：imports[u] 是 u 导入的单元，rev[u] 是导入 u 的单元。都按单元的序号排好
	n := len(units)
	imports := make([][]int, n)
	rev := make([][]int, n)
	for i, u := range units {
		seen := make(map[int]bool)
		for _, p := range u {
			for _, q := range deps[p] {
				if j := unitOf[q]; j != i && !seen[j] {
					seen[j] = true
					imports[i] = append(imports[i], j)
				}
			}
		}
		sort.Ints(imports[i])
		for _, j := range imports[i] {
			rev[j] = append(rev[j], i)
		}
	}

	// 含根（程序入口或库入口）的单元。孤岛包照旧进孤岛包组，不当根
	declared := false
	entry := make([]bool, n)
	for i, u := range units {
		for _, p := range u {
			if entrySet[p] && !island[p] {
				entry[i] = true
				declared = true
			}
		}
	}
	// 从入口走得到哪些单元：在完整的运行时图上从入口出发走过一遍的结果（见 reachableFrom）。
	// 没声明入口（或者声明的都是孤岛包）就都算走得到，退回老规矩
	reached := make([]bool, n)
	for i, u := range units {
		reached[i] = !declared || reach[u[0]]
	}

	height := make([]int, n)
	done := make([]bool, n)
	var calc func(u int) int
	calc = func(u int) int {
		if done[u] {
			return height[u]
		}
		// 正在算的先记 0，环回到这里就当它没有上游
		done[u] = true
		height[u] = 0
		// 入口固定在最上面时高度记 0；不固定时和别的单元一样算
		if !entry[u] || !pin {
			m := 0
			for _, w := range rev[u] {
				// 走不到的单元不算上游
				if !reached[w] {
					continue
				}
				if v := calc(w) + 1; v > m {
					m = v
				}
			}
			height[u] = m
		}
		return height[u]
	}
	for u := 0; u < n; u++ {
		calc(u)
	}
	maxH := 0
	for _, h := range height {
		if h > maxH {
			maxH = h
		}
	}

	layer = make(map[string]int, len(pkgs))
	unreachable = make(map[string]bool)
	entryPkg = make(map[string]bool)
	for i, u := range units {
		l := maxH - height[i]
		switch {
		case declared && !reached[i]:
			l = -1
		case !declared && len(u) == 1 && len(imports[i]) == 0 && len(rev[i]) == 0:
			l = -1
		}
		for _, p := range u {
			layer[p] = l
			if entry[i] {
				entryPkg[p] = true
			}
			// 孤岛包不算「走不到」
			if l < 0 && declared && !reached[i] && !island[p] {
				unreachable[p] = true
			}
		}
	}
	return layer, unreachable, entryPkg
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

	// 先子后父地走：父组的路径是子组路径的前缀，按路径从长到短排就是这个顺序。
	// 反过来会丢包：父组已经拷进结果里了，子组再并进来，并进来的包只改了原切片里那一份，结果里看不到。
	// 目录 scripts 自己是一个包、scripts/release 另成一组时，release 就这么时有时无。
	order := make([]int, len(groups))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return groups[order[a]].Path > groups[order[b]].Path })

	merged := make([]Group, 0, len(groups))
	for _, i := range order {
		g := groups[i]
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
	// 并完按路径排回去，后面每一步「先处理哪个模块」才有确定的顺序
	sort.Slice(merged, func(i, j int) bool { return merged[i].Path < merged[j].Path })
	// 并完之后中位层要重算，不然分组定位还是老的
	// 并进来的包接在了后面，重排一遍，组里的包还是按包路径排
	for i := range merged {
		sort.Strings(merged[i].Packages)
		ls := make([]int, 0, len(merged[i].Packages))
		for _, p := range merged[i].Packages {
			ls = append(ls, layer[p])
		}
		sort.Ints(ls)
		merged[i].Median = ls[len(ls)/2]
	}
	return merged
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
//
// 旧排法（入口固定在第 0 层）下，导入入口模块的边不进互引的判断（见 intoEntryIsFine）；默认和别的边一样拆。
func splitReverseDeps(groups []Group, deps map[string][]string, layer map[string]int, byPath map[string]schema.Node, unitOf map[string]int, entryPkg map[string]bool, pin bool) []Group {
	// 多轮迭代.拆完一轮可能冒出新的互引对（tool#1 → app 仍然向上），
	// 继续拆直到没有互引。
	// 上限只是防死循环的保险，正常情况一两轮就收敛了。
	const maxIter = 6

	for iter := 0; iter < maxIter; iter++ {
		// 包 -> 所在模块的下标；entry 是不是入口模块。模块用下标当编号，查表比拿路径当键快
		ownerIdx := make(map[string]int)
		entry := make([]bool, len(groups))
		for i, g := range groups {
			for _, p := range g.Packages {
				ownerIdx[p] = i
				if entryPkg[p] {
					entry[i] = true
				}
			}
		}

		edges := map[[2]int]bool{}
		for i, g := range groups {
			for _, p := range g.Packages {
				for _, q := range deps[p] {
					if j, ok := ownerIdx[q]; ok && j != i {
						// 旧排法下，导入入口模块的边不算问题（见 intoEntryIsFine），不进互引的判断
						if intoEntryIsFine(entry[j], pin) {
							continue
						}
						edges[[2]int{i, j}] = true
					}
				}
			}
		}

		var pairs [][2]int
		seen := map[[2]int]bool{}
		for e := range edges {
			if !edges[[2]int{e[1], e[0]}] {
				continue
			}
			// 一对互引的两个方向都在表里，只留一个，下标小的当 a
			pr := e
			if pr[1] < pr[0] {
				pr = [2]int{pr[1], pr[0]}
			}
			if seen[pr] {
				continue
			}
			seen[pr] = true
			pairs = append(pairs, pr)
		}
		if len(pairs) == 0 {
			return groups
		}
		// 先拆哪一对也是定的：a 的路径小的先拆。后拆的一边看到的是先拆的那边剩下的包，
		// 换个先后拆出来的片就不一样，不能跟着 map 的遍历顺序走
		sort.Slice(pairs, func(i, j int) bool {
			a, b := groups[pairs[i][0]].Path, groups[pairs[j][0]].Path
			if a != b {
				return a < b
			}
			return groups[pairs[i][1]].Path < groups[pairs[j][1]].Path
		})

		// 拆不动的模块（只有一个包、自定义分组、循环模块、孤岛包组）不用叫进去白找一遍
		canSplit := func(i int) bool {
			g := groups[i]
			return len(g.Packages) >= 2 && !g.Manual && !g.Island && !g.Cycle
		}
		before := len(groups)
		for _, pr := range pairs {
			// 拆分不挪动已有模块的位置，下标在两次拆分之间还有效
			if canSplit(pr[0]) {
				groups = extractImporters(groups, groups[pr[0]].Path, groups[pr[1]].Path, deps, layer, byPath, unitOf)
			}
			if canSplit(pr[1]) {
				groups = extractImporters(groups, groups[pr[1]].Path, groups[pr[0]].Path, deps, layer, byPath, unitOf)
			}
		}
		// 这一轮一对都拆不动（比如两边都是单包模块），再来一轮也是白找
		if len(groups) == before {
			return groups
		}
	}
	return groups
}

// splitUpward 处理不是上下游的依赖：模块 A 依赖模块 B，按包的层号 A 却没有排在 B 的上面——往上指的，或者和 B 同层的。
//
// splitReverseDeps 只管互相依赖的模块对，只有一边依赖的归这里：图上留下红色的反向依赖，或者两个模块并排、中间却连着线。
// 有依赖关系的两个模块必须是上下游，所以同层的也拆。做法都一样：把 A 里依赖 B 的包拆出来单独成组，
// 新组按自己的层落下来，排在 B 的上面，箭头变成往下指。
//
// 拆之前先算拆了有没有用：新组必须排在 B 的上面，和 B 同层也不行。拆不了、拆了也没用的不拆，记下来不再试：
// 导入方是自定义分组（人定的，不动）或循环模块（永远不拆）、导入方整个都依赖对方（没有剩下的可留）。
// 这些边留在图上，不用另外处理：模块随后按模块图排行（见 rankRows），导入方排在被导入的上面，多半不再是违规；
// 真正拆不开的是模块图上的环，由 modEdges 的 judge 标成违规。旧排法（入口固定在第 0 行）下，导入入口模块的边不在这里管，见 intoEntryIsFine；
// 默认入口和入口之间的引用也按这里的规矩拆。
//
// 每拆一次多出一个模块，模块数不会超过包数，所以这个上限够跑到没有可拆的边为止，只是防死循环的保险。
// 原来写死 12 轮，包多的仓库还没拆完就停了，剩下的同层、往上指的边全被当成拆不掉的留着。
func splitUpward(groups []Group, deps map[string][]string, layer map[string]int, byPath map[string]schema.Node, unitOf map[string]int, entryPkg map[string]bool, pin bool) []Group {
	maxIter := len(layer) + 12
	// 含入口包的模块。旧排法下，导入入口模块的引用（包括入口和入口之间的）不拆
	hasEntry := func(pkgs []string) bool {
		for _, p := range pkgs {
			if entryPkg[p] {
				return true
			}
		}
		return false
	}
	entryGrp := make([]bool, len(groups))
	for i, g := range groups {
		entryGrp[i] = hasEntry(g.Packages)
	}
	// 模块用它在这份切片里的位置当编号，包记着自己所属模块的位置，pos 是每个模块的锚点。
	// 拆一次只动被挪走的包和两个模块，所以跨轮维护，不用每轮重建
	ownerIdx := make(map[string]int)
	pos := make([]int, len(groups))
	for i, g := range groups {
		pos[i] = anchor(g)
		for _, p := range g.Packages {
			ownerIdx[p] = i
		}
	}
	// 包 -> 导入它的包。拆完靠它找出哪些模块导入了「剩下的包」和「拆出去的包」
	rev := make(map[string][]string)
	for from, list := range deps {
		for _, to := range list {
			rev[to] = append(rev[to], from)
		}
	}
	// p 是否依赖了第 j 个模块
	toGroup := func(p string, j int) bool {
		for _, q := range deps[p] {
			if k, ok := ownerIdx[q]; ok && k == j {
				return true
			}
		}
		return false
	}
	unfixable := make(map[[2]int]bool)
	seen := make(map[[2]int]bool)
	// 这一轮从哪个模块开始找。每拆一次，排在前面（更早被扫到）的模块里，只有导入了「剩下的包」或「拆出去的包」的
	// 才可能冒出新的可拆的边（其余模块的锚点都没变，原来不是可拆的边现在也不是），所以下一轮从它们里排在最前面的那个开始。
	// 和每轮从头找的结果一模一样，只是不用每轮把扫过又跳过的边再扫一遍
	start := 0
	for iter := 0; iter < maxIter; iter++ {
		clear(seen)
		var done bool
	search:
		for i := start; i < len(groups); i++ {
			g := groups[i]
			// 自定义分组是人定的，不拆；循环模块永远不拆；孤岛包组没有依赖，轮不到它
			if g.Manual || g.Island || g.Cycle {
				continue
			}
			gp := pos[i]
			for _, p := range g.Packages {
				for _, q := range deps[p] {
					j, ok := ownerIdx[q]
					// 先比层号再查表：往下指的占大多数，是正常的上下游，不值得为它查表。
					// g 排在第 j 个模块的上面才是上下游，同层的、比它低的都要拆
					if !ok || j == i || gp > pos[j] {
						continue
					}
					// 旧排法下，导入入口模块的边不算往上指、也不算同层引用，不拆（见 intoEntryIsFine）
					if intoEntryIsFine(entryGrp[j], pin) {
						continue
					}
					key := [2]int{i, j}
					if seen[key] || unfixable[key] {
						continue
					}
					seen[key] = true
					// 按单元分：单元里只要有一个包依赖第 j 个模块，整个单元都走，单元不能被拆到两个模块里
					keep, moved := splitUnits(g.Packages, unitOf, func(x string) bool { return toGroup(x, j) })
					// 全都依赖就没有「剩下的」可留；新组排不到它的上面（同层也不行），拆了还是违规
					if len(moved) == 0 || len(keep) == 0 || anchorOf(moved, layer) <= pos[j] {
						unfixable[key] = true
						continue
					}
					groups = splitOff(groups, i, keep, moved, byPath, layer)
					done = true
					// 新片接在最后，被挪走的包改归它；原模块还在原来的位置，只是锚点可能升高了
					piece := len(groups) - 1
					pos = append(pos, groups[piece].Min)
					pos[i] = groups[i].Min
					entryGrp = append(entryGrp, hasEntry(groups[piece].Packages))
					entryGrp[i] = hasEntry(groups[i].Packages)
					for _, x := range groups[piece].Packages {
						ownerIdx[x] = piece
					}
					start = i
					for _, list := range [][]string{groups[i].Packages, groups[piece].Packages} {
						for _, x := range list {
							for _, u := range rev[x] {
								k, ok := ownerIdx[u]
								if !ok || groups[k].Manual || groups[k].Island || groups[k].Cycle {
									continue
								}
								if k < start {
									start = k
								}
							}
						}
					}
					break search
				}
			}
		}
		if !done {
			return groups
		}
	}
	return groups
}

// anchorOf 算一组包要是单独成模块会排在哪一层，口径和 anchor 一致。
func anchorOf(pkgs []string, layer map[string]int) int {
	min, _ := layerRange(pkgs, layer)
	return min
}

// piecePath 是一个被单独拆出来的包在图上的路径：就是它自己的路径（去掉主模块前缀，由插件给的分组路径拼成）。
//
// 以前是「父模块的路径 / 包名」，中间的目录被丢掉：internal/app/turnadapter/tool 会被叫成 internal/app/tool，
// 和目录上的单包组「用包自己的路径」不是一个写法，看图的人也找不到它在仓库的哪里。
// 插件没给分组路径的（理论上只有外部包，不会被拆出来）退回到老的写法。
func piecePath(n schema.Node, root string) string {
	if len(n.Group) > 0 {
		return strings.Join(n.Group, "/")
	}
	return root + "/" + lastSegment(n.Pkg)
}

// extractImporters 把 src 组里「依赖 target 组」的包拆成一个新组。
func extractImporters(groups []Group, src, target string, deps map[string][]string, layer map[string]int, byPath map[string]schema.Node, unitOf map[string]int) []Group {
	// 自定义分组是人定的，自动拆分不动它；循环模块永远不拆；孤岛包组没有依赖，没什么可拆。
	// 对面的组照拆：依赖它的那些包层号比兄弟高，留在一起会把整组拉高
	srcIdx := -1
	for i := range groups {
		if groups[i].Path == src {
			if groups[i].Manual || groups[i].Island || groups[i].Cycle {
				return groups
			}
			srcIdx = i
			break
		}
	}
	tgt := map[string]bool{}
	for _, g := range groups {
		if g.Path == target {
			for _, p := range g.Packages {
				tgt[p] = true
			}
		}
	}
	if srcIdx < 0 || len(tgt) == 0 {
		return groups
	}
	// 只有一个包的模块没什么可拆的
	if len(groups[srcIdx].Packages) < 2 {
		return groups
	}

	// 单元里只要有一个包依赖对方，整个单元都走
	keep, move := splitUnits(groups[srcIdx].Packages, unitOf, func(p string) bool {
		for _, q := range deps[p] {
			if tgt[q] {
				return true
			}
		}
		return false
	})
	// 全都依赖就不拆，拆了等于没拆
	if len(move) == 0 || len(keep) == 0 {
		return groups
	}
	return splitOff(groups, srcIdx, keep, move, byPath, layer)
}

// splitUnits 把一个模块里的包分成留下和拆走两堆，按单元算：单元里只要有一个包命中，整个单元都走。
// 单元不能被拆到两个模块里。自定义分组先抠走了一部分的话，留在模块里的那部分自成一体，一起走。
func splitUnits(pkgs []string, unitOf map[string]int, hit func(string) bool) (keep, move []string) {
	gone := make(map[int]bool)
	for _, p := range pkgs {
		if u := unitOf[p]; !gone[u] && hit(p) {
			gone[u] = true
		}
	}
	for _, p := range pkgs {
		if gone[unitOf[p]] {
			move = append(move, p)
		} else {
			keep = append(keep, p)
		}
	}
	return keep, move
}

// splitOff 把第 src 个模块拆成两半：keep 留在原来的位置，move 成一个新片接在最后。
// 调用方保证两边都不是空的、原模块不是自定义分组。
//
// 原模块留在原来的位置、也不另建一份切片：每拆一次都把全部模块拷一遍的话，拆得多的仓库光这一步就占去大半时间。
//
// 新组名拍平：不管拆了几轮，都挂在最初的目录下面，编号接着往下排。
// 不拍平会出现 app#1#1#1 这种名字，看不出层级也读不出来。
func splitOff(groups []Group, src int, keep, move []string, byPath map[string]schema.Node, layer map[string]int) []Group {
	root := groups[src].Path
	if i := strings.IndexByte(root, '#'); i >= 0 {
		root = root[:i]
	}
	n := 1
	prefix := root + "#"
	for i := range groups {
		if !strings.HasPrefix(groups[i].Path, prefix) {
			continue
		}
		if k, err := strconv.Atoi(groups[i].Path[len(prefix):]); err == nil && k >= n {
			n = k + 1
		}
	}
	display := prefix + strconv.Itoa(n)
	if len(move) == 1 {
		// 只有一个包就直接叫包自己的路径，比「#3」好认
		display = piecePath(byPath[move[0]], root)
	}

	groups[src].Packages = keep
	groups[src].Min, groups[src].Max = layerRange(keep, layer)
	groups[src].Median = medianOf(keep, layer)
	sort.Strings(move)
	minL, maxL := layerRange(move, layer)
	return append(groups, Group{
		Path:      prefix + strconv.Itoa(n),
		Name:      display,
		Display:   display,
		Packages:  move,
		Min:       minL,
		Max:       maxL,
		Median:    medianOf(move, layer),
		Synthetic: true,
	})
}

// renumberSynthetic 按层号给拆出来的组重新编号。
//
// 拆分是按发现顺序编号的，会出现「#1 在第 4 层、#2 在第 1 层」这种乱序。
// 按包的层号重排之后，同一个目录下 #1 永远在 #2 下面（离入口远的前），名字和深浅一致。
func renumberSynthetic(groups []Group, byPath map[string]schema.Node) []Group {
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
		byRoot[root] = append(byRoot[root], item{idx: i, layer: anchor(g)})
	}

	// 先给哪个目录下的片编号也是定的：按目录路径排。
	// 同层的片还是按拆出的先后编号（在切片里的位置）：先后现在也是定的——互引的先拆、路径小的那对先拆，
	// 然后才是往上指的——所以不用再换别的依据
	roots := make([]string, 0, len(byRoot))
	for root := range byRoot {
		roots = append(roots, root)
	}
	sort.Strings(roots)
	// 哪些路径已经被占了：路径 -> 现在有几个模块叫这个名字。名字一改就跟着增减，
	// 和每处理一个目录就把全部模块的路径重新数一遍的结果一样，只是不用数一百多遍（拆得多的仓库有一百多个目录）
	used := make(map[string]int, len(groups))
	for _, g := range groups {
		used[g.Path]++
	}
	rename := func(g *Group, path string) {
		if used[g.Path]--; used[g.Path] <= 0 {
			delete(used, g.Path)
		}
		used[path]++
		g.Path = path
	}
	for _, root := range roots {
		items := byRoot[root]
		sort.Slice(items, func(a, b int) bool {
			if items[a].layer != items[b].layer {
				return items[a].layer < items[b].layer
			}
			return items[a].idx < items[b].idx
		})
		// 只有拆成多包的组才占编号，单包用包名，不然会出现 #1 #3 #5 这种空档
		// 先给多包的片编号，再处理单包的：单包的要用包自己的路径，得先知道哪些路径已经被占了
		n := 0
		type single struct {
			idx  int
			path string
		}
		var singles []single
		for _, it := range items {
			g := &groups[it.idx]
			if len(g.Packages) == 1 {
				singles = append(singles, single{it.idx, piecePath(byPath[g.Packages[0]], root)})
				continue
			}
			n++
			rename(g, root+"#"+strconv.Itoa(n))
			g.Display = g.Path
			g.Name = g.Display
		}
		// 单包的片叫包自己的路径。这个路径可能已经被别的模块用了：internal/app 目录自己那个包的路径
		// 就是 internal/app，和装着它那些子目录包的模块同名。两个模块同一个路径，依赖归谁就乱了。
		// 撞了就退回「父模块的路径 / 包名」（internal/app/app），再撞就在后面加一撇，保证唯一
		if len(singles) == 0 {
			continue
		}
		for _, sg := range singles {
			g := &groups[sg.idx]
			path := sg.path
			if used[path] > 0 {
				path = root + "/" + lastSegment(g.Packages[0])
			}
			for used[path] > 0 {
				path += "'"
			}
			rename(g, path)
			g.Display = path
			g.Name = lastSegment(g.Packages[0])
		}
	}
	return groups
}

func layerRange(pkgs []string, layer map[string]int) (int, int) {
	if len(pkgs) == 0 {
		return 0, 0
	}
	min, max := 1<<30, -(1 << 30)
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

// anchor 是一个模块「离入口最远的那个包」的层号：取它的包被用到的最深处（层号最小）。
//
// 模块里的包散在很多层是常态（一个公共模块会被各个深度的代码用到），模块在图上却只有一个框。
// 拆分拿它当位置：拆出来的片必须排在对方的上面；一对一合并也拿它把关：并出来的模块必须仍在每一个下游的上面。
// 模块的框现在排在哪一行由模块图定（见 rankRows），不再直接用它；拆出来的片还按它排编号。
// （最早框就放在这一层：实测放在最深处往上指的线有 2 条，放中位层 11 条，放最靠近入口的那层 35 条。）
func anchor(g Group) int {
	return g.Min
}

// cyclesOf 从强连通分量里挑出环：不止一个包的分量。初始化成空切片，nil 会被序列化成 null，前端取 length 会炸。
func cyclesOf(units [][]string) [][]string {
	out := [][]string{}
	for _, u := range units {
		if len(u) > 1 {
			out = append(out, u)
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

// moduleGraph 是模块之间的图：只在占行的模块之间（从根走得到、不是孤岛包），只看运行时的导入。
// carveComponents 拿掉的那个方向不在这里——那是标成违规的边，不参与排行。
// down[a] 是 a 导入的模块，up[b] 是导入 b 的模块，都是模块在 groups 里的下标，排好序、不重复、不含自己；并掉一个模块以后它的下标作废（layered 记成假）。
// 结果和包在模块里、边在图里的先后无关。
type moduleGraph struct {
	layered []bool         // 这个模块占不占行（并掉的、孤岛包组、走不到的都是假）
	down    [][]int        // 下游：它导入的模块，按下标排好、不重复、不含自己
	up      [][]int        // 上游：导入它的模块，同上
	entry   []bool         // 含入口包的模块（旧排法下固定在第 0 行）
	owner   map[string]int // 包 -> 所在模块
}

func moduleGraphOf(groups []Group, layerDeps map[string][]string) moduleGraph {
	m := moduleGraph{
		layered: make([]bool, len(groups)),
		down:    make([][]int, len(groups)),
		up:      make([][]int, len(groups)),
		owner:   make(map[string]int),
	}
	for i := range groups {
		m.layered[i] = !groups[i].Island && !groups[i].Unreachable
		for _, p := range groups[i].Packages {
			m.owner[p] = i
		}
	}
	for i := range groups {
		if !m.layered[i] {
			continue
		}
		for _, p := range groups[i].Packages {
			for _, q := range layerDeps[p] {
				j, ok := m.owner[q]
				if !ok || j == i || !m.layered[j] {
					continue
				}
				m.down[i] = append(m.down[i], j)
			}
		}
	}
	// 去重、排序；上游从下游倒出来就是排好序的（i 从小到大）
	for i := range m.down {
		if len(m.down[i]) == 0 {
			continue
		}
		sort.Ints(m.down[i])
		m.down[i] = slices.Compact(m.down[i])
		for _, j := range m.down[i] {
			m.up[j] = append(m.up[j], i)
		}
	}
	return m
}

// insertInt 把 x 插进排好序、不重复的列表；已经有了就不动。
func insertInt(s []int, x int) []int {
	i, ok := slices.BinarySearch(s, x)
	if ok {
		return s
	}
	return slices.Insert(s, i, x)
}

// removeInt 从排好序的列表里拿掉 x；没有就不动。
func removeInt(s []int, x int) []int {
	i, ok := slices.BinarySearch(s, x)
	if !ok {
		return s
	}
	return slices.Delete(s, i, i+1)
}

// forcedBetween 报告两个模块之间有没有环按家拆开时拿掉的那个方向的边（见 carveComponents 的 dropped）。
// 这种一对其实互相都有边：并成一个模块的话，那条标成违规的边就被并到模块内部、从图上消失了，所以不并。
func forcedBetween(groups []Group, owner map[string]int, dropped map[string][]string, a, b int) bool {
	for _, ab := range [][2]int{{a, b}, {b, a}} {
		for _, p := range groups[ab[0]].Packages {
			for _, q := range dropped[p] {
				if owner[q] == ab[1] {
					return true
				}
			}
		}
	}
	return false
}

// mergePairs 把一对一的两个模块合成一个，排在所有拆分之后、聚合边之前。
//
// A 只导入 B（下游只有 B），B 只被 A 导入（上游只有 A），两个模块在图上就是一条线上前后相接的两节：
// A 的位置由 B 决定，B 的位置由 A 决定，谁也离不开谁，合成一个模块以后图上少一个框、少一条线。
// 一对一对地并，并完重找，直到没有为止：合并以后可能冒出新的一对一（A 并进 B 以后，A 原来的上游和并出来的模块又成了一对一）。
// 先并哪一对也是定的：按两个模块的路径排。不能一轮全并：前一对并完会改变后一对「下游的最深处」在哪。
//
// 下游、上游只看参与排行的边。环按家拆开时拿掉的那个方向不算上下游，但两个模块之间只要有这种边就不并（见 forcedBetween）。
// 自定义分组是人定的，既不并别人、也不被并；孤岛包组和从入口走不到的模块不占行，不参与。
// 循环模块照常参与，并出来的模块里只要有一边带 cycle，就还是循环模块。
// 名字用包多的那一方，一样多用 B（被导入的那一方）的。被并掉的那一方如果原来是拆出来的片，编号空出来就空着。
//
// 合并不能破坏拆分的规矩：并出来的模块不再拆，它的最深处（见 anchor）必须在它每一个下游的最深处之上；
// 不成立的那一对不合并，留成拆不掉的边。
//
// 返回并完的模块（并掉的位置留一个空模块，后面排完行再压掉，这样模块图里的下标不用换）和最后的模块图。
func mergePairs(groups []Group, layerDeps map[string][]string, dropped map[string][]string, layer map[string]int) ([]Group, moduleGraph) {
	// 模块图只建一次，每并一次就地改：候选要找很多轮，每轮从头聚合一遍包级的依赖太慢
	m := moduleGraphOf(groups, layerDeps)
	type pair struct{ a, b int }
	for {
		var cands []pair
		for a := range groups {
			if !m.layered[a] || groups[a].Manual || len(m.down[a]) != 1 {
				continue
			}
			b := m.down[a][0]
			if groups[b].Manual || len(m.up[b]) != 1 || forcedBetween(groups, m.owner, dropped, a, b) {
				continue
			}
			cands = append(cands, pair{a, b})
		}
		slices.SortFunc(cands, func(x, y pair) int {
			if c := strings.Compare(groups[x.a].Path, groups[y.a].Path); c != 0 {
				return c
			}
			return strings.Compare(groups[x.b].Path, groups[y.b].Path)
		})
		merged := false
		for _, c := range cands {
			// 并出来的模块的最深处是两边里深的那个；它下面还有下游的话，必须仍然在那些下游的上面
			deep := min(groups[c.a].Min, groups[c.b].Min)
			ok := true
			for _, s := range [][]int{m.down[c.a], m.down[c.b]} {
				for _, d := range s {
					if d != c.a && d != c.b && deep <= groups[d].Min {
						ok = false
					}
				}
			}
			if !ok {
				continue
			}
			// 名字用包多的那一方，一样多用 B（被导入的那一方）的
			keep, drop := c.b, c.a
			if len(groups[c.a].Packages) > len(groups[c.b].Packages) {
				keep, drop = c.a, c.b
			}
			g := &groups[keep]
			pkgs := append(slices.Clone(g.Packages), groups[drop].Packages...)
			sort.Strings(pkgs)
			g.Packages = pkgs
			g.Min, g.Max = layerRange(pkgs, layer)
			g.Median = medianOf(pkgs, layer)
			g.Cycle = g.Cycle || groups[drop].Cycle
			// 图上把 drop 摘掉：它的下游、上游改挂到 keep 上；并到一起的两个模块之间那条边成了模块内部的，去掉
			outs, ins := slices.Clone(m.down[drop]), slices.Clone(m.up[drop])
			for _, x := range outs {
				m.up[x] = removeInt(m.up[x], drop)
				if x != keep {
					m.up[x] = insertInt(m.up[x], keep)
					m.down[keep] = insertInt(m.down[keep], x)
				}
			}
			for _, x := range ins {
				m.down[x] = removeInt(m.down[x], drop)
				if x != keep {
					m.down[x] = insertInt(m.down[x], keep)
					m.up[keep] = insertInt(m.up[keep], x)
				}
			}
			groups[drop] = Group{}
			m.layered[drop] = false
			m.down[drop], m.up[drop] = nil, nil
			merged = true
			break
		}
		if !merged {
			return groups, m
		}
	}
}

// rankRows 给占行的模块排行，写回 Group 的 Band；返回一共几行，以及模块图上的环。
// m 是 mergePairs 留下的模块图，下标和 groups 对应（并掉的位置是空模块，不占行）。
//
// 行由模块图算，不是把包的层号压一压：没有上游的模块在第 0 行，其余是 1 加上「导入它的那些模块里最大的行号」。
// 这样有依赖的两个模块一定是上下游：箭头从上面的行指向下面的行，同层的、往上指的只剩两种。
//
// 模块图上要是有环——拆分以后还互相连成环的模块，比如互相导入的两个自定义分组——没有一种排法能让它们都往下指。
// 这里不悄悄给一个数：环里的模块同行，它们之间的边照判违规（见 modEdges 的 judge），环本身单独报出来
// （Architecture 的 ModuleCycles），每个环里的模块按路径排好，环之间也按路径排好。排在第几行是定的：
// 和单个模块一样，是 1 加上环外上游里最大的行号。
//
// 旧排法（pin）下含入口包的模块固定在第 0 行，被多少模块用到都不沉；导入它的边照旧不算违规（见 intoEntryIsFine）。
// 它先定下来，别的模块再照公式算（上游里有它时按第 0 行算），所以行号是连着的。
// 每一行都至少有一个模块：行号是 1 加上上游的行号，一路往下追到第 0 行为止。
// 只有一种模块不按这条排：它的包都没有层号，在模块图上又和谁都没连着（运行时的图上只有仅类型的导入），
// 放最后一行；模块图上有它的边就照模块图排。
func rankRows(groups []Group, m moduleGraph, entryPkg map[string]bool, pin bool) (rows int, cycles [][]string) {
	// 一对一合并以后才接上来的模块（从入口走不到的）不在模块图里，下标超出了它的范围
	layered := func(i int) bool { return i < len(m.layered) && m.layered[i] }
	m.entry = make([]bool, len(groups))
	for i := range groups {
		if !layered(i) {
			continue
		}
		for _, p := range groups[i].Packages {
			if entryPkg[p] {
				m.entry[i] = true
				break
			}
		}
	}
	paths := make([]string, len(groups))
	adj := make([][]int32, len(groups))
	for i := range groups {
		paths[i] = groups[i].Path
		if !layered(i) {
			continue
		}
		for _, j := range m.down[i] {
			adj[i] = append(adj[i], int32(j))
		}
	}
	// 互相离不开的模块是图上的一个环（强连通分量），整个分量一起排行：分量之间没有环，行号是 1 加上分量外上游里最大的行号
	comps := tarjan(paths, adj)
	idx := make(map[string]int, len(groups))
	for i, p := range paths {
		idx[p] = i
	}
	comp := make([]int, len(groups))
	for ci, c := range comps {
		for _, p := range c {
			comp[idx[p]] = ci
		}
	}
	// 旧排法下含入口包的模块固定在第 0 行：先把它定下来，别的模块再照公式算
	pinned := make([]bool, len(groups))
	if pin {
		for i := range groups {
			pinned[i] = layered(i) && m.entry[i]
		}
	}
	compRow := make([]int, len(comps))
	done := make([]bool, len(comps))
	var calc func(c int) int
	calc = func(c int) int {
		if done[c] {
			return compRow[c]
		}
		done[c] = true
		best, hasPinned, hasOther := -1, false, false
		for _, p := range comps[c] {
			i := idx[p]
			if pinned[i] {
				hasPinned = true
				continue
			}
			hasOther = true
			for _, u := range m.up[i] {
				switch {
				case pinned[u]:
					// 固定在第 0 行的入口就是别人的上游
					if best < 0 {
						best = 0
					}
				case comp[u] != c:
					// 同一个环里的其他模块同行，不算上游
					if v := calc(comp[u]); v > best {
						best = v
					}
				}
			}
		}
		// 环里既有入口又有别的模块：入口指向同伴的边要往下指，同伴至少得在第 1 行
		if hasPinned && hasOther && best < 0 {
			best = 0
		}
		compRow[c] = best + 1
		return compRow[c]
	}
	for ci, c := range comps {
		if len(c) > 1 {
			cycles = append(cycles, comps[ci])
		}
	}
	for i := range groups {
		switch {
		case !layered(i):
			// 孤岛包组和从入口走不到的模块不占行；排在一对一合并之后接上来的走不到的模块也不在模块图里
			groups[i].Band = -1
			continue
		case pinned[i]:
			groups[i].Band = 0
		default:
			groups[i].Band = calc(comp[i])
		}
		if groups[i].Band+1 > rows {
			rows = groups[i].Band + 1
		}
	}
	if rows == 0 {
		// 一个占行的模块都没有（全是孤岛包，或者图是空的）：只留一行
		rows = 1
	}
	for i := range groups {
		// 它不是入口，照旧放最后一行，不和入口并排在最上面
		if layered(i) && groups[i].Max < 0 && len(m.down[i]) == 0 && len(m.up[i]) == 0 {
			groups[i].Band = rows - 1
		}
	}
	return rows, cycles
}
