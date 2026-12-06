// Package view 把图和比较结果渲染成一个自包含的 HTML。
//
// M3 的定位是交互原型：验证「结构地图 + 变更叠加」这个组合好不好用，
// 不追求视觉完成度。所以不引任何前端框架，全部塞在一个文件里，
// 双击就能打开，不需要起服务。
//
// 页面拿到的不是整张图，而是投影：包级依赖、每个包的符号清单、以及变更。
// 整图动辄几万条边，塞进网页只会让浏览器放弃执行脚本。
package view

import (
	_ "embed"
	"encoding/json"
	"fmt"
	tmplt "html/template"
	"io"
	"sort"
	"strings"

	"github.com/goroutined/fathom/engine/internal/annotate"
	"github.com/goroutined/fathom/engine/internal/arch"
	"github.com/goroutined/fathom/engine/internal/diff"
	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/schema"
)

//go:embed template.html
var template string

//go:embed home.html
var homeHTML string
var homeTmpl = tmplt.Must(tmplt.New("home").Parse(homeHTML))

// RenderHome 渲染选仓库的首页。
func RenderHome(w io.Writer, d HomeData) error { return homeTmpl.Execute(w, d) }

// Package 是地图上的一个节点。
type Package struct {
	Pkg      string   `json:"pkg"`
	Name     string   `json:"name"`
	Group    []string `json:"group,omitempty"`
	External bool     `json:"external,omitempty"`
}

// Import 是包之间的一条依赖，两端都是包路径。
type Import struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Symbol 是包里的一个符号。
type Symbol struct {
	ID       string `json:"id,omitempty"` // 节点 ID，页面拿它对变更标记。身份规则由插件定，页面不要自己拼
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Exported bool   `json:"exported,omitempty"`
	Recv     string `json:"recv,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// Change 是一次对比里改过的一个文件。
//
// 和 diff.PackageChange 是两层：那层是图上的结构变化（符号增删、换文件），
// 这层是 git 看到的文本变化。改了函数体但签名没变，图上没有痕迹，git 里有。
// review 要的是后者也不能漏，所以两层都给页面，由页面合起来展示。
type Change struct {
	Path   string `json:"path"`
	Status string `json:"status"` // A 新增 / M 修改 / D 删除
	Add    int    `json:"add"`    // 二进制文件为 -1
	Del    int    `json:"del"`
	// Pkg 是这个文件归属的包，由图里的「包包含文件」边决定；非代码文件为空。
	// 走边而不走目录，是因为「文件在哪个目录就属于哪个包」是 Go 的规则，内核不该知道。
	Pkg string `json:"pkg,omitempty"`
}

// RepoEntry 是「最近打开的仓库」里的一条，首页和页头的仓库下拉都用它。
type RepoEntry struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Hint    string `json:"hint,omitempty"` // 比如「当前目录」
	Current bool   `json:"current,omitempty"`
}

// Compare 是页头那句「谁跟谁比」的人话。读的人不一定知道 HEAD 和分叉点，
// 所以正文用「最近一次提交」「main 的分叉点」，术语放括号里，解释放 Tip 里悬停看。
type Compare struct {
	Text string `json:"text,omitempty"`
	Tip  string `json:"tip,omitempty"`
}

// HomeData 是选仓库首页的数据。
type HomeData struct {
	Repos    []RepoEntry
	StartDir string // 启动目录；是仓库时输入框里预填它
	Err      string
	Cache    CacheInfo
}

// RefEntry 是基线下拉里的一个候选。Ref 是 URL 里的 base 参数，空表示 HEAD。
type RefEntry struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

// Params 是当前页面对应的 URL 参数。页面上的下拉改的就是它，跳转时以此为基础。
type Params struct {
	Repo   string `json:"repo"`
	Base   string `json:"base"`
	Target string `json:"target"`
}

// CacheInfo 告诉用户缓存放在哪、有多大。缓存是用户磁盘上的东西，不能藏着。
type CacheInfo struct {
	Path string `json:"path"`
	Size string `json:"size"`
}

// Options 是渲染一个页面需要的、图之外的信息。
type Options struct {
	Changes   []git.FileChange
	BaseRef   string // 基线的 commit，页面用它读旧版本文件
	TargetRef string // 目标的 ref，空表示工作区
	// BaselineError 非空表示基线没建起来，页面照常显示，只是没有对比。
	BaselineError string
	// CompareError 非空表示目标版本没建起来。
	CompareError string
	Compare      Compare     // 「谁跟谁比」的人话
	Targets      []RefEntry  // 目标下拉的候选
	Params       Params      // 当前 URL 参数
	Repos        []RepoEntry // 最近打开的仓库
	Refs         []RefEntry  // 基线候选
	Cache        CacheInfo
}

// Data 是嵌进页面的数据。
type Data struct {
	Repo     string              `json:"repo"`
	Module   string              `json:"module"`
	Lang     string              `json:"lang,omitempty"` // 插件报的语言名，页面按它挑语法高亮规则
	Packages []Package           `json:"packages"`
	Imports  []Import            `json:"imports"`
	Symbols  map[string][]Symbol `json:"symbols"`
	Arch     *arch.Architecture  `json:"arch"`
	Diff     *diff.Result        `json:"diff,omitempty"`
	Changes  []Change            `json:"changes,omitempty"`
	// BaseRef 是基线的 commit，页面用它读删除的符号所在的旧版本文件。
	BaseRef   string `json:"baseRef,omitempty"`
	TargetRef string `json:"targetRef,omitempty"`
	// BaselineError 非空表示基线没建起来（比如仓库还没提交过任何东西），页面照常显示，只是没有对比。
	BaselineError string `json:"baselineError,omitempty"`
	// CompareError 非空表示目标版本没建起来，同样只是没有对比。
	CompareError string      `json:"compareError,omitempty"`
	Compare      Compare     `json:"compare"`
	Targets      []RefEntry  `json:"targets"`
	Params       Params      `json:"params"`
	Repos        []RepoEntry `json:"repos"`
	Refs         []RefEntry  `json:"refs"`
	Cache        CacheInfo   `json:"cache"`
}

// Project 把整张图压成视图需要的那部分。
func Project(repo string, g *schema.Graph, r *diff.Result, bandCount int, opt Options) *Data {
	d := &Data{
		Repo:          repo,
		Module:        g.Module,
		Lang:          g.Lang,
		Symbols:       map[string][]Symbol{},
		Diff:          r,
		BaseRef:       opt.BaseRef,
		TargetRef:     opt.TargetRef,
		BaselineError: opt.BaselineError,
		CompareError:  opt.CompareError,
		Compare:       opt.Compare,
		Targets:       opt.Targets,
		Params:        opt.Params,
		Repos:         opt.Repos,
		Refs:          opt.Refs,
		Cache:         opt.Cache,
		Arch:          arch.Build(g, bandCount),
	}
	applyAnnotations(repo, d.Arch)

	// 文件归哪个包：从「包 → 文件」的包含边反查
	pkgOfFile := map[string]string{}
	for _, e := range g.Edges {
		if e.Kind != schema.EdgeContains {
			continue
		}
		p, ok1 := pkgPath(e.From)
		f, ok2 := strings.CutPrefix(e.To, "file:")
		if ok1 && ok2 {
			pkgOfFile[f] = p
		}
	}
	for _, c := range opt.Changes {
		d.Changes = append(d.Changes, Change{
			Path: c.Path, Status: c.Status, Add: c.Add, Del: c.Del,
			Pkg: pkgOfFile[c.Path],
		})
	}

	pkgSeen := map[string]bool{}
	for _, n := range g.Nodes {
		switch n.Kind {
		case schema.KindPackage:
			if !pkgSeen[n.Pkg] {
				pkgSeen[n.Pkg] = true
				d.Packages = append(d.Packages, Package{
					Pkg: n.Pkg, Name: n.Name, Group: n.Group, External: n.External,
				})
			}
		case schema.KindType, schema.KindFunc, schema.KindMethod:
			d.Symbols[n.Pkg] = append(d.Symbols[n.Pkg], Symbol{
				ID:       n.ID,
				Name:     n.Name,
				Kind:     string(n.Kind),
				Exported: n.Exported,
				Recv:     n.Recv,
				File:     n.Position.File,
				Line:     n.Position.Line,
			})
		}
	}

	for _, e := range g.Edges {
		if e.Kind != schema.EdgeImports {
			continue
		}
		from, ok1 := pkgPath(e.From)
		to, ok2 := pkgPath(e.To)
		if !ok1 || !ok2 {
			continue
		}
		d.Imports = append(d.Imports, Import{From: from, To: to})
	}

	sort.Slice(d.Packages, func(i, j int) bool { return d.Packages[i].Pkg < d.Packages[j].Pkg })
	for _, s := range d.Symbols {
		sort.Slice(s, func(i, j int) bool { return s[i].Name < s[j].Name })
	}
	return d
}

// applyAnnotations 把标注覆盖层的名字和角色贴到骨架上。
// 标注只影响展示，不参与任何计算。
func applyAnnotations(repo string, a *arch.Architecture) {
	f, err := annotate.Load(repo)
	if err != nil || f == nil {
		return
	}
	for i := range a.Bands {
		if label, ok := f.Bands[fmt.Sprint(a.Bands[i].Index)]; ok {
			a.Bands[i].Label = label
		}
	}
	for i := range a.Groups {
		if anno, ok := f.Groups[a.Groups[i].Path]; ok {
			a.Groups[i].Label = anno.Label
			a.Groups[i].Role = anno.Role
			a.Groups[i].Note = anno.Note
		}
	}
}

// StaleAnnotations 列出标注文件里对不上任何模块或层的键。
//
// 带 # 的分组是代码变了以后重新拆出来的，旧名字会对不上；不提醒的话，名字看着像生效了，其实没有。
// 层的键写成「层 9」，和模块的键区分开。
func StaleAnnotations(repo string, a *arch.Architecture) []string {
	f, err := annotate.Load(repo)
	if err != nil || f == nil {
		return nil
	}
	groups := make(map[string]bool, len(a.Groups))
	for _, g := range a.Groups {
		groups[g.Path] = true
	}
	bands := make(map[string]bool, len(a.Bands))
	for _, b := range a.Bands {
		bands[fmt.Sprint(b.Index)] = true
	}
	var out []string
	for k := range f.Groups {
		if !groups[k] {
			out = append(out, k)
		}
	}
	for k := range f.Bands {
		if !bands[k] {
			out = append(out, "层 "+k)
		}
	}
	sort.Strings(out)
	return out
}

// pkgPath 从节点 ID 里取出包路径。
func pkgPath(id string) (string, bool) {
	p, ok := strings.CutPrefix(id, "package:")
	return p, ok
}

// Render 生成自包含的 HTML。没有对比时 Options 里和对比有关的字段传零值。
func Render(repo string, g *schema.Graph, r *diff.Result, opt Options) (string, error) {
	if g == nil {
		return "", fmt.Errorf("图为空")
	}
	data, err := json.Marshal(Project(repo, g, r, 5, opt))
	if err != nil {
		return "", fmt.Errorf("编码页面数据失败: %w", err)
	}

	// 内联进 <script>，必须转义 <，否则内容里出现 </script> 会截断页面
	payload := strings.ReplaceAll(string(data), "<", `\u003c`)
	return strings.ReplaceAll(template, "__DATA__", payload), nil
}
