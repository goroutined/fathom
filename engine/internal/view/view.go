// Package view 把图和比较结果渲染成一个自包含的 HTML。
//
// M3 的定位是交互原型：验证「结构地图 + 变更叠加」这个组合好不好用，
// 不追求视觉完成度。所以不引任何前端框架。页面按关注点拆在 parts/ 下，
// 构建时按固定顺序拼成一个自包含的 HTML（见 assemblePage），双击就能打开，不需要起服务。
//
// 页面拿到的不是整张图，而是投影：包级依赖、每个包的符号清单、以及变更。
// 整图动辄几万条边，塞进网页只会让浏览器放弃执行脚本。
package view

import (
	"embed"
	"encoding/json"
	"fmt"
	tmplt "html/template"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/goroutined/fathom/engine/internal/annotate"
	"github.com/goroutined/fathom/engine/internal/arch"
	"github.com/goroutined/fathom/engine/internal/diff"
	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/schema"
)

//go:embed parts
var partDir embed.FS

// pageParts 是页面的各个片段，按这个顺序拼成一个页面。顺序不能动：
// 样式的顺序是层叠顺序，后写的盖住先写的；脚本的顺序是执行顺序，顶层语句有先后依赖。
// 新增片段必须登记在这里，漏了会有测试报出来（TestEveryPartIsListed）。
// 几个人同时改页面时各认领各的片段，不同片段的改动互不覆盖。
var pageParts = []string{
	"00-head.html",       // 文档头
	"10-style-base.css",  // 页面骨架、页头、面包屑、图例、气泡
	"12-style-panel.css", // 右栏：头部、各块、行、标签、「＋」的菜单、提示
	"14-style-arch.css",  // 架构图：层带、模块框、线、图钉、来源线
	"16-style-rows.css",  // 右栏的包行、符号胶囊
	"18-style-focus.css", // 模块视图：三列、线、接点
	"20-style-code.css",  // 文件窗口、diff、语法高亮
	"22-body.html",       // 页头和主体的骨架，到主脚本之前
	"30-data.js",         // 页面数据，和从数据推出来的东西
	"32-state-canvas.js", // 状态、画布、视图变换、右栏用的公共小件
	"40-arch.js",         // 架构图
	"45-history.js",      // 重画、地址、浏览器历史
	"50-focus.js",        // 模块视图
	"55-crumb.js",        // 面包屑
	"60-panel.js",        // 右栏的各种详情
	"65-events.js",       // 画布上的点击、拖拽、缩放
	"68-bubbles.js",      // 架构图上选中模块后的气泡和改名
	"70-header.js",       // 页头：仓库、对比、摘要
	"72-anno.js",         // 标注保存
	"74-resize.js",       // 右栏宽度拖拽
	"80-code.js",         // 语法高亮、文件窗口
	"82-nav.js",          // 右栏里点一下之后图怎么动、进模块视图
	"90-split.js",        // 自定义分组
	"99-hover-init.js",   // 图和右栏互相指认、启动
}

var template = assemblePage()

// assemblePage 按固定顺序把片段拼成页面：文档头、样式、主体骨架、脚本。
func assemblePage() string {
	read := func(name string) string {
		data, err := partDir.ReadFile("parts/" + name)
		if err != nil {
			panic(err) // 片段是编译时嵌进去的，缺了是代码错了，启动时就该失败
		}
		return string(data)
	}
	var b strings.Builder
	b.WriteString(read("00-head.html"))
	b.WriteString("<style>\n")
	for _, n := range pageParts {
		if strings.HasSuffix(n, ".css") {
			b.WriteString(read(n))
		}
	}
	b.WriteString("</style>\n")
	b.WriteString(read("22-body.html"))
	b.WriteString("<script>\n")
	for _, n := range pageParts {
		if strings.HasSuffix(n, ".js") {
			b.WriteString(read(n))
		}
	}
	b.WriteString("</script>\n</body>\n</html>\n")
	return b.String()
}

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
	// Pkg 是这个文件归属的包，归不到任何包时为空（README、docs 这类），页面把它们单独列在「仓库文件」里。
	//
	// 代码文件走图里的「包包含文件」边；插件没解析的文件（模板、文档、配置，以及被删掉的代码文件）
	// 走目录：从文件所在目录往上找，最近的包目录就是它的包。包目录是插件报的（包节点的 Position.File），
	// 内核只认「目录是谁的」，不认「哪种文件算代码」。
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
	// LayerMode 是地址里的分层规则（layers 参数）：空是从基础往上数，entry 是从入口往下数（试验）。
	// 页头的下拉靠它回显，页内跳转、换架构图时也靠它带着走。
	LayerMode string `json:"layers,omitempty"`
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
	// LayerMode 是分层规则，空是默认的（从基础往上数）。
	LayerMode arch.LayerMode
}

// Data 是嵌进页面的数据。
type Data struct {
	Repo     string              `json:"repo"`
	Module   string              `json:"module"`
	Lang     string              `json:"lang,omitempty"` // 插件报的语言名。页面的语法高亮按文件扩展名挑规则，不用它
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
		Arch:          buildArch(repo, g, bandCount, opt.LayerMode),
	}

	// 文件归哪个包：先从「包 → 文件」的包含边反查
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
	dirs := pkgDirs(g)
	for _, c := range opt.Changes {
		// fathom 自己的标注文件不算代码变更。在页面上改一个模块名它就会变，
		// 列出来的话每次改名地图上都多一块，看起来像代码动了
		if strings.HasPrefix(c.Path, ".fathom/") {
			continue
		}
		pkg := pkgOfFile[c.Path]
		if pkg == "" {
			pkg = ownerPkg(c.Path, dirs)
		}
		d.Changes = append(d.Changes, Change{
			Path: c.Path, Status: c.Status, Add: c.Add, Del: c.Del,
			Pkg: pkg,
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

// pkgDirs 列出图里每个包的目录，键是相对仓库根的目录（斜杠分隔）。
//
// 外部包没有目录。根目录上的包也不列：根目录下的 README、go.mod、package.json 是整个仓库的，
// 不是根包的，硬归过去会让一个叫「.」的模块因为改了 README 而亮起来。
// 同一个目录出现两个包时（插件一般不会这样产）留先出现的那个，保证结果稳定。
func pkgDirs(g *schema.Graph) map[string]string {
	dirs := make(map[string]string)
	for _, n := range g.Nodes {
		if n.Kind != schema.KindPackage || n.External || n.Position.File == "" {
			continue
		}
		dir := path.Clean(n.Position.File)
		if dir == "." || dir == ".." || strings.HasPrefix(dir, "../") {
			continue
		}
		if _, ok := dirs[dir]; !ok {
			dirs[dir] = n.Pkg
		}
	}
	return dirs
}

// ownerPkg 找一个文件所属的包：从它所在目录往上找，最近的包目录就是它的包。
// 找不到返回空串，这个文件就不属于任何模块。
func ownerPkg(file string, dirs map[string]string) string {
	for dir := path.Dir(path.Clean(file)); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
		if p, ok := dirs[dir]; ok {
			return p
		}
	}
	return ""
}

// buildArch 算架构骨架：先读标注（自定义分组参与分组计算），算完再把名字和职责贴上去。
// 页面、换图的接口、命令行用的都是这一个，三处看到的图一致。
func buildArch(repo string, g *schema.Graph, bandCount int, mode arch.LayerMode) *arch.Architecture {
	// 标注要先读：自定义分组参与分组计算，名字、职责、备注才是事后贴上去的
	f, _ := annotate.Load(repo)
	a := arch.BuildWith(g, bandCount, splitsOf(f), mode)
	applyFile(f, a)
	// 层名是按默认规则起的（「进程入口」在第 0 层），换成对照的试验规则后对不上，不套用。
	// 自动拆出来的片（路径里带 # 的）同理：两种规则下切出来的片不是同一批包，名字套上去就是张冠李戴。
	// 目录模块和自定义分组的名字照常生效，它们在哪种规则下都是同一批包
	if mode != "" {
		for i := range a.Bands {
			a.Bands[i].Label = ""
		}
		for i := range a.Groups {
			if !a.Groups[i].Manual && strings.Contains(a.Groups[i].Path, "#") {
				a.Groups[i].Label, a.Groups[i].Role, a.Groups[i].Note = "", "", ""
			}
		}
	}
	return a
}

// splitsOf 把标注文件里的自定义分组转成引擎的输入，按名字排好序。
func splitsOf(f *annotate.File) []arch.Split {
	if f == nil || len(f.Splits) == 0 {
		return nil
	}
	names := make([]string, 0, len(f.Splits))
	for name := range f.Splits {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]arch.Split, 0, len(names))
	for _, name := range names {
		out = append(out, arch.Split{Name: name, Packages: f.Splits[name]})
	}
	return out
}

// applyFile 把标注覆盖层的名字和角色贴到骨架上。
// 标注只影响展示，不参与任何计算。
func applyFile(f *annotate.File, a *arch.Architecture) {
	if f == nil {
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
	// 自定义分组的键（#名字）不算对不上：分组里的包都没了时它不在图上，但分组还在文件里，
	// 由「自定义分组提醒」单独说，不在这里重复报
	splitNames := make(map[string]bool, len(f.Splits))
	for name := range f.Splits {
		splitNames[name] = true
	}
	for k := range f.Groups {
		if !groups[k] && !(annotate.IsSplitKey(k) && splitNames[annotate.SplitNameOf(k)]) {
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
