package arch

import (
	"reflect"
	"sort"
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

// 只有一个包的组用包自己的路径当键和名字：groupKeyOf 只取前两段，
// 不这样的话 plugins/internal/treelang 在图上显示成「internal」，包名反而看不见。
func TestSingletonGroupNamedByPackage(t *testing.T) {
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/plugins/internal/treelang", "plugins", "internal", "treelang"),
		pkg("m/engine/cmd/fathomctl", "engine", "cmd", "fathomctl"),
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
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/plugins/internal/treelang", "plugins", "internal", "treelang"),
		pkg("m/plugins/internal/other", "plugins", "internal", "other"),
	}}, 1, nil)
	g := findGroup(a, "plugins/internal")
	if g == nil || len(g.Packages) != 2 {
		t.Fatalf("两个包应该还在 plugins/internal 里，现有的组：%v", paths(a))
	}
}

// 自定义分组先抠出来，再轮到自动拆分：
//   - 抠出来的包从原来的模块里消失，组成路径是「#名字」的新模块；
//   - 它跨的层数再多也不拆（包是人指定的）；
//   - 剩下的包照常自动拆分，这里剩下的跨度不大，就还是原来一个模块。
//
// 图：tool/x 里 aa 在第 0 层，bb 依赖 aa，dd 依赖 bb，cc 不依赖谁，ee 依赖 base 里的 p2（第 3 层）。
// 不抠的话 tool/x 跨 0~3 层，一定会被按层拆开。抠走 aa、ee 之后，剩下的跨 0~2 层，不用拆。
func TestCustomGroupIsCarvedBeforeAutoSplit(t *testing.T) {
	a := Build(&schema.Graph{
		Nodes: []schema.Node{
			pkg("m/tool/x/aa", "tool", "x", "aa"), pkg("m/tool/x/bb", "tool", "x", "bb"), pkg("m/tool/x/cc", "tool", "x", "cc"),
			pkg("m/tool/x/dd", "tool", "x", "dd"), pkg("m/tool/x/ee", "tool", "x", "ee"),
			pkg("m/base/p0", "base", "p0"), pkg("m/base/p1", "base", "p1"), pkg("m/base/p2", "base", "p2"),
		},
		Edges: []schema.Edge{
			imp("m/tool/x/bb", "m/tool/x/aa"), imp("m/tool/x/dd", "m/tool/x/bb"),
			imp("m/tool/x/ee", "m/base/p2"), imp("m/base/p2", "m/base/p1"), imp("m/base/p1", "m/base/p0"),
		},
	}, 1, []Split{{Name: "核心", Packages: []string{"m/tool/x/aa", "m/tool/x/ee"}}})

	c := findGroup(a, "#核心")
	if c == nil {
		t.Fatalf("应该有自定义分组 #核心，现有的组：%v", paths(a))
	}
	if !c.Manual || c.Name != "核心" || len(c.Packages) != 2 || c.Min != 0 || c.Max != 3 {
		t.Fatalf("#核心 应该是不拆的 2 个包、跨 0~3 层，实际 %+v", *c)
	}
	rest := findGroup(a, "tool/x")
	if rest == nil || len(rest.Packages) != 3 || rest.Min != 0 || rest.Max != 2 {
		t.Fatalf("tool/x 里应该剩下 bb、cc、dd，跨 0~2 层，现有的组：%v", paths(a))
	}
	got := paths(a)
	sort.Strings(got)
	if want := []string{"#核心", "base/p0", "base/p1", "base/p2", "tool/x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("剩下的包跨度不大，不该再被自动拆开。应该是 %v，实际 %v", want, got)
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
	// 抠走 aa 之后，tool/x 剩下的包跨 0~3 层，被自动拆成四片（tool/x/bb、cc、dd、ee，各一个包）。
	// 来源 tool/x 只连一根，四片一样大，连到路径排在最前的那片；另一个来源是 ent/x
	if got := c.Splits[0].Origins; !reflect.DeepEqual(got, []string{"ent/x", "tool/x/bb"}) {
		t.Fatalf("丁 的来源应该是 ent/x、tool/x/bb，实际 %v；现有的组 %v", got, paths(c))
	}

	// 整个目录只有这一个包、还被拿走了：没有来源
	b := Build(&schema.Graph{Nodes: []schema.Node{pkg("m/tool/x/aa", "tool", "x", "aa")}}, 1,
		[]Split{{Name: "丙", Packages: []string{"m/tool/x/aa"}}})
	if len(b.Splits) != 1 || len(b.Splits[0].Origins) != 0 {
		t.Fatalf("丙 不该有来源，实际 %+v", b.Splits)
	}
}

// 对照用的分层规则（从入口往下数）：入口都在最上面，不管它往下依赖多深；
// 既没有上游也没有下游的包不算入口，放到最底下。
func TestLayerFromEntryPutsEntriesOnTop(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e1", "e1"), pkg("m/a", "a"), pkg("m/b", "b"), pkg("m/e2", "e2"), pkg("m/c", "c"), pkg("m/x", "x"),
	}, Edges: []schema.Edge{imp("m/e1", "m/a"), imp("m/a", "m/b"), imp("m/e2", "m/c")}}

	// 默认规则：e1 往下依赖两层，在最上面；e2 只往下依赖一层，被排到了第二层
	base := Build(g, 1, nil)
	if findGroup(base, "e1").Band != 0 || findGroup(base, "e2").Band != 1 {
		t.Fatalf("默认规则下 e1 应该在第 0 层、e2 在第 1 层，实际第 %d、%d 层", findGroup(base, "e1").Band, findGroup(base, "e2").Band)
	}
	// 试验规则：两个入口并列在最上面；a、c 在第二层；b 在第三层；孤立的 x 在最底下
	entry := BuildWith(g, 1, nil, LayerFromEntry)
	for name, band := range map[string]int{"e1": 0, "e2": 0, "a": 1, "c": 1, "b": 2, "x": 3} {
		if got := findGroup(entry, name).Band; got != band {
			t.Errorf("%s 应该在第 %d 层，实际第 %d 层", name, band, got)
		}
	}
}

// 从入口往下数时不按层拆：一个模块里的包散在好几层也还是一个框，整个框沉到它被用到的最深处，
// 用它的模块就都在它上面。默认规则下同一个模块因为包的依赖深度不同，会被按层拆成三片。
func TestLayerFromEntryKeepsModuleWholeAndSinksIt(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"), pkg("m/mid", "mid"), pkg("m/n", "n"), pkg("m/o", "o"),
		pkg("m/tool/x/p", "tool", "x", "p"), pkg("m/tool/x/q", "tool", "x", "q"), pkg("m/tool/x/r", "tool", "x", "r"),
	}, Edges: []schema.Edge{
		imp("m/e", "m/tool/x/p"), imp("m/e", "m/mid"), imp("m/mid", "m/tool/x/q"), imp("m/mid", "m/n"),
		imp("m/tool/x/q", "m/n"), imp("m/n", "m/o"), imp("m/o", "m/tool/x/r"),
	}}

	base := Build(g, 1, nil)
	if findGroup(base, "tool/x") != nil || findGroup(base, "tool/x/q") == nil {
		t.Fatalf("默认规则下 tool/x 的包依赖深度不同（0、1、3），应该被按层拆开，现有的组：%v", paths(base))
	}

	entry := BuildWith(g, 1, nil, LayerFromEntry)
	// 不按层拆：p 和 r 还在一个框里。q 依赖 n，而整个框排在 n 的下面，箭头会是往上指的，
	// 所以 q 被单独拆了出去（见 splitUpward），落在 n 的同一层
	g2 := findGroup(entry, "tool/x")
	if g2 == nil || len(g2.Packages) != 2 || findGroup(entry, "tool/x/q") == nil {
		t.Fatalf("tool/x 应该剩 p、r 两个包，q 单独一组，现有的组：%v", paths(entry))
	}
	// p 被入口直接用到，r 只在最深的那条链上被用到：框跟着最深的那个走，落在 o 的下面。
	// q 拆出去以后自己占了一层（第 2 层，和 n 同层），所以一共 6 层
	if g2.Band != 5 || findGroup(entry, "e").Band != 0 || findGroup(entry, "o").Band != 4 || findGroup(entry, "tool/x/q").Band != 2 {
		t.Fatalf("tool/x 应该沉到第 5 层（在 o 的下面），q 在第 2 层，入口在第 0 层，o 在第 4 层；实际 tool/x 第 %d 层、q 第 %d 层、e 第 %d 层、o 第 %d 层",
			g2.Band, findGroup(entry, "tool/x/q").Band, findGroup(entry, "e").Band, findGroup(entry, "o").Band)
	}
	assertNoUpward(t, entry)
	// 每个包自己的层号照旧给页面：层号越大越靠近入口，模块视图靠它排组内的上下
	for p, want := range map[string]int{"m/tool/x/r": 0, "m/tool/x/q": 3, "m/tool/x/p": 4, "m/e": 5} {
		if got := entry.PkgLayer[p]; got != want {
			t.Errorf("%s 的层号应该是 %d，实际 %d", p, want, got)
		}
	}
}

// 单向的反向依赖也要拆：模块 a 整体排在 b 的下面（a 里的 a1 被用得很深），a 里的 a2 却依赖 b。
// 互相依赖的那条规则管不到这种只有一边依赖的，所以单独有一步：把 a2 从 a 里拆出来，它被用的深度比 b 浅，落在 b 的上面。
func TestLayerFromEntrySplitsPackagesThatPointUpward(t *testing.T) {
	g := &schema.Graph{Nodes: []schema.Node{
		pkg("m/e", "e"), pkg("m/m1", "m1"), pkg("m/m2", "m2"), pkg("m/m3", "m3"),
		pkg("m/a/x/a1", "a", "x", "a1"), pkg("m/a/x/a2", "a", "x", "a2"), pkg("m/b/b1", "b"),
	}, Edges: []schema.Edge{
		imp("m/e", "m/m1"), imp("m/m1", "m/m2"), imp("m/m2", "m/m3"), imp("m/m3", "m/a/x/a1"),
		imp("m/e", "m/a/x/a2"), imp("m/a/x/a2", "m/b/b1"),
	}}
	entry := BuildWith(g, 1, nil, LayerFromEntry)
	// a1 被用得最深，a 这个框沉到最底下；a2 依赖 b，拆出去以后落在 b 的上面
	if a := findGroup(entry, "a/x"); a == nil || len(a.Packages) != 1 || a.Packages[0] != "m/a/x/a1" || a.Band != 4 {
		t.Fatalf("a/x 应该只剩 a1、在第 4 层，实际 %+v", a)
	}
	if a2 := findGroup(entry, "a/x/a2"); a2 == nil || a2.Band != 1 {
		t.Fatalf("a2 应该被拆成 a/x/a2、在第 1 层，现有的组：%v", paths(entry))
	}
	if b := findGroup(entry, "b"); b.Band != 2 {
		t.Fatalf("b 应该在第 2 层，实际第 %d 层", b.Band)
	}
	assertNoUpward(t, entry)
}

// assertNoUpward 断言没有往上指的模块级依赖：每条边的箭头都从上面的层指向下面的层，或者同层。
func assertNoUpward(t *testing.T, a *Architecture) {
	t.Helper()
	band := make(map[string]int, len(a.Groups))
	for _, g := range a.Groups {
		band[g.Path] = g.Band
	}
	for _, e := range a.Edges {
		if band[e.From] > band[e.To] {
			t.Errorf("%s（第 %d 层）-> %s（第 %d 层）是往上指的", e.From, band[e.From], e.To, band[e.To])
		}
	}
}

// 拆出来的单包组叫包自己的路径，不丢中间的目录：internal/app/turnadapter/tool 不能被叫成 internal/app/tool。
// 图：app 里的 turnadapter/tool 依赖 lib/dep，lib/dep 又依赖 app 里的另一个包，两个模块互引，tool 被单独拆出来。
func TestSplitSinglePackagePieceKeepsMiddleDirs(t *testing.T) {
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/internal/app/aaa", "internal", "app", "aaa"),
		pkg("m/internal/app/turnadapter/tool", "internal", "app", "turnadapter", "tool"),
		pkg("m/internal/lib/dep", "internal", "lib", "dep"),
	}, Edges: []schema.Edge{
		imp("m/internal/app/turnadapter/tool", "m/internal/lib/dep"),
		imp("m/internal/lib/dep", "m/internal/app/aaa"),
	}}, 1, nil)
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
	a := Build(&schema.Graph{Nodes: []schema.Node{
		pkg("m/internal/app", "internal", "app"),
		pkg("m/internal/app/turnadapter/tool", "internal", "app", "turnadapter", "tool"),
		pkg("m/internal/lib/dep", "internal", "lib", "dep"),
	}, Edges: []schema.Edge{
		imp("m/internal/app", "m/internal/lib/dep"),
		imp("m/internal/lib/dep", "m/internal/app/turnadapter/tool"),
	}}, 1, nil)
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

func paths(a *Architecture) []string {
	out := make([]string, 0, len(a.Groups))
	for _, g := range a.Groups {
		out = append(out, g.Path)
	}
	return out
}
