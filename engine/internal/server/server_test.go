package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/arch"
	"github.com/goroutined/fathom/engine/internal/index"
	"github.com/goroutined/fathom/engine/internal/view"
	"github.com/goroutined/fathom/schema"
)

// fixedPlugin 不看目录，每次都交同一张图。
type fixedPlugin struct{ g *schema.Graph }

func (p fixedPlugin) Lang() string { return "x" }

func (p fixedPlugin) Index(context.Context, string) (*schema.Graph, error) { return p.g, nil }

// entryGraph 是一张两种排法不一样的图：cmd/app、cmd/tool、cmd/other、cmd/another 都是入口，
// app 和 tool 都导入 internal/a，other 和 another 都导入 tool。
// 默认（入口不固定）时 tool 被 other、another 用到，落到第 1 层，一共 3 条带；
// 旧排法（入口固定在第 0 层）时四个入口并列在第 0 层，一共 2 条带。
// tool 得有两个上游：只有 other 一个的话，它和 tool 一对一，会被引擎并成一个模块（见 arch 的 mergePairs），两种排法就分不出来了。
func entryGraph() *schema.Graph {
	// 模块按插件给的 Group 定：目录加包名，所以 cmd/app、cmd/tool、cmd/other 各是一个模块
	pkg := func(name string) schema.Node {
		return schema.Node{
			ID: "package:m/" + name, Kind: schema.KindPackage, Name: filepath.Base(name), Pkg: "m/" + name,
			Group: []string{filepath.Dir(name), filepath.Base(name)}, Position: schema.Position{File: name},
		}
	}
	imp := func(from, to string) schema.Edge {
		return schema.Edge{From: "package:m/" + from, To: "package:m/" + to, Kind: schema.EdgeImports, Count: 1}
	}
	return &schema.Graph{
		Lang: "x", Module: "m",
		Nodes: []schema.Node{
			pkg("cmd/app"), pkg("cmd/tool"), pkg("cmd/other"), pkg("cmd/another"), pkg("internal/a"),
		},
		Edges: []schema.Edge{
			imp("cmd/app", "internal/a"), imp("cmd/tool", "internal/a"), imp("cmd/other", "cmd/tool"), imp("cmd/another", "cmd/tool"),
		},
		Entries: []string{"package:m/cmd/app", "package:m/cmd/tool", "package:m/cmd/other", "package:m/cmd/another"},
	}
}

// 两种排法各自的形状：带数，和 cmd/tool 所在的层。
const (
	unpinnedBands, unpinnedTool = 3, 1
	pinnedBands, pinnedTool     = 2, 0
)

// newServers 建两个服务：一个按默认排法，一个启动时带着 -pin-entries（旧排法）。仓库是一个空目录，图由插件给。
func newServers(t *testing.T) (repo string, plain, pinned *Server) {
	t.Helper()
	t.Setenv("FATHOM_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))
	pick := func(string) (index.Source, error) { return fixedPlugin{entryGraph()}, nil }
	plain, pinned = New(pick), New(pick)
	pinned.PinEntries = true
	return t.TempDir(), plain, pinned
}

// shape 用两个数认出一张图是哪种排法：带数，和 cmd/tool 所在的层。
func shape(a *arch.Architecture) (bands, tool int) {
	tool = -2 // 图里找不到这个模块时留着这个数，和「不在任何层」的 -1 分开
	for _, g := range a.Groups {
		if g.Path == "cmd/tool" {
			tool = g.Band
		}
	}
	return len(a.Bands), tool
}

// get 请求一次，状态不是 200 就让测试失败。
func get(t *testing.T, s *Server, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s：状态 %d，内容 %s", target, rec.Code, rec.Body.String())
	}
	return rec
}

// getArch 请求 /api/arch，返回它写出的内容和解析出来的架构图。
func getArch(t *testing.T, s *Server, repo, query string) (body string, a *arch.Architecture) {
	t.Helper()
	rec := get(t, s, "/api/arch?repo="+url.QueryEscape(repo)+query)
	var out struct {
		Arch *arch.Architecture `json:"arch"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Arch == nil {
		t.Fatalf("/api/arch%s 返回的不是架构图: %v", query, err)
	}
	return rec.Body.String(), out.Arch
}

// pageArch 取页面里内嵌的架构图：页面打开时画的就是这一份，不用再请求 /api/arch。
func pageArch(t *testing.T, s *Server, repo, query string) *arch.Architecture {
	t.Helper()
	body := get(t, s, "/?repo="+url.QueryEscape(repo)+query).Body.String()
	const openTag = `<script type="application/json" id="fathom-data">`
	i := strings.Index(body, openTag)
	if i < 0 {
		t.Fatal("页面里没有内嵌的数据")
	}
	data := body[i+len(openTag):]
	j := strings.Index(data, "</script>")
	if j < 0 {
		t.Fatal("页面里内嵌的数据没有收尾")
	}
	var d struct {
		Arch *arch.Architecture `json:"arch"`
	}
	if err := json.Unmarshal([]byte(data[:j]), &d); err != nil || d.Arch == nil {
		t.Fatalf("页面里内嵌的不是架构图: %v", err)
	}
	return d.Arch
}

// assertLayout 检查页面里的图和 /api/arch 给的图都是同一种排法。页面改完自定义分组后就是拿着地址参数来调 /api/arch 的。
func assertLayout(t *testing.T, s *Server, repo, query string, bands, tool int) {
	t.Helper()
	if b, tl := shape(pageArch(t, s, repo, query)); b != bands || tl != tool {
		t.Errorf("页面里的图是 %d 条带、cmd/tool 在第 %d 层，想要 %d 条、第 %d 层", b, tl, bands, tool)
	}
	_, a := getArch(t, s, repo, query)
	if b, tl := shape(a); b != bands || tl != tool {
		t.Errorf("/api/arch 是 %d 条带、cmd/tool 在第 %d 层，想要 %d 条、第 %d 层", b, tl, bands, tool)
	}
}

// expectBad 检查写错的参数在页面和接口上都回 400，并说明只收什么。
func expectBad(t *testing.T, s *Server, repo, query, want string) {
	t.Helper()
	for _, target := range []string{"/api/arch?repo=" + url.QueryEscape(repo) + query, "/?repo=" + url.QueryEscape(repo) + query} {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s 应该回 400 并说明 %q，实际 %d：%s", target, want, rec.Code, rec.Body.String())
		}
	}
}

// pin 参数按请求决定入口固不固定在第 0 层，优先于启动参数 -pin-entries。
// 页面和 /api/arch 同一条规矩：在同一个服务上改一下地址就能切换两种排法；不带参数时就是默认排法。
func TestPinParamOverridesTheStartupFlag(t *testing.T) {
	repo, plain, pinned := newServers(t)
	cases := []struct {
		name  string
		s     *Server
		query string
		bands int
		tool  int
	}{
		{"不带参数，服务没带启动参数", plain, "", unpinnedBands, unpinnedTool},
		{"请求旧排法", plain, "&pin=1", pinnedBands, pinnedTool},
		{"请求不固定，本来就没固定", plain, "&pin=0", unpinnedBands, unpinnedTool},
		{"不带参数，服务带着 -pin-entries", pinned, "", pinnedBands, pinnedTool},
		{"请求不固定，优先于启动参数", pinned, "&pin=0", unpinnedBands, unpinnedTool},
		{"请求旧排法，和启动参数一样", pinned, "&pin=1", pinnedBands, pinnedTool},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertLayout(t, c.s, repo, c.query, c.bands, c.tool)
		})
	}

	// 不带参数、服务也没带启动参数：走的就是默认那条路，和 view.Architecture 一点不差。
	// /api/arch 比的是字节；页面里内嵌的图比的是序列化以后的样子（Package 不进 JSON，页面用的是 PkgLayer）
	defaultArch := view.Architecture(repo, entryGraph())
	body, _ := getArch(t, plain, repo, "")
	want, err := json.Marshal(map[string]any{"arch": defaultArch})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimRight(body, "\n") != string(want) {
		t.Errorf("/api/arch 不带 pin 的输出变了:\n得到 %s\n想要 %s", body, want)
	}
	got, err := json.Marshal(pageArch(t, plain, repo, ""))
	wantPage, _ := json.Marshal(defaultArch)
	if err != nil || string(got) != string(wantPage) {
		t.Errorf("页面里内嵌的图和 view.Architecture 不一样:\n得到 %s\n想要 %s", got, wantPage)
	}

	// 写错了的值不猜，直接说明只收 1 和 0；页面和接口都一样
	expectBad(t, plain, repo, "&pin=2", "pin 参数只能是 1 或 0")
	expectBad(t, plain, repo, "&pin=yes", "pin 参数只能是 1 或 0")
}

// 昨天的 unpin 参数留一天兼容：unpin=0 等于 pin=1，unpin=1 等于没带。
// 地址里同时有 pin 时听 pin 的；写了别的值照样回 400，不因为 pin 在场就放过。
func TestUnpinParamIsKeptForOneDay(t *testing.T) {
	repo, plain, pinned := newServers(t)
	cases := []struct {
		name  string
		s     *Server
		query string
		bands int
		tool  int
	}{
		{"unpin=1 等于没带，服务没带启动参数", plain, "&unpin=1", unpinnedBands, unpinnedTool},
		{"unpin=0 等于 pin=1", plain, "&unpin=0", pinnedBands, pinnedTool},
		{"unpin=1 等于没带，服务带着 -pin-entries", pinned, "&unpin=1", pinnedBands, pinnedTool},
		{"unpin=0 等于 pin=1，和启动参数一样", pinned, "&unpin=0", pinnedBands, pinnedTool},
		{"同时有 pin，听 pin 的", plain, "&pin=1&unpin=1", pinnedBands, pinnedTool},
		{"同时有 pin，听 pin 的（反方向）", pinned, "&pin=0&unpin=0", unpinnedBands, unpinnedTool},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertLayout(t, c.s, repo, c.query, c.bands, c.tool)
		})
	}
	expectBad(t, plain, repo, "&unpin=2", "unpin 参数只能是 1 或 0")
	expectBad(t, plain, repo, "&unpin=yes", "unpin 参数只能是 1 或 0")
	expectBad(t, plain, repo, "&pin=1&unpin=2", "unpin 参数只能是 1 或 0")
}
