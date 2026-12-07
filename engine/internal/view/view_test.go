package view

import (
	"testing"

	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/schema"
)

// 改过的文件归哪个包：代码文件走「包包含文件」边，插件没解析的文件走目录（往上找最近的包目录）。
// 根目录下的文件、fathom 自己的标注文件不归任何包。
func TestProjectAttributesChangedFiles(t *testing.T) {
	pkg := func(dir, p string) schema.Node {
		return schema.Node{ID: "package:m/" + p, Kind: schema.KindPackage, Pkg: "m/" + p, Group: []string{"internal", p}, Position: schema.Position{File: dir}}
	}
	g := &schema.Graph{
		Lang:   "go",
		Module: "m",
		Nodes: []schema.Node{
			pkg("internal/view", "internal/view"),
			pkg("internal/app", "internal/app"),
			// Go 插件给根目录上的包写的位置是模块路径，不是目录
			{ID: "package:m", Kind: schema.KindPackage, Pkg: "m", Group: []string{"."}, Position: schema.Position{File: "m"}},
			{ID: "package:dep/x", Kind: schema.KindPackage, Pkg: "dep/x", External: true},
			{ID: "file:internal/view/view.go", Kind: schema.KindFile, Pkg: "m/internal/view", Position: schema.Position{File: "internal/view/view.go"}},
		},
		Edges: []schema.Edge{
			{From: "package:m/internal/view", To: "file:internal/view/view.go", Kind: schema.EdgeContains, Count: 1},
		},
	}
	changes := []git.FileChange{
		{Path: "internal/view/view.go", Status: "M", Add: 3, Del: 1},
		{Path: "internal/view/template.html", Status: "M", Add: 9, Del: 2},
		{Path: "internal/view/sub/notes.md", Status: "A", Add: 4},
		// 被删掉的代码文件在目标图里已经没有节点，只能靠目录归回去
		{Path: "internal/app/deleted.go", Status: "D", Del: 7},
		{Path: "README.md", Status: "M", Add: 1, Del: 1},
		{Path: "go.mod", Status: "M", Add: 1},
		{Path: "docs/spec.md", Status: "M", Add: 5, Del: 0},
		{Path: ".fathom/architecture.yaml", Status: "M", Add: 1},
	}

	d := Project(t.TempDir(), g, nil, 5, Options{Changes: changes})

	want := map[string]string{
		"internal/view/view.go":       "m/internal/view",
		"internal/view/template.html": "m/internal/view",
		// 子目录不是包，归到上面最近的那个包
		"internal/view/sub/notes.md": "m/internal/view",
		"internal/app/deleted.go":    "m/internal/app",
		"README.md":                  "",
		"go.mod":                     "",
		"docs/spec.md":               "",
	}
	got := map[string]string{}
	for _, c := range d.Changes {
		got[c.Path] = c.Pkg
	}
	if len(got) != len(want) {
		t.Fatalf("应该有 %d 个文件进了页面，实际 %d 个：%v", len(want), len(got), got)
	}
	for p, pkg := range want {
		if got[p] != pkg {
			t.Errorf("%s 应该归到 %q，实际 %q", p, pkg, got[p])
		}
	}
}
