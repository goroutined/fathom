package view

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/arch"
	"github.com/goroutined/fathom/schema"
)

// 四个包排成菱形：a 依赖 b 和 c，b、c 都依赖 d。a 在第 0 层，b、c 在第 1 层，d 在第 2 层。
// 验证两件事：包的层号和页面的编号方向一致；文本里有 Agent 要用的那几样信息。
// 不用一条链：A 只导入 B、B 只被 A 导入的一对模块会被引擎并成一个（见 arch 的 mergePairs），一条链只剩一层。
func TestArchitectureText(t *testing.T) {
	pkg := func(name string) schema.Node {
		return schema.Node{ID: "package:m/" + name, Kind: schema.KindPackage, Pkg: "m/" + name, Group: []string{name}}
	}
	g := &schema.Graph{
		Lang:   "go",
		Module: "m",
		Nodes:  []schema.Node{pkg("a"), pkg("b"), pkg("c"), pkg("d")},
		Edges: []schema.Edge{
			{From: "package:m/a", To: "package:m/b", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/a", To: "package:m/c", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/b", To: "package:m/d", Kind: schema.EdgeImports, Count: 2},
			{From: "package:m/c", To: "package:m/d", Kind: schema.EdgeImports, Count: 1},
		},
	}
	a := Architecture(t.TempDir(), g)

	bands := PackageBands(a)
	if bands["m/a"] != 0 || bands["m/b"] != 1 || bands["m/c"] != 1 || bands["m/d"] != 2 {
		t.Fatalf("层号应该是 a 0、b 和 c 1、d 2，实际 %v", bands)
	}

	text := ArchitectureText(a, ArchTextOptions{Repo: "/r", Lang: g.Lang, Module: g.Module})
	for _, want := range []string{
		"仓库 /r   语言 go",
		"模块 4   层 3",
		"第 0 层  a",
		"第 2 层  d",
		"包：a", // 包路径去掉了主模块前缀
		"a -> b   1",
		"b -> d   1", // 同一对包之间导入多次只算一对
	} {
		if !strings.Contains(text, want) {
			t.Errorf("文本里缺少 %q\n%s", want, text)
		}
	}

	// 开头那句说明层号怎么来的：默认排法没人依赖的模块在第 0 层，旧排法（-pin-entries）入口固定在第 0 层，各说各的
	const head = "模块 4   层 3（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）\n"
	if !strings.Contains(text, head) {
		t.Errorf("开头应该说明层号怎么算的，缺少 %q:\n%s", head, text)
	}
	pinned := ArchitectureText(a, ArchTextOptions{Repo: "/r", Lang: g.Lang, Module: g.Module, PinEntries: true})
	if want := "模块 4   层 3（每个模块只占一层：入口固定在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）\n"; !strings.Contains(pinned, want) {
		t.Errorf("旧排法下开头应该说明入口固定在第 0 层，缺少 %q:\n%s", want, pinned)
	}
	// 排法的开关只改开头这一句
	if want := strings.Replace(text, "没人依赖它的模块在第 0 层，", "入口固定在第 0 层，", 1); pinned != want {
		t.Errorf("排法的开关只该改开头那一句。得到：\n%s\n想要：\n%s", pinned, want)
	}
}

// 标注文件里对不上任何模块或层的名字要点出来：代码变了拆法会跟着变，旧名字看着像生效了，其实没有。
func TestStaleAnnotationsAreReported(t *testing.T) {
	repo := t.TempDir()
	path := filepath.Join(repo, ".fathom", "architecture.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// 四个包 a、b、c、d 排成菱形，分三层；这里写的 gone 和第 9 层都早就不存在了
	anno := "bands:\n  \"9\": 早就没有的层\n  \"0\": 入口\n" +
		"groups:\n  gone/pkg:\n    label: 早就没有的模块\n  a:\n    label: 甲\n"
	if err := os.WriteFile(path, []byte(anno), 0o644); err != nil {
		t.Fatal(err)
	}

	pkg := func(name string) schema.Node {
		return schema.Node{ID: "package:m/" + name, Kind: schema.KindPackage, Pkg: "m/" + name, Group: []string{name}}
	}
	g := &schema.Graph{Lang: "go", Module: "m",
		Nodes: []schema.Node{pkg("a"), pkg("b"), pkg("c"), pkg("d")},
		Edges: []schema.Edge{
			{From: "package:m/a", To: "package:m/b", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/a", To: "package:m/c", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/b", To: "package:m/d", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/c", To: "package:m/d", Kind: schema.EdgeImports, Count: 1},
		}}
	a := Architecture(repo, g)
	found := false
	for _, grp := range a.Groups {
		if grp.Path == "a" {
			found = grp.Label == "甲"
		}
	}
	if !found {
		t.Fatalf("测试前提不对：对得上模块的标注应该照常生效")
	}
	stale := StaleAnnotations(repo, a)
	if len(stale) != 2 || stale[0] != "gone/pkg" || stale[1] != "层 9" {
		t.Errorf("应该正好列出对不上的两个键，得到 %v", stale)
	}
	text := ArchitectureText(a, ArchTextOptions{Repo: repo, Lang: g.Lang, Module: g.Module, Stale: stale})
	for _, want := range []string{"标注提醒", "2 个名字对不上任何模块或层", "gone/pkg、层 9", "groups[].path"} {
		if !strings.Contains(text, want) {
			t.Errorf("文本里缺少 %q\n%s", want, text)
		}
	}
	if plain := ArchitectureText(a, ArchTextOptions{Repo: repo, Lang: g.Lang, Module: g.Module}); strings.Contains(plain, "标注提醒") {
		t.Errorf("没有对不上的键时不该出现提醒")
	}
}

// 一个模块只占一层：模块里的包不管自己的层号是多少，都算在模块那一层。
// 图：e 依赖 tool/x/p，p 依赖 tool/x/q，f 也依赖 q；p、q 同在 tool/x 里。按包算 q 比 p 深一层，
// 按模块算两个都在第 1 层（模块的上面是 e 和 f，两个模块都在第 0 层）。
// tool/x 有两个上游，不会和谁并成一个模块。
func TestPackageBandsFollowTheModule(t *testing.T) {
	g := &schema.Graph{
		Lang: "go",
		Nodes: []schema.Node{
			{ID: "package:m/e", Kind: schema.KindPackage, Pkg: "m/e", Group: []string{"e"}},
			{ID: "package:m/f", Kind: schema.KindPackage, Pkg: "m/f", Group: []string{"f"}},
			{ID: "package:m/tool/x/p", Kind: schema.KindPackage, Pkg: "m/tool/x/p", Group: []string{"tool", "x", "p"}},
			{ID: "package:m/tool/x/q", Kind: schema.KindPackage, Pkg: "m/tool/x/q", Group: []string{"tool", "x", "q"}},
		},
		Edges: []schema.Edge{
			{From: "package:m/e", To: "package:m/tool/x/p", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/f", To: "package:m/tool/x/q", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/tool/x/p", To: "package:m/tool/x/q", Kind: schema.EdgeImports, Count: 1},
		},
	}
	a := Architecture(t.TempDir(), g)
	// 测试前提：这两个包自己的层号不一样、在同一个模块里，不然说明不了「跟着模块走」
	if a.Package["m/tool/x/p"] == a.Package["m/tool/x/q"] {
		t.Fatalf("测试前提不对：p、q 自己的层号应该不一样，实际都是 %d", a.Package["m/tool/x/p"])
	}
	moduleBand := -2
	for _, g := range a.Groups {
		if g.Path == "tool/x" {
			moduleBand = g.Band
		}
	}
	if moduleBand != 1 {
		t.Fatalf("测试前提不对：模块 tool/x 应该在第 1 层，实际第 %d 层", moduleBand)
	}
	bands := PackageBands(a)
	for p, want := range map[string]int{"m/e": 0, "m/f": 0, "m/tool/x/q": 1, "m/tool/x/p": 1} {
		if bands[p] != want {
			t.Errorf("%s 应该在第 %d 层，实际第 %d 层", p, want, bands[p])
		}
	}
	for _, want := range []string{"第 0 层  e", "第 1 层  tool/x/p", "第 1 层  tool/x/q"} {
		if !strings.Contains(ArchitectureText(a, ArchTextOptions{Module: "m", WithPackages: true}), want) {
			t.Errorf("带包的文本里应该有 %q", want)
		}
	}
}

// 包的层号不看它自己的层号，也不看带上的锚点层号：一个模块只占一层，模块里的包都在这一层。
// 骨架手工拼，不经引擎：自定义分组 #adapter 的两个包自己的层号是 7 和 6，分组在第 5 层，两个包都算第 5 层；
// 从入口走不到的模块和孤岛包组的包照旧是 -1，不在任何模块里的包也是 -1。
func TestPackageBandsIgnorePackageLayers(t *testing.T) {
	a := &arch.Architecture{
		Bands: []arch.Band{{Index: 0}, {Index: 1}, {Index: 2}, {Index: 3}, {Index: 4}, {Index: 5}, {Index: 6}},
		Groups: []arch.Group{
			{Path: "#adapter", Packages: []string{"m/adapter/deep", "m/adapter/shallow"}, Min: 6, Max: 7, Band: 5, Manual: true},
			{Path: "internal/domain/core", Packages: []string{"m/internal/domain/core"}, Min: 6, Max: 6, Band: 6},
			{Path: "legacy", Packages: []string{"m/legacy/x"}, Band: -1, Unreachable: true},
			{Path: arch.IslandPath, Packages: []string{"m/isl"}, Band: -1, Island: true},
		},
		Package: map[string]int{
			"m/adapter/deep": 7, "m/adapter/shallow": 6, "m/internal/domain/core": 6,
			"m/legacy/x": -1, "m/isl": -1, "m/orphan": 3,
		},
	}
	for p, want := range map[string]int{
		"m/adapter/deep": 5, "m/adapter/shallow": 5, "m/internal/domain/core": 6,
		"m/legacy/x": -1, "m/isl": -1, "m/orphan": -1,
	} {
		if got := PackageBands(a)[p]; got != want {
			t.Errorf("%s 应该记成 %d，实际 %d", p, want, got)
		}
	}
	// 带包的文本里，同一个模块的包写在同一层
	text := ArchitectureText(a, ArchTextOptions{Module: "m", WithPackages: true})
	for _, want := range []string{
		"第 5 层  adapter/deep", "第 5 层  adapter/shallow", "第 6 层  internal/domain/core",
		"未连到入口  legacy/x", "不在任何层  isl", "不在任何层  orphan",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("带包的文本里应该有 %q:\n%s", want, text)
		}
	}

	// 被自定义分组点名了的孤岛包跟着分组走，不记成 -1；留在孤岛包组里的才是 -1
	named := &arch.Architecture{
		Groups: []arch.Group{
			{Path: "#组", Packages: []string{"m/isl/z"}, Band: 3, Manual: true},
			{Path: arch.IslandPath, Packages: []string{"m/isl/y"}, Band: -1, Island: true},
		},
		Package: map[string]int{"m/isl/z": -1, "m/isl/y": -1},
	}
	if bands := PackageBands(named); bands["m/isl/z"] != 3 || bands["m/isl/y"] != -1 {
		t.Errorf("被自定义分组点名的孤岛包应该跟着分组记成 3，留在孤岛包组的记成 -1，实际 %v", bands)
	}
}

// annotatedDiamond 造一份带标注的图：a 依赖 b 和 c，c 被人划进了自定义分组；b 和自定义分组都依赖 tool/x，
// tool/x 里 p 依赖 q。四个模块三层：a 第 0 层，b 和自定义分组第 1 层，tool/x 第 2 层。
// 不用一条链：一对一的两个模块会被引擎并成一个。标注文件给 a 起了名字，还留着一个对不上的键 tool/x/p。
func annotatedDiamond(t *testing.T) (*arch.Architecture, *schema.Graph, []string) {
	t.Helper()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".fathom"), 0o755); err != nil {
		t.Fatal(err)
	}
	anno := "bands:\n  \"0\": 入口\n  \"2\": 基础\ngroups:\n  a:\n    label: 甲\n    role: 对外的入口\n    note: 只做转发\n  tool/x/p:\n    label: 工具\nsplits:\n  自定义组:\n    - m/c\n"
	if err := os.WriteFile(filepath.Join(repo, ".fathom", "architecture.yaml"), []byte(anno), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := func(p string, group ...string) schema.Node {
		return schema.Node{ID: "package:" + p, Kind: schema.KindPackage, Pkg: p, Group: group}
	}
	imp := func(from, to string) schema.Edge {
		return schema.Edge{From: "package:" + from, To: "package:" + to, Kind: schema.EdgeImports, Count: 1}
	}
	g := &schema.Graph{Lang: "go", Module: "m",
		Nodes: []schema.Node{
			pkg("m/a", "a"), pkg("m/b", "b"), pkg("m/c", "c"),
			pkg("m/tool/x/p", "tool", "x", "p"), pkg("m/tool/x/q", "tool", "x", "q"),
		},
		Edges: []schema.Edge{
			imp("m/a", "m/b"), imp("m/a", "m/c"), imp("m/b", "m/tool/x/p"), imp("m/c", "m/tool/x/q"), imp("m/tool/x/p", "m/tool/x/q"),
		}}
	a := Architecture(repo, g)
	return a, g, StaleAnnotations(repo, a)
}

// golden 取出一段原样贴在测试里的输出。原样字符串为了好读，开头多了一个换行，去掉它。
func golden(s string) string { return strings.TrimPrefix(s, "\n") }

// 仓库里没有孤岛包时，文本和 JSON 由下面这三段金样守住：分层、模块、依赖、枢纽、循环依赖、标注提醒都在。
// 层是按模块算的：tool/x 在第 2 层，它的两个包都算第 2 层，不按包自己的层号分开（q 比 p 深一层）。
func TestOutputWithoutIslandsIsUnchanged(t *testing.T) {
	a, g, stale := annotatedDiamond(t)
	opt := ArchTextOptions{Repo: "/r", Lang: g.Lang, Module: g.Module, Stale: stale}
	if got := ArchitectureText(a, opt); got != golden(`
仓库 /r   语言 go
模块 4   层 3（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）

分层
  第 0 层  入口
  第 2 层  基础

模块
  第 0 层  甲（a）   包 1   被依赖 0   依赖 2
           角色：对外的入口
           备注：只做转发
           包：a
  第 1 层  b   包 1   被依赖 1   依赖 1
           包：b
  第 1 层  自定义组（自定义分组）   包 1   被依赖 1   依赖 1
           包：c
  第 2 层  tool/x   包 2   被依赖 3   依赖 1
           包：tool/x/p、tool/x/q

依赖（箭头从使用方指向被使用方，数字是两边有导入关系的「包对」数：一个包导入另一个包算一对）
  自定义组 -> tool/x   1
  a -> 自定义组   1
  a -> b   1
  b -> tool/x   1

枢纽（被依赖最多的包）
  tool/x/q（第 2 层）
  b（第 1 层）
  c（第 1 层）
  tool/x/p（第 2 层）

循环依赖
  无

标注提醒
  .fathom/architecture.yaml 里有 1 个名字对不上任何模块或层：tool/x/p
  代码变了拆法可能跟着变；现在的键以 fathomctl arch -json 的 groups[].path 和 bands[].index 为准
`) {
		t.Errorf("文本输出变了。得到：\n%s", got)
	}
	opt.WithPackages = true
	if got := ArchitectureText(a, opt); got != golden(`
仓库 /r   语言 go
模块 4   层 3（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）

分层
  第 0 层  入口
  第 2 层  基础

模块
  第 0 层  甲（a）   包 1   被依赖 0   依赖 2
           角色：对外的入口
           备注：只做转发
           包：a
  第 1 层  b   包 1   被依赖 1   依赖 1
           包：b
  第 1 层  自定义组（自定义分组）   包 1   被依赖 1   依赖 1
           包：c
  第 2 层  tool/x   包 2   被依赖 3   依赖 1
           包：tool/x/p、tool/x/q

依赖（箭头从使用方指向被使用方，数字是两边有导入关系的「包对」数：一个包导入另一个包算一对）
  自定义组 -> tool/x   1
  a -> 自定义组   1
  a -> b   1
  b -> tool/x   1

枢纽（被依赖最多的包）
  tool/x/q（第 2 层）
  b（第 1 层）
  c（第 1 层）
  tool/x/p（第 2 层）

循环依赖
  无

标注提醒
  .fathom/architecture.yaml 里有 1 个名字对不上任何模块或层：tool/x/p
  代码变了拆法可能跟着变；现在的键以 fathomctl arch -json 的 groups[].path 和 bands[].index 为准

包所在的层
  第 0 层  a
  第 1 层  b
  第 1 层  c
  第 2 层  tool/x/p
  第 2 层  tool/x/q
`) {
		t.Errorf("带包的文本输出变了。得到：\n%s", got)
	}
	b, err := json.MarshalIndent(ArchReport{Architecture: a, Repo: "/r", Lang: g.Lang, Module: g.Module, Stale: stale, Packages: PackageBands(a)}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b) + "\n"; got != golden(`
{
  "bands": [
    {
      "index": 0,
      "label": "入口"
    },
    {
      "index": 1
    },
    {
      "index": 2,
      "label": "基础"
    }
  ],
  "groups": [
    {
      "path": "a",
      "name": "a",
      "packages": [
        "m/a"
      ],
      "min": 3,
      "max": 3,
      "median": 3,
      "band": 0,
      "inDegree": 0,
      "outDegree": 2,
      "display": "a",
      "label": "甲",
      "role": "对外的入口",
      "note": "只做转发"
    },
    {
      "path": "#自定义组",
      "name": "自定义组",
      "packages": [
        "m/c"
      ],
      "min": 2,
      "max": 2,
      "median": 2,
      "band": 1,
      "inDegree": 1,
      "outDegree": 1,
      "display": "自定义组",
      "manual": true
    },
    {
      "path": "b",
      "name": "b",
      "packages": [
        "m/b"
      ],
      "min": 2,
      "max": 2,
      "median": 2,
      "band": 1,
      "inDegree": 1,
      "outDegree": 1,
      "display": "b"
    },
    {
      "path": "tool/x",
      "name": "x",
      "packages": [
        "m/tool/x/p",
        "m/tool/x/q"
      ],
      "min": 0,
      "max": 1,
      "median": 1,
      "band": 2,
      "inDegree": 3,
      "outDegree": 1,
      "display": "tool/x"
    }
  ],
  "edges": [
    {
      "from": "#自定义组",
      "to": "tool/x",
      "count": 1
    },
    {
      "from": "a",
      "to": "#自定义组",
      "count": 1
    },
    {
      "from": "a",
      "to": "b",
      "count": 1
    },
    {
      "from": "b",
      "to": "tool/x",
      "count": 1
    }
  ],
  "hubs": [
    "m/tool/x/q",
    "m/b",
    "m/c",
    "m/tool/x/p"
  ],
  "cycles": [],
  "splits": [
    {
      "name": "自定义组",
      "path": "#自定义组",
      "packages": [
        "m/c"
      ]
    }
  ],
  "pkgLayers": {
    "m/a": 3,
    "m/b": 2,
    "m/c": 2,
    "m/tool/x/p": 1,
    "m/tool/x/q": 0
  },
  "repo": "/r",
  "lang": "go",
  "module": "m",
  "packages": {
    "m/a": 0,
    "m/b": 1,
    "m/c": 1,
    "m/tool/x/p": 2,
    "m/tool/x/q": 2
  },
  "stale": [
    "tool/x/p"
  ]
}
`) {
		t.Errorf("JSON 输出变了。得到：\n%s", got)
	}
}

// 孤岛包不在任何层：文本里单独一小节，不写成「第 -1 层」；JSON 里它们的层号是 -1，不是最后一条带的下一条。
// 图：a 依赖 b 和 c，b、c 都依赖 d，三个模块两层；x、y 谁都不依赖、也没人依赖它们。z 也是这样的包，
// 但被人划进了自定义分组，分组里还有 d：分组上面有 b 和 c，在第 2 层，z 跟着它走。
func TestIslandPackagesAreNotALayer(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".fathom"), 0o755); err != nil {
		t.Fatal(err)
	}
	anno := "splits:\n  自定义组:\n    - m/isl/z\n    - m/d\n"
	if err := os.WriteFile(filepath.Join(repo, ".fathom", "architecture.yaml"), []byte(anno), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := func(p string, group ...string) schema.Node {
		return schema.Node{ID: "package:" + p, Kind: schema.KindPackage, Pkg: p, Group: group}
	}
	imp := func(from, to string) schema.Edge {
		return schema.Edge{From: "package:" + from, To: "package:" + to, Kind: schema.EdgeImports, Count: 1}
	}
	g := &schema.Graph{Lang: "go", Module: "m",
		Nodes: []schema.Node{
			pkg("m/a", "a"), pkg("m/b", "b"), pkg("m/c", "c"), pkg("m/d", "d"),
			pkg("m/isl/x", "isl", "x"), pkg("m/isl/y", "isl", "y"), pkg("m/isl/z", "isl", "z"),
		},
		Edges: []schema.Edge{imp("m/a", "m/b"), imp("m/a", "m/c"), imp("m/b", "m/d"), imp("m/c", "m/d")}}
	a := Architecture(repo, g)

	// a 第 0 层，b、c 第 1 层，装着 d 和 z 的自定义分组第 2 层；x、y 在孤岛包组里，没有层号。
	// z 自己是孤岛包，层号跟着所在的分组走
	for p, want := range map[string]int{
		"m/a": 0, "m/b": 1, "m/c": 1, "m/d": 2, "m/isl/z": 2, "m/isl/x": -1, "m/isl/y": -1,
	} {
		if got := PackageBands(a)[p]; got != want {
			t.Errorf("%s 应该记成 %d，实际 %d", p, want, got)
		}
	}

	opt := ArchTextOptions{Repo: "/r", Lang: g.Lang, Module: g.Module}
	text := ArchitectureText(a, opt)
	for _, want := range []string{
		"模块 4   层 3（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）\n孤岛包 2 个（不在任何层，不算在上面的模块数里）\n",
		"\n孤岛包（不在任何层：既不导入别的包，也没有别的包导入它）  包 2\n           包：isl/x、isl/y\n",
		"自定义组（自定义分组）", // z 在自定义分组里，照常列在模块中
		"包：d、isl/z",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("文本里缺少 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "-1") {
		t.Errorf("孤岛包不该被写成「第 -1 层」:\n%s", text)
	}
	// 小节排在分层模块后面、依赖前面
	island, deps := strings.Index(text, "\n孤岛包（"), strings.Index(text, "\n依赖（")
	if z := strings.Index(text, "包：d、isl/z"); island < z || island > deps {
		t.Errorf("孤岛包那一节应该排在分层模块后面、依赖前面:\n%s", text)
	}

	// 带包的文本：孤岛包排在最后，写成「不在任何层」
	opt.WithPackages = true
	if got := ArchitectureText(a, opt); !strings.HasSuffix(got,
		"  第 1 层  c\n  第 2 层  d\n  第 2 层  isl/z\n  不在任何层  isl/x\n  不在任何层  isl/y\n") || strings.Contains(got, "第 -1 层") {
		t.Errorf("「包所在的层」里孤岛包应该排在最后、写成不在任何层:\n%s", got)
	}

	b, err := json.MarshalIndent(ArchReport{Architecture: a, Repo: "/r", Lang: g.Lang, Module: g.Module, Packages: PackageBands(a)}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Groups   []arch.Group
		Packages map[string]int
	}
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"m/isl/x", "m/isl/y"} {
		if report.Packages[p] != -1 {
			t.Errorf("JSON 的 packages 里 %s 应该是 -1，实际 %d", p, report.Packages[p])
		}
	}
	// z 的层号等于它所在的自定义分组的 band；d 在同一个分组里，层号和 z 一样
	for _, g := range report.Groups {
		if g.Path == "#自定义组" && (report.Packages["m/isl/z"] != g.Band || report.Packages["m/d"] != g.Band) {
			t.Errorf("z 和 d 应该跟着自定义分组记成第 %d 层，实际 %d 和 %d", g.Band, report.Packages["m/isl/z"], report.Packages["m/d"])
		}
	}
	// groups 没有变：孤岛包组还是最后一个，带着 island 和 -1 的 band
	last := report.Groups[len(report.Groups)-1]
	if len(report.Groups) != 5 || last.Path != arch.IslandPath || !last.Island || last.Band != -1 || len(last.Packages) != 2 {
		t.Errorf("groups 不该因为这件事变化，最后一组实际 %+v", last)
	}
}

// 模块图上的环：两个自定义分组互相导入，拆分以后还连成环。文本里在「循环依赖」后面单独列出，并说明它只影响排行。
// 图：分组甲装着 x/a 和 y/c，分组乙装着 x/b 和 y/d；x/a 导入 y/d（甲导入乙），x/b 导入 x/a（乙导入甲）。
// 包这一层没有环，所以「循环依赖」那一节是空的；top 导入 x/a，环外有个上游，环排在第 1 层。
func TestModuleCyclesInText(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".fathom"), 0o755); err != nil {
		t.Fatal(err)
	}
	anno := "splits:\n  甲:\n    - m/x/a\n    - m/y/c\n  乙:\n    - m/x/b\n    - m/y/d\n"
	if err := os.WriteFile(filepath.Join(repo, ".fathom", "architecture.yaml"), []byte(anno), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := func(p string, group ...string) schema.Node {
		return schema.Node{ID: "package:" + p, Kind: schema.KindPackage, Pkg: p, Group: group}
	}
	imp := func(from, to string) schema.Edge {
		return schema.Edge{From: "package:" + from, To: "package:" + to, Kind: schema.EdgeImports, Count: 1}
	}
	g := &schema.Graph{Lang: "go", Module: "m",
		Nodes: []schema.Node{
			pkg("m/top", "top"), pkg("m/x/a", "x", "a"), pkg("m/x/b", "x", "b"), pkg("m/y/c", "y", "c"), pkg("m/y/d", "y", "d"),
		},
		Edges: []schema.Edge{imp("m/top", "m/x/a"), imp("m/x/a", "m/y/d"), imp("m/x/b", "m/x/a")}}
	a := Architecture(repo, g)

	// 测试前提：引擎报了一个模块之间的环，两个分组都占层
	if len(a.ModuleCycles) != 1 || len(a.ModuleCycles[0]) != 2 || len(a.Cycles) != 0 {
		t.Fatalf("测试前提不对：应该正好有一个模块之间的环、包这一层没有环，实际 %v / %v", a.ModuleCycles, a.Cycles)
	}

	text := ArchitectureText(a, ArchTextOptions{Repo: "/r", Lang: g.Lang, Module: g.Module})
	for _, want := range []string{
		"\n模块之间的环（互相导入、拆不开）\n  乙 <-> 甲\n",
		"环只影响排行：环里的模块排在同一层；依赖算不算违规照常判断。",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("文本里缺少 %q:\n%s", want, text)
		}
	}
	// 位置：紧跟在「循环依赖」那一节后面，不插到别的节中间；环里的两个分组排在同一层
	section := "\n模块之间的环（互相导入、拆不开）\n  乙 <-> 甲\n"
	if at := strings.Index(text, section); at < strings.Index(text, "\n循环依赖\n") || strings.Contains(text[at+len(section):], "\n循环依赖\n") {
		t.Errorf("模块之间的环应该排在循环依赖后面:\n%s", text)
	}
	var bands []int
	for _, grp := range a.Groups {
		if grp.Manual {
			bands = append(bands, grp.Band)
		}
	}
	if len(bands) != 2 || bands[0] != bands[1] || bands[0] != 1 {
		t.Errorf("环里的两个模块应该都排在第 1 层，实际 %v", bands)
	}

	// 没有模块之间的环时不打印这一节：手工拼的骨架和仓库里没有环的金样都守着这一点
	if plain := ArchitectureText(plainArch(), ArchTextOptions{Repo: "/r", Module: "m"}); strings.Contains(plain, "模块之间的环") {
		t.Errorf("没有模块之间的环时不该打印这一节:\n%s", plain)
	}
}

// plainArch 手工拼一份骨架，不经引擎：有层名、自定义分组、拆出来的片、互相依赖、反向依赖、
// 循环依赖、自定义分组里没生效的包。没有循环模块，也没有从入口走不到的模块。
func plainArch() *arch.Architecture {
	return &arch.Architecture{
		Bands: []arch.Band{{Index: 0, Label: "入口"}, {Index: 1}, {Index: 2, Label: "基础"}, {Index: 3}},
		Groups: []arch.Group{
			{Path: "tool/x", Name: "x", Display: "tool/x", Packages: []string{"m/tool/x/p", "m/tool/x/q"}, Min: 0, Max: 1, Median: 1, Band: 3, InDegree: 2, OutDegree: 1},
			{Path: "#自定义组", Name: "自定义组", Display: "自定义组", Packages: []string{"m/c"}, Min: 1, Max: 1, Median: 1, Band: 2, InDegree: 1, Manual: true, Role: "人定的"},
			{Path: "internal/app#1", Name: "app#1", Display: "internal/app#1", Packages: []string{"m/internal/app/b"}, Min: 2, Max: 2, Median: 2, Band: 1, InDegree: 1, OutDegree: 2},
			{Path: "a", Name: "a", Display: "a", Packages: []string{"m/a"}, Min: 3, Max: 3, Median: 3, Band: 0, OutDegree: 1, Label: "甲", Role: "对外的入口", Note: "只做转发"},
		},
		Edges: []arch.Edge{
			{From: "a", To: "internal/app#1", Count: 1},
			{From: "internal/app#1", To: "#自定义组", Count: 1},
			{From: "internal/app#1", To: "tool/x", Count: 1, Mutual: true},
			{From: "tool/x", To: "internal/app#1", Count: 1, Mutual: true},
			{From: "tool/x", To: "a", Count: 1, Violation: true},
		},
		Hubs:    []string{"m/tool/x/p", "m/tool/x/q"},
		Cycles:  [][]string{{"m/internal/app/b", "m/tool/x/p"}},
		Package: map[string]int{"m/a": 3, "m/internal/app/b": 2, "m/c": 1, "m/tool/x/p": 1, "m/tool/x/q": 0},
		Splits:  []arch.SplitState{{Name: "自定义组", Path: "#自定义组", Packages: []string{"m/c"}, Missing: []string{"m/gone"}}},
	}
}

// 两类模块都没有的骨架，文本输出由下面这两段金样守住。
// tool/x 在第 3 层，它的两个包都算第 3 层：层按模块算，不按包自己的层号分。
func TestOutputWithoutCycleOrUnreachableIsUnchanged(t *testing.T) {
	a := plainArch()
	opt := ArchTextOptions{Repo: "/r", Lang: "go", Module: "m", Stale: []string{"gone/pkg", "层 9"}}
	if got := ArchitectureText(a, opt); got != golden(`
仓库 /r   语言 go
模块 4   层 4（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）

分层
  第 0 层  入口
  第 2 层  基础

模块
  第 0 层  甲（a）   包 1   被依赖 0   依赖 1
           角色：对外的入口
           备注：只做转发
           包：a
  第 1 层  internal/app#1   包 1   被依赖 1   依赖 2
           包：internal/app/b
  第 2 层  自定义组（自定义分组）   包 1   被依赖 1   依赖 0
           角色：人定的
           包：c
  第 3 层  tool/x   包 2   被依赖 2   依赖 1
           包：tool/x/p、tool/x/q

依赖（箭头从使用方指向被使用方，数字是两边有导入关系的「包对」数：一个包导入另一个包算一对）
  a -> internal/app#1   1
  internal/app#1 -> 自定义组   1

互相依赖（两块的职责没切开）
  internal/app#1 <-> tool/x   1

反向依赖（依赖指向了更靠入口的模块，或者同层的两个模块之间有依赖。能拆的都拆掉了，这里列的是拆不掉的；旧排法 pin=1 下导入入口模块的边不算）
  tool/x -> a   1

枢纽（被依赖最多的包）
  tool/x/p（第 3 层）
  tool/x/q（第 3 层）

循环依赖
  internal/app/b -> tool/x/p

标注提醒
  .fathom/architecture.yaml 里有 2 个名字对不上任何模块或层：gone/pkg、层 9
  代码变了拆法可能跟着变；现在的键以 fathomctl arch -json 的 groups[].path 和 bands[].index 为准

自定义分组提醒
  自定义组：1 个包没生效（gone）
  没生效的包是仓库里已经没有的（删除、改名、挪走），或者被写进了排在前面的另一个分组；在 .fathom/architecture.yaml 的 splits 里改
`) {
		t.Errorf("文本输出变了。得到：\n%s", got)
	}
	opt.WithPackages = true
	if got := ArchitectureText(a, opt); got != golden(`
仓库 /r   语言 go
模块 4   层 4（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）

分层
  第 0 层  入口
  第 2 层  基础

模块
  第 0 层  甲（a）   包 1   被依赖 0   依赖 1
           角色：对外的入口
           备注：只做转发
           包：a
  第 1 层  internal/app#1   包 1   被依赖 1   依赖 2
           包：internal/app/b
  第 2 层  自定义组（自定义分组）   包 1   被依赖 1   依赖 0
           角色：人定的
           包：c
  第 3 层  tool/x   包 2   被依赖 2   依赖 1
           包：tool/x/p、tool/x/q

依赖（箭头从使用方指向被使用方，数字是两边有导入关系的「包对」数：一个包导入另一个包算一对）
  a -> internal/app#1   1
  internal/app#1 -> 自定义组   1

互相依赖（两块的职责没切开）
  internal/app#1 <-> tool/x   1

反向依赖（依赖指向了更靠入口的模块，或者同层的两个模块之间有依赖。能拆的都拆掉了，这里列的是拆不掉的；旧排法 pin=1 下导入入口模块的边不算）
  tool/x -> a   1

枢纽（被依赖最多的包）
  tool/x/p（第 3 层）
  tool/x/q（第 3 层）

循环依赖
  internal/app/b -> tool/x/p

标注提醒
  .fathom/architecture.yaml 里有 2 个名字对不上任何模块或层：gone/pkg、层 9
  代码变了拆法可能跟着变；现在的键以 fathomctl arch -json 的 groups[].path 和 bands[].index 为准

自定义分组提醒
  自定义组：1 个包没生效（gone）
  没生效的包是仓库里已经没有的（删除、改名、挪走），或者被写进了排在前面的另一个分组；在 .fathom/architecture.yaml 的 splits 里改

包所在的层
  第 0 层  a
  第 1 层  internal/app/b
  第 2 层  c
  第 3 层  tool/x/p
  第 3 层  tool/x/q
`) {
		t.Errorf("带包的文本输出变了。得到：\n%s", got)
	}
}

// cycleAndLostArch 手工拼一份三类模块都有的骨架：一个循环模块、两个从入口走不到的模块
// （old 所在的目录还有走得到的包，路径被占着，引擎在后面加了后缀）、一个孤岛包组；依赖里有仅为类型的。
func cycleAndLostArch() *arch.Architecture {
	cycle := arch.CyclePathPrefix + "lib"
	old := "old" + arch.UnreachableSuffix
	return &arch.Architecture{
		Bands: []arch.Band{{Index: 0}, {Index: 1}, {Index: 2}},
		Groups: []arch.Group{
			{Path: "cmd", Name: "cmd", Display: "cmd", Packages: []string{"m/cmd"}, Min: 3, Max: 3, Median: 3, Band: 0, OutDegree: 1},
			{Path: "svc", Name: "svc", Display: "svc", Packages: []string{"m/svc"}, Min: 2, Max: 2, Median: 2, Band: 1, InDegree: 1, OutDegree: 2},
			{Path: cycle, Name: "循环：lib、util", Display: "循环：lib、util", Packages: []string{"m/lib", "m/util"}, Min: 1, Max: 1, Median: 1, Band: 2, InDegree: 2, OutDegree: 1, Cycle: true},
			{Path: "legacy", Name: "未连到入口：legacy", Display: "未连到入口：legacy", Packages: []string{"m/legacy", "m/legacy/x"}, Band: -1, OutDegree: 1, Unreachable: true, Label: "遗留", Role: "还没接进来"},
			{Path: old, Name: "未连到入口：old", Display: "未连到入口：old", Packages: []string{"m/old"}, Band: -1, OutDegree: 2, Unreachable: true},
			{Path: arch.IslandPath, Name: arch.IslandName, Display: arch.IslandName, Packages: []string{"m/isl"}, Band: -1, Island: true},
		},
		Edges: []arch.Edge{
			{From: "cmd", To: "svc", Count: 1},
			{From: "svc", To: cycle, Count: 2, TypeCount: 3, Mutual: true},
			{From: cycle, To: "svc", Count: 1, Mutual: true},
			{From: "legacy", To: cycle, Count: 1},
			{From: old, To: "svc", TypeCount: 2},
			{From: cycle, To: "cmd", Count: 1, Violation: true},
		},
		Hubs:    []string{"m/lib", "m/legacy"},
		Cycles:  [][]string{{"m/lib", "m/util"}},
		Package: map[string]int{"m/cmd": 3, "m/svc": 2, "m/lib": 1, "m/util": 1, "m/old": -1, "m/legacy": -1, "m/legacy/x": -1, "m/isl": -1},
	}
}

// 循环模块照常列在它那一层，行尾带 [循环]；从入口走不到的模块单独一小节，不写成「第 -1 层」；
// 仅为类型的依赖在依赖清单里标出来。
func TestCycleAndUnreachableModulesInText(t *testing.T) {
	a := cycleAndLostArch()
	opt := ArchTextOptions{Repo: "/r", Lang: "go", Module: "m"}
	text := ArchitectureText(a, opt)
	for _, want := range []string{
		"模块 3，未连到入口 2   层 3（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）\n其中循环模块 1 个\n孤岛包 1 个（不在任何层，不算在上面的模块数里）\n",
		"  第 2 层  循环：lib、util   包 2   被依赖 2   依赖 1   [循环]\n           包：lib、util\n",
		"\n[循环] 行尾带这个标记的模块，里面的包跨目录互相依赖，拆不开。\n",
		"\n未连到入口（从任何入口都走不到）  模块 2\n" +
			"  遗留（legacy）   包 2   导入 循环：lib、util\n           角色：还没接进来\n           包：legacy、legacy/x\n" +
			"  old   包 1   导入 svc\n",
		"\n孤岛包（不在任何层：既不导入别的包，也没有别的包导入它）  包 1\n",
		"算一对；「仅类型 N」是只为类型导入的「包对」数，例如 TS 的 import type，运行时并不存在）\n",
		"  未连到入口：legacy -> 循环：lib、util   1\n",
		"  未连到入口：old -> svc   0（仅类型 2）\n",
		"  svc <-> 循环：lib、util   2（仅类型 3）\n",
		"  legacy（未连到入口）\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("文本里缺少 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "-1") {
		t.Errorf("不该出现「第 -1 层」:\n%s", text)
	}
	// 几块的先后：分层模块、[循环] 的说明、未连到入口、孤岛包、依赖
	at := func(s string) int { return strings.Index(text, s) }
	if !(at("包：lib、util\n") < at("\n[循环] ") && at("\n[循环] ") < at("\n未连到入口（") &&
		at("\n未连到入口（") < at("\n孤岛包（") && at("\n孤岛包（") < at("\n依赖（")) {
		t.Errorf("几块的先后不对:\n%s", text)
	}

	// 带包的文本：层的后面是未连到入口的模块的包，孤岛包最后
	opt.WithPackages = true
	if got := ArchitectureText(a, opt); !strings.HasSuffix(got,
		"  第 2 层  lib\n  第 2 层  util\n  未连到入口  legacy\n  未连到入口  legacy/x\n  未连到入口  old\n  不在任何层  isl\n") ||
		strings.Contains(got, "第 -1 层") {
		t.Errorf("「包所在的层」不对:\n%s", got)
	}
	// 没有仅为类型的依赖时，依赖那一节的标题不多出解释
	if plain := ArchitectureText(plainArch(), opt); strings.Contains(plain, "仅类型") {
		t.Errorf("没有仅为类型的依赖时不该解释「仅类型」:\n%s", plain)
	}

	// JSON 的 packages 里：未连到入口的模块和孤岛包组的包都是 -1，有层号的照常
	bands := PackageBands(a)
	for p, want := range map[string]int{"m/cmd": 0, "m/svc": 1, "m/lib": 2, "m/util": 2, "m/legacy": -1, "m/legacy/x": -1, "m/old": -1, "m/isl": -1} {
		if bands[p] != want {
			t.Errorf("%s 应该记成 %d，实际 %d", p, want, bands[p])
		}
	}

	// JSON 里带着引擎给的这几个字段，packages 也和上面算出来的一致
	b, err := json.MarshalIndent(ArchReport{Architecture: a, Packages: PackageBands(a)}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var report struct{ Packages map[string]int }
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatal(err)
	}
	if report.Packages["m/legacy"] != -1 || report.Packages["m/old"] != -1 || report.Packages["m/isl"] != -1 || report.Packages["m/cmd"] != 0 {
		t.Errorf("JSON 的 packages 不对: %v", report.Packages)
	}
	for _, want := range []string{"\"cycle\": true", "\"unreachable\": true", "\"typeCount\": 3"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("JSON 里缺少 %s", want)
		}
	}
}
