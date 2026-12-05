package view

import (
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
