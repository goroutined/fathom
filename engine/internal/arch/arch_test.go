package arch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/goroutined/fathom/schema"
)

func pkg(id string, group ...string) schema.Node {
	return schema.Node{ID: "package:" + id, Kind: schema.KindPackage, Name: id, Pkg: id, Group: group}
}

// imp 是一条「from 依赖 to」的导入边，层号由此而来：没有内部依赖的包是第 0 层。
func imp(from, to string) schema.Edge {
	return schema.Edge{From: "package:" + from, To: "package:" + to, Kind: schema.EdgeImports, Count: 1}
}

func findGroup(a *Architecture, path string) *Group {
	for i := range a.Groups {
		if a.Groups[i].Path == path {
			return &a.Groups[i]
		}
	}
	return nil
}

// noMerge 是只算到拆分为止的 Build：关掉一对一合并（见 mergePairs）。
// 测拆分、认家、入口这些规矩的测试故意把图画成一条链，真跑到底时一对一合并会把链上的模块并成一个，拆出来的片就看不见了。
// 合并自己另有测试（TestOneToOne…），默认行为下走完整 Build 的测试也还有一批。
func noMerge(g *schema.Graph, splits []Split) *Architecture {
	return build(g, splits, Options{}, false)
}

// noMergePinned 同 noMerge，用旧排法（含入口的模块固定在第 0 行，见 Options 的 PinEntries）。
func noMergePinned(g *schema.Graph, splits []Split) *Architecture {
	return build(g, splits, Options{PinEntries: true}, false)
}

// assertRowsFollowModuleGraph 断言模块的行是按模块图排的（见 rankRows），拿结果自己核对一遍：
// 没有上游的模块在第 0 行，其余是 1 加上游里最大的行号；每一行都至少有一个模块。
// 模块之间的运行时的边都往下指，只剩两种例外，都标了违规：环按家拆开时拿掉的方向（往上指），和模块图上的环里同行的边。
// 旧排法下导入入口模块的边不算（见 intoEntryIsFine）。包都没有层号的模块不在这个图里，固定在最后一行。
func assertRowsFollowModuleGraph(t *testing.T, a *Architecture, pin bool) {
	t.Helper()
	assertRowsIn(t, a, pin, entryPkgsOf(a))
}

// entryPkgsOf 报告哪些包在含入口的单元里：声明的入口自己，加上和它在同一个环里的包（入口所在的单元整个算入口，
// 见 unitLayers 的 entryPkg）。环按家拆开时单元比环小，这里只会多算、不会少算，所以拿不准的模块不核对（见 assertRowsIn）。
func entryPkgsOf(a *Architecture) map[string]bool {
	entryPkg := map[string]bool{}
	for _, id := range append(append([]string(nil), a.Entries...), a.LibEntries...) {
		entryPkg[strings.TrimPrefix(id, "package:")] = true
	}
	for _, c := range a.Cycles {
		hit := false
		for _, p := range c {
			if entryPkg[p] {
				hit = true
			}
		}
		if hit {
			for _, p := range c {
				entryPkg[p] = true
			}
		}
	}
	return entryPkg
}

// hasEntryPkg 报告模块里有没有含入口单元里的包。
func hasEntryPkg(entryPkg map[string]bool, g *Group) bool {
	for _, p := range g.Packages {
		if entryPkg[p] {
			return true
		}
	}
	return false
}

// assertRowsIn 是 assertRowsFollowModuleGraph 本身，entryPkg 是「含入口单元里的包」，由调用方给准。
func assertRowsIn(t *testing.T, a *Architecture, pin bool, entryPkg map[string]bool) {
	t.Helper()
	band := map[string]int{}
	entry := map[string]bool{}
	owner := map[string]string{}
	for _, g := range a.Groups {
		band[g.Path] = g.Band
		for _, p := range g.Packages {
			owner[p] = g.Path
			if entryPkg[p] {
				entry[g.Path] = true
			}
		}
	}
	inCycle := map[string]bool{}
	for _, c := range a.ModuleCycles {
		for _, m := range c {
			inCycle[m] = true
		}
	}
	// 占行的模块之间的运行时的边，全部记一份：判断一个模块是不是「和谁都没连着」要用
	allUp := map[string]map[string]bool{}
	feeds := map[string]map[string]bool{}
	live := func(p string) bool { return band[p] >= 0 }
	for _, e := range a.Edges {
		if e.Count == 0 || !live(e.From) || !live(e.To) {
			continue
		}
		if allUp[e.To] == nil {
			allUp[e.To] = map[string]bool{}
		}
		allUp[e.To][e.From] = true
		if feeds[e.From] == nil {
			feeds[e.From] = map[string]bool{}
		}
		feeds[e.From][e.To] = true
	}
	// 包都没有层号、在模块图上又和谁都没连着的模块放最后一行（见 rankRows）
	stray := func(path string) bool {
		g := findGroup(a, path)
		return g != nil && g.Max < 0 && len(allUp[path]) == 0 && len(feeds[path]) == 0
	}
	// 上游：导入它的模块，按排行的口径。拿掉的方向（往上指的违规边）和旧排法下导入入口模块的边不算
	up := map[string]map[string]bool{}
	for _, e := range a.Edges {
		if e.Count == 0 || !live(e.From) || !live(e.To) || stray(e.From) || stray(e.To) {
			continue
		}
		switch {
		case pin && entry[e.To]:
			// 旧排法下导入入口模块的边不算上下游
			continue
		case band[e.From] > band[e.To]:
			if !e.Violation {
				t.Errorf("%s -> %s 往上指，只能是环按家拆开时拿掉的方向，该标成违规", e.From, e.To)
			}
			continue
		case band[e.From] == band[e.To]:
			if !e.Violation || !inCycle[e.From] || !inCycle[e.To] {
				t.Errorf("%s -> %s 同行，只有模块图上的环里的边才能这样，而且要标成违规：%+v", e.From, e.To, e)
			}
			continue
		case e.Violation:
			t.Errorf("%s -> %s 往下指，不该标成违规", e.From, e.To)
		}
		if up[e.To] == nil {
			up[e.To] = map[string]bool{}
		}
		up[e.To][e.From] = true
	}
	// 一个模块的行：环外的上游里最大的行号加 1；旧排法下固定在第 0 行的入口按 0 算
	rowOf := func(m string) int {
		best := -1
		for x := range up[m] {
			r := band[x]
			if pin && entry[x] {
				r = 0
			}
			if r > best {
				best = r
			}
		}
		return best + 1
	}
	// 有层号的模块一共占到第几行；放最后一行的那些不算
	rows := 1
	perRow := map[int]int{}
	for _, g := range a.Groups {
		if g.Band >= 0 && !stray(g.Path) {
			if g.Band+1 > rows {
				rows = g.Band + 1
			}
		}
	}
	for _, g := range a.Groups {
		if g.Band < 0 {
			if !g.Island && !g.Unreachable {
				t.Errorf("%s 不占行，却不是孤岛包组也不是走不到的", g.Path)
			}
			continue
		}
		perRow[g.Band]++
		want := rows - 1
		if !stray(g.Path) {
			want = rowOf(g.Path)
			if inCycle[g.Path] {
				cyc := a.ModuleCycles[slices.IndexFunc(a.ModuleCycles, func(c []string) bool { return slices.Contains(c, g.Path) })]
				hasEntry, hasOther := false, false
				for _, m := range cyc {
					if entry[m] {
						hasEntry = true
					} else {
						hasOther = true
					}
					// 旧排法下环里的入口固定在第 0 行，它的上游不算
					if pin && entry[m] {
						continue
					}
					if w := rowOf(m); w > want {
						want = w
					}
				}
				// 旧排法下环里既有入口又有别的模块：入口指向同伴，同伴至少在第 1 行
				if pin && hasEntry && hasOther && want < 1 {
					want = 1
				}
			}
			if pin && entry[g.Path] {
				want = 0
			}
		}
		if g.Band != want {
			t.Errorf("%s 应该在第 %d 行（上游 %v），实际第 %d 行", g.Path, want, up[g.Path], g.Band)
		}
	}
	if len(a.Bands) != rows {
		t.Errorf("应该一共 %d 行，实际 %d 条带", rows, len(a.Bands))
	}
	for i, b := range a.Bands {
		if b.Index != i {
			t.Errorf("第 %d 条带的 Index 应该是 %d，实际 %+v", i, i, b)
		}
		if perRow[i] == 0 && len(a.Bands) > 1 {
			t.Errorf("第 %d 行没有模块，行号该连着编", i)
		}
	}
}

// 只有一个包的组用包自己的路径当键和名字：groupKeyOf 只取前两段，
// 不这样的话 plugins/internal/treelang 在图上显示成「internal」，包名反而看不见。
func TestSingletonGroupNamedByPackage(t *testing.T) {
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/plugins/internal/treelang", "plugins", "internal", "treelang"),
		pkg("m/engine/cmd/fathomctl", "engine", "cmd", "fathomctl"),
		// 孤岛包会被拿出去单独成组，给两个包各接一条依赖，它们才留在各自的目录组里
		pkg("m/base", "base"),
	}, Edges: []schema.Edge{
		imp("m/plugins/internal/treelang", "m/base"), imp("m/engine/cmd/fathomctl", "m/base"),
	}}, 1, nil)
	g := findGroup(a, "plugins/internal/treelang")
	if g == nil {
		t.Fatalf("没有按包路径建组，现有的组：%v", paths(a))
	}
	if g.Name != "treelang" || g.Display != "plugins/internal/treelang" {
		t.Fatalf("名字不对：%q / %q", g.Name, g.Display)
	}
	if findGroup(a, "plugins/internal") != nil {
		t.Fatalf("不该再有按前两段截出来的组 plugins/internal")
	}
}

// 前两段下面有几个包时还是按前两段分组，不受影响。
func TestMultiPackageGroupKeepsPrefixKey(t *testing.T) {
	// base 只被 plugins/internal 导入，plugins/internal 也只导入 base：真跑到底会被一对一合并（见 mergePairs），这里只看分组键
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkg("m/plugins/internal/treelang", "plugins", "internal", "treelang"),
		pkg("m/plugins/internal/other", "plugins", "internal", "other"),
		pkg("m/base", "base"),
	}, Edges: []schema.Edge{
		imp("m/plugins/internal/treelang", "m/base"), imp("m/plugins/internal/other", "m/base"),
	}}, nil)
	g := findGroup(a, "plugins/internal")
	if g == nil || len(g.Packages) != 2 {
		t.Fatalf("两个包应该还在 plugins/internal 里，现有的组：%v", paths(a))
	}
}

// 自定义分组先抠出来，再轮到自动拆分。
//
// 图：tool/x 里的 t1 依赖 base 里的 b1，b1 又依赖 tool/x 里的 t2，两个目录模块互相依赖。
// 不抠的话，自动拆分会把 t1 单独拆出去（tool/x/t1）。
// 把 t2 钉成自定义分组以后，剩下的 t1 → b1 → t2 一路往下，没有互引也没有往上指的，什么都不用拆。
// 自动拆分不会动自定义分组。
// t1 -> b1 -> t2 是一条链，真跑到底会被一对一合并成一个模块（见 mergePairs）；这里只看拆分的先后。
func TestCustomGroupIsCarvedBeforeAutoSplit(t *testing.T) {
	graph := func() *schema.Graph {
		return &schema.Graph{Nodes: []schema.Node{
			pkg("m/tool/x/t1", "tool", "x", "t1"), pkg("m/tool/x/t2", "tool", "x", "t2"),
			pkg("m/base/b1", "base", "b1"),
		}, Edges: []schema.Edge{
			imp("m/tool/x/t1", "m/base/b1"), imp("m/base/b1", "m/tool/x/t2"),
		}}
	}
	plain := noMerge(graph(), nil)
	if findGroup(plain, "tool/x/t1") == nil {
		t.Fatalf("不钉自定义分组时，t1 是造成互引的那个包，应该被拆出去，现有的组：%v", paths(plain))
	}

	a := noMerge(graph(), []Split{{Name: "核心", Packages: []string{"m/tool/x/t2"}}})
	c := findGroup(a, "#核心")
	if c == nil {
		t.Fatalf("应该有自定义分组 #核心，现有的组：%v", paths(a))
	}
	// t2 被 b1 依赖，b1 被 t1 依赖：t2 在最底下（层号 0）。自定义分组跨多少层都不拆
	if !c.Manual || c.Name != "核心" || len(c.Packages) != 1 || c.Min != 0 || c.Max != 0 || c.Band != 2 {
		t.Fatalf("#核心 应该是原样保留的 t2、在最底下，实际 %+v", *c)
	}
	got := paths(a)
	sort.Strings(got)
	// tool/x 只剩下 t1，沿用原来的目录名 tool/x（单包目录组改用自己路径的那一步发生在抠分组之前）
	if want := []string{"#核心", "base/b1", "tool/x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("钉了 t2 以后没有互引了，不该再拆。应该是 %v，实际 %v", want, got)
	}
}

// 和自定义分组互相依赖时：自定义分组不拆，对面照拆。
// 图：x/y 里的 x1 依赖「核心」的 m1，m1 又依赖 x/y 里的 x2。
func TestAutoSplitLeavesCustomGroupAloneButSplitsTheOtherSide(t *testing.T) {
	a := Build(&schema.Graph{
		Nodes: []schema.Node{
			pkg("m/ent/x/m1", "ent", "x", "m1"), pkg("m/ent/x/m2", "ent", "x", "m2"),
			pkg("m/x/y/x1", "x", "y", "x1"), pkg("m/x/y/x2", "x", "y", "x2"),
		},
		Edges: []schema.Edge{imp("m/x/y/x1", "m/ent/x/m1"), imp("m/ent/x/m1", "m/x/y/x2")},
	}, 1, []Split{{Name: "核心", Packages: []string{"m/ent/x/m1"}}})

	c := findGroup(a, "#核心")
	if c == nil || len(c.Packages) != 1 || c.Packages[0] != "m/ent/x/m1" {
		t.Fatalf("#核心 应该原样保留 m1，现有的组：%v", paths(a))
	}
	// x/y 里依赖「核心」的 x1 层号比 x2 高，要被抠出去，不然 x/y 和「核心」还是互引
	if g := findGroup(a, "x/y"); g == nil || len(g.Packages) != 1 || g.Packages[0] != "m/x/y/x2" {
		t.Fatalf("x/y 里应该只剩 x2，现有的组：%v", paths(a))
	}
}

// 列了但没生效的包记在状态里：仓库里没有的、写进两个分组的。
// 一个包都没生效的分组不进图，但状态里还有它。
// 分组按名字排序后依次套用：aa 归了排在前的 a-group，b-group 里它就不生效。
func TestCustomGroupRecordsMissingPackages(t *testing.T) {
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/tool/x/aa", "tool", "x", "aa"), pkg("m/tool/x/bb", "tool", "x", "bb"),
		pkg("m/base", "base"),
	}, Edges: []schema.Edge{
		imp("m/tool/x/aa", "m/base"), imp("m/tool/x/bb", "m/base"),
	}}, 1, []Split{
		{Name: "a-group", Packages: []string{"m/tool/x/aa", "m/tool/x/gone", "m/tool/x/aa"}},
		{Name: "b-group", Packages: []string{"m/tool/x/aa", "m/tool/x/nothing"}},
		{Name: "c-group", Packages: []string{"m/tool/x/vanished"}},
	})

	byName := map[string]SplitState{}
	for _, s := range a.Splits {
		byName[s.Name] = s
	}
	if s := byName["a-group"]; s.Path != "#a-group" || len(s.Packages) != 1 || s.Packages[0] != "m/tool/x/aa" || len(s.Missing) != 1 || s.Missing[0] != "m/tool/x/gone" {
		t.Fatalf("a-group 应该有 aa、少了 gone（重复写的 aa 只算一次），实际 %+v", s)
	}
	// aa 归了排在前的 a-group；b-group 里只剩一个不存在的包，整个分组不进图
	if s := byName["b-group"]; len(s.Packages) != 0 || len(s.Missing) != 2 {
		t.Fatalf("b-group 的包都没生效，实际 %+v", s)
	}
	if s := byName["c-group"]; len(s.Packages) != 0 || len(s.Missing) != 1 {
		t.Fatalf("c-group 列的包不存在，实际 %+v", s)
	}
	if findGroup(a, "#a-group") == nil || findGroup(a, "#b-group") != nil || findGroup(a, "#c-group") != nil {
		t.Fatalf("只有 a-group 应该进图，现有的组：%v", paths(a))
	}
	if g := findGroup(a, "tool/x"); g == nil || len(g.Packages) != 1 || g.Packages[0] != "m/tool/x/bb" {
		t.Fatalf("tool/x 里应该只剩 bb，现有的组：%v", paths(a))
	}
}

// 自定义分组的「来源」是它的包原来所在的模块：同目录里还有别的包，就是那些包所在的模块；
// 同目录的包全进了这个分组，就往上一层找；到根目录还没有，就没有来源。
func TestCustomGroupOrigins(t *testing.T) {
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/tool/x/aa", "tool", "x", "aa"), pkg("m/tool/x/bb", "tool", "x", "bb"),
		pkg("m/ent/x/m1", "ent", "x", "m1"), pkg("m/ent/x/m2", "ent", "x", "m2"),
		pkg("m/ent/y/n1", "ent", "y", "n1"),
		// 孤岛包会被拿出去单独成组，每个包都接一条依赖，它们才留在各自的目录组里
		pkg("m/base/b1", "base"), pkg("m/base/b2", "base"),
	}, Edges: []schema.Edge{
		imp("m/tool/x/aa", "m/base/b1"), imp("m/tool/x/bb", "m/base/b1"), imp("m/ent/y/n1", "m/base/b1"),
		imp("m/ent/x/m1", "m/base/b2"), imp("m/ent/x/m2", "m/base/b2"),
	}}, 1, []Split{
		{Name: "甲", Packages: []string{"m/tool/x/aa", "m/ent/x/m1"}},
		{Name: "乙", Packages: []string{"m/ent/y/n1"}},
	})
	byName := map[string]SplitState{}
	for _, s := range a.Splits {
		byName[s.Name] = s
	}
	// 甲 的两个包各自的同目录里都还有包：来源是 tool/x 和 ent/x
	if got := byName["甲"].Origins; !reflect.DeepEqual(got, []string{"ent/x", "tool/x"}) {
		t.Fatalf("甲 的来源应该是 ent/x、tool/x，实际 %v", got)
	}
	// 乙 把目录模块 ent/y 下唯一的包拿走了：那个目录在图上已经没有它，就不连来源
	if got := byName["乙"].Origins; len(got) != 0 {
		t.Fatalf("乙 不该有来源，实际 %v", got)
	}
	// 一个目录模块被自动拆成几片时，每个来源只连一根：连到剩下的包最多的那一片
	c := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/tool/x/aa", "tool", "x", "aa"), pkg("m/tool/x/bb", "tool", "x", "bb"), pkg("m/tool/x/cc", "tool", "x", "cc"),
		pkg("m/tool/x/dd", "tool", "x", "dd"), pkg("m/tool/x/ee", "tool", "x", "ee"),
		pkg("m/ent/x/m1", "ent", "x", "m1"), pkg("m/ent/x/m2", "ent", "x", "m2"),
	}, Edges: []schema.Edge{
		imp("m/tool/x/bb", "m/tool/x/aa"), imp("m/tool/x/dd", "m/tool/x/bb"), imp("m/tool/x/ee", "m/tool/x/dd"),
		imp("m/tool/x/ee", "m/ent/x/m1"), imp("m/ent/x/m1", "m/ent/x/m2"),
	}}, 1, []Split{{Name: "丁", Packages: []string{"m/tool/x/aa", "m/ent/x/m1"}}})
	// 抠走 aa、m1 之后，tool/x 剩下的包被互引和往上指的规则拆成了几片。
	// 来源 tool/x 只连一根：几片一样大时连到路径排在最前的那片；另一个来源是 ent/x
	if got := c.Splits[0].Origins; !reflect.DeepEqual(got, []string{"ent/x", "tool/x"}) {
		t.Fatalf("丁 的来源应该是 ent/x、tool/x，实际 %v；现有的组 %v", got, paths(c))
	}

	// 整个目录只有这一个包、还被拿走了：没有来源
	b := Build(&schema.Graph{Nodes: []schema.Node{pkg("m/tool/x/aa", "tool", "x", "aa")}}, 1,
		[]Split{{Name: "丙", Packages: []string{"m/tool/x/aa"}}})
	if len(b.Splits) != 1 || len(b.Splits[0].Origins) != 0 {
		t.Fatalf("丙 不该有来源，实际 %+v", b.Splits)
	}
}

// 层号从入口往下数：入口都在最上面，不管它往下依赖多深；
// 既没有上游也没有下游的包是孤岛包，单独成组、不占层。
func TestLayersCountFromEntries(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e1", "e1"), pkg("m/a", "a"), pkg("m/b", "b"), pkg("m/e2", "e2"), pkg("m/c", "c"), pkg("m/x", "x"),
	}, Edges: []schema.Edge{imp("m/e1", "m/a"), imp("m/a", "m/b"), imp("m/e2", "m/c")}}

	// e1 -> a -> b 是一条链，真跑到底会被一对一合并成一个模块（见 TestOneToOneModulesAreMerged）；这里只看行怎么数
	a := noMerge(g, nil)
	// e1 往下依赖两层、e2 只依赖一层，两个入口并列在最上面；a、c 在第二行；b 在第三行；一共三行
	for name, band := range map[string]int{"e1": 0, "e2": 0, "a": 1, "c": 1, "b": 2} {
		if got := findGroup(a, name).Band; got != band {
			t.Errorf("%s 应该在第 %d 层，实际第 %d 层", name, band, got)
		}
	}
	if len(a.Bands) != 3 {
		t.Errorf("孤立的 x 不该占一层，应该一共 3 层，实际 %d", len(a.Bands))
	}
	if x := findGroup(a, "x"); x != nil {
		t.Errorf("孤立的 x 不该再占着一个目录模块，现有的组：%v", paths(a))
	}
}

// 不按层拆：一个模块里的包散在好几层也还是一个框；框在哪一行由模块图定（见 rankRows），导入它的模块都在它上面。
// 组里如果有包依赖排在上面的模块，那个包会被单独拆出去（见下一条测试）。
func TestModuleStaysWholeAndSinksToDeepestUse(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"), pkg("m/mid", "mid"), pkg("m/n", "n"), pkg("m/o", "o"),
		pkg("m/tool/x/p", "tool", "x", "p"), pkg("m/tool/x/q", "tool", "x", "q"), pkg("m/tool/x/r", "tool", "x", "r"),
	}, Edges: []schema.Edge{
		imp("m/e", "m/tool/x/p"), imp("m/e", "m/mid"), imp("m/mid", "m/tool/x/q"), imp("m/mid", "m/n"),
		imp("m/tool/x/q", "m/n"), imp("m/n", "m/o"), imp("m/o", "m/tool/x/r"),
	}}

	entry := noMerge(g, nil)
	// 不按层拆：p 和 r 还在一个框里。按包的层号，框（r 被用得最深）排在 n 的下面，q 依赖 n 的箭头会是往上指的，
	// 所以 q 被单独拆了出去（见 splitUpward），落在 n 的同一层
	g2 := findGroup(entry, "tool/x")
	if g2 == nil || len(g2.Packages) != 2 || findGroup(entry, "tool/x/q") == nil {
		t.Fatalf("tool/x 应该剩 p、r 两个包，q 单独一组，现有的组：%v", paths(entry))
	}
	// 行由模块图算：e 在第 0 行，mid 第 1 行，q 第 2 行，n 第 3 行（mid 和 q 都导入它），o 第 4 行；
	// tool/x 被 e 和 o 导入，在第 5 行，在 o 的下面。一共 6 行
	if g2.Band != 5 || findGroup(entry, "e").Band != 0 || findGroup(entry, "o").Band != 4 || findGroup(entry, "tool/x/q").Band != 2 || findGroup(entry, "n").Band != 3 {
		t.Fatalf("tool/x 应该在第 5 行（在 o 的下面），q 在第 2 行、n 在第 3 行，入口在第 0 行，o 在第 4 行；实际 tool/x 第 %d 行、q 第 %d 行、n 第 %d 行、e 第 %d 行、o 第 %d 行",
			g2.Band, findGroup(entry, "tool/x/q").Band, findGroup(entry, "n").Band, findGroup(entry, "e").Band, findGroup(entry, "o").Band)
	}
	if len(entry.Bands) != 6 {
		t.Fatalf("应该一共 6 行，实际 %d", len(entry.Bands))
	}
	assertRowsFollowModuleGraph(t, entry, false)
	assertStrictlyLayered(t, entry)
	// 每个包自己的层号照旧给页面：层号越大越靠近入口，模块视图靠它排组内的上下
	for p, want := range map[string]int{"m/tool/x/r": 0, "m/tool/x/q": 3, "m/tool/x/p": 4, "m/e": 5} {
		if got := entry.PkgLayer[p]; got != want {
			t.Errorf("%s 的层号应该是 %d，实际 %d", p, want, got)
		}
	}
}

// 单向的反向依赖也要拆：模块 a 整体排在 b 的下面（a 里的 a1 被用得很深），a 里的 a2 却依赖 b。
// 互相依赖的那条规则管不到这种只有一边依赖的，所以单独有一步：把 a2 从 a 里拆出来，它被用的深度比 b 浅，落在 b 的上面。
func TestPackagesThatPointUpwardAreSplitOut(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"), pkg("m/m1", "m1"), pkg("m/m2", "m2"), pkg("m/m3", "m3"),
		pkg("m/a/x/a1", "a", "x", "a1"), pkg("m/a/x/a2", "a", "x", "a2"), pkg("m/b/b1", "b"),
	}, Edges: []schema.Edge{
		imp("m/e", "m/m1"), imp("m/m1", "m/m2"), imp("m/m2", "m/m3"), imp("m/m3", "m/a/x/a1"),
		imp("m/e", "m/a/x/a2"), imp("m/a/x/a2", "m/b/b1"),
	}}
	// e -> m1 -> m2 -> m3 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看拆分
	entry := noMerge(g, nil)
	// a1 被用得最深，a 这个框排在最底下；a2 依赖 b，拆出去以后落在 b 的上面
	if a := findGroup(entry, "a/x"); a == nil || len(a.Packages) != 1 || a.Packages[0] != "m/a/x/a1" || a.Band != 4 {
		t.Fatalf("a/x 应该只剩 a1、在第 4 层，实际 %+v", a)
	}
	if a2 := findGroup(entry, "a/x/a2"); a2 == nil || a2.Band != 1 {
		t.Fatalf("a2 应该被拆成 a/x/a2、在第 1 层，现有的组：%v", paths(entry))
	}
	if b := findGroup(entry, "b"); b.Band != 2 {
		t.Fatalf("b 应该在第 2 层，实际第 %d 层", b.Band)
	}
	assertStrictlyLayered(t, entry)
}

// 有依赖关系的两个模块必须是上下游，同层的也拆。
//
// 图：a0 和 b1 都只被第 1 层的包用到，所以 a/x 和 b/y 的锚点相同、并排；a/x 里的 a1 又导入了 b/y 里的 b1。
// b0 放在 b/y 里只是为了让它保持多包的目录名（单包目录组会改用包自己的路径）。
// 不拆的话两个模块并排，中间却连着线。拆开以后 a1 单独成片，落在 b/y 的上面。
func TestSameLevelDependencyIsSplit(t *testing.T) {
	graph := func() *schema.Graph {
		return &schema.Graph{Nodes: []schema.Node{
			pkg("m/e", "e"),
			pkg("m/a/x/a0", "a", "x", "a0"), pkg("m/a/x/a1", "a", "x", "a1"),
			pkg("m/b/y/b1", "b", "y", "b1"), pkg("m/b/y/b0", "b", "y", "b0"), pkg("m/c", "c"),
		}, Edges: []schema.Edge{
			imp("m/e", "m/a/x/a1"), imp("m/e", "m/b/y/b1"), imp("m/e", "m/c"),
			imp("m/c", "m/a/x/a0"), imp("m/a/x/a1", "m/b/y/b1"), imp("m/b/y/b0", "m/b/y/b1"),
		}}
	}
	a := noMerge(graph(), nil)
	// 拆之前 a/x 和 b/y 都在第 2 行；拆开以后 a1 在第 1 行，b/y 的上面
	if ax := findGroup(a, "a/x"); ax == nil || !reflect.DeepEqual(ax.Packages, []string{"m/a/x/a0"}) || ax.Band != 2 {
		t.Fatalf("a/x 里应该只剩 a0、在第 2 层，实际 %+v，现有的组：%v", ax, paths(a))
	}
	if b := findGroup(a, "b/y"); b == nil || b.Band != 2 {
		t.Fatalf("b/y 应该在第 2 层，实际 %+v", b)
	}
	if a1 := findGroup(a, "a/x/a1"); a1 == nil || a1.Band != 1 {
		t.Fatalf("a1 应该被拆成 a/x/a1、在第 1 层（b/y 的上面），现有的组：%v", paths(a))
	}
	assertStrictlyLayered(t, a)

	// 导入方是人定的自定义分组时拆不了，但行是由模块图算的（见 rankRows），拆不了的模块不用挪：
	// 导入它的 e 在第 0 行、c 在第 1 行，它自己在第 2 行，它导入的 b/y 在第 3 行，这条边往下指，不是违规
	manual := noMerge(graph(), []Split{{Name: "核心", Packages: []string{"m/a/x/a0", "m/a/x/a1"}}})
	core := findGroup(manual, "#核心")
	if core == nil || len(core.Packages) != 2 || core.Band != 2 || findGroup(manual, "b/y").Band != 3 {
		t.Fatalf("自定义分组应该原样保留、在第 2 行（c 的下面、b/y 的上面），实际 %+v，现有的组：%v", core, paths(manual))
	}
	var kept *Edge
	for i := range manual.Edges {
		if manual.Edges[i].From == "#核心" && manual.Edges[i].To == "b/y" {
			kept = &manual.Edges[i]
		}
	}
	if kept == nil || kept.Violation {
		t.Fatalf("自定义分组导入 b/y 的边应该留着、往下指、不违规，实际 %+v，所有的边：%v", kept, manual.Edges)
	}
	assertRowsFollowModuleGraph(t, manual, false)
}

// 孤岛包（既不导入别人、也没人导入它）全部并成一个组：不按目录分，不占层号，也不再把所在目录的模块拖到最底下；
// 自定义分组点名了的，以自定义分组为准。
//
// 图：
//   - scripts 自己是孤岛包，scripts/release 导入 app，两个原来并成模块 scripts
//   - internal/infra 里的 lsp 是孤岛包，同模块的 auth 导入 internal/shared/id；internal/shared 里的 device 也是孤岛包
//   - internal/lonely 整个目录只有它自己，tools 里剩下的 bb 也是孤岛包：这两个目录模块跟着消失
//   - 自定义分组「工具」点名了 lsp，「杂项」拿走了 tools/aa，tools 剩下的包全在孤岛包组里，不连来源
func TestIslandPackagesFormOneGroup(t *testing.T) {
	// 几条链真跑到底会被一对一合并（见 mergePairs），这里只看孤岛包怎么归
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkg("m/app", "app"),
		pkg("m/scripts", "scripts"), pkg("m/scripts/release", "scripts", "release"),
		pkg("m/internal/infra/lsp", "internal", "infra", "lsp"), pkg("m/internal/infra/auth", "internal", "infra", "auth"),
		pkg("m/internal/shared/device", "internal", "shared", "device"), pkg("m/internal/shared/id", "internal", "shared", "id"),
		pkg("m/internal/lonely", "internal", "lonely"),
		pkg("m/tools/aa", "tools", "aa"), pkg("m/tools/bb", "tools", "bb"),
	}, Edges: []schema.Edge{
		imp("m/scripts/release", "m/app"), imp("m/app", "m/internal/infra/auth"),
		imp("m/internal/infra/auth", "m/internal/shared/id"), imp("m/tools/aa", "m/app"),
	}}, []Split{
		{Name: "工具", Packages: []string{"m/internal/infra/lsp"}},
		{Name: "杂项", Packages: []string{"m/tools/aa"}},
	})

	island := findGroup(a, IslandPath)
	// 点名了的 lsp 归自定义分组，不进来
	want := []string{"m/internal/lonely", "m/internal/shared/device", "m/scripts", "m/tools/bb"}
	if island == nil || !island.Island || !reflect.DeepEqual(island.Packages, want) {
		t.Fatalf("孤岛包应该都在 %s 里：%v，现有的组：%v", IslandPath, want, paths(a))
	}
	if island.Name != "孤岛包" || island.Display != "孤岛包" || island.Manual {
		t.Fatalf("孤岛包组的名字不对：%+v", *island)
	}
	// 不占层号：层范围和带号都是 -1，不在任何一条层带里，排在所有模块的最后
	if island.Min != -1 || island.Max != -1 || island.Median != -1 || island.Band != -1 {
		t.Fatalf("孤岛包组不该占层号，实际 min=%d max=%d median=%d band=%d", island.Min, island.Max, island.Median, island.Band)
	}
	if last := a.Groups[len(a.Groups)-1]; !last.Island {
		t.Fatalf("孤岛包组应该排在最后一个，最后一个是 %s", last.Path)
	}
	// 行由模块图算（见 rankRows），孤岛包不占行：没有上游的 scripts 和「杂项」在第 0 行，app 第 1 行，
	// internal/infra 第 2 行，internal/shared 第 3 行；只装着孤岛包的自定义分组「工具」没有层号，放最后一行
	if len(a.Bands) != 4 || findGroup(a, "#工具").Band != 3 || findGroup(a, "scripts").Band != 0 {
		t.Fatalf("应该一共 4 行、「工具」在最后一行、scripts 在第 0 行，实际 %d 行，现有的组：%v", len(a.Bands), paths(a))
	}
	assertRowsFollowModuleGraph(t, a, false)
	// 没有任何边：孤岛包按定义既不导入别人也没人导入它
	if island.InDegree != 0 || island.OutDegree != 0 {
		t.Fatalf("孤岛包组不该有依赖，实际被依赖 %d、依赖 %d", island.InDegree, island.OutDegree)
	}
	for _, e := range a.Edges {
		if e.From == IslandPath || e.To == IslandPath {
			t.Fatalf("孤岛包组不该有边：%+v", e)
		}
	}
	// 包自己的层号还是 -1
	for _, p := range want {
		if a.PkgLayer[p] != -1 {
			t.Errorf("孤岛包 %s 的层号应该是 -1，实际 %d", p, a.PkgLayer[p])
		}
	}
	// 以自定义分组为准
	if g := findGroup(a, "#工具"); g == nil || !g.Manual || !reflect.DeepEqual(g.Packages, []string{"m/internal/infra/lsp"}) {
		t.Fatalf("lsp 应该在自定义分组 #工具 里，现有的组：%v", paths(a))
	}
	// 目录模块不再被孤岛包拖到最底下
	if g := findGroup(a, "internal/infra"); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/internal/infra/auth"}) || g.Min < 0 {
		t.Fatalf("internal/infra 应该只剩 auth、层号不再是 -1，实际 %+v", g)
	}
	if g := findGroup(a, "internal/shared"); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/internal/shared/id"}) || g.Min < 0 {
		t.Fatalf("internal/shared 应该只剩 id、层号不再是 -1，实际 %+v", g)
	}
	// 整个模块都是孤岛包的，模块跟着消失；被拿走一个的沿用目录名
	if findGroup(a, "internal/lonely") != nil || findGroup(a, "tools") != nil {
		t.Fatalf("只剩孤岛包的目录模块不该还在，现有的组：%v", paths(a))
	}
	if g := findGroup(a, "scripts"); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/scripts/release"}) {
		t.Fatalf("scripts 里应该只剩 release，现有的组：%v", paths(a))
	}
	// 自定义分组的来源不连到孤岛包组：工具 的来源是 internal/infra；杂项 的同目录包都在孤岛包组里，就没有来源
	byName := map[string]SplitState{}
	for _, s := range a.Splits {
		byName[s.Name] = s
	}
	if got := byName["工具"].Origins; !reflect.DeepEqual(got, []string{"internal/infra"}) {
		t.Fatalf("工具 的来源应该是 internal/infra，实际 %v", got)
	}
	if got := byName["杂项"].Origins; len(got) != 0 {
		t.Fatalf("杂项 的同目录包都在孤岛包组里，不该有来源，实际 %v", got)
	}
	assertStrictlyLayered(t, a)
}

// assertStrictlyLayered 断言模块之间的依赖都是上下游：每条边的箭头都从上面的层指向下面的层，同层的也不行。
func assertStrictlyLayered(t *testing.T, a *Architecture) {
	t.Helper()
	band := make(map[string]int, len(a.Groups))
	for _, g := range a.Groups {
		band[g.Path] = g.Band
	}
	for _, e := range a.Edges {
		if band[e.From] >= band[e.To] {
			t.Errorf("%s（第 %d 层）-> %s（第 %d 层）不是往下指的", e.From, band[e.From], e.To, band[e.To])
		}
		if e.Violation != (band[e.From] >= band[e.To]) {
			t.Errorf("%s -> %s 的违规标记是 %v，和层号对不上", e.From, e.To, e.Violation)
		}
	}
}

// 拆出来的单包组叫包自己的路径，不丢中间的目录：internal/app/turnadapter/tool 不能被叫成 internal/app/tool。
// 图：app 里的 turnadapter/tool 依赖 lib/dep，lib/dep 又依赖 app 里的另一个包，两个模块互引，tool 被单独拆出来。
func TestSplitSinglePackagePieceKeepsMiddleDirs(t *testing.T) {
	// 三条包依赖连成一条链，真跑到底会被一对一合并成一个模块（见 mergePairs）；这里只看拆出来的片叫什么
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkg("m/internal/app/aaa", "internal", "app", "aaa"),
		pkg("m/internal/app/turnadapter/tool", "internal", "app", "turnadapter", "tool"),
		pkg("m/internal/lib/dep", "internal", "lib", "dep"),
	}, Edges: []schema.Edge{
		imp("m/internal/app/turnadapter/tool", "m/internal/lib/dep"),
		imp("m/internal/lib/dep", "m/internal/app/aaa"),
	}}, nil)
	g := findGroup(a, "internal/app/turnadapter/tool")
	if g == nil || len(g.Packages) != 1 || g.Display != "internal/app/turnadapter/tool" || g.Name != "tool" {
		t.Fatalf("拆出来的单包组应该叫 internal/app/turnadapter/tool、短名 tool，现有的组：%v", paths(a))
	}
	if findGroup(a, "internal/app/tool") != nil {
		t.Fatalf("不该再有丢了中间目录的名字 internal/app/tool")
	}
}

// 单包的片用包自己的路径，但这个路径可能已经被父模块用了：internal/app 目录自己那个包就叫 internal/app。
// 撞了要退回「父模块的路径 / 包名」，两个模块不能是同一个路径，不然依赖归谁就乱了。
func TestSplitSinglePackagePieceDoesNotStealParentPath(t *testing.T) {
	// 同上，只算到拆分为止
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkg("m/internal/app", "internal", "app"),
		pkg("m/internal/app/turnadapter/tool", "internal", "app", "turnadapter", "tool"),
		pkg("m/internal/lib/dep", "internal", "lib", "dep"),
	}, Edges: []schema.Edge{
		imp("m/internal/app", "m/internal/lib/dep"),
		imp("m/internal/lib/dep", "m/internal/app/turnadapter/tool"),
	}}, nil)
	seen := make(map[string]bool)
	for _, g := range a.Groups {
		if seen[g.Path] {
			t.Fatalf("两个模块是同一个路径 %s：%v", g.Path, paths(a))
		}
		seen[g.Path] = true
	}
	// 目录自己的包被拆了出去，路径只能退回 internal/app/app；原来的模块还叫 internal/app
	if findGroup(a, "internal/app") == nil || findGroup(a, "internal/app/app") == nil {
		t.Fatalf("应该有 internal/app 和 internal/app/app 两个模块，现有的组：%v", paths(a))
	}
}

// 目录自己是一个包、子目录另成一组（scripts、scripts/release）时，子组并进父组。
// 并的先后不能跟着遍历顺序走：父组先被拷进结果、子组再并进来，release 就丢了。
func TestSingletonMergedIntoParentKeepsItsPackage(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/scripts", "scripts"), pkg("m/scripts/release", "scripts", "release"),
	}, Edges: []schema.Edge{imp("m/scripts/release", "m/scripts")}}
	for i := 0; i < 20; i++ {
		a := Build(g, 1, nil)
		if gr := findGroup(a, "scripts"); gr == nil || !reflect.DeepEqual(gr.Packages, []string{"m/scripts", "m/scripts/release"}) {
			t.Fatalf("scripts 和 scripts/release 应该都在模块 scripts 里，现有的组：%v", paths(a))
		}
	}
}

// 同一份图，算多少次、节点和边怎么排，结果都必须一模一样。
//
// 图里把「结果会取决于遍历顺序」的几种情况放在一起：
//   - tool/x 里有环（c1 → c2 → c3 → c1）：环当成一个单元，三个包同一个层号
//   - tool/x 和 app/y 互相依赖、p/q 和 r/s 互相依赖：先拆哪一对、先拆哪一边，拆出来的片不一样
//   - u0 同时依赖 app/y/a1 和 base/b1：先拆哪一条，u0 落在哪一片就不一样
//   - 拆出来的两片（#1、#2）在同一层：谁编 #1
//   - scripts 自己是一个包、scripts/release 另成一组：并进父组时谁先谁后
//   - 一对一合并：先并哪一对、并完以后谁又成了一对一（见 mergePairs）
func TestBuildDoesNotDependOnIterationOrder(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"),
		pkg("m/tool/x/c1", "tool", "x", "c1"), pkg("m/tool/x/c2", "tool", "x", "c2"), pkg("m/tool/x/c3", "tool", "x", "c3"),
		pkg("m/tool/x/deep", "tool", "x", "deep"),
		pkg("m/tool/x/u0", "tool", "x", "u0"), pkg("m/tool/x/u1", "tool", "x", "u1"), pkg("m/tool/x/u2", "tool", "x", "u2"),
		pkg("m/tool/x/u3", "tool", "x", "u3"), pkg("m/tool/x/u4", "tool", "x", "u4"),
		pkg("m/app/y/a1", "app", "y", "a1"), pkg("m/app/y/a2", "app", "y", "a2"),
		pkg("m/base/b1", "base"), pkg("m/base/b2", "base", "b2"),
		pkg("m/p/q/p1", "p", "q", "p1"), pkg("m/p/q/p2", "p", "q", "p2"), pkg("m/p/q/p3", "p", "q", "p3"),
		pkg("m/r/s/r1", "r", "s", "r1"), pkg("m/r/s/r2", "r", "s", "r2"), pkg("m/r/s/r3", "r", "s", "r3"),
		pkg("m/scripts", "scripts"), pkg("m/scripts/release", "scripts", "release"),
		pkg("m/alone", "alone"),
	}, Edges: []schema.Edge{
		imp("m/tool/x/c1", "m/tool/x/c2"), imp("m/tool/x/c2", "m/tool/x/c3"), imp("m/tool/x/c3", "m/tool/x/c1"),
		imp("m/e", "m/tool/x/u0"), imp("m/e", "m/tool/x/u1"), imp("m/e", "m/tool/x/u3"), imp("m/e", "m/p/q/p1"), imp("m/e", "m/r/s/r1"),
		imp("m/tool/x/u0", "m/app/y/a1"), imp("m/tool/x/u0", "m/base/b1"),
		imp("m/tool/x/u1", "m/app/y/a2"), imp("m/tool/x/u2", "m/app/y/a2"),
		imp("m/tool/x/u3", "m/base/b1"), imp("m/tool/x/u4", "m/base/b1"),
		imp("m/app/y/a1", "m/tool/x/deep"), imp("m/base/b1", "m/tool/x/deep"), imp("m/tool/x/deep", "m/base/b2"),
		imp("m/p/q/p1", "m/r/s/r1"), imp("m/r/s/r2", "m/p/q/p2"), imp("m/p/q/p3", "m/r/s/r3"), imp("m/r/s/r3", "m/p/q/p3"),
		// scripts 两个包接上依赖，不然都是孤岛包、被拿去孤岛包组，就测不到并组了；alone 故意不接，留给孤岛包组
		imp("m/scripts/release", "m/scripts"), imp("m/scripts", "m/base/b2"),
	}}

	want := Build(g, 5, nil)
	for i := 0; i < 30; i++ {
		assertSame(t, want, Build(g, 5, nil))
	}
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, want, Build(permuted(g, seed), 5, nil))
	}
	// 带上自定义分组再走一遍：自定义分组的来源、它和自动拆分的先后也在里面
	splits := []Split{{Name: "核心", Packages: []string{"m/app/y/a2", "m/base/b1", "m/p/q/p3"}}}
	wantSplit := Build(g, 5, splits)
	for i := 0; i < 30; i++ {
		assertSame(t, wantSplit, Build(g, 5, splits))
	}
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, wantSplit, Build(permuted(g, seed), 5, splits))
	}

	// 这张图确实踩到了上面几种情况，不然上面比的是空气
	total := 0
	for _, gr := range want.Groups {
		total += len(gr.Packages)
	}
	if total != len(g.Nodes) {
		t.Fatalf("有包没落在任何模块里：%d 个包，模块里一共 %d 个", len(g.Nodes), total)
	}
	if gr := findGroup(want, "scripts"); gr == nil || !reflect.DeepEqual(gr.Packages, []string{"m/scripts", "m/scripts/release"}) {
		t.Fatalf("scripts/release 应该并进 scripts，现有的组：%v", paths(want))
	}
	// 环当成一个整体：c1、c2、c3 是同一个单元，层号相同。这个单元和外面没有运行时的依赖，照「没有上游」排在最上面
	c1, c2, c3 := want.PkgLayer["m/tool/x/c1"], want.PkgLayer["m/tool/x/c2"], want.PkgLayer["m/tool/x/c3"]
	if c1 != c2 || c2 != c3 {
		t.Fatalf("环里的包是同一个单元，层号应该相同，实际 %d、%d、%d", c1, c2, c3)
	}
	// 环当成整体以后这张图只剩一对外部互引：app/y 和 tool/x。a1 被拆出去，tool/x 里依赖剩下 app/y 的 u1、u2 成了 tool/x#1；
	// a2 所在的单包模块 app/y/a2 只导入这一片、这一片也只导入它，一对一并了进来（见 mergePairs）
	if p1 := findGroup(want, "tool/x#1"); p1 == nil || !reflect.DeepEqual(p1.Packages, []string{"m/app/y/a2", "m/tool/x/u1", "m/tool/x/u2"}) {
		t.Fatalf("tool/x#1 应该是 u1、u2 和并进来的 a2，实际 %+v，现有的组：%v", p1, paths(want))
	}
	if findGroup(want, "app/y/a2") != nil {
		t.Fatalf("a2 并进 tool/x#1 以后不该再有 app/y/a2 这个模块，现有的组：%v", paths(want))
	}
	// 三家连成环（c1 → c2 → c3 → c1，互相不是一家人）、三家各一个包的照旧是循环模块，名字是最近公共目录 tool/x
	if g := findGroup(want, CyclePathPrefix+"tool/x"); g == nil || !g.Cycle || !reflect.DeepEqual(g.Packages, []string{"m/tool/x/c1", "m/tool/x/c2", "m/tool/x/c3"}) {
		t.Fatalf("(循环)tool/x 应该是带 cycle 的模块，实际 %+v，现有的组：%v", g, paths(want))
	}
	// p3 和 r3 是两家（p/q、r/s），互相都有边，但两家各只有一个包，拆开没有两块够大的：不拆，整个是一个循环模块
	if g := findGroup(want, CyclePathPrefix+"p/q/p3"); g == nil || !g.Cycle || !reflect.DeepEqual(g.Packages, []string{"m/p/q/p3", "m/r/s/r3"}) {
		t.Fatalf("两家各一个包的环不该拆，应该是一个循环模块，现有的组：%v", paths(want))
	}
	// 不拆就没有拿掉的边：这张图里不该有任何违规边
	for _, e := range want.Edges {
		if e.Violation {
			t.Fatalf("不该有违规边：%+v", e)
		}
	}
	assertRowsFollowModuleGraph(t, want, false)
	assertRowsFollowModuleGraph(t, wantSplit, false)
	// 同层的片按拆出的先后编号，另见 TestSameLevelPiecesAreNumberedBySplitOrder
	// 环之间也按路径排，不跟着「先走到哪个环」变
	if got := want.Cycles; !reflect.DeepEqual(got, [][]string{{"m/p/q/p3", "m/r/s/r3"}, {"m/tool/x/c1", "m/tool/x/c2", "m/tool/x/c3"}}) {
		t.Fatalf("环应该按路径排成 [p3 r3]、[c1 c2 c3] 两个，实际 %v", got)
	}
}

// permuted 把图的节点和边换个顺序：先后反过来，再按固定的种子洗牌。
// 引擎只认「有哪些包、有哪些依赖」，不认它们排在哪。
func permuted(g *schema.Graph, seed int64) *schema.Graph {
	out := &schema.Graph{
		Nodes:      append([]schema.Node(nil), g.Nodes...),
		Edges:      append([]schema.Edge(nil), g.Edges...),
		Entries:    append([]string(nil), g.Entries...),
		LibEntries: append([]string(nil), g.LibEntries...),
	}
	slices.Reverse(out.Nodes)
	slices.Reverse(out.Edges)
	r := rand.New(rand.NewSource(seed))
	r.Shuffle(len(out.Nodes), func(i, j int) { out.Nodes[i], out.Nodes[j] = out.Nodes[j], out.Nodes[i] })
	r.Shuffle(len(out.Edges), func(i, j int) { out.Edges[i], out.Edges[j] = out.Edges[j], out.Edges[i] })
	return out
}

// assertSame 断言两次推导的结果完全一样：结构逐字段比，序列化以后再逐字节比。
func assertSame(t *testing.T, want, got *Architecture) {
	t.Helper()
	wb, _ := json.Marshal(want)
	gb, _ := json.Marshal(got)
	if reflect.DeepEqual(want, got) && bytes.Equal(wb, gb) {
		return
	}
	// 报出第一个不一样的模块和层号不一样的包，好定位是哪一步跟着遍历顺序走了
	msg := ""
	for i := 0; i < len(want.Groups) && i < len(got.Groups); i++ {
		if !reflect.DeepEqual(want.Groups[i], got.Groups[i]) {
			msg = fmt.Sprintf("第 %d 个模块不一样： %+v / %+v\n", i, want.Groups[i], got.Groups[i])
			break
		}
	}
	for p, l := range want.PkgLayer {
		if got.PkgLayer[p] != l {
			msg += fmt.Sprintf("包 %s 的层号：第 %d 层 / 第 %d 层\n", p, l, got.PkgLayer[p])
			break
		}
	}
	t.Fatalf("同一份图算出了两个结果（序列化后 %d 字节 / %d 字节）。%s", len(wb), len(gb), msg)
}

// moduleOf 返回一个包所在的模块的路径。
func moduleOf(a *Architecture, pkg string) string {
	for _, g := range a.Groups {
		if slices.Contains(g.Packages, pkg) {
			return g.Path
		}
	}
	return ""
}

func paths(a *Architecture) []string {
	out := make([]string, 0, len(a.Groups))
	for _, g := range a.Groups {
		out = append(out, g.Path)
	}
	return out
}

// pkgAt 和 pkg 一样，只是带上包的目录（包节点的 Position 写的就是目录）。
// 认父子环、给环起名靠的是目录，不是分组：TS 的子包整个子包只有一个分组。
func pkgAt(id, dir string, group ...string) schema.Node {
	n := pkg(id, group...)
	n.Position.File = dir
	return n
}

// typeImp 是一条只为类型的导入：编译以后就不在了，运行时并不依赖对方。
func typeImp(from, to string) schema.Edge {
	e := imp(from, to)
	e.TypeOnly = true
	return e
}

// 父子环是同一个模块被目录切开了：并成一个单元，整个进最浅的那个包所在的模块，不单独成循环模块。
// 图：x 和 x/y/z 互相导入；x/y/z 的目录在 x 的下面，所以是一条父子链。top 导入 x，免得它们和图上别的部分没有关系。
// top 只导入 x、x 只被 top 导入，真跑到底会被一对一合并（见 mergePairs，那时是模块 x 把 top 并进来）；这里只看环怎么并。
func TestParentChildCycleMergesIntoOneModule(t *testing.T) {
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkgAt("m/top", "top", "top"),
		pkgAt("m/x", "x", "x"), pkgAt("m/x/y/z", "x/y/z", "x", "y", "z"),
	}, Edges: []schema.Edge{
		imp("m/top", "m/x"), imp("m/x", "m/x/y/z"), imp("m/x/y/z", "m/x"),
	}}, nil)

	if g := findGroup(a, "x"); g == nil || g.Cycle || !reflect.DeepEqual(g.Packages, []string{"m/x", "m/x/y/z"}) {
		t.Fatalf("x 和 x/y/z 应该并在模块 x 里，现有的组：%v", paths(a))
	}
	if findGroup(a, CyclePathPrefix+"x") != nil || findGroup(a, "x/y/z") != nil {
		t.Fatalf("父子环不该单独成模块，也不该还按目录分成两个，现有的组：%v", paths(a))
	}
	// 环本身还在：页面「循环依赖」那一栏照旧列出来
	if got := a.Cycles; !reflect.DeepEqual(got, [][]string{{"m/x", "m/x/y/z"}}) {
		t.Fatalf("循环依赖应该是 [x x/y/z]，实际 %v", got)
	}
	// 一个单元一个层号
	if a.PkgLayer["m/x"] != a.PkgLayer["m/x/y/z"] {
		t.Fatalf("同一个单元的包应该同层，实际 %d、%d", a.PkgLayer["m/x"], a.PkgLayer["m/x/y/z"])
	}
	assertStrictlyLayered(t, a)
}

// 三级的父子环也一样并成一个：x、x/y/z、x/y/z/w。
func TestParentChildCycleOfThreeMergesIntoOneModule(t *testing.T) {
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkgAt("m/top", "top", "top"),
		pkgAt("m/x", "x", "x"), pkgAt("m/x/y/z", "x/y/z", "x", "y", "z"), pkgAt("m/x/y/z/w", "x/y/z/w", "x", "y", "z", "w"),
	}, Edges: []schema.Edge{
		imp("m/top", "m/x"), imp("m/x", "m/x/y/z"), imp("m/x/y/z", "m/x/y/z/w"), imp("m/x/y/z/w", "m/x"),
	}}, nil)
	if g := findGroup(a, "x"); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/x", "m/x/y/z", "m/x/y/z/w"}) {
		t.Fatalf("x、x/y/z、x/y/z/w 应该都在模块 x 里，现有的组：%v", paths(a))
	}
}

// 三家连成环的照旧是一个带 cycle 的模块，永远不拆。
// 图：a/b/c → d/e/f → g/h/i → a/b/c，三个目录互相不是一家人，每个方向只有一条边，拿不掉。
// p/q 里的 z1 导入 a/b/c，p/q 整体和这个环同层，拆的是 p/q（z1 拆出去，落在环的上面）；循环模块自己不动。
func TestCrossDirectoryCycleBecomesCycleModule(t *testing.T) {
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkgAt("m/top", "top", "top"),
		pkgAt("m/a/b/c", "a/b/c", "a", "b", "c"), pkgAt("m/d/e/f", "d/e/f", "d", "e", "f"), pkgAt("m/g/h/i", "g/h/i", "g", "h", "i"),
		pkgAt("m/p/q/z1", "p/q/z1", "p", "q", "z1"), pkgAt("m/p/q/z2", "p/q/z2", "p", "q", "z2"),
	}, Edges: []schema.Edge{
		imp("m/a/b/c", "m/d/e/f"), imp("m/d/e/f", "m/g/h/i"), imp("m/g/h/i", "m/a/b/c"),
		imp("m/top", "m/a/b/c"), imp("m/p/q/z1", "m/a/b/c"), imp("m/top", "m/p/q/z2"),
	}}, 1, nil)

	c := findGroup(a, CyclePathPrefix+"a/b/c")
	if c == nil || !c.Cycle || !reflect.DeepEqual(c.Packages, []string{"m/a/b/c", "m/d/e/f", "m/g/h/i"}) {
		t.Fatalf("三家连成的环应该是一个带 cycle 的模块，现有的组：%v", paths(a))
	}
	if c.Name != "循环：c、f、i" || c.Display != c.Name {
		t.Fatalf("循环模块的名字应该是「循环：c、f、i」，实际 %q", c.Name)
	}
	if c.Band != 1 || c.Min != c.Max {
		t.Fatalf("循环模块应该占第 1 层，实际第 %d 层（min %d max %d）", c.Band, c.Min, c.Max)
	}
	// 同层的是 p/q：拆的是 p/q（z1 拆出去，落在环的上面），循环模块原样不动
	if g := findGroup(a, "p/q"); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/p/q/z2"}) || g.Band != 1 {
		t.Fatalf("p/q 里应该只剩 z2、和环同层，实际 %+v，现有的组：%v", g, paths(a))
	}
	if g := findGroup(a, "p/q/z1"); g == nil || g.Band != 0 {
		t.Fatalf("z1 应该被拆成 p/q/z1、在环的上面，现有的组：%v", paths(a))
	}
	// 环内部的边是同一个模块里的，不进 edges
	for _, e := range a.Edges {
		if e.To == "m/d/e/f" || e.To == "m/g/h/i" || e.To == "m/a/b/c" {
			if moduleOf(a, e.From) == c.Path {
				t.Fatalf("环内部的边不该出现在模块之间的边上：%+v", e)
			}
		}
	}
	for _, e := range a.Edges {
		if e.Violation {
			t.Errorf("三家连成环、每个方向只有一条边，拿不掉，也不该有违规边：%+v", e)
		}
	}
	assertStrictlyLayered(t, a)
}

// 一个目录带几个子目录（星形）也是一家：src、src/drivers、src/state 互相离不开，并成一个单元、一个模块，不是循环模块。
func TestStarShapedCycleIsOneUnit(t *testing.T) {
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkgAt("m/top", "top", "top"),
		pkgAt("m/x/src", "x/src", "x", "src"), pkgAt("m/x/src/drivers", "x/src/drivers", "x", "src", "drivers"), pkgAt("m/x/src/state", "x/src/state", "x", "src", "state"),
	}, Edges: []schema.Edge{
		imp("m/x/src", "m/x/src/drivers"), imp("m/x/src/drivers", "m/x/src/state"), imp("m/x/src/state", "m/x/src"), imp("m/top", "m/x/src"),
	}}, nil)
	if g := findGroup(a, "x/src"); g == nil || g.Cycle || !reflect.DeepEqual(g.Packages, []string{"m/x/src", "m/x/src/drivers", "m/x/src/state"}) {
		t.Fatalf("src 和它的两个子目录应该并成模块 x/src，现有的组：%v", paths(a))
	}
	for _, gr := range a.Groups {
		if gr.Cycle {
			t.Fatalf("星形是一家人，不该有循环模块：%+v", gr)
		}
	}
	if len(a.Cycles) != 1 {
		t.Fatalf("代码里的环还在，应该列出来，实际 %v", a.Cycles)
	}
	assertStrictlyLayered(t, a)
}

// family 造一个家给下面几个测试用：n 个包都在 dir 这个目录里，首尾相接成一个环（同一家里的边），分组路径就是 dir。
// 返回节点和环上的边；包路径是 m/<dir>/p<序号>。
func family(n int, dir string) (nodes []schema.Node, edges []schema.Edge) {
	at := func(i int) string { return fmt.Sprintf("m/%s/p%d", dir, i) }
	for i := 0; i < n; i++ {
		nodes = append(nodes, pkgAt(at(i), dir, dir))
	}
	for i := 0; i < n; i++ {
		edges = append(edges, imp(at(i), at((i+1)%n)))
	}
	return nodes, edges
}

// 一个分量里混了两家、两家互相都有边，两家都够大：只留条数多的那个方向，另一方向拿掉、标成违规、不参与分层。
// 图：a、b 两家各 5 个包；a/p0 -> b/p0、a/p1 -> b/p1 两条，b/p2 -> a/p2 一条。
func TestTwoFamiliesKeepTheHeavierDirection(t *testing.T) {
	an, ae := family(minCyclePiece, "a")
	bn, be := family(minCyclePiece, "b")
	a := Build(&schema.Graph{Nodes: append(an, bn...), Edges: append(append(ae, be...),
		imp("m/a/p0", "m/b/p0"), imp("m/a/p1", "m/b/p1"), imp("m/b/p2", "m/a/p2"),
	)}, 1, nil)
	if g := findGroup(a, "a"); g == nil || g.Cycle || len(g.Packages) != minCyclePiece {
		t.Fatalf("a 这一家应该是一个普通模块，现有的组：%v", paths(a))
	}
	if g := findGroup(a, "b"); g == nil || g.Cycle || len(g.Packages) != minCyclePiece {
		t.Fatalf("b 这一家应该是一个普通模块，现有的组：%v", paths(a))
	}
	var down, up *Edge
	for i := range a.Edges {
		switch a.Edges[i].From {
		case "a":
			down = &a.Edges[i]
		case "b":
			up = &a.Edges[i]
		}
	}
	if down == nil || down.To != "b" || down.Count != 2 || down.Violation {
		t.Fatalf("条数多的方向 a -> b 应该照常留着（2 条），实际 %+v", down)
	}
	if up == nil || up.To != "a" || up.Count != 1 || !up.Violation {
		t.Fatalf("条数少的方向 b -> a 应该留着并标成违规（1 条），实际 %+v", up)
	}
	// 拿掉的方向不参与分层：a 没有上游了，排在 b 上面
	if findGroup(a, "a").Band != 0 || findGroup(a, "b").Band != 1 {
		t.Fatalf("a 应该在第 0 层、b 在第 1 层，现有的组：%v", paths(a))
	}
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, Build(permuted(&schema.Graph{Nodes: append(an, bn...), Edges: append(append(ae, be...),
			imp("m/a/p0", "m/b/p0"), imp("m/a/p1", "m/b/p1"), imp("m/b/p2", "m/a/p2"),
		)}, seed), 1, nil))
	}
}

// 两个方向条数一样时，含根的那一家指出去：它指出的边留着，另一家指出的边标成违规。
// 图：a、b 两家各 5 个包；a/p0 -> b/p0 一条，b/p1 -> a/p1 一条；b/p0 是入口。
func TestEntryFamilyPointsOutWhenTied(t *testing.T) {
	an, ae := family(minCyclePiece, "a")
	bn, be := family(minCyclePiece, "b")
	g := &schema.Graph{Nodes: append(an, bn...), Edges: append(append(ae, be...),
		imp("m/a/p0", "m/b/p0"), imp("m/b/p1", "m/a/p1"),
	), Entries: []string{"package:m/b/p0"}}
	a := Build(g, 1, nil)
	var ab, ba *Edge
	for i := range a.Edges {
		if a.Edges[i].From == "a" {
			ab = &a.Edges[i]
		} else {
			ba = &a.Edges[i]
		}
	}
	if ab == nil || !ab.Violation {
		t.Fatalf("一样多时含入口的 b 指出去，a -> b 应该标成违规，实际 %+v", ab)
	}
	if ba == nil || ba.Violation {
		t.Fatalf("入口那一家指出的边 b -> a 应该留着、不违规，实际 %+v", ba)
	}
	// 保留的边照常参与分层：a 被入口用到，在入口下面
	if findGroup(a, "b").Band != 0 || findGroup(a, "a").Band != 1 {
		t.Fatalf("b 应该在第 0 层、a 在第 1 层，现有的组：%v", paths(a))
	}
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, Build(permuted(g, seed), 1, nil))
	}
}

// 跨目录的环按家拆开以后，只有一块够大：不拆，整组是一个带 cycle 的模块，名字是所有包的最近公共目录；
// 它内部的边不算违规，也不产生跨家的违规边。代码里的环照旧列出来。
// 图：app/store 一家 7 个包，app/ui 一家 3 个包，两家互相都有边。
func TestSmallCrossDirectoryCycleStaysWhole(t *testing.T) {
	sn, se := family(7, "app/store")
	un, ue := family(3, "app/ui")
	g := &schema.Graph{Nodes: append(sn, un...), Edges: append(append(se, ue...),
		imp("m/app/store/p0", "m/app/ui/p0"), imp("m/app/ui/p1", "m/app/store/p1"),
	)}
	a := Build(g, 1, nil)
	c := findGroup(a, CyclePathPrefix+"app")
	if c == nil || !c.Cycle || len(c.Packages) != 10 || c.Name != "循环：app" || c.Display != c.Name {
		t.Fatalf("只有一个家够大的环不该拆，应该是一个叫「循环：app」的循环模块，现有的组：%v", paths(a))
	}
	for _, p := range append(sn, un...) {
		if moduleOf(a, p.Pkg) != c.Path {
			t.Fatalf("环里的包 %s 应该都在循环模块里，现有的组：%v", p.Pkg, paths(a))
		}
	}
	if len(a.Edges) != 0 {
		t.Fatalf("环里的边都是同一个模块内部的，不该有模块之间的边：%v", a.Edges)
	}
	if got := a.Cycles; len(got) != 1 || len(got[0]) != 10 {
		t.Fatalf("代码里的环还在，应该照旧列出来（10 个包的一组），实际 %v", got)
	}
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, Build(permuted(g, seed), 1, nil))
	}
}

// 循环模块的名字最多列三个目录，多了写「等 N 个」。
func TestCycleModuleNameListsThreeDirs(t *testing.T) {
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkgAt("m/top", "top", "top"),
		pkgAt("m/a/a1", "a/a1", "a", "a1"), pkgAt("m/b/b1", "b/b1", "b", "b1"), pkgAt("m/c/c1", "c/c1", "c", "c1"), pkgAt("m/d/d1", "d/d1", "d", "d1"),
	}, Edges: []schema.Edge{
		imp("m/a/a1", "m/b/b1"), imp("m/b/b1", "m/c/c1"), imp("m/c/c1", "m/d/d1"), imp("m/d/d1", "m/a/a1"), imp("m/top", "m/a/a1"),
	}}, 1, nil)
	c := findGroup(a, CyclePathPrefix+"a/a1")
	if c == nil || c.Name != "循环：a1、b1、c1 等 4 个" {
		t.Fatalf("循环模块应该叫「循环：a1、b1、c1 等 4 个」，实际 %+v", c)
	}
}

// 只为类型的导入不参与分层、拆分和上下游，只在模块之间的边上记一笔 typeCount。
// 图：top 运行时依赖 a；a 只为了类型导入 b。b 在运行时的图上和谁都没关系，放到最底下，但不算孤岛包（它导入了别人）。
func TestTypeOnlyEdgesDoNotAffectLayers(t *testing.T) {
	// top -> a 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看仅类型的边
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkg("m/top", "top"), pkg("m/a", "a"), pkg("m/b", "b"),
	}, Edges: []schema.Edge{
		imp("m/top", "m/a"), typeImp("m/a", "m/b"),
	}}, nil)
	if a.PkgLayer["m/top"] != 1 || a.PkgLayer["m/a"] != 0 || a.PkgLayer["m/b"] != -1 {
		t.Fatalf("层号应该是 top 1、a 0、b -1，实际 %d、%d、%d", a.PkgLayer["m/top"], a.PkgLayer["m/a"], a.PkgLayer["m/b"])
	}
	// b 在运行时的图上和谁都没关系，没有层号：它不是入口，不排在第 0 行，放最后一行（和 a 同行，它们之间只有仅类型的边，不算上下游）
	if g := findGroup(a, "b"); g == nil || g.Band != 1 || len(a.Bands) != 2 {
		t.Fatalf("b 应该在模块 b 里、排在最后一行（第 1 行），现有的组：%v，带：%v", paths(a), a.Bands)
	}
	assertRowsFollowModuleGraph(t, a, false)
	if findGroup(a, IslandPath) != nil {
		t.Fatalf("b 有仅类型的导入，不是孤岛包，现有的组：%v", paths(a))
	}
	var ab, ta *Edge
	for i := range a.Edges {
		switch {
		case a.Edges[i].From == "a":
			ab = &a.Edges[i]
		case a.Edges[i].From == "top":
			ta = &a.Edges[i]
		}
	}
	if ab == nil || ab.Count != 0 || ab.TypeCount != 1 || ab.Violation {
		t.Fatalf("a -> b 应该是 count 0、typeCount 1、不违规，实际 %+v", ab)
	}
	if ta == nil || ta.Count != 1 || ta.TypeCount != 0 {
		t.Fatalf("top -> a 应该是 count 1、typeCount 0，实际 %+v", ta)
	}
	if g := findGroup(a, "a"); g.InDegree != 1 || g.OutDegree != 0 {
		t.Fatalf("上下游只看运行时的边：a 应该被依赖 1、依赖 0，实际 %d、%d", g.InDegree, g.OutDegree)
	}
}

// 插件声明了入口以后，从入口往下数：入口在最上面，其余按被依赖的深度排；从入口走不到的不占层号。
// 图：cmd/app（入口）-> internal/a -> internal/b；cmd/tool -> internal/dead -> internal/a，这两个没有入口走得到；
// internal/a/old1、old2 也没有入口走得到，它们和走得到的 internal/a 在同一个目录键下，路径要分开；
// internal/b/extra 既不导入别人也没人导入，是孤岛包。
// cmd/app -> internal/a -> internal/b 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看声明了入口以后层怎么算。
func TestDeclaredEntriesDecideLayers(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/cmd/tool", "cmd", "tool"),
		pkg("m/internal/a", "internal", "a"), pkg("m/internal/b", "internal", "b"), pkg("m/internal/dead", "internal", "dead"),
		pkg("m/internal/a/old1", "internal", "a", "old1"), pkg("m/internal/a/old2", "internal", "a", "old2"),
		pkg("m/internal/b/extra", "internal", "b", "extra"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/a"), imp("m/internal/a", "m/internal/b"),
		imp("m/cmd/tool", "m/internal/dead"), imp("m/internal/dead", "m/internal/a"),
		imp("m/internal/a/old1", "m/internal/b"), imp("m/internal/a/old2", "m/internal/b"),
	}, Entries: []string{"package:m/cmd/app"}}
	a := noMerge(g, nil)

	// 走得到的：入口第 0 层，a 第 1 层，b 第 2 层；一共三条带
	for path, band := range map[string]int{"cmd/app": 0, "internal/a": 1, "internal/b": 2} {
		if gr := findGroup(a, path); gr == nil || gr.Band != band || gr.Unreachable {
			t.Fatalf("%s 应该在第 %d 层，实际 %+v，现有的组：%v", path, band, gr, paths(a))
		}
	}
	if len(a.Bands) != 3 {
		t.Fatalf("走不到的不占层，应该一共 3 条带，实际 %d", len(a.Bands))
	}
	// 走不到的：层号 -1、带 unreachable、名字前面带「未连到入口：」、路径还是目录路径
	lost := map[string]*Group{}
	for i := range a.Groups {
		if a.Groups[i].Unreachable {
			lost[a.Groups[i].Path] = &a.Groups[i]
		}
	}
	if len(lost) != 3 {
		t.Fatalf("应该有 3 个走不到的模块，现有的组：%v", paths(a))
	}
	for path, want := range map[string][]string{
		"cmd/tool": {"m/cmd/tool"}, "internal/dead": {"m/internal/dead"},
		"internal/a" + UnreachableSuffix: {"m/internal/a/old1", "m/internal/a/old2"},
	} {
		gr := lost[path]
		if gr == nil || !reflect.DeepEqual(gr.Packages, want) || gr.Band != -1 || gr.Min != -1 || gr.Max != -1 {
			t.Fatalf("走不到的模块 %s 应该是 %v、不占层，实际 %+v，现有的组：%v", path, want, gr, paths(a))
		}
	}
	if lost["cmd/tool"].Name != UnreachablePrefix+"tool" || lost["cmd/tool"].Display != UnreachablePrefix+"cmd/tool" {
		t.Fatalf("走不到的模块名字前面应该带「未连到入口：」，实际 %q / %q", lost["cmd/tool"].Name, lost["cmd/tool"].Display)
	}
	for _, p := range []string{"m/cmd/tool", "m/internal/dead", "m/internal/a/old1"} {
		if a.PkgLayer[p] != -1 {
			t.Errorf("走不到的包 %s 不该有层号，实际 %d", p, a.PkgLayer[p])
		}
	}
	// 顺序：分层的在前（按行，从上往下），走不到的接着（按路径），孤岛包组最后
	var order []string
	for _, gr := range a.Groups {
		order = append(order, gr.Path)
	}
	if want := []string{"cmd/app", "internal/a", "internal/b", "cmd/tool", "internal/a" + UnreachableSuffix, "internal/dead", IslandPath}; !reflect.DeepEqual(order, want) {
		t.Fatalf("模块顺序不对，应该 %v，实际 %v", want, order)
	}
	assertRowsFollowModuleGraph(t, a, false)
	// 走不到的模块之间的边、走不到的指向走得到的边，照画，但不判违规
	for _, e := range a.Edges {
		if e.Violation {
			t.Errorf("走不到的模块的边不该判违规：%+v", e)
		}
	}
	// 孤岛包照旧
	if g := findGroup(a, IslandPath); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/internal/b/extra"}) {
		t.Fatalf("extra 应该在孤岛包组里，现有的组：%v", paths(a))
	}
}

// 入口就是 cmd 下的 main 包时，声明入口和「没有上游的在最上面」算出来的一样（Go 的分层结果不变）。
// 图：两个 main 各自往下依赖；另有一个没人导入、也不是入口的 internal/idle——声明入口以后它就成了走不到的，被挪出去。
func TestEntriesAtMainPackagesKeepLegacyLayers(t *testing.T) {
	base := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/cmd/tool", "cmd", "tool"),
		pkg("m/internal/a", "internal", "a"), pkg("m/internal/b", "internal", "b"), pkg("m/internal/c", "internal", "c"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/a"), imp("m/internal/a", "m/internal/b"), imp("m/cmd/tool", "m/internal/c"),
	}}
	// app -> a -> b 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只比声明入口前后的结果
	legacy := noMerge(base, nil)
	withMains := *base
	withMains.Entries = []string{"package:m/cmd/app", "package:m/cmd/tool"}
	got := noMerge(&withMains, nil)
	got.Entries = nil // 入口清单是另外报的（见 TestArchitectureReportsEntries），这里只比分层
	if !reflect.DeepEqual(legacy, got) {
		t.Fatalf("入口就是 cmd 下的 main 包时，结果应该和没声明入口一样")
	}
	for path, band := range map[string]int{"cmd/app": 0, "cmd/tool": 0, "internal/a": 1, "internal/b": 2, "internal/c": 1} {
		if got := findGroup(legacy, path).Band; got != band {
			t.Errorf("%s 应该在第 %d 层，实际第 %d 层", path, band, got)
		}
	}

	// 多一个没人导入、也不是入口的包：没声明入口时它和 main 并列在最上面；声明了以后它是走不到的
	idle := *base
	idle.Nodes = append(append([]schema.Node(nil), base.Nodes...), pkg("m/internal/idle", "internal", "idle"))
	idle.Edges = append(append([]schema.Edge(nil), base.Edges...), imp("m/internal/idle", "m/internal/b"))
	if got := findGroup(noMerge(&idle, nil), "internal/idle"); got == nil || got.Band != 0 {
		t.Fatalf("没声明入口时 idle 没有上游，应该和 main 并列在第 0 层，实际 %+v", got)
	}
	idle.Entries = withMains.Entries
	if got := findGroup(noMerge(&idle, nil), "internal/idle"); got == nil || !got.Unreachable || got.Band != -1 || got.Name != UnreachablePrefix+"idle" {
		t.Fatalf("声明入口以后 idle 走不到，应该带 unreachable、不占层，实际 %+v", got)
	}
}

// 入口一个都对不上仓库里的包时，当没声明处理。
func TestUnresolvableEntriesFallBackToNoEntries(t *testing.T) {
	base := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/internal/a", "internal", "a"),
	}, Edges: []schema.Edge{imp("m/cmd/app", "m/internal/a")}}
	legacy := Build(base, 1, nil)
	bad := *base
	bad.Entries = []string{"package:m/nope"}
	if got := Build(&bad, 1, nil); !reflect.DeepEqual(legacy, got) {
		t.Fatalf("入口对不上包时应该和没声明一样")
	}
}

// 同一层的片按拆出的先后编号：互引的那一对先拆，往上指的后拆。
// 图：a/b 里有 d（被用得最深）、m1、m2（依赖 c/d）、u1、u2（依赖 e/f）。c/d 反过来依赖 a/b 的 d，是互引；
// e/f 和 a/b 没有互引，但 a/b 整体排在 e/f 的下面，u1、u2 要拆出去。
func TestSameLevelPiecesAreNumberedBySplitOrder(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/top", "top"),
		pkg("m/a/b/d", "a", "b", "d"), pkg("m/a/b/m1", "a", "b", "m1"), pkg("m/a/b/m2", "a", "b", "m2"), pkg("m/a/b/u1", "a", "b", "u1"), pkg("m/a/b/u2", "a", "b", "u2"),
		pkg("m/c/d/x1", "c", "d", "x1"), pkg("m/e/f/y1", "e", "f", "y1"),
	}, Edges: []schema.Edge{
		imp("m/top", "m/a/b/m1"), imp("m/top", "m/a/b/m2"), imp("m/top", "m/a/b/u1"), imp("m/top", "m/a/b/u2"),
		imp("m/a/b/m1", "m/c/d/x1"), imp("m/a/b/m2", "m/c/d/x1"), imp("m/c/d/x1", "m/a/b/d"),
		imp("m/a/b/u1", "m/e/f/y1"), imp("m/a/b/u2", "m/e/f/y1"),
	}}
	// 几条链真跑到底会被一对一合并（见 mergePairs）；这里只看片的编号
	want := noMerge(g, nil)
	p1, p2 := findGroup(want, "a/b#1"), findGroup(want, "a/b#2")
	if p1 == nil || p2 == nil || p1.Min != p2.Min || len(p1.Packages) != 2 || len(p2.Packages) != 2 {
		t.Fatalf("应该有同层的两片 a/b#1、a/b#2 各两个包，实际 %+v / %+v，现有的组：%v", p1, p2, paths(want))
	}
	if !reflect.DeepEqual(p1.Packages, []string{"m/a/b/m1", "m/a/b/m2"}) || !reflect.DeepEqual(p2.Packages, []string{"m/a/b/u1", "m/a/b/u2"}) {
		t.Fatalf("互引的先拆（m1、m2 是 #1），往上指的后拆（u1、u2 是 #2），实际 %v / %v", p1.Packages, p2.Packages)
	}
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, want, noMerge(permuted(g, seed), nil))
	}
	assertStrictlyLayered(t, want)
	assertRowsFollowModuleGraph(t, want, false)
}

// 自定义分组点名了环里的包时以自定义分组为准：被点名的进自定义分组。
// 图里的环是两家（a/b/c、d/e/f），按家拆开以后各自是一个单元；d/e/f 被自定义分组拿走，a/b/c 只是一个普通的包，
// 回到目录模块里（目录下只有它，叫包自己的路径）。代码里这两个包还是互相导入的，循环依赖照旧列出来。
func TestCustomGroupWinsOverCycleUnit(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkgAt("m/top", "top", "top"),
		pkgAt("m/a/b/c", "a/b/c", "a", "b", "c"), pkgAt("m/d/e/f", "d/e/f", "d", "e", "f"),
	}, Edges: []schema.Edge{
		imp("m/a/b/c", "m/d/e/f"), imp("m/d/e/f", "m/a/b/c"), imp("m/top", "m/a/b/c"),
	}}
	a := Build(g, 1, []Split{{Name: "核心", Packages: []string{"m/d/e/f"}}})
	if c := findGroup(a, "#核心"); c == nil || !reflect.DeepEqual(c.Packages, []string{"m/d/e/f"}) {
		t.Fatalf("被点名的包应该在自定义分组里，现有的组：%v", paths(a))
	}
	for _, gr := range a.Groups {
		if gr.Cycle {
			t.Fatalf("不该再有循环模块：%+v", gr)
		}
	}
	if g := findGroup(a, "a/b/c"); g == nil || g.Cycle || !reflect.DeepEqual(g.Packages, []string{"m/a/b/c"}) {
		t.Fatalf("剩下的包应该回到目录模块 a/b/c 里，现有的组：%v", paths(a))
	}
	if got := a.Cycles; !reflect.DeepEqual(got, [][]string{{"m/a/b/c", "m/d/e/f"}}) {
		t.Fatalf("代码里的环还在，循环依赖应该照旧列出来，实际 %v", got)
	}
}

// 旧排法（Options.PinEntries，入口固定在第 0 层）下，入口和入口之间的引用不算同层引用：都是起点，一个起点用到另一个起点是正常的，不拆、不违规。
// 图：cmd/app 和 cmd/tool 都是入口，cmd/app 导入 cmd/tool；不豁免的话这条边是同层引用，cmd/app 整个都依赖对方、拆不了，只能标成违规。
// 默认排法下两个入口一上一下，这条边是往下指的，见 TestEdgesIntoEntriesFollowTheNormalRule。
// cmd/app -> cmd/tool -> internal/a 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看旧排法怎么排。
func TestPinnedEdgesBetweenEntriesAreNotViolations(t *testing.T) {
	a := noMergePinned(&schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/cmd/tool", "cmd", "tool"), pkg("m/internal/a", "internal", "a"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/cmd/tool"), imp("m/cmd/tool", "m/internal/a"),
	}, Entries: []string{"package:m/cmd/app", "package:m/cmd/tool"}}, nil)

	if g := findGroup(a, "cmd/app"); g == nil || g.Band != 0 || !reflect.DeepEqual(g.Packages, []string{"m/cmd/app"}) {
		t.Fatalf("cmd/app 应该原样保留、在第 0 层，实际 %+v，现有的组：%v", g, paths(a))
	}
	if findGroup(a, "cmd/tool").Band != 0 || findGroup(a, "internal/a").Band != 1 {
		t.Fatalf("两个入口都在第 0 层、internal/a 在第 1 层，现有的组：%v", paths(a))
	}
	var toTool *Edge
	for i := range a.Edges {
		if a.Edges[i].To == "cmd/tool" {
			toTool = &a.Edges[i]
		}
	}
	if toTool == nil || toTool.From != "cmd/app" || toTool.Count != 1 || toTool.Violation {
		t.Fatalf("入口到入口的边应该留着、不违规，实际 %+v，所有的边：%v", toTool, a.Edges)
	}
	for _, e := range a.Edges {
		if e.Violation {
			t.Errorf("不该有违规边：%+v", e)
		}
	}
	assertRowsFollowModuleGraph(t, a, true)
}

// 从入口走不到的环不单独成循环模块：走不到的包照常按目录组成模块，带上 unreachable，不占层号。
// 入口 -> internal/c 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看走不到的环。
func TestUnreachableCycleIsGroupedByDirectory(t *testing.T) {
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/internal/c", "internal", "c"),
		pkg("m/x/y/a", "x", "y", "a"), pkg("m/u/v/b", "u", "v", "b"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/c"), imp("m/x/y/a", "m/u/v/b"), imp("m/u/v/b", "m/x/y/a"),
	}, Entries: []string{"package:m/cmd/app"}}, nil)

	for _, gr := range a.Groups {
		if gr.Cycle {
			t.Fatalf("走不到的环不该成循环模块：%+v", gr)
		}
	}
	// 目录下只有它一个包，照单包目录组的规矩叫包自己的路径
	for path, want := range map[string][]string{"x/y/a": {"m/x/y/a"}, "u/v/b": {"m/u/v/b"}} {
		g := findGroup(a, path)
		if g == nil || !g.Unreachable || g.Band != -1 || g.Min != -1 || g.Max != -1 || !reflect.DeepEqual(g.Packages, want) {
			t.Fatalf("走不到的环里的包应该按目录组成模块 %s、带 unreachable、不占层，实际 %+v，现有的组：%v", path, g, paths(a))
		}
	}
	if len(a.Bands) != 2 || findGroup(a, "cmd/app").Band != 0 {
		t.Fatalf("应该只有入口和 internal/c 两层，实际 %d 条带", len(a.Bands))
	}
	var ab *Edge
	for i := range a.Edges {
		if a.Edges[i].From == "x/y/a" {
			ab = &a.Edges[i]
		}
	}
	if ab == nil || ab.To != "u/v/b" || ab.Violation {
		t.Fatalf("走不到的模块之间的边照画、不违规，实际 %+v", ab)
	}
	if got := a.Cycles; !reflect.DeepEqual(got, [][]string{{"m/u/v/b", "m/x/y/a"}}) {
		t.Fatalf("代码里的环还在，应该照旧列出来，实际 %v", got)
	}
}

// 旧排法（Options.PinEntries，入口固定在第 0 层）下，不是入口的模块导入入口模块：不留违规、不拆。
// 图：cmd/app、cmd/tool 都是入口；internal/lib 里的 x 导入 cmd/tool，cmd/tool 又反过来导入 internal/lib 里的 y。
// 不豁免的话 internal/lib 导入入口是往上指（入口固定在第 0 层，它排不到入口上面），x 会被拆出去，拆完还是违规。
// 默认排法下入口能排到下面去，这样的边照普通规则管，见 TestEdgesIntoEntriesFollowTheNormalRule。
// 这几个模块两两之间都是一对一，真跑到底会被合并（见 mergePairs）；这里只看旧排法下导入入口的边。
func TestPinnedEdgesIntoEntriesAreNotViolations(t *testing.T) {
	a := noMergePinned(&schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/cmd/tool", "cmd", "tool"),
		pkg("m/internal/lib/x", "internal", "lib"), pkg("m/internal/lib/y", "internal", "lib"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/lib/x"), imp("m/internal/lib/x", "m/internal/lib/y"), imp("m/internal/lib/x", "m/cmd/tool"), imp("m/cmd/tool", "m/internal/lib/y"),
	}, Entries: []string{"package:m/cmd/app", "package:m/cmd/tool"}}, nil)

	if g := findGroup(a, "internal/lib"); g == nil || g.Band != 1 || !reflect.DeepEqual(g.Packages, []string{"m/internal/lib/x", "m/internal/lib/y"}) {
		t.Fatalf("internal/lib 应该原样保留、在入口下面那层（第 1 层），实际 %+v，现有的组：%v", g, paths(a))
	}
	if findGroup(a, "internal/lib/x") != nil || findGroup(a, "cmd/tool") == nil || findGroup(a, "cmd/tool").Band != 0 {
		t.Fatalf("x 不该被拆出去，cmd/tool 应该在第 0 层，现有的组：%v", paths(a))
	}
	var into, back *Edge
	for i := range a.Edges {
		switch {
		case a.Edges[i].From == "internal/lib":
			into = &a.Edges[i]
		case a.Edges[i].From == "cmd/tool":
			back = &a.Edges[i]
		}
	}
	if into == nil || into.To != "cmd/tool" || into.Count != 1 || into.Violation {
		t.Fatalf("internal/lib 导入入口的边应该照常画、不违规，实际 %+v", into)
	}
	if back == nil || back.To != "internal/lib" || back.Violation {
		t.Fatalf("入口导入 internal/lib 的边应该照常画、不违规，实际 %+v", back)
	}

	for _, e := range a.Edges {
		if e.Violation {
			t.Errorf("不该有违规边：%+v", e)
		}
	}
}

// 含入口的单元不固定在第 0 层，照普通规则排（这是默认；旧排法用 Options.PinEntries）：没有单元导入的入口才在最上面，
// 被导入的入口排在导入它的那些单元的下面；从入口走不走得到不受影响，仍然从所有入口出发算。
// 图：cmd/app、cmd/tool、cmd/other 都是入口，app 和 tool 都导入 internal/a，other 又导入 tool；
// internal/dead 也导入 internal/a，但没有入口走得到它；internal/b 是孤岛包。
func TestEntriesFollowTheNormalRule(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/cmd/tool", "cmd", "tool"), pkg("m/cmd/other", "cmd", "other"),
		pkg("m/internal/a", "internal", "a"), pkg("m/internal/dead", "internal", "dead"), pkg("m/internal/b", "internal", "b"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/a"), imp("m/cmd/tool", "m/internal/a"), imp("m/cmd/other", "m/cmd/tool"), imp("m/internal/dead", "m/internal/a"),
	}, Entries: []string{"package:m/cmd/app", "package:m/cmd/tool", "package:m/cmd/other"}}

	// cmd/other -> cmd/tool 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看两种排法。
	// 旧排法下三个入口并列在第 0 行，a 在第 1 行
	if a := noMergePinned(g, nil); len(a.Bands) != 2 || findGroup(a, "cmd/tool").Band != 0 {
		t.Fatalf("旧排法下三个入口都应该在第 0 行、一共 2 行，实际 %d 行，现有的组：%v", len(a.Bands), paths(a))
	}

	a := noMerge(g, nil)
	// 没人导入的 app、other 还在第 0 层；tool 被 other 导入，落到第 1 层；a 的导入方里最高的是第 1 层的 tool，所以是第 2 层
	for path, band := range map[string]int{"cmd/app": 0, "cmd/other": 0, "cmd/tool": 1, "internal/a": 2} {
		if gr := findGroup(a, path); gr == nil || gr.Band != band {
			t.Fatalf("%s 应该在第 %d 层，实际 %+v，现有的组：%v", path, band, gr, paths(a))
		}
	}
	if len(a.Bands) != 3 {
		t.Fatalf("应该一共 3 条带，实际 %d", len(a.Bands))
	}
	// 走不到的判定不变：dead 不是入口、也没有入口走得到它；b 照旧是孤岛包
	if gr := findGroup(a, "internal/dead"); gr == nil || !gr.Unreachable || a.PkgLayer["m/internal/dead"] != -1 {
		t.Fatalf("internal/dead 应该是走不到的、不占层，实际 %+v，层号 %d", gr, a.PkgLayer["m/internal/dead"])
	}
	if gr := findGroup(a, IslandPath); gr == nil || !reflect.DeepEqual(gr.Packages, []string{"m/internal/b"}) {
		t.Fatalf("b 应该在孤岛包组里，现有的组：%v", paths(a))
	}
	// other 导入 tool 现在是往下指，照常不违规
	for _, e := range a.Edges {
		if e.Violation {
			t.Fatalf("不该有违规边：%+v", e)
		}
	}
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, noMerge(permuted(g, seed), nil))
	}
	assertRowsFollowModuleGraph(t, a, false)
}

// 导入入口模块的边也按「必须上下游」的规矩管，和别的边一样（入口不固定在第 0 层，这是默认）。
// 下面三种情况在旧排法（入口固定在第 0 层，Options.PinEntries）下都因为「终点是入口模块」放过：
// 默认是能拆的拆掉；拆不掉的（自定义分组）按模块图排行，排在它导入的模块上面，不留违规。
// 这几张图里的模块两两多半是一对一，真跑到底会被合并（见 mergePairs）；这里只看拆分的规矩，都只算到拆分为止。
//   - 同层：app/y 里的 main 是入口、导入另一个入口 cmd/tool；同模块的 feature 被入口 top 用到，比 main 低一层，
//     整个模块沉到和 cmd/tool 同层。拆法是把 main 单独拆出去，排在 cmd/tool 上面。
//   - 拆不掉：同一张图上把 app/y 的两个包放进自定义分组，人定的不拆。行是由模块图算的，「核心」排在 cmd/tool 上面，
//     这条边往下指，不留违规。
//   - 互引：cmd/app 里的两个入口一个被 lib 导入、一个导入 lib，两个模块互相都有边。两边各拆出导入对方的包，变成一上一下。
func TestEdgesIntoEntriesFollowTheNormalRule(t *testing.T) {
	sameLevel := func() *schema.Graph {
		return &schema.Graph{Nodes: []schema.Node{
			pkg("m/app/y/main", "app", "y"), pkg("m/app/y/feature", "app", "y", "feature"),
			pkg("m/top", "top"), pkg("m/lib/deep", "lib"), pkg("m/cmd/tool", "cmd", "tool"),
		}, Edges: []schema.Edge{
			imp("m/app/y/main", "m/cmd/tool"), imp("m/top", "m/app/y/feature"), imp("m/app/y/feature", "m/lib/deep"),
		}, Entries: []string{"package:m/app/y/main", "package:m/top", "package:m/cmd/tool"}}
	}
	assertNoBadEdges := func(t *testing.T, a *Architecture) {
		t.Helper()
		for _, e := range a.Edges {
			if gf, gt := findGroup(a, e.From), findGroup(a, e.To); gf.Band >= gt.Band {
				t.Errorf("同层的、往上指的边应该都拆掉，不留违规：%+v", e)
			}
			if e.Violation {
				t.Errorf("不该有违规边：%+v", e)
			}
		}
	}

	// 旧排法下：main 和 cmd/tool 都在最上面，app/y 沉到 feature 那层，它导入 cmd/tool 是往上指，但终点是入口模块，不管
	g := sameLevel()
	if a := noMergePinned(g, nil); len(a.Groups) != 4 || findGroup(a, "app/y") == nil || len(findGroup(a, "app/y").Packages) != 2 {
		t.Fatalf("入口固定时 app/y 应该原样保留，现有的组：%v", paths(a))
	}
	// 默认：cmd/tool 被 main 导入，落到 feature 那层，和 app/y 同层；main 被拆出去
	a := noMerge(g, nil)
	if gr := findGroup(a, "app/y/main"); gr == nil || !reflect.DeepEqual(gr.Packages, []string{"m/app/y/main"}) || gr.Band != 0 {
		t.Fatalf("main 应该被拆成 app/y/main、排在最上面，实际 %+v，现有的组：%v", gr, paths(a))
	}
	if gr := findGroup(a, "app/y"); gr == nil || !reflect.DeepEqual(gr.Packages, []string{"m/app/y/feature"}) || gr.Band != 1 {
		t.Fatalf("app/y 里应该只剩 feature、和 cmd/tool 同在第 1 层，实际 %+v，现有的组：%v", gr, paths(a))
	}
	if findGroup(a, "cmd/tool").Band != 1 {
		t.Fatalf("cmd/tool 被入口 main 导入，应该在 main 下面那层（第 1 层），现有的组：%v", paths(a))
	}
	assertNoBadEdges(t, a)
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, noMerge(permuted(g, seed), nil))
	}
	assertRowsFollowModuleGraph(t, a, false)

	// 拆不掉的：自定义分组是人定的，不拆。但行是由模块图算的（见 rankRows），「核心」排在导入它的 top 下面、
	// 它导入的 cmd/tool 上面，这条边往下指，不留违规；旧排法下「核心」含入口、固定在第 0 行，这条边被放过
	splits := []Split{{Name: "核心", Packages: []string{"m/app/y/main", "m/app/y/feature"}}}
	for _, e := range noMergePinned(g, splits).Edges {
		if e.Violation {
			t.Fatalf("入口固定时导入入口模块的边不该违规：%+v", e)
		}
	}
	a = noMerge(g, splits)
	if findGroup(a, "#核心") == nil || findGroup(a, "app/y/main") != nil {
		t.Fatalf("自定义分组优先，app/y 的包都应该在「核心」里，现有的组：%v", paths(a))
	}
	if core := findGroup(a, "#核心"); core.Band != 1 || findGroup(a, "top").Band != 0 || findGroup(a, "cmd/tool").Band != 2 {
		t.Fatalf("「核心」应该在第 1 行（top 的下面、cmd/tool 的上面），实际 %+v，现有的组：%v", core, paths(a))
	}
	assertNoBadEdges(t, a)
	assertRowsFollowModuleGraph(t, a, false)

	// 互引：cmd/app 里的 main、other 都是入口，other 导入 lib，lib 里的 x 又导入 main，两个模块互相都有边、锚点还交错。
	// 旧排法下 lib 导入入口模块的边不进互引的判断，它往上指着也不拆、不违规，两个模块都原样留着；
	// 默认它是互引的一边，两边各拆出导入对方的包，变成一上一下。
	mutual := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app/main", "cmd", "app"), pkg("m/cmd/app/other", "cmd", "app", "other"),
		pkg("m/lib/x", "lib"), pkg("m/lib/z", "lib"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app/main", "m/lib/z"), imp("m/lib/x", "m/cmd/app/main"), imp("m/cmd/app/other", "m/lib/x"),
	}, Entries: []string{"package:m/cmd/app/main", "package:m/cmd/app/other"}}
	if a := noMergePinned(mutual, nil); len(a.Groups) != 2 {
		t.Fatalf("入口固定时 cmd/app 和 lib 都不该拆，现有的组：%v", paths(a))
	} else {
		for _, e := range a.Edges {
			if e.From == "lib" && (e.To != "cmd/app" || e.Violation || findGroup(a, "lib").Band <= findGroup(a, "cmd/app").Band) {
				t.Fatalf("入口固定时 lib 导入入口模块的边往上指着也该留着、不违规，实际 %+v", e)
			}
		}
	}
	a = noMerge(mutual, nil)
	for path, want := range map[string][]string{
		"cmd/app": {"m/cmd/app/main"}, "cmd/app/other": {"m/cmd/app/other"}, "lib": {"m/lib/z"}, "lib/x": {"m/lib/x"},
	} {
		if gr := findGroup(a, path); gr == nil || !reflect.DeepEqual(gr.Packages, want) {
			t.Fatalf("%s 应该是 %v，实际 %+v，现有的组：%v", path, want, gr, paths(a))
		}
	}
	assertNoBadEdges(t, a)
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, noMerge(permuted(mutual, seed), nil))
	}
}

// 没声明入口时开关不起作用：两种排法的结果逐字节一样。
// 图里带一个模块之间的互引（app ⇄ tool），拆分那条路也走到了。
func TestPinEntriesDoesNothingWithoutEntries(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"), pkg("m/tool/a", "tool"), pkg("m/tool/b", "tool"), pkg("m/app/a", "app"), pkg("m/app/b", "app"), pkg("m/base", "base"),
	}, Edges: []schema.Edge{
		imp("m/e", "m/tool/a"), imp("m/tool/a", "m/app/a"), imp("m/app/b", "m/tool/b"), imp("m/app/a", "m/base"), imp("m/tool/b", "m/base"),
	}}
	assertSame(t, Build(g, 5, nil), BuildWith(g, 5, nil, Options{PinEntries: true}))
}

// 对外报入口（Architecture 的 Entries）：插件声明的入口包里对得上图、引擎也当成入口用的那些，去重、按包路径排好，报的是包 ID。
// 孤岛包不当入口，不报；对不上包的不报；按 ID 和按包路径各声明一次的只报一次。两种排法报的都一样。
// 图：cmd/app、cmd/tool 是入口；scripts/alone 也声明了，但它是孤岛包。
func TestArchitectureReportsEntries(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/tool", "cmd", "tool"), pkg("m/cmd/app", "cmd", "app"), pkg("m/internal/a", "internal", "a"),
		pkg("m/scripts/alone", "scripts", "alone"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/a"), imp("m/cmd/tool", "m/internal/a"),
	}, Entries: []string{
		"package:m/cmd/tool", "package:m/cmd/app", "package:m/cmd/app", "m/cmd/tool",
		"package:m/scripts/alone", "package:m/nope", "m/nowhere",
	}}
	want := []string{"package:m/cmd/app", "package:m/cmd/tool"}
	byID := map[string]schema.Node{}
	for _, n := range g.Nodes {
		byID[n.ID] = n
	}
	for _, a := range []*Architecture{Build(g, 1, nil), BuildWith(g, 1, nil, Options{PinEntries: true}), Build(permuted(g, 3), 1, nil)} {
		if !reflect.DeepEqual(a.Entries, want) {
			t.Fatalf("入口应该是 %v，实际 %v", want, a.Entries)
		}
		// 报出来的入口都在占层的模块里，页面拿它去找模块不会落空
		for _, id := range a.Entries {
			if gr := findGroup(a, moduleOf(a, byID[id].Pkg)); gr == nil || gr.Band < 0 {
				t.Fatalf("入口 %s 不在占层的模块里，现有的组：%v", id, paths(a))
			}
		}
	}
	// 没声明入口、或者声明的都对不上：没有这个字段，序列化以后也不带
	none := *g
	none.Entries = nil
	if a := Build(&none, 1, nil); a.Entries != nil {
		t.Fatalf("没声明入口时不该有入口清单，实际 %v", a.Entries)
	}
	none.Entries = []string{"package:m/nope", "m/nowhere"}
	a := Build(&none, 1, nil)
	if a.Entries != nil {
		t.Fatalf("入口都对不上时不该有入口清单，实际 %v", a.Entries)
	}
	if b, _ := json.Marshal(a); bytes.Contains(b, []byte("entries")) {
		t.Fatalf("没有入口时不该带 entries 这个键：%s", b)
	}
	// 声明的都是孤岛包：引擎当没声明处理，入口清单也是空的
	none.Entries = []string{"package:m/scripts/alone"}
	if a := Build(&none, 1, nil); a.Entries != nil {
		t.Fatalf("声明的入口都是孤岛包时不该有入口清单，实际 %v", a.Entries)
	}
}

// 库入口也是根：只有库入口走得到的包不再算「未连到入口」；程序入口和库入口分开报。
// 图：cmd/app（程序入口）-> internal/a；lib/api（库入口）-> internal/b。
// 两条都是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看库入口算不算根。
func TestLibEntriesAreRoots(t *testing.T) {
	base := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/internal/a", "internal", "a"), pkg("m/lib/api", "lib", "api"), pkg("m/internal/b", "internal", "b"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/a"), imp("m/lib/api", "m/internal/b"),
	}, Entries: []string{"package:m/cmd/app"}}

	// 没报库入口：lib/api 和 internal/b 没有任何根走得到
	plain := noMerge(base, nil)
	lost := map[string]bool{}
	for _, gr := range plain.Groups {
		if gr.Unreachable {
			lost[gr.Path] = true
		}
	}
	if len(lost) != 2 || !lost["lib/api"] || !lost["internal/b"] || plain.LibEntries != nil {
		t.Fatalf("没报库入口时 lib/api、internal/b 应该是走不到的，实际 %v，库入口 %v", lost, plain.LibEntries)
	}

	g := *base
	g.LibEntries = []string{"package:m/lib/api", "m/lib/api", "package:m/nope", "m/internal/b/none"}
	a := noMerge(&g, nil)
	if len(a.LibEntries) != 1 || a.LibEntries[0] != "package:m/lib/api" || len(a.Entries) != 1 || a.Entries[0] != "package:m/cmd/app" {
		t.Fatalf("程序入口和库入口应该分开报、各一个、去重，实际 %v / %v", a.Entries, a.LibEntries)
	}
	// 没有单元导入的库入口和程序入口一样在第 0 层；它们导入的在下一层
	for path, band := range map[string]int{"cmd/app": 0, "lib/api": 0, "internal/a": 1, "internal/b": 1} {
		if gr := findGroup(a, path); gr == nil || gr.Band != band || gr.Unreachable {
			t.Fatalf("%s 应该在第 %d 层，实际 %+v，现有的组：%v", path, band, gr, paths(a))
		}
	}
	for _, gr := range a.Groups {
		if gr.Unreachable {
			t.Fatalf("库入口走得到的包不该是走不到的：%+v", gr)
		}
	}
	// 报的库入口对不上图：和没报一样
	bad := *base
	bad.LibEntries = []string{"package:m/nope", "m/nowhere"}
	assertSame(t, plain, noMerge(&bad, nil))
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, noMerge(permuted(&g, seed), nil))
	}
	assertRowsFollowModuleGraph(t, a, false)
}

// 库入口被别的单元用到时照普通规则排在它下面；旧排法（PinEntries）下它和程序入口一样固定在第 0 层，导入它的边不算违规。
// 图：cmd/app -> internal/x -> lib/api -> internal/y。一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看两种排法。
func TestLibEntryThatIsUsedFollowsTheNormalRule(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/app", "cmd", "app"), pkg("m/internal/x", "internal", "x"), pkg("m/lib/api", "lib", "api"), pkg("m/internal/y", "internal", "y"),
	}, Edges: []schema.Edge{
		imp("m/cmd/app", "m/internal/x"), imp("m/internal/x", "m/lib/api"), imp("m/lib/api", "m/internal/y"),
	}, Entries: []string{"package:m/cmd/app"}, LibEntries: []string{"package:m/lib/api"}}

	a := noMerge(g, nil)
	for path, band := range map[string]int{"cmd/app": 0, "internal/x": 1, "lib/api": 2, "internal/y": 3} {
		if findGroup(a, path).Band != band {
			t.Fatalf("%s 应该在第 %d 层，现有的组：%v", path, band, paths(a))
		}
	}
	pinned := noMergePinned(g, nil)
	for path, band := range map[string]int{"cmd/app": 0, "lib/api": 0, "internal/x": 1, "internal/y": 1} {
		if findGroup(pinned, path).Band != band {
			t.Fatalf("旧排法下 %s 应该在第 %d 层，现有的组：%v", path, band, paths(pinned))
		}
	}
	var into *Edge
	for i := range pinned.Edges {
		if pinned.Edges[i].From == "internal/x" && pinned.Edges[i].To == "lib/api" {
			into = &pinned.Edges[i]
		}
	}
	if into == nil || into.Violation {
		t.Fatalf("旧排法下导入库入口的边应该留着、不违规，实际 %+v", into)
	}
	if !reflect.DeepEqual(a.Entries, pinned.Entries) || !reflect.DeepEqual(a.LibEntries, pinned.LibEntries) {
		t.Fatalf("两种排法报的入口应该一样：%v / %v，%v / %v", a.Entries, pinned.Entries, a.LibEntries, pinned.LibEntries)
	}
	assertRowsFollowModuleGraph(t, a, false)
	assertRowsFollowModuleGraph(t, pinned, true)
}

// 一个单元里既有程序入口又有库入口：层号照同一条规则，不另外处理。
// 图：lib/a（程序入口）和 lib/b（库入口）互相导入，在同一个目录，是一个单元；cmd/app -> x -> lib/a。
// cmd/app -> x -> lib 是一条链，真跑到底会被一对一合并（见 mergePairs）；这里只看这个单元怎么排。
func TestProgramAndLibEntryInOneUnit(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkgAt("m/lib/a", "lib", "lib", "a"), pkgAt("m/lib/b", "lib", "lib", "b"), pkg("m/x", "x", "x"), pkg("m/cmd/app", "cmd", "app"),
	}, Edges: []schema.Edge{
		imp("m/lib/a", "m/lib/b"), imp("m/lib/b", "m/lib/a"), imp("m/x", "m/lib/a"), imp("m/cmd/app", "m/x"),
	}, Entries: []string{"package:m/lib/a", "package:m/cmd/app"}, LibEntries: []string{"package:m/lib/b"}}

	// 默认：这个单元被 x 用到，整个排在 x 下面
	a := noMerge(g, nil)
	if gr := findGroup(a, "lib"); gr == nil || gr.Band != 2 || !reflect.DeepEqual(gr.Packages, []string{"m/lib/a", "m/lib/b"}) || findGroup(a, "x/x").Band != 1 || findGroup(a, "cmd/app").Band != 0 {
		t.Fatalf("这个单元应该整个在第 2 层、x 在第 1 层、cmd/app 在第 0 层，实际 %+v，现有的组：%v", gr, paths(a))
	}
	// 旧排法：固定在第 0 层，和程序入口一个待遇
	if pinned := noMergePinned(g, nil); findGroup(pinned, "lib").Band != 0 {
		t.Fatalf("旧排法下这个单元应该固定在第 0 层，现有的组：%v", paths(pinned))
	}
	// 程序入口报两个（按包路径排）、库入口报一个
	if want := []string{"package:m/cmd/app", "package:m/lib/a"}; !reflect.DeepEqual(a.Entries, want) || !reflect.DeepEqual(a.LibEntries, []string{"package:m/lib/b"}) {
		t.Fatalf("程序入口应该是 %v、库入口一个，实际 %v / %v", want, a.Entries, a.LibEntries)
	}
}

// 拆不了的模块（自定义分组、循环模块）和别的模块一样按模块图排行，不再自己挑带（见 rankRows）。
//
// 图：自定义分组「适配」装的是适配层的 adapter、deep 两个包。入口 e 导入 session 和 adapter；
// session 导入 deep（被用得很深）；adapter 导入 domain/agent。
//
// 按包的层号，适配（deep 在层号 0）和 domain/agent（层号 0）一样深：以前两个框并排，「适配 -> domain/agent」是拆不掉的同层引用。
// 按模块图排，适配在 session 下面、domain/agent 上面：这条边往下指，没有违规。
func TestManualModuleSitsBetweenItsUsersAndItsImports(t *testing.T) {
	splits := []Split{{Name: "适配", Packages: []string{"m/t/adapter", "m/t/deep"}}}
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"), pkg("m/sess", "sess"),
		pkg("m/t/adapter", "t", "adapter"), pkg("m/t/deep", "t", "deep"), pkg("m/d/agent", "d", "agent"),
	}, Edges: []schema.Edge{
		imp("m/e", "m/sess"), imp("m/sess", "m/t/deep"), imp("m/e", "m/t/adapter"), imp("m/t/adapter", "m/d/agent"),
	}}
	a := Build(g, 1, splits)
	if core := findGroup(a, "#适配"); core == nil || !core.Manual || core.Band != 2 || core.Min != 0 || core.Max != 1 {
		t.Fatalf("「适配」应该原样保留、在第 2 行（它的包在层号 0 和 1），实际 %+v，现有的组：%v", core, paths(a))
	}
	// 它和 domain/agent 的最深处一样（都是层号 0），行不一样：适配在它上面
	for path, band := range map[string]int{"e": 0, "sess": 1, "#适配": 2, "d/agent": 3} {
		if got := findGroup(a, path).Band; got != band {
			t.Errorf("%s 应该在第 %d 行，实际第 %d 行", path, band, got)
		}
	}
	if len(a.Bands) != 4 {
		t.Fatalf("应该一共 4 行，实际 %d", len(a.Bands))
	}
	for _, e := range a.Edges {
		if e.Violation {
			t.Errorf("不该有违规边：%+v", e)
		}
	}
	assertRowsFollowModuleGraph(t, a, false)
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, Build(permuted(g, seed), 1, splits))
	}
}

// 一对一合并（见 mergePairs）：A 只导入 B、B 只被 A 导入，两个模块并成一个。
//
// 图：app/e 里的两个包都导入 core/a/x，e/one 还导入 base/z；core/a/x 导入 base/y。
//
// core/a/x 只导入 base/y，base/y 只被 core/a/x 导入：并成一个模块。app/e 还导入 base/z，不和 core/a/x 并；
// base/z 的上游只有 app/e，可 app/e 的下游不止它一个，也不并。
func TestOneToOneModulesAreMerged(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/app/e/one", "app", "e", "one"), pkg("m/app/e/two", "app", "e", "two"),
		pkg("m/core/a/x", "core", "a", "x"), pkg("m/base/y", "base", "y"), pkg("m/base/z", "base", "z"),
	}, Edges: []schema.Edge{
		imp("m/app/e/one", "m/core/a/x"), imp("m/app/e/two", "m/core/a/x"), imp("m/core/a/x", "m/base/y"), imp("m/app/e/one", "m/base/z"),
	}}
	a := Build(g, 1, nil)
	if findGroup(a, "core/a/x") != nil {
		t.Fatalf("core/a/x 应该并进 base/y，现有的组：%v", paths(a))
	}
	got := findGroup(a, "base/y")
	if got == nil || !reflect.DeepEqual(got.Packages, []string{"m/base/y", "m/core/a/x"}) || got.Name != "y" || got.Display != "base/y" || got.Manual || got.Cycle {
		t.Fatalf("core/a/x 和 base/y 应该并成模块 base/y（两边一样多，名字用被导入的那一方），实际 %+v", got)
	}
	// 层范围、行号、上下游都是两个模块加起来的：层号 core/a/x 1、base/y 0；第 1 行；core/a/x 被依赖 2、base/y 被依赖 1
	if got.Min != 0 || got.Max != 1 || got.Median != 1 || got.Band != 1 || got.InDegree != 3 || got.OutDegree != 1 {
		t.Fatalf("并出来的模块应该是 min 0、max 1、median 1、第 1 行、被依赖 3、依赖 1，实际 %+v", got)
	}
	for path, band := range map[string]int{"app/e": 0, "base/y": 1, "base/z": 1} {
		if got := findGroup(a, path).Band; got != band {
			t.Errorf("%s 应该在第 %d 行，实际第 %d 行", path, band, got)
		}
	}
	var toB *Edge
	for i := range a.Edges {
		if a.Edges[i].To == "base/y" {
			toB = &a.Edges[i]
		}
		if a.Edges[i].From == "core/a/x" || a.Edges[i].To == "core/a/x" {
			t.Fatalf("并到模块内部的边不该再出现：%+v", a.Edges[i])
		}
	}
	if toB == nil || toB.From != "app/e" || toB.Count != 2 {
		t.Fatalf("app/e 导入 base/y 的边应该把 core/a/x 那两条一起算上（2 条），实际 %+v", toB)
	}
	assertRowsFollowModuleGraph(t, a, false)
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, Build(permuted(g, seed), 1, nil))
	}
}

// 合并以后可能冒出新的一对一，并到没有为止：e -> a -> b，e 和 a 先并成 a，a 又和 b 成了一对一，再并成 b。
// 每一步都是「导入的只导入它、被导入的只被它导入」，名字用被导入的那一方。
func TestOneToOneMergeRunsUntilNoneIsLeft(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"), pkg("m/a", "a"), pkg("m/b", "b"),
	}, Edges: []schema.Edge{imp("m/e", "m/a"), imp("m/a", "m/b")}}
	a := Build(g, 1, nil)
	if len(a.Groups) != 1 || a.Groups[0].Path != "b" || !reflect.DeepEqual(a.Groups[0].Packages, []string{"m/a", "m/b", "m/e"}) {
		t.Fatalf("一条链应该并成一个模块 b，现有的组：%v", paths(a))
	}
	if g := &a.Groups[0]; g.Band != 0 || g.Min != 0 || g.Max != 2 || len(a.Bands) != 1 || len(a.Edges) != 0 {
		t.Fatalf("并完应该只有一个模块、一行、没有模块之间的边，实际 %+v，带：%v，边：%v", *g, a.Bands, a.Edges)
	}
	assertRowsFollowModuleGraph(t, a, false)
}

// 并出来的模块叫什么：包多的那一方的名字，一样多用 B（被导入的那一方）的。
// 图同 TestOneToOneModulesAreMerged，只换 core/a 和 base 两边各有几个包；e 还导入 base/z，所以不和别的一对一。
func TestOneToOneMergeNamesTheSideWithMorePackages(t *testing.T) {
	e := []schema.Node{pkg("m/app/e/one", "app", "e", "one"), pkg("m/app/e/two", "app", "e", "two"), pkg("m/base/z", "base", "z")}
	feed := []schema.Edge{imp("m/app/e/one", "m/core/a/x"), imp("m/app/e/two", "m/core/a/x"), imp("m/app/e/one", "m/base/z")}
	for _, c := range []struct {
		name  string
		nodes []schema.Node
		edges []schema.Edge
		keep  string
		pkgs  []string
	}{
		{
			name:  "导入的一方包多，用它的名字",
			nodes: []schema.Node{pkg("m/core/a/x", "core", "a", "x"), pkg("m/core/a/w", "core", "a", "w"), pkg("m/base/y", "base", "y")},
			edges: []schema.Edge{imp("m/core/a/x", "m/base/y"), imp("m/core/a/w", "m/base/y")},
			keep:  "core/a", pkgs: []string{"m/base/y", "m/core/a/w", "m/core/a/x"},
		},
		{
			name:  "被导入的一方包多，用它的名字",
			nodes: []schema.Node{pkg("m/core/a/x", "core", "a", "x"), pkg("m/base/lib/y", "base", "lib", "y"), pkg("m/base/lib/v", "base", "lib", "v")},
			edges: []schema.Edge{imp("m/core/a/x", "m/base/lib/y"), imp("m/core/a/x", "m/base/lib/v")},
			keep:  "base/lib", pkgs: []string{"m/base/lib/v", "m/base/lib/y", "m/core/a/x"},
		},
		{
			name:  "一样多，用被导入的那一方的名字",
			nodes: []schema.Node{pkg("m/core/a/x", "core", "a", "x"), pkg("m/base/y", "base", "y")},
			edges: []schema.Edge{imp("m/core/a/x", "m/base/y")},
			keep:  "base/y", pkgs: []string{"m/base/y", "m/core/a/x"},
		},
	} {
		a := Build(&schema.Graph{Nodes: append(append([]schema.Node(nil), e...), c.nodes...), Edges: append(append([]schema.Edge(nil), feed...), c.edges...)}, 1, nil)
		if len(a.Groups) != 3 {
			t.Fatalf("%s：应该剩下 app/e、base/z 和并出来的模块三个，现有的组：%v", c.name, paths(a))
		}
		g := findGroup(a, c.keep)
		if g == nil || !reflect.DeepEqual(g.Packages, c.pkgs) || g.Display != c.keep {
			t.Fatalf("%s：并出来的模块应该是 %s、包是 %v，实际 %+v，现有的组：%v", c.name, c.keep, c.pkgs, g, paths(a))
		}
		assertRowsFollowModuleGraph(t, a, false)
	}
}

// 合并不能破坏拆分的规矩：并出来的模块不再拆，它的最深处必须在它每一个下游的最深处之上；不成立的那一对不合并。
//
// 默认排法下走不到「不成立」：拆分会保证每条运行时的边都是导入方比被导入的深，并出来的模块（最深处就是被导入那一方的）一定在下游上面。
// 旧排法下含入口的模块固定在第 0 行，导入它的边不拆，才可能出现「导入方比它导入的模块还深」。
//
// 图（入口 cmd/app/main 和 e/top，旧排法）：e/top 导入 b/x、c/y、d/lib；b/x 导入 cmd/app；cmd/app 里的 helper 导入 d/lib。
//
// b/x 只导入 cmd/app，cmd/app 只被 b/x 导入（导入入口模块的边也算上下游），是一对一。
// 近的那条：b/x 比它导入的 cmd/app 浅，并出来的模块在 d/lib 上面，可以并。
// 远的那条再接一个导入方（e/top -> g/one -> f/one -> b/x），b/x 被用得深了，比 d/lib 还深：并出来的模块就不在 d/lib 上面了，不并。
func TestOneToOneMergeKeepsTheMergedModuleAboveItsDownstream(t *testing.T) {
	nodes := []schema.Node{
		pkg("m/cmd/app/main", "cmd", "app", "main"), pkg("m/cmd/app/helper", "cmd", "app", "helper"),
		pkg("m/b/x", "b", "x"), pkg("m/e/top", "e", "top"), pkg("m/c/y", "c", "y"), pkg("m/d/lib", "d", "lib"),
	}
	edges := []schema.Edge{
		imp("m/cmd/app/main", "m/cmd/app/helper"), imp("m/cmd/app/helper", "m/d/lib"),
		imp("m/b/x", "m/cmd/app/main"), imp("m/e/top", "m/c/y"), imp("m/e/top", "m/d/lib"), imp("m/e/top", "m/b/x"),
	}
	entries := []string{"package:m/cmd/app/main", "package:m/e/top"}
	short := &schema.Graph{Nodes: nodes, Edges: edges, Entries: entries}
	long := &schema.Graph{Nodes: append(append([]schema.Node(nil), nodes...), pkg("m/f/one", "f", "one"), pkg("m/g/one", "g", "one")),
		Edges: append(append([]schema.Edge(nil), edges...), imp("m/e/top", "m/g/one"), imp("m/g/one", "m/f/one"), imp("m/f/one", "m/b/x")), Entries: entries}

	// 近的那条：b/x（层号 1）比 d/lib（层号 0）深，并出来的模块在 d/lib 上面，可以并；cmd/app 包多，名字用它自己的
	a := BuildWith(short, 1, nil, Options{PinEntries: true})
	if findGroup(a, "b/x") != nil {
		t.Fatalf("b/x 应该并进 cmd/app，现有的组：%v", paths(a))
	}
	if g := findGroup(a, "cmd/app"); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/b/x", "m/cmd/app/helper", "m/cmd/app/main"}) {
		t.Fatalf("cmd/app 应该把 b/x 并进来，实际 %+v，现有的组：%v", g, paths(a))
	}
	for path, band := range map[string]int{"cmd/app": 0, "e/top": 0, "c/y": 1, "d/lib": 1} {
		if got := findGroup(a, path).Band; got != band {
			t.Errorf("%s 应该在第 %d 行，实际第 %d 行", path, band, got)
		}
	}
	assertRowsFollowModuleGraph(t, a, true)

	// 远的那条：b/x（层号 0）比 d/lib（层号 1）还深，并完排不到 d/lib 上面，不并
	b := BuildWith(long, 1, nil, Options{PinEntries: true})
	if g := findGroup(b, "cmd/app"); g == nil || !reflect.DeepEqual(g.Packages, []string{"m/cmd/app/helper", "m/cmd/app/main"}) {
		t.Fatalf("并完排不到 d/lib 上面，cmd/app 不该把 b/x 并进来，实际 %+v，现有的组：%v", g, paths(b))
	}
	if x := findGroup(b, "b/x"); x == nil || !reflect.DeepEqual(x.Packages, []string{"m/b/x"}) || x.Band != 2 || findGroup(b, "d/lib").Band != 1 {
		t.Fatalf("b/x 应该原样留着、在第 2 行（d/lib 在第 1 行），实际 %+v，现有的组：%v", x, paths(b))
	}
	// g/one 和 f/one 是另一对一对一，照常并
	if f := findGroup(b, "f/one"); f == nil || !reflect.DeepEqual(f.Packages, []string{"m/f/one", "m/g/one"}) || f.Band != 1 {
		t.Fatalf("g/one 应该并进 f/one、在第 1 行，实际 %+v，现有的组：%v", f, paths(b))
	}
	assertRowsFollowModuleGraph(t, b, true)
}

// 自定义分组是人定的，一对一合并不动它：它是导入的一方不并，是被导入的一方也不并。
// 从入口走不到的模块和孤岛包组不占行，不参与：走不到的模块不算上游，也不并。
func TestOneToOneMergeLeavesManualGroupsAndUnreachableModulesAlone(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e/one", "e", "one"), pkg("m/e/two", "e", "two"),
		pkg("m/a/x", "a", "x"), pkg("m/b/y", "b", "y"), pkg("m/c/z", "c", "z"),
		pkg("m/dead/one", "dead", "one"), pkg("m/alone", "alone"),
	}, Edges: []schema.Edge{
		imp("m/e/one", "m/a/x"), imp("m/e/two", "m/a/x"), imp("m/a/x", "m/b/y"), imp("m/e/one", "m/c/z"), imp("m/dead/one", "m/a/x"),
	}, Entries: []string{"package:m/e/one", "package:m/e/two"}}

	for _, c := range []struct {
		name string
		keep []string
	}{{"甲", []string{"m/a/x"}}, {"乙", []string{"m/b/y"}}} {
		a := Build(g, 1, []Split{{Name: c.name, Packages: c.keep}})
		if m := findGroup(a, "#"+c.name); m == nil || !m.Manual || !reflect.DeepEqual(m.Packages, c.keep) {
			t.Fatalf("自定义分组 %s 应该原样保留，实际 %+v，现有的组：%v", c.name, m, paths(a))
		}
		other := "m/b/y"
		if c.name == "乙" {
			other = "m/a/x"
		}
		for _, gr := range a.Groups {
			if gr.Manual {
				continue
			}
			for _, p := range gr.Packages {
				if slices.Contains(c.keep, p) {
					t.Fatalf("自定义分组 %s 不该被并进别的模块：%+v", c.name, gr)
				}
			}
			if slices.Contains(gr.Packages, other) && len(gr.Packages) != 1 {
				t.Fatalf("对面那个模块不该把自定义分组并进来：%+v", gr)
			}
		}
	}

	// 没有自定义分组时照常并；dead/one 从入口走不到，不在模块图里，不算 a/x 的上游
	a := Build(g, 1, nil)
	if y := findGroup(a, "b/y"); y == nil || !reflect.DeepEqual(y.Packages, []string{"m/a/x", "m/b/y"}) {
		t.Fatalf("a/x 应该并进 b/y（走不到的模块不算它的上游），实际 %+v，现有的组：%v", y, paths(a))
	}
	if d := findGroup(a, "dead/one"); d == nil || !d.Unreachable || d.Band != -1 || !reflect.DeepEqual(d.Packages, []string{"m/dead/one"}) {
		t.Fatalf("走不到的模块应该原样留着、不占行，实际 %+v，现有的组：%v", d, paths(a))
	}
	if isl := findGroup(a, IslandPath); isl == nil || !reflect.DeepEqual(isl.Packages, []string{"m/alone"}) {
		t.Fatalf("孤岛包不该参与合并，现有的组：%v", paths(a))
	}
	var fromDead *Edge
	for i := range a.Edges {
		if a.Edges[i].From == "dead/one" {
			fromDead = &a.Edges[i]
		}
	}
	if fromDead == nil || fromDead.To != "b/y" || fromDead.Violation {
		t.Fatalf("走不到的模块指向 b/y 的边应该照画、不违规，实际 %+v", fromDead)
	}
	assertRowsFollowModuleGraph(t, a, false)
}

// 环按家拆开的一对不合并：a 只导入 b、b 在参与排行的图上只被 a 导入，看着是一对一；
// 可 b -> a 那几条边其实还在（环按家拆开时拿掉的方向，标成违规），并成一个模块的话它们就被并到模块内部、从图上消失。
func TestCarvedFamiliesAreNotMerged(t *testing.T) {
	an, ae := family(minCyclePiece, "a")
	bn, be := family(minCyclePiece, "b")
	a := Build(&schema.Graph{Nodes: append(an, bn...), Edges: append(append(ae, be...),
		imp("m/a/p0", "m/b/p0"), imp("m/a/p1", "m/b/p1"), imp("m/b/p2", "m/a/p2"),
	)}, 1, nil)
	if x := findGroup(a, "a"); x == nil || len(x.Packages) != minCyclePiece || x.Band != 0 {
		t.Fatalf("a 应该还是一个模块、在第 0 行，实际 %+v，现有的组：%v", x, paths(a))
	}
	if y := findGroup(a, "b"); y == nil || len(y.Packages) != minCyclePiece || y.Band != 1 {
		t.Fatalf("b 应该还是一个模块、在第 1 行，实际 %+v，现有的组：%v", y, paths(a))
	}
	var up *Edge
	for i := range a.Edges {
		if a.Edges[i].From == "b" {
			up = &a.Edges[i]
		}
	}
	if up == nil || !up.Violation {
		t.Fatalf("拿掉的方向 b -> a 应该还画着、标成违规，实际 %+v", up)
	}
	assertRowsFollowModuleGraph(t, a, false)
}

// 循环模块可以参与合并，并出来的模块还是循环模块。
// 图：app/store（7 个包）和 app/ui（3 个包）两家互相都有边，没有两块各不少于 5 个包的，整组是一个循环模块；top 只导入它。
func TestCycleModuleKeepsItsFlagWhenMerged(t *testing.T) {
	sn, se := family(7, "app/store")
	un, ue := family(3, "app/ui")
	a := Build(&schema.Graph{Nodes: append(append([]schema.Node{pkg("m/top", "top")}, sn...), un...), Edges: append(append(se, ue...),
		imp("m/app/store/p0", "m/app/ui/p0"), imp("m/app/ui/p1", "m/app/store/p1"), imp("m/top", "m/app/store/p2"),
	)}, 1, nil)
	c := findGroup(a, CyclePathPrefix+"app")
	if c == nil || !c.Cycle || len(c.Packages) != 11 || findGroup(a, "top") != nil {
		t.Fatalf("top 只导入循环模块、循环模块只被 top 导入，应该并成一个还是循环模块，实际 %+v，现有的组：%v", c, paths(a))
	}
	if c.Band != 0 || len(a.Bands) != 1 || len(a.Edges) != 0 {
		t.Fatalf("并完只剩一个模块、一行、没有模块之间的边，实际第 %d 行，带：%v，边：%v", c.Band, a.Bands, a.Edges)
	}
	assertRowsFollowModuleGraph(t, a, false)
}

// 模块图上要是有环，没有一种排法能让环里的边都往下指：环里的模块同行，边都标成违规，环单独报出来（Architecture 的 ModuleCycles）。
// 图：两个自定义分组「甲」「乙」互相导入，谁也不拆；x/top 导入「甲」。
func TestModuleGraphCycleIsReported(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/x/top", "x", "top"),
		pkg("m/a/one", "a", "one"), pkg("m/a/two", "a", "two"),
		pkg("m/b/one", "b", "one"), pkg("m/b/two", "b", "two"),
	}, Edges: []schema.Edge{
		imp("m/x/top", "m/a/one"), imp("m/a/one", "m/b/one"), imp("m/b/two", "m/a/two"),
	}}
	splits := []Split{{Name: "甲", Packages: []string{"m/a/one", "m/a/two"}}, {Name: "乙", Packages: []string{"m/b/one", "m/b/two"}}}
	a := Build(g, 1, splits)
	if got := a.ModuleCycles; !reflect.DeepEqual(got, [][]string{{"#乙", "#甲"}}) {
		t.Fatalf("模块图上的环应该报出来（环里的模块按路径排），实际 %v", got)
	}
	// 环外只有一个上游 x/top（第 0 行），环在第 1 行：环里的两个模块同行
	for path, band := range map[string]int{"x/top": 0, "#甲": 1, "#乙": 1} {
		if got := findGroup(a, path).Band; got != band {
			t.Errorf("%s 应该在第 %d 行，实际第 %d 行", path, band, got)
		}
	}
	if len(a.Bands) != 2 {
		t.Fatalf("应该一共 2 行，实际 %d", len(a.Bands))
	}
	var bad int
	for _, e := range a.Edges {
		switch {
		case e.From == "#甲" || e.From == "#乙":
			if !e.Violation || !e.Mutual {
				t.Errorf("环里的边应该都标成违规、互引：%+v", e)
			}
			bad++
		case e.Violation:
			t.Errorf("环外的边不该违规：%+v", e)
		}
	}
	if bad != 2 {
		t.Fatalf("环里应该正好 2 条边，实际 %d，所有的边：%v", bad, a.Edges)
	}
	assertRowsFollowModuleGraph(t, a, false)
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, a, Build(permuted(g, seed), 1, splits))
	}

	// 没有环就没有这个字段，序列化以后也不带。同一张图不钉自定义分组时两个目录模块互引，拆得开，没有环
	plain := Build(g, 1, nil)
	if plain.ModuleCycles != nil {
		t.Fatalf("没有模块图上的环时不该报，实际 %v", plain.ModuleCycles)
	}
	if b, _ := json.Marshal(plain); bytes.Contains(b, []byte("moduleCycles")) {
		t.Fatalf("没有环时不该带 moduleCycles 这个键：%s", b)
	}
}

// 一行一条带，Index 就是从上往下的行号。
// 图：a -> x/d/p -> x/d/q。a 在第 0 行；x/d 这个模块的包在层号 1 和 0，只看模块，它在第 1 行。
func TestBandsAreTheRows(t *testing.T) {
	a := noMerge(&schema.Graph{Nodes: []schema.Node{
		pkg("m/a", "a"), pkg("m/x/d/p", "x", "d", "p"), pkg("m/x/d/q", "x", "d", "q"),
	}, Edges: []schema.Edge{imp("m/a", "m/x/d/p"), imp("m/x/d/p", "m/x/d/q")}}, nil)
	if len(a.Bands) != 2 || a.Bands[0] != (Band{Index: 0}) || a.Bands[1] != (Band{Index: 1}) {
		t.Fatalf("应该有两行，实际 %+v", a.Bands)
	}
	if g := findGroup(a, "x/d"); g == nil || g.Band != 1 || g.Min != 0 || g.Max != 1 {
		t.Fatalf("x/d 应该在第 1 行（它的包在层号 0 和 1），实际 %+v", g)
	}
	// 一个占行的模块都没有时只留一行：空图，或者全是孤岛包
	for _, a := range []*Architecture{
		Build(&schema.Graph{}, 1, nil),
		Build(&schema.Graph{Nodes: []schema.Node{pkg("m/alone", "alone")}}, 1, nil),
	} {
		if len(a.Bands) != 1 || a.Bands[0] != (Band{Index: 0}) {
			t.Fatalf("没有占行的模块时应该只留一行，实际 %+v", a.Bands)
		}
	}
}

// 旧排法下含入口的模块固定在第 0 行，要先定下来，其余模块再照公式算：上游里有入口模块的按第 0 行算。
//
// 图：入口 cmd/root 导入 internal/x 和 internal/z；x 导入另一个入口 cmd/tool 和 internal/y；cmd/tool 也导入 internal/y。
//
// internal/y 的上游是入口 cmd/tool 和 internal/x：cmd/tool 按第 0 行算，internal/y 就是第 2 行。
// 入口要是先按公式算（被 internal/x 用到，算到第 1 行）再改记第 0 行，internal/y 会落到第 3 行，第 2 行空着。
// 这个图里没有一对一：cmd/root 和 internal/x 的下游都不止一个，internal/y 的上游也不止一个。
func TestPinEntriesFixesEntryRowsFirst(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/cmd/root", "cmd", "root"), pkg("m/cmd/tool", "cmd", "tool"),
		pkg("m/internal/x", "internal", "x"), pkg("m/internal/z", "internal", "z"), pkg("m/internal/y", "internal", "y"),
	}, Edges: []schema.Edge{
		imp("m/cmd/root", "m/internal/x"), imp("m/cmd/root", "m/internal/z"),
		imp("m/internal/x", "m/cmd/tool"), imp("m/internal/x", "m/internal/y"), imp("m/cmd/tool", "m/internal/y"),
	}, Entries: []string{"package:m/cmd/root", "package:m/cmd/tool"}}

	pinned := BuildWith(g, 1, nil, Options{PinEntries: true})
	for path, band := range map[string]int{"cmd/root": 0, "cmd/tool": 0, "internal/x": 1, "internal/z": 1, "internal/y": 2} {
		if got := findGroup(pinned, path).Band; got != band {
			t.Errorf("旧排法下 %s 应该在第 %d 行，实际第 %d 行", path, band, got)
		}
	}
	if len(pinned.Bands) != 3 {
		t.Fatalf("旧排法下应该一共 3 行、行号连着编，实际 %d", len(pinned.Bands))
	}
	for _, e := range pinned.Edges {
		if e.Violation {
			t.Errorf("旧排法下不该有违规边：%+v", e)
		}
	}
	assertRowsFollowModuleGraph(t, pinned, true)

	// 默认：入口照普通规则排。cmd/tool 被 internal/x 用到，落到第 1 行；internal/y 的上游里最高的是它，所以是第 3 行
	a := Build(g, 1, nil)
	for path, band := range map[string]int{"cmd/root": 0, "internal/x": 1, "internal/z": 1, "cmd/tool": 2, "internal/y": 3} {
		if got := findGroup(a, path).Band; got != band {
			t.Errorf("%s 应该在第 %d 行，实际第 %d 行", path, band, got)
		}
	}
	assertRowsFollowModuleGraph(t, a, false)
	for seed := int64(1); seed <= 8; seed++ {
		assertSame(t, pinned, BuildWith(permuted(g, seed), 1, nil, Options{PinEntries: true}))
		assertSame(t, a, Build(permuted(g, seed), 1, nil))
	}
}

// 互相依赖要两个方向都有运行时的导入才算，两条都标 mutual；一个方向只有仅类型的导入时，两条都不标。
// 图：自定义分组「甲」「乙」（各两个包，人定的不拆），top 都导入；乙 -> 甲 是运行时的导入，甲 -> 乙 只有仅类型的导入。
func TestMutualNeedsRuntimeEdgesInBothDirections(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/top", "top"),
		pkg("m/x/one/a", "x", "one", "a"), pkg("m/x/one/b", "x", "one", "b"), pkg("m/y/one/c", "y", "one", "c"), pkg("m/y/one/d", "y", "one", "d"),
	}, Edges: []schema.Edge{
		imp("m/top", "m/x/one/a"), imp("m/top", "m/y/one/c"), imp("m/y/one/d", "m/x/one/b"), typeImp("m/x/one/a", "m/y/one/c"),
	}}
	mutual := func(a *Architecture) map[string]bool {
		out := map[string]bool{}
		for _, e := range a.Edges {
			out[e.From+" -> "+e.To] = e.Mutual
		}
		return out
	}
	splits := []Split{{Name: "甲", Packages: []string{"m/x/one/a", "m/x/one/b"}}, {Name: "乙", Packages: []string{"m/y/one/c", "m/y/one/d"}}}
	a := Build(g, 1, splits)
	if got := mutual(a); got["#甲 -> #乙"] || got["#乙 -> #甲"] {
		t.Fatalf("一个方向只有仅类型的导入，两条都不该标互引，实际 %v", got)
	}
	for _, e := range a.Edges {
		if e.From == "#甲" && (e.To != "#乙" || e.Count != 0 || e.TypeCount != 1) {
			t.Fatalf("甲 -> 乙 应该只有仅类型的导入（不算上下游），实际 %+v", e)
		}
	}
	assertRowsFollowModuleGraph(t, a, false)

	// 再加一条运行时的导入，两个方向都有了：两条都标
	both := *g
	both.Nodes = append(append([]schema.Node(nil), g.Nodes...), pkg("m/x/one/e", "x", "one", "e"))
	splits[0].Packages = append(splits[0].Packages, "m/x/one/e")
	both.Edges = append(append([]schema.Edge(nil), g.Edges...), imp("m/x/one/e", "m/y/one/c"))
	b := Build(&both, 1, splits)
	if got := mutual(b); !got["#甲 -> #乙"] || !got["#乙 -> #甲"] {
		t.Fatalf("两个方向都有运行时的导入，两条都该标互引，实际 %v", got)
	}
}

// randomGraph 造一张随机图：包落在十来个目录里，包和包之间随机连运行时的边和仅类型的边（会有环），
// 一部分图声明程序入口、库入口，一部分带自定义分组。只给下面两个随机图测试用。
func randomGraph(seed int64) (g *schema.Graph, splits []Split) {
	r := rand.New(rand.NewSource(seed))
	dirs := []string{"a", "b", "c/d", "c/e", "f/g/h", "scripts", "scripts/release", "x y", "zz", "q/r", "q/r/s", "k"}
	n := 20 + r.Intn(40)
	names := make([]string, 0, n)
	g = &schema.Graph{}
	for i := 0; i < n; i++ {
		d := dirs[r.Intn(len(dirs))]
		id := "m/" + d + "/p" + fmt.Sprint(i)
		names = append(names, id)
		g.Nodes = append(g.Nodes, pkgAt(id, d, strings.Split(d, "/")...))
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if i == j || r.Float64() >= 0.07 {
				continue
			}
			e := imp(names[i], names[j])
			if r.Float64() < 0.15 {
				e.TypeOnly = true
			}
			g.Edges = append(g.Edges, e)
		}
	}
	if seed%3 == 0 {
		for k := 0; k < 1+r.Intn(2); k++ {
			var ps []string
			for x := 0; x < 1+r.Intn(3); x++ {
				ps = append(ps, names[r.Intn(n)])
			}
			splits = append(splits, Split{Name: fmt.Sprintf("组%d", k), Packages: ps})
		}
	}
	if seed%2 == 0 {
		for i := 0; i < 1+r.Intn(3); i++ {
			g.Entries = append(g.Entries, "package:"+names[r.Intn(n)])
		}
	}
	if seed%4 == 0 {
		for i := 0; i < 1+r.Intn(4); i++ {
			g.LibEntries = append(g.LibEntries, "package:"+names[r.Intn(n)])
		}
	}
	return g, splits
}

// 随机图上的性质检查，两种排法各走一遍：
//   - 同图重算、打乱输入，结果逐字节一样；
//   - 行按模块图排（assertRowsFollowModuleGraph），包不丢、不重；
//   - 没标违规的运行时的边都严格往下指，旧排法下导入入口模块的除外；
//   - 一对一合并做到了头：还留着的一对一，只能是自定义分组、两个模块之间有拿掉的方向、或者并完排不到下游上面的。
func TestRandomGraphsFollowTheRules(t *testing.T) {
	left := 0
	for seed := int64(1); seed <= 150; seed++ {
		g, splits := randomGraph(seed)
		// 和 Build 一样的口径：运行时的依赖、拿掉的方向
		byPath := map[string]schema.Node{}
		deps := map[string][]string{}
		typeDeps := map[string][]string{}
		for _, n := range g.Nodes {
			byPath[n.Pkg] = n
		}
		for _, e := range g.Edges {
			f, _ := cutPrefix(e.From, "package:")
			tt, _ := cutPrefix(e.To, "package:")
			if _, ok := byPath[f]; !ok {
				continue
			}
			if _, ok := byPath[tt]; !ok {
				continue
			}
			if e.TypeOnly {
				typeDeps[f] = append(typeDeps[f], tt)
			} else {
				deps[f] = append(deps[f], tt)
			}
		}
		var pkgs []schema.Node
		for _, n := range g.Nodes {
			pkgs = append(pkgs, n)
		}
		roots := map[string]bool{}
		for p := range resolveDeclared(g.Entries, pkgs, byPath) {
			roots[p] = true
		}
		for p := range resolveDeclared(g.LibEntries, pkgs, byPath) {
			roots[p] = true
		}
		names := make([]string, 0, len(pkgs))
		for _, n := range pkgs {
			names = append(names, n.Pkg)
		}
		_, _, dropped := carveComponents(stronglyConnected(names, deps), deps, dirsOf(pkgs), roots, reachableFrom(roots, deps))
		layerDeps := removeEdges(deps, dropped)

		for _, pin := range []bool{false, true} {
			opts := Options{PinEntries: pin}
			want := BuildWith(g, 5, splits, opts)
			assertSame(t, want, BuildWith(g, 5, splits, opts))
			assertSame(t, want, BuildWith(permuted(g, seed), 5, splits, opts))
			assertRowsFollowModuleGraph(t, want, pin)
			owner := map[string]bool{}
			for _, gr := range want.Groups {
				for _, p := range gr.Packages {
					if owner[p] {
						t.Fatalf("seed %d：包 %s 在两个模块里", seed, p)
					}
					owner[p] = true
				}
			}
			if len(owner) != len(g.Nodes) {
				t.Fatalf("seed %d：有包没落在模块里：%d 个包，模块里 %d 个", seed, len(g.Nodes), len(owner))
			}
			// 没标违规的运行时的边严格往下指
			for _, e := range want.Edges {
				gf, gt := findGroup(want, e.From), findGroup(want, e.To)
				if e.Count == 0 || gf.Band < 0 || gt.Band < 0 {
					continue
				}
				if !e.Violation && gf.Band >= gt.Band && !(pin && hasEntryPkg(entryPkgsOf(want), gt)) {
					t.Fatalf("seed %d pin=%v：没标违规的边不是往下指的：%+v", seed, pin, e)
				}
			}
			// 一对一合并做到了头
			m := moduleGraphOf(want.Groups, layerDeps)
			for a := range want.Groups {
				if !m.layered[a] || want.Groups[a].Manual || len(m.down[a]) != 1 {
					continue
				}
				b := m.down[a][0]
				if want.Groups[b].Manual || len(m.up[b]) != 1 || forcedBetween(want.Groups, m.owner, dropped, a, b) {
					continue
				}
				deep := min(want.Groups[a].Min, want.Groups[b].Min)
				blocked := false
				for _, s := range [][]int{m.down[a], m.down[b]} {
					for _, d := range s {
						if d != a && d != b && deep <= want.Groups[d].Min {
							blocked = true
						}
					}
				}
				if !blocked {
					t.Fatalf("seed %d pin=%v：%s 和 %s 还是一对一，却没有并：%+v / %+v", seed, pin, want.Groups[a].Path, want.Groups[b].Path, want.Groups[a], want.Groups[b])
				}
				left++
			}
		}
	}
	if left == 0 {
		t.Fatal("这些随机图没有碰到「一对一是被拿掉的方向或者深浅挡住的」，下面这条检查没被测到")
	}
}
