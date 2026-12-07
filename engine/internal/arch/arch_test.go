package arch

import (
	"testing"

	"github.com/goroutined/fathom/schema"
)

func pkg(id string, group ...string) schema.Node {
	return schema.Node{ID: "package:" + id, Kind: schema.KindPackage, Name: id, Pkg: id, Group: group}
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
	}}, 1)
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
	}}, 1)
	g := findGroup(a, "plugins/internal")
	if g == nil || len(g.Packages) != 2 {
		t.Fatalf("两个包应该还在 plugins/internal 里，现有的组：%v", paths(a))
	}
}

func paths(a *Architecture) []string {
	out := make([]string, 0, len(a.Groups))
	for _, g := range a.Groups {
		out = append(out, g.Path)
	}
	return out
}
