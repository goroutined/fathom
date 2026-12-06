package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goroutined/fathom/schema"
)

// 三个包排成一条链：a 是入口（第 0 层），c 是基础（第 2 层）。
// 验证两件事：包的层号和页面的编号方向一致；文本里有 Agent 要用的那几样信息。
func TestArchitectureText(t *testing.T) {
	pkg := func(name string) schema.Node {
		return schema.Node{ID: "package:m/" + name, Kind: schema.KindPackage, Pkg: "m/" + name, Group: []string{name}}
	}
	g := &schema.Graph{
		Lang:   "go",
		Module: "m",
		Nodes:  []schema.Node{pkg("a"), pkg("b"), pkg("c")},
		Edges: []schema.Edge{
			{From: "package:m/a", To: "package:m/b", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/b", To: "package:m/c", Kind: schema.EdgeImports, Count: 2},
		},
	}
	a := Architecture(t.TempDir(), g)

	bands := PackageBands(a)
	if bands["m/a"] != 0 || bands["m/b"] != 1 || bands["m/c"] != 2 {
		t.Fatalf("层号应该是入口 0、基础 2，实际 %v", bands)
	}

	text := ArchitectureText(a, ArchTextOptions{Repo: "/r", Lang: g.Lang, Module: g.Module})
	for _, want := range []string{
		"仓库 /r   语言 go",
		"模块 3   层 3",
		"第 0 层  a",
		"第 2 层  c",
		"包：a", // 包路径去掉了主模块前缀
		"a -> b   1",
		"b -> c   1", // 同一对包之间导入多次只算一对
	} {
		if !strings.Contains(text, want) {
			t.Errorf("文本里缺少 %q\n%s", want, text)
		}
	}
}

// 标注文件里对不上任何模块或层的名字要点出来：代码变了拆法会跟着变，旧名字看着像生效了，其实没有。
func TestStaleAnnotationsAreReported(t *testing.T) {
	repo := t.TempDir()
	path := filepath.Join(repo, ".fathom", "architecture.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// 只有三个包 a、b、c，分成三层；这里写的 gone 和第 9 层都早就不存在了
	anno := "bands:\n  \"9\": 早就没有的层\n  \"0\": 入口\n" +
		"groups:\n  gone/pkg:\n    label: 早就没有的模块\n  a:\n    label: 甲\n"
	if err := os.WriteFile(path, []byte(anno), 0o644); err != nil {
		t.Fatal(err)
	}

	pkg := func(name string) schema.Node {
		return schema.Node{ID: "package:m/" + name, Kind: schema.KindPackage, Pkg: "m/" + name, Group: []string{name}}
	}
	g := &schema.Graph{Lang: "go", Module: "m",
		Nodes: []schema.Node{pkg("a"), pkg("b"), pkg("c")},
		Edges: []schema.Edge{
			{From: "package:m/a", To: "package:m/b", Kind: schema.EdgeImports, Count: 1},
			{From: "package:m/b", To: "package:m/c", Kind: schema.EdgeImports, Count: 1},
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
