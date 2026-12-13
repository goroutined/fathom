// Package tsplugin 把 JS / TS / JSX / TSX 仓库解析成 schema.Graph。
//
// 边界约定：这个包只能 import schema 和 plugins/internal 下的公共辅助包，不得 import 引擎的任何包。
// 语法树是 tree-sitter 的，它一个字都进不了内核。
//
// 概念对照：
//   - 包就是目录。JS 的模块是文件，但文件太碎，画不出架构；目录是大家组织代码的单位，
//     所以目录是包，文件挂在包下。
//   - 符号的身份带文件：JS 里把函数挪到另一个文件，所有 import 都得改，这是结构变化不是搬家，
//     和 Go 里「同包挪文件图上零变化」正好相反。
//   - 导入边从 import 语句来，把模块说明符解析到仓库里的文件，再落到文件所在的目录。
//   - 调用和引用边只做名字层面的解析：同文件的声明、import 进来的名字、this 上的方法、
//     声明了类型的变量上的方法。推断不出来的宁可少一条边，也不要一条错的边。
//
// 测试代码和另两种语言一个规矩：不算包、不产生依赖，只建一个文件节点挂在被它测试的那个包下
// （认法见 attachTests）。测试代码没有谁导入，单独成包只会浮到最上面被当成入口。
package tsplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	tsxgrammar "github.com/odvcencio/gotreesitter/grammars/tsx"
	tsgrammar "github.com/odvcencio/gotreesitter/grammars/typescript"

	"github.com/goroutined/fathom/plugins/internal/treelang"
	"github.com/goroutined/fathom/schema"
)

// Plugin 是 JS/TS 插件。一种语法覆盖四种后缀，所以语言名只有一个 ts。
type Plugin struct{}

// New 创建插件。
func New() *Plugin { return &Plugin{} }

// Lang 返回语言名，写进 Graph.Lang，页面按它挑语法高亮规则。
func (p *Plugin) Lang() string { return "ts" }

// RuleVersion 返回插件的规则版本，内核靠它让旧快照自动作废（接口是 engine/internal/index 里的 RuleVersioned，这里不用 import）。
// 每改一次会影响产出的规则就加一：哪些目录跳过、测试代码怎么算、导入和引用怎么解析；
// plugins/internal/treelang 里影响 java、ts 产出的改动，两个插件都要加。只修问题、改性能而不改产出的不用动。
// 现在的规则（版本 5）：测试文件归被测的包，示例等目录不进地图，工作区读两处声明，别名按最近的 tsconfig 算并跟 extends，
// 只为了类型的导入记成 TypeOnly 的边，程序的入口文件所在的包报成入口，库包的 main、exports 指到的包报成库入口。
func (p *Plugin) RuleVersion() int { return 5 }

// Match 让插件自己认领仓库：根目录有 package.json 就是 JS/TS 项目。
func (p *Plugin) Match(root string) bool {
	_, err := os.Stat(filepath.Join(root, "package.json"))
	return err == nil
}

// 源码后缀。.d.ts 单独处理：有同名实现文件时它是产物，不索引。
var (
	srcExts   = map[string]bool{".js": true, ".jsx": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".mts": true, ".cts": true}
	allExts   = map[string]bool{".js": true, ".jsx": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".mts": true, ".cts": true, ".d.ts": true}
	skipDir   = map[string]bool{"node_modules": true, "bower_components": true, "dist": true, "build": true, "out": true, "vendor": true, "coverage": true, ".next": true, ".nuxt": true, ".output": true, ".svelte-kit": true, ".turbo": true, "storybook-static": true}
	minified  = regexp.MustCompile(`(?i)\.min\.js$`)
	trailing1 = regexp.MustCompile(`,\s*([}\]])`)
)

// skipAll 是遍历时整棵跳过的目录：依赖和产物目录，加上三个插件共用的「不是产品」的目录
// （示例、基准、固定数据，名单在 treelang）。
var skipAll = skipDirs()

func skipDirs() map[string]bool {
	m := maps.Clone(skipDir)
	maps.Copy(m, treelang.NotProductDirs)
	return m
}

// resolveExts 是把没有后缀的说明符补成文件时依次尝试的后缀，顺序即优先级。
var resolveExts = []string{".ts", ".tsx", ".d.ts", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts"}

// Index 解析 root 下的 JS/TS 项目并返回整张图。
func (p *Plugin) Index(ctx context.Context, root string) (*schema.Graph, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("解析仓库路径失败: %w", err)
	}
	module := packageName(root)

	// TS 语法是 JS 的超集，.js 也用它解析；只有 JSX 要换 TSX 语法
	tsParser := treelang.NewParser(tsgrammar.Language)
	tsxParser := treelang.NewParser(tsxgrammar.Language)

	x := &indexer{
		ctx: ctx, root: root, module: module,
		ts: tsParser, tsx: tsxParser,
		b:        treelang.NewBuilder(root, module),
		set:      map[string]bool{},
		syms:     map[string]map[string]string{},
		def:      map[string]string{},
		classes:  map[string]*classInfo{},
		imports:  map[string][]importSpec{},
		parentOf: map[string]nameRef{},
		superOf:  map[string]string{},
		aliasAt:  map[string]*aliases{},
		cfgCache: map[string]*tsconfig{},
		cfgLoad:  map[string]bool{},
	}
	x.wsByName, x.wsByDir = loadWorkspaces(root)
	if err := x.run(); err != nil {
		return nil, err
	}
	g := x.b.Graph(p.Lang())
	g.Entries, g.LibEntries = x.entries()
	return g, nil
}

// importSpec 是一条 import 子句。imported 是对方文件里的导出名，默认导出记 default，名字空间导入记 *。
type importSpec struct {
	local    string
	spec     string
	imported string
}

// nameRef 是「某个文件里看到的一个名字」，等所有文件的符号表都建好以后再解析成 ID。
type nameRef struct {
	file string
	name string
}

// classInfo 记一个类是怎么拼出 ID 的。方法不单独存表：
// 类的文件、包、名字加上方法名就能确定性拼出方法 ID，查存在性即可。
type classInfo struct {
	file string
	pkg  string
	recv string
}

type indexer struct {
	ctx    context.Context
	root   string
	module string
	ts     *treelang.Parser
	tsx    *treelang.Parser
	b      *treelang.Builder

	files []string
	set   map[string]bool // 已索引文件（相对路径）

	syms    map[string]map[string]string // 文件 -> 模块级名字 -> 符号 ID
	def     map[string]string            // 文件 -> 默认导出的符号 ID
	classes map[string]*classInfo
	imports map[string][]importSpec // 文件 -> 导入子句

	parentOf map[string]nameRef   // 类 ID -> 父类名字
	superOf  map[string]string    // 类 ID -> 父类 ID
	aliasAt  map[string]*aliases  // 目录 -> 离它最近的配置里的别名，按目录缓存
	cfgCache map[string]*tsconfig // 配置文件 -> 沿 extends 合并后的结果，nil 表示读不了；每个文件最多读一次
	cfgLoad  map[string]bool      // 正在沿 extends 合并的配置文件，用来防循环

	// 工作区：monorepo 里的子包之间用包名互相引用（@scope/pkg），不走相对路径。
	// 不认识工作区，这些引用就全成了「外部依赖」，架构图上内部边所剩无几。
	// 声明读两处：根 package.json 的 workspaces，和 pnpm-workspace.yaml 的 packages。
	wsByName map[string]*workspace
	wsByDir  map[string]*workspace
}

func (x *indexer) run() error {
	all, err := treelang.WalkFiles(x.root, allExts, skipAll, x.skipOutputDir)
	if err != nil {
		return err
	}
	// 有同名实现文件的 .d.ts 是编译产物；压缩过的文件不是给人读的。
	stems := map[string]bool{}
	for _, f := range all {
		if srcExts[extOf(f)] {
			stems[strings.TrimSuffix(f, extOf(f))] = true
		}
	}
	for _, f := range all {
		if extOf(f) == ".d.ts" && stems[strings.TrimSuffix(f, ".d.ts")] {
			continue
		}
		if minified.MatchString(f) {
			continue
		}
		x.files = append(x.files, f)
		x.set[f] = true
	}
	x.attachTests()

	// 第一遍：建包、文件、符号，记下导入和继承关系。符号表齐了才谈得上解析引用。
	if err := treelang.EachFile(x.ctx, x.root, x.files, x.parserFor, x.prepare, x.scanFile); err != nil {
		return err
	}

	// 第一遍和第二遍之间：父类名字解析成 ID。类的方法查找要沿继承链走，链必须先连好。
	ids := make([]string, 0, len(x.parentOf))
	for id := range x.parentOf {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ref := x.parentOf[id]
		if pid, ok := x.lookupImportedName(ref.file, ref.name); ok {
			if n, ok := x.b.Get(pid); ok && n.Kind == schema.KindType {
				x.superOf[id] = pid
			}
		}
	}

	// 第二遍：导入边、调用边、引用边。树是重新解析的，不在两遍之间攒着。
	return treelang.EachFile(x.ctx, x.root, x.files, x.parserFor, x.prepare, x.linkFile)
}

// ---------- 测试文件 ----------

// isTestFileName 认测试文件的名字：*.test.*、*.spec.*、*.stories.*、*.e2e.*（端到端测试的通行后缀）。
// 带 .config. 的是测试的配置文件（vitest.e2e.config.ts），不算测试代码本身。
func isTestFileName(base string) bool {
	if strings.Contains(base, ".config.") {
		return false
	}
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
		strings.Contains(base, ".stories.") || strings.Contains(base, ".e2e.")
}

// testDirs 找出测试目录，后面它下面的源码整棵算测试代码。
//
// __tests__、__test__ 只要有源码文件就算，这种名字就是为放测试起的。
// 叫 test、tests 的不单凭名字算，那种目录里经常是真的辅助包：要等看到下面确实有测试文件、
// 而且目录自己没有入口（index.* 或 package.json，有入口说明别人会把它当一个包来引用）才算。
func (x *indexer) testDirs() map[string]bool {
	dirs := map[string]bool{}
	for _, f := range x.files {
		named := isTestFileName(path.Base(f))
		for d := dirOf(f); d != "."; d = path.Dir(d) {
			switch path.Base(d) {
			case "__tests__", "__test__":
				dirs[d] = true
			case "test", "tests":
				if named {
					dirs[d] = true
				}
			}
		}
	}
	for d := range dirs {
		if path.Base(d) != "test" && path.Base(d) != "tests" {
			continue
		}
		if x.hasEntry(d) {
			delete(dirs, d)
		}
	}
	return dirs
}

// hasEntry 报告一个目录自己有没有入口文件：index.<源码后缀> 或 package.json。
func (x *indexer) hasEntry(dir string) bool {
	for _, e := range resolveExts {
		if x.set[dir+"/index"+e] {
			return true
		}
	}
	_, err := os.Stat(filepath.Join(x.root, filepath.FromSlash(dir), "package.json"))
	return err == nil
}

// attachTests 给测试文件定归属，把它们从后续两遍解析里拿掉。
//
// 测试文件是：名字像测试的，或者在测试目录里的。它不算包、不建符号、不产生依赖，
// 只建一个文件节点（带 test 标记）挂在被它测试的那个包下，和 Go 插件处理 _test.go 的做法一致。
// 测试文件对导入解析也不可见：主代码万一 import 了测试文件，不建这条依赖。
// 从测试文件所在的目录往上找不到能归的包时，这个文件就不进地图。
func (x *indexer) attachTests() {
	dirs := x.testDirs()
	isTest := func(f string) bool {
		if isTestFileName(path.Base(f)) {
			return true
		}
		for d := dirOf(f); d != "."; d = path.Dir(d) {
			if dirs[d] {
				return true
			}
		}
		return false
	}

	// 主代码所在的目录：测试文件往上找归属时，找的就是最近的这样一个目录
	mainDirs := map[string]bool{}
	var main []string
	for _, f := range x.files {
		if !isTest(f) {
			mainDirs[dirOf(f)] = true
			main = append(main, f)
		}
	}
	for _, f := range x.files {
		if !isTest(f) {
			continue
		}
		delete(x.set, f)
		// 和主代码同一条规矩：读不了的、像二进制的文件不算源码。测试文件不解析，所以要在这里自己读一遍
		src, err := os.ReadFile(filepath.Join(x.root, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		if _, ok := x.prepare(f, src); !ok {
			continue
		}
		owner := x.testOwner(dirOf(f), mainDirs)
		if owner == "" {
			continue
		}
		pkgID := x.ensurePackage(owner)
		x.b.Add(schema.Node{
			ID: "file:" + f, Kind: schema.KindFile, Name: path.Base(f), Pkg: x.pkgPath(owner),
			Position: schema.Position{File: f, Line: 1, Column: 1}, Attrs: treelang.TestAttrs(),
		})
		x.b.Edge(pkgID, "file:"+f, schema.EdgeContains, 1)
	}
	x.files = main
}

// testOwner 从测试文件所在的目录往上找它该归属的包：最近的、自己就有主代码的目录。
//
// 走到带 package.json 的目录（子包根，仓库根也算）还没有找到，说明测试放在子包根上（源码在 src/ 这类子目录里）。
// 归属不能越过这一层：先归这一层自己声明的入口（package.json 的 main / exports，退回到 src/index）所在的目录，
// 入口解析不出来，就在这一层里面找离测试目录路径最近的包。这一层里没有主代码时返回空，测试文件就不进地图。
func (x *indexer) testOwner(dir string, mainDirs map[string]bool) string {
	for d := dir; ; d = path.Dir(d) {
		if mainDirs[d] {
			return d
		}
		root := d == "."
		// readWorkspace 只在目录里有带名字的 package.json 时才返回非空
		ws := readWorkspace(x.root, filepath.Join(x.root, filepath.FromSlash(d)))
		if !root && ws == nil {
			continue
		}
		if ws != nil {
			for _, in := range ws.inputs {
				if c := x.candidate(path.Join(d, in)); c != "" && mainDirs[dirOf(c)] {
					return dirOf(c)
				}
			}
		}
		return nearestMain(dir, d, mainDirs)
	}
}

// nearestMain 在 limit 这一层里面，找离 dir 的路径最近的、自己就有主代码的目录。
// 路径距离是「从 dir 往上走到共同祖先的步数」加「再往下走到候选目录的步数」，一样近的取字典序小的。
// 只在测试文件不在任何主代码目录下面时才用到，比如测试放在子包根上、源码在同级的 scripts/ 里。
func nearestMain(dir, limit string, mainDirs map[string]bool) string {
	a := splitUnder(dir, limit)
	best, bestDist := "", -1
	for d := range mainDirs {
		if d != limit && !strings.HasPrefix(d, limit+"/") {
			continue
		}
		b := splitUnder(d, limit)
		i := 0
		for i < len(a) && i < len(b) && a[i] == b[i] {
			i++
		}
		dist := len(a) + len(b) - 2*i
		if bestDist < 0 || dist < bestDist || (dist == bestDist && d < best) {
			best, bestDist = d, dist
		}
	}
	return best
}

// splitUnder 把 limit 下面的相对路径切成段；limit 自己是空切片。
func splitUnder(dir, limit string) []string {
	switch {
	case dir == limit:
		return nil
	case limit == ".":
		return strings.Split(dir, "/")
	}
	return strings.Split(strings.TrimPrefix(dir, limit+"/"), "/")
}

// parserFor 按后缀挑语法：JSX 要 TSX 语法，其余（含 .js）都用 TS 语法，它是 JS 的超集。
func (x *indexer) parserFor(rel string) *treelang.Parser {
	switch extOf(rel) {
	case ".jsx", ".tsx":
		return x.tsx
	}
	return x.ts
}

// prepare 是两个 pass 共用的源码预处理：去掉 BOM，丢掉二进制文件。
// 两遍必须一样处理，同一个文件在两遍里的位置才对得上。
func (x *indexer) prepare(rel string, src []byte) ([]byte, bool) {
	src = stripBOM(src)
	if isBinary(src) {
		return nil, false
	}
	return src, true
}

// workspace 是 monorepo 里的一个子包。
type workspace struct {
	name   string   // package.json 里的 name
	dir    string   // 相对仓库根的目录
	inputs []string // 可能的入口（不带后缀，相对包目录），按优先级排

	// 下面几项是给「找启动入口」用的（见 entries），和解析导入用的 inputs 分开：
	// 解析导入只要能落到一个文件，入口要尽量落到真正的启动源码上。
	entryPaths  []string          // main、module、browser、exports 指到的原始路径，相对包目录，可能带产物目录
	binPaths    []string          // bin 指到的原始路径
	scripts     map[string]string // scripts
	reactNative bool              // dependencies 里有 react-native
}

// loadWorkspaces 读工作区的声明，把每个子包的包名和目录记下来。
//
// 声明有两处，取并集：根 package.json 的 workspaces（npm、yarn）和 pnpm-workspace.yaml 的 packages（pnpm）。
// 根目录自己不算子包：单包项目里所有文件都在根下，它不是一个「分组」。
func loadWorkspaces(root string) (map[string]*workspace, map[string]*workspace) {
	globs := packageWorkspaceGlobs(root)
	globs = append(globs, pnpmWorkspaceGlobs(root)...)
	if len(globs) == 0 {
		return nil, nil
	}

	byName := map[string]*workspace{}
	byDir := map[string]*workspace{}
	for _, g := range globs {
		for _, dir := range expandWorkspaceGlob(root, g) {
			ws := readWorkspace(root, filepath.Join(root, filepath.FromSlash(dir)))
			if ws == nil || byDir[ws.dir] != nil {
				continue
			}
			// 同名子包取路径短的，嵌套子包的父目录优先级更高
			if old, ok := byName[ws.name]; !ok || len(ws.dir) < len(old.dir) {
				byName[ws.name] = ws
			}
			byDir[ws.dir] = ws
		}
	}
	return byName, byDir
}

// packageWorkspaceGlobs 读根 package.json 的 workspaces：数组，或者 { packages: [...] }（yarn 的写法）。
func packageWorkspaceGlobs(root string) []string {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal(stripJSONExtras(data), &pkg) != nil || len(pkg.Workspaces) == 0 {
		return nil
	}
	var asList []string
	var asObj struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(pkg.Workspaces, &asList) == nil {
		return asList
	}
	if json.Unmarshal(pkg.Workspaces, &asObj) == nil {
		return asObj.Packages
	}
	return nil
}

// pnpmWorkspaceGlobs 读 pnpm-workspace.yaml 的 packages：pnpm 的工作区声明在这个文件里，不在 package.json。
//
// 只认两种写法：packages: 下面换行缩进写成列表（- apps/*），或者写成一行方括号（[apps/*, packages/*]）。
// 这里不引入 YAML 库：文件里别的键（catalog、overrides……）和 YAML 的其他语法都用不上，
// 读到列表结束就停，不认识的条目跳过。
func pnpmWorkspaceGlobs(root string) []string {
	data, err := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml"))
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		// 顶层的 packages：前面不能有缩进，缩进的是别的结构里的同名键
		key, rest, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(key) != "packages" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		if rest = yamlValue(rest); rest != "" {
			return splitFlowList(rest)
		}
		var out []string
		for _, l := range lines[i+1:] {
			t := strings.TrimSpace(l)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			if !strings.HasPrefix(t, "-") {
				break // 列表结束，下面是别的键
			}
			// 排除模式（! 开头）不认，跳过
			if item := yamlValue(strings.TrimSpace(strings.TrimPrefix(t, "-"))); item != "" && !strings.HasPrefix(item, "!") {
				out = append(out, item)
			}
		}
		return out
	}
	return nil
}

// yamlValue 取一个 YAML 标量的值：去掉后面的注释和两边的引号。
func yamlValue(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, " #"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// splitFlowList 拆一行写法的列表：[apps/*, packages/*]。
func splitFlowList(s string) []string {
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	var out []string
	for _, item := range strings.Split(s[1:len(s)-1], ",") {
		if item = yamlValue(item); item != "" && !strings.HasPrefix(item, "!") {
			out = append(out, item)
		}
	}
	return out
}

// expandWorkspaceGlob 按 pnpm 的规矩展开一个工作区的 glob，返回匹配到的目录（相对仓库根，已排序去重）。
// * 匹配一层目录名里的一段，** 匹配零层或多层；不进 node_modules 和点开头的目录，也不跟符号链接。
// 根目录自己不算子包，不会出现在结果里。
func expandWorkspaceGlob(root, pattern string) []string {
	pattern = strings.Trim(filepath.ToSlash(pattern), "/")
	for strings.HasPrefix(pattern, "./") {
		pattern = strings.TrimPrefix(pattern, "./")
	}
	if pattern == "" || pattern == "." {
		return nil
	}
	matches := []string{""}
	for _, seg := range strings.Split(pattern, "/") {
		var next []string
		seen := map[string]bool{}
		add := func(dir string) {
			if !seen[dir] {
				seen[dir] = true
				next = append(next, dir)
			}
		}
		if seg == "**" {
			for _, m := range matches {
				add(m)
				for _, d := range dirsUnder(root, m) {
					add(d)
				}
			}
		} else {
			for _, m := range matches {
				for _, name := range childDirs(root, m) {
					if ok, _ := path.Match(seg, name); ok {
						add(path.Join(m, name))
					}
				}
			}
		}
		matches = next
	}
	out := matches[:0]
	for _, m := range matches {
		if m != "" {
			out = append(out, m)
		}
	}
	return out
}

// childDirs 列出一个目录（相对仓库根，空串是根）下面的子目录，已排序。
func childDirs(root, dir string) []string {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "node_modules" {
			out = append(out, e.Name())
		}
	}
	return out
}

// dirsUnder 列出一个目录下面所有的目录（不含它自己），深度优先，按名字排序。
func dirsUnder(root, dir string) []string {
	var out []string
	for _, name := range childDirs(root, dir) {
		d := path.Join(dir, name)
		out = append(out, d)
		out = append(out, dirsUnder(root, d)...)
	}
	return out
}

// readWorkspace 读一个子包目录的 package.json：名字和可能的入口。
// 没有 package.json、解析不了，或者没写 name 时返回 nil：按包名引用子包要靠 name。
func readWorkspace(root, dir string) *workspace {
	ws := readPackage(root, dir)
	if ws == nil || ws.name == "" {
		return nil
	}
	return ws
}

// readPackage 读一个目录的 package.json，不要求有 name（根上的 package.json 常常只写 scripts）。
func readPackage(root, dir string) *workspace {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Name         string            `json:"name"`
		Main         string            `json:"main"`
		Module       string            `json:"module"`
		Browser      json.RawMessage   `json:"browser"`
		Bin          json.RawMessage   `json:"bin"`
		Types        string            `json:"types"`
		Typings      string            `json:"typings"`
		Exports      json.RawMessage   `json:"exports"`
		Scripts      map[string]string `json:"scripts"`
		Dependencies map[string]string `json:"dependencies"`
	}
	if json.Unmarshal(stripJSONExtras(data), &pkg) != nil {
		return nil
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return nil
	}
	ws := &workspace{
		name: pkg.Name, dir: filepath.ToSlash(rel), scripts: pkg.Scripts,
		reactNative: pkg.Dependencies["react-native"] != "",
	}
	ws.inputs = append(ws.inputs, cleanEntry(pkg.Types), cleanEntry(pkg.Typings), cleanEntry(pkg.Main), cleanEntry(pkg.Module))
	var b string
	if json.Unmarshal(pkg.Browser, &b) == nil {
		ws.inputs = append(ws.inputs, cleanEntry(b))
	}
	ws.inputs = append(ws.inputs, exportEntries(pkg.Exports)...)
	// 构建产物不在仓库里时，入口就退回到约定位置
	ws.inputs = append(ws.inputs, "index", "src/index", "main", "src/main", "src/mod")

	ws.entryPaths = append(ws.entryPaths, pkg.Main, pkg.Module)
	ws.entryPaths = append(ws.entryPaths, stringValues(pkg.Browser)...)
	ws.entryPaths = append(ws.entryPaths, stringValues(pkg.Exports)...)
	ws.binPaths = stringValues(pkg.Bin)
	return ws
}

// stringValues 把一个 JSON 值里的字符串全找出来。exports、bin、browser 的形态很多
// （字符串、命令到路径的映射、带条件的对象、字符串数组），值里的才是文件路径，所以不分层全走一遍；键不取。
func stringValues(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var out []string
		for _, item := range list {
			out = append(out, stringValues(item)...)
		}
		return out
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []string
		for _, k := range keys {
			out = append(out, stringValues(obj[k])...)
		}
		return out
	}
	return nil
}

// cleanEntry 把 package.json 里的入口字段规整成相对包目录、不带 ./ 的路径。
func cleanEntry(s string) string {
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "./")
	if ext := path.Ext(s); ext != "" {
		s = strings.TrimSuffix(s, ext)
	}
	return s
}

// exportEntries 从 exports 字段里挖出可能的入口路径，只看根键 .。
// 它的形态很多（字符串、条件对象、字符串数组），全都递归找字符串就行。
func exportEntries(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return []string{cleanEntry(s)}
		}
		return nil
	}
	dot, ok := root["."]
	if !ok {
		return nil
	}
	var out []string
	var walk func(raw json.RawMessage)
	walk = func(raw json.RawMessage) {
		switch {
		case len(raw) == 0:
		case raw[0] == '"':
			var s string
			if json.Unmarshal(raw, &s) == nil {
				out = append(out, cleanEntry(s))
			}
		case raw[0] == '[':
			var list []json.RawMessage
			if json.Unmarshal(raw, &list) == nil {
				for _, item := range list {
					walk(item)
				}
			}
		case raw[0] == '{':
			var obj map[string]json.RawMessage
			if json.Unmarshal(raw, &obj) == nil {
				keys := make([]string, 0, len(obj))
				for k := range obj {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					walk(obj[k])
				}
			}
		}
	}
	walk(dot)
	return out
}

// skipOutputDir 排除包目录下的 lib：它是 tsc 之类编译器常见的产物目录，里面的 .d.ts 没有同名实现，
// 光靠后缀规则识别不出来。只在带 package.json 的目录下生效，src/lib 这种源码目录不受影响。
func (x *indexer) skipOutputDir(relDir string) bool {
	if path.Base(relDir) != "lib" {
		return false
	}
	_, err := os.Stat(filepath.Join(x.root, filepath.FromSlash(path.Dir(relDir)), "package.json"))
	return err == nil
}

// groupOf 决定一个目录怎么分组：子包里的目录统一归到子包这一组，
// 子包是一个整体，src 和 tests 分成两组反而看不出它是一个东西。其他情况按目录切。
func (x *indexer) groupOf(dir string) []string {
	for d := dir; d != "." && d != "/"; d = path.Dir(d) {
		if _, ok := x.wsByDir[d]; ok {
			return []string{d}
		}
	}
	if dir == "." {
		return []string{"."}
	}
	return strings.Split(dir, "/")
}

// ---------- 路径和身份 ----------

// extOf 认 .d.ts 这种双后缀。
func extOf(f string) string {
	if strings.HasSuffix(f, ".d.ts") {
		return ".d.ts"
	}
	return path.Ext(f)
}

// dirOf 是文件所在的目录，根目录记成 .。
func dirOf(f string) string {
	d := path.Dir(f)
	if d == "" || d == "/" {
		return "."
	}
	return d
}

// pkgPath 是目录对应的包路径。有包名时带上包名当前缀，和 Go 的「模块路径/目录」同一个形状，
// 外部依赖的包名不可能撞上它。
func (x *indexer) pkgPath(dir string) string {
	if x.module == "" {
		return dir
	}
	if dir == "." {
		return x.module
	}
	return x.module + "/" + dir
}

func packageID(pkg string) string { return "package:" + pkg }

// symID 是符号的身份：种类:包/文件.名字，方法再多一段所属类。
// 带文件是 JS 和 Go 最大的不同，理由见包注释。
func symID(kind schema.NodeKind, pkg, file, recv, name string) string {
	id := string(kind) + ":" + pkg + "/" + stem(file) + "."
	if recv != "" {
		return id + recv + "." + name
	}
	return id + name
}

func stem(file string) string {
	base := path.Base(file)
	if strings.HasSuffix(base, ".d.ts") {
		return strings.TrimSuffix(base, ".d.ts")
	}
	return strings.TrimSuffix(base, path.Ext(base))
}

func stripBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

// isBinary 粗判二进制：开头一段里有 NUL 就不当源码。
func isBinary(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	return bytes.IndexByte(b[:n], 0) >= 0
}

// pathRule 是 tsconfig / jsconfig 里 paths 的一行：一个键和它的几个目标，保持着书写顺序。
type pathRule struct {
	key     string
	targets []string
}

// pathAlias 是一条能拿来匹配说明符的规则。
//
// 键里没有 * 的是精确规则，说明符要和键一字不差，目标原样用。
// 键里带 * 的是模式（TS 只认一段 *）：* 前面是 prefix、后面是 suffix，中间匹配到的文本
// 替换掉目标里的第一个 *。anchor 是目标路径相对它算的目录（相对仓库根）：
// 有 baseUrl 时是 baseUrl，没有时是写 paths 的那份配置所在的目录。
type pathAlias struct {
	star    bool     // 键里有没有 *
	prefix  string   // * 前面的文本；没有 * 的规则这里是键本身
	suffix  string   // * 后面的文本
	targets []string // 目标路径，相对 anchor
	anchor  string
}

// match 报告一个模式能不能匹配这个说明符。
func (p *pathAlias) match(spec string) bool {
	return len(spec) >= len(p.prefix)+len(p.suffix) &&
		strings.HasPrefix(spec, p.prefix) && strings.HasSuffix(spec, p.suffix)
}

// aliases 是一份配置里的 paths，照 TS 的匹配规矩用。
//
// 先看精确规则，命中了就是它。都不命中再看模式：前缀最长的那个说了算（一样长的先写的说了算），
// 它的目标都试不到文件，也不再去试别的模式。
type aliases struct {
	exact    map[string]pathAlias
	patterns []pathAlias // 按书写顺序
}

// tsconfig 是一份 tsconfig / jsconfig 沿 extends 合并以后，和别名有关的部分。
//
// TS 的规矩是「相对路径相对写它的那份配置算」：baseUrl 相对声明它的那份配置所在的目录，
// 写在 base 里的 baseUrl 被 extends 继承以后不会跟着挪。paths 解析时相对 baseUrl，
// 整条继承链上都没有 baseUrl 时，相对写 paths 的那份配置所在的目录（TS 内部叫 pathsBasePath）。
type tsconfig struct {
	hasBaseURL bool
	baseURL    string // 生效的 baseUrl，绝对路径
	hasPaths   bool
	paths      []pathRule // 生效的 paths，保持着书写顺序
	pathsDir   string     // 写 paths 的那份配置所在的目录，绝对路径
	set        *aliases   // 由上面几项算出来的规则
}

// merge 用 parent 里写了的部分盖掉自己对应的部分：extends 的那头是父，自己的设置优先。
func (c *tsconfig) merge(parent *tsconfig) {
	if parent.hasBaseURL {
		c.hasBaseURL, c.baseURL = true, parent.baseURL
	}
	if parent.hasPaths {
		c.hasPaths, c.paths, c.pathsDir = true, parent.paths, parent.pathsDir
	}
}

// tsconfigRaw 是一份配置文件原样读出来的内容，还没沿 extends 合并。
type tsconfigRaw struct {
	hasBaseURL bool
	baseURL    string
	hasPaths   bool
	paths      []pathRule
	extends    []string
}

// aliasesFor 给一个目录取解析导入时要用的别名：离它最近的 tsconfig / jsconfig 里的 paths 和 baseUrl。
//
// monorepo 里每个子包往往各有一份 tsconfig（"@/*": ["./src/*"] 指的是这个子包自己的 src），
// 所以别名不能只看仓库根：从文件所在的目录一路往上找，子包配置里的 paths 只对它目录下的文件生效，
// 根上的配置对所有文件生效。自己这一层没有带别名的配置就沿用上一层的。
// 结果按目录缓存；配置文件沿 extends 合并的结果也按文件缓存，每个文件最多读一次。
func (x *indexer) aliasesFor(dir string) *aliases {
	if a, ok := x.aliasAt[dir]; ok {
		return a
	}
	a := x.configAliases(dir)
	if a == nil && dir != "." {
		a = x.aliasesFor(path.Dir(dir))
	}
	x.aliasAt[dir] = a
	return a
}

// configAliases 取一个目录里 tsconfig.json / jsconfig.json（沿 extends 合并以后）的别名。
// 同一个目录里两份都有时 tsconfig 优先；它没有别名再看 jsconfig。文件不存在或者解析不了就当没有。
func (x *indexer) configAliases(dir string) *aliases {
	abs := filepath.Join(x.root, filepath.FromSlash(dir))
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		if c := x.configOf(filepath.Join(abs, name)); c != nil && c.hasPaths {
			return c.set
		}
	}
	return nil
}

// configOf 读一份配置文件并沿 extends 合并。文件不存在、读不了、解析不了时返回 nil，结果按文件缓存。
// 循环 extends（A 继承 B、B 又继承 A）时，回到已经在合并途中的那一份就当它没贡献，不会卡死。
func (x *indexer) configOf(file string) *tsconfig {
	if c, ok := x.cfgCache[file]; ok {
		return c
	}
	if x.cfgLoad[file] {
		return nil
	}
	raw := readTsconfig(file)
	if raw == nil {
		x.cfgCache[file] = nil
		return nil
	}
	x.cfgLoad[file] = true

	// 先铺 extends 来的（写了几份就按顺序，后面的盖前面的），再铺自己的
	c := &tsconfig{}
	for _, parent := range raw.extends {
		if pf := x.resolveExtends(file, parent); pf != "" {
			if pc := x.configOf(pf); pc != nil {
				c.merge(pc)
			}
		}
	}
	dir := filepath.Dir(file)
	own := &tsconfig{hasPaths: raw.hasPaths, paths: raw.paths, pathsDir: dir}
	if raw.hasBaseURL {
		own.hasBaseURL = true
		own.baseURL = absPathFrom(dir, expandConfigDir(raw.baseURL, dir))
	}
	c.merge(own)
	c.set = x.aliasesOf(c)

	delete(x.cfgLoad, file)
	x.cfgCache[file] = c
	return c
}

// aliasesOf 把一份合并后的配置变成能拿来匹配的规则：paths 相对 baseUrl，没有 baseUrl 时相对写 paths 的那份配置所在的目录。
// 基准目录落在仓库外面时一条也用不上。
func (x *indexer) aliasesOf(c *tsconfig) *aliases {
	if !c.hasPaths {
		return nil
	}
	anchor := c.pathsDir
	if c.hasBaseURL {
		anchor = c.baseURL
	}
	rel, err := filepath.Rel(x.root, anchor)
	if err != nil {
		return nil
	}
	rel = filepath.ToSlash(rel)
	set := &aliases{exact: map[string]pathAlias{}}
	for _, rule := range c.paths {
		targets := make([]string, 0, len(rule.targets))
		for _, t := range rule.targets {
			targets = append(targets, expandConfigDir(t, c.pathsDir))
		}
		switch strings.Count(rule.key, "*") {
		case 0:
			set.exact[rule.key] = pathAlias{prefix: rule.key, targets: targets, anchor: rel}
		case 1:
			// 只认一段 *；* 前面什么都没有的规则不认，它会把所有外部依赖都卷进来
			if i := strings.IndexByte(rule.key, '*'); i > 0 {
				set.patterns = append(set.patterns, pathAlias{
					star: true, prefix: rule.key[:i], suffix: rule.key[i+1:], targets: targets, anchor: rel,
				})
			}
		}
	}
	return set
}

// readTsconfig 读一个配置文件里和别名有关的部分。文件不存在或者不是合法 JSON（允许注释和尾逗号）时返回 nil。
func readTsconfig(file string) *tsconfigRaw {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var cfg struct {
		CompilerOptions struct {
			BaseURL *string         `json:"baseUrl"`
			Paths   json.RawMessage `json:"paths"`
		} `json:"compilerOptions"`
		Extends json.RawMessage `json:"extends"`
	}
	if json.Unmarshal(stripJSONExtras(data), &cfg) != nil {
		return nil
	}
	raw := &tsconfigRaw{}
	// 空字符串在 TS 里就是当前目录
	if cfg.CompilerOptions.BaseURL != nil {
		raw.hasBaseURL = true
		raw.baseURL = *cfg.CompilerOptions.BaseURL
		if raw.baseURL == "" {
			raw.baseURL = "."
		}
	}
	raw.paths, raw.hasPaths = readPaths(cfg.CompilerOptions.Paths)
	// extends 可以写一个，也可以写一组（TS 5 以后）
	var one string
	var many []string
	switch {
	case json.Unmarshal(cfg.Extends, &one) == nil:
		raw.extends = []string{one}
	case json.Unmarshal(cfg.Extends, &many) == nil:
		raw.extends = many
	}
	return raw
}

// readPaths 按书写顺序读出 paths 里的键和目标。TS 挑模式时前缀一样长的先写的优先，所以顺序要留着，
// 不能解成 map。第二个返回值表示这份配置有没有写 paths（写成空对象也算写了：会盖掉继承来的）。
func readPaths(raw json.RawMessage) ([]pathRule, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	var rules []pathRule
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		var targets []string
		if err := dec.Decode(&targets); err != nil {
			return nil, false
		}
		rules = append(rules, pathRule{key: keyTok.(string), targets: targets})
	}
	return rules, true
}

// resolveExtends 找出 extends 指向的配置文件，找不到返回空。规则照 TS：
// 相对路径（./ ../ 或绝对路径）相对当前这份配置算，没写后缀就补 .json；
// 别的写法当成装进来的包，从配置所在目录往上找到仓库根为止找 node_modules，
// 包里按 package.json 的 tsconfig 字段找，没有这个字段就用包里的 tsconfig.json。
func (x *indexer) resolveExtends(fromFile, spec string) string {
	spec = filepath.ToSlash(spec)
	dir := filepath.Dir(fromFile)
	if filepath.IsAbs(spec) || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		return configFileAt(filepath.Join(dir, filepath.FromSlash(spec)))
	}
	pkg, sub := spec, ""
	if i := strings.IndexByte(spec, '/'); i >= 0 {
		pkg, sub = spec[:i], spec[i+1:]
		// 带作用域的包名有两段：@scope/name
		if strings.HasPrefix(pkg, "@") {
			if j := strings.IndexByte(sub, '/'); j >= 0 {
				pkg, sub = spec[:i+1+j], sub[j+1:]
			} else {
				pkg, sub = spec, ""
			}
		}
	}
	for d := dir; ; d = filepath.Dir(d) {
		inPkg := filepath.Join(d, "node_modules", filepath.FromSlash(pkg))
		if sub == "" {
			if f := configInPackage(inPkg); f != "" {
				return f
			}
		} else if f := configFileAt(filepath.Join(inPkg, filepath.FromSlash(sub))); f != "" {
			return f
		}
		if d == x.root || filepath.Dir(d) == d {
			return ""
		}
	}
}

// configFileAt 把 extends 可能指向的路径规整成存在的配置文件：是个文件就用它，
// 没写后缀的补 .json 再试，是个目录就到目录里按包的规矩找。
func configFileAt(p string) string {
	if st, err := os.Stat(p); err == nil {
		if !st.IsDir() {
			return filepath.Clean(p)
		}
		return configInPackage(p)
	}
	if !strings.HasSuffix(p, ".json") {
		if st, err := os.Stat(p + ".json"); err == nil && !st.IsDir() {
			return filepath.Clean(p + ".json")
		}
	}
	return ""
}

// configInPackage 在一个包目录里找它对外提供的配置：package.json 的 tsconfig 字段，没有就用 tsconfig.json。
func configInPackage(dir string) string {
	if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Tsconfig string `json:"tsconfig"`
		}
		if json.Unmarshal(data, &pkg) == nil && pkg.Tsconfig != "" {
			f := filepath.Join(dir, filepath.FromSlash(pkg.Tsconfig))
			if !strings.HasSuffix(f, ".json") {
				f += ".json"
			}
			if _, err := os.Stat(f); err == nil {
				return f
			}
		}
	}
	f := filepath.Join(dir, "tsconfig.json")
	if _, err := os.Stat(f); err == nil {
		return f
	}
	return ""
}

// expandConfigDir 把 TS 5.5 起支持的 ${configDir} 换成写这份配置的目录；别的原样返回。
func expandConfigDir(s, dir string) string {
	return strings.ReplaceAll(s, "${configDir}", dir)
}

// absPathFrom 把 base 相对 dir 算成绝对路径；base 自己就是绝对路径时原样用。
func absPathFrom(dir, base string) string {
	if filepath.IsAbs(base) {
		return filepath.Clean(base)
	}
	return filepath.Join(dir, filepath.FromSlash(base))
}

// ---------- 第一遍：符号 ----------

// ensurePackage 给目录建包节点。根目录的包名用 package.json 里的名字。
func (x *indexer) ensurePackage(dir string) string {
	pkg := x.pkgPath(dir)
	id := packageID(pkg)
	if _, ok := x.b.Get(id); ok {
		return id
	}
	name := path.Base(dir)
	if dir == "." {
		name = x.module
		if name == "" {
			name = "."
		}
	}
	group := x.groupOf(dir)
	x.b.Package(id, name, pkg, group, schema.Position{File: dir}, false)
	return id
}

// scanFile 建一个文件里的包、文件和所有模块级符号，并记下导入和继承关系。
func (x *indexer) scanFile(rel string, src []byte, tree *treelang.Tree) error {
	pkgDir := dirOf(rel)
	pkgID := x.ensurePackage(pkgDir)
	pkg := x.pkgPath(pkgDir)

	fileID := "file:" + rel
	x.b.Add(schema.Node{ID: fileID, Kind: schema.KindFile, Name: path.Base(rel), Pkg: pkg, Position: schema.Position{File: rel, Line: 1, Column: 1}})
	x.b.Edge(pkgID, fileID, schema.EdgeContains, 1)

	fs := &fileScan{
		rel: rel, pkg: pkg, pkgID: pkgID, src: src,
		syms:     map[string]string{},
		exported: nil,
	}
	root := tree.Root()
	for _, c := range named(root) {
		x.scanTop(c, false, "", fs)
	}
	// 事后才标记的导出：export { foo } 写在声明前面也照样生效
	for _, name := range fs.exported {
		if id, ok := fs.syms[name]; ok {
			x.b.Update(id, func(n *schema.Node) { n.Exported = true })
		}
	}
	x.syms[rel] = fs.syms
	return nil
}

// fileScan 是扫一个文件时的临时状态。
type fileScan struct {
	rel      string
	pkg      string
	pkgID    string
	src      []byte
	syms     map[string]string
	exported []string // export { x } 里出现的本地名字，文件扫完再回填
}

// scanTop 处理模块级的一个声明。ns 是所在 namespace 的名字前缀（NS.），exported 是不是被 export 了。
func (x *indexer) scanTop(n *treelang.Node, exported bool, ns string, fs *fileScan) {
	switch n.Kind() {
	case "import_statement":
		if srcNode := n.ChildByFieldName("source"); srcNode != nil {
			x.imports[fs.rel] = append(x.imports[fs.rel], parseImportClause(n, unquote(srcNode, fs.src), fs.src)...)
		}

	case "export_statement":
		if decl := n.ChildByFieldName("declaration"); decl != nil {
			x.scanTop(decl, true, ns, fs)
			return
		}
		if v := n.ChildByFieldName("value"); v != nil {
			// export default X：有名字的声明已经在别处登记，这里只管匿名的
			switch v.Kind() {
			case "arrow_function", "function_expression":
				fs.syms[ns+"default"] = x.addSymbol(schema.KindFunc, fs, ns+"default", "", true, treelang.Pos(fs.rel, v))
				fs.syms["default"] = fs.syms[ns+"default"]
				x.def[fs.rel] = fs.syms["default"]
			case "class":
				x.scanClass(v, fs, "default", true, ns)
				if id, ok := fs.syms[ns+"default"]; ok {
					x.def[fs.rel] = id
				}
			case "identifier":
				fs.exported = append(fs.exported, ns+txt(v, fs.src))
				if id, ok := fs.syms[ns+txt(v, fs.src)]; ok {
					x.def[fs.rel] = id
				}
			}
			return
		}
		// export { a as b } / export = foo：没有 source 就是导出本地名字
		if n.ChildByFieldName("source") != nil {
			return
		}
		for _, c := range named(n) {
			switch c.Kind() {
			case "identifier":
				fs.exported = append(fs.exported, ns+txt(c, fs.src))
			case "export_clause":
				for _, sp := range named(c) {
					if sp.Kind() != "export_specifier" {
						continue
					}
					if nm := sp.ChildByFieldName("name"); nm != nil {
						fs.exported = append(fs.exported, ns+txt(nm, fs.src))
					}
				}
			}
		}

	case "function_declaration", "generator_function_declaration":
		name := txt(n.ChildByFieldName("name"), fs.src)
		if name == "" {
			return
		}
		fs.syms[ns+name] = x.addSymbol(schema.KindFunc, fs, ns+name, "", exported, treelang.Pos(fs.rel, n))

	case "class_declaration", "abstract_class_declaration":
		name := txt(n.ChildByFieldName("name"), fs.src)
		if name == "" {
			return
		}
		x.scanClass(n, fs, name, exported, ns)

	case "interface_declaration":
		name := txt(n.ChildByFieldName("name"), fs.src)
		if name == "" {
			return
		}
		id := x.addSymbol(schema.KindType, fs, ns+name, "", exported, treelang.Pos(fs.rel, n))
		x.scanMembers(id, n.ChildByFieldName("body"), fs, ns+name, exported, true)
		for _, c := range named(n.ChildByFieldName("extends_type_clause")) {
			// 接口不能被 new，但接口之间的继承同样决定方法在哪，记下来给方法查找用
			if c.Kind() == "type_identifier" {
				x.parentOf[id] = nameRef{file: fs.rel, name: txt(c, fs.src)}
				break
			}
		}

	case "type_alias_declaration", "enum_declaration":
		name := txt(n.ChildByFieldName("name"), fs.src)
		if name == "" {
			return
		}
		fs.syms[ns+name] = x.addSymbol(schema.KindType, fs, ns+name, "", exported, treelang.Pos(fs.rel, n))

	case "lexical_declaration", "var_declaration":
		for _, d := range named(n) {
			if d.Kind() != "variable_declarator" {
				continue
			}
			nm := d.ChildByFieldName("name")
			if nm == nil || nm.Kind() != "identifier" {
				continue
			}
			v := d.ChildByFieldName("value")
			if v == nil || !isFunctionValue(v) {
				continue
			}
			name := txt(nm, fs.src)
			fs.syms[ns+name] = x.addSymbol(schema.KindFunc, fs, ns+name, "", exported, treelang.Pos(fs.rel, d))
		}

	case "internal_module":
		nm := n.ChildByFieldName("name")
		if nm == nil {
			return
		}
		for _, c := range named(n.ChildByFieldName("body")) {
			x.scanTop(c, exported, ns+txt(nm, fs.src)+".", fs)
		}

	case "ambient_declaration":
		// declare 是只描述不实现的声明：.d.ts 里全是它。函数签名和类照样是符号，
		// declare module "x" 是给别人补类型，不算。
		for _, c := range named(n) {
			switch c.Kind() {
			case "function_signature":
				if nm := c.ChildByFieldName("name"); nm != nil {
					name := txt(nm, fs.src)
					fs.syms[ns+name] = x.addSymbol(schema.KindFunc, fs, ns+name, "", exported, treelang.Pos(fs.rel, c))
				}
			case "module":
				// 字符串名字的是模块扩充，跳过
			default:
				x.scanTop(c, exported, ns, fs)
			}
		}
	}
}

// addSymbol 登记一个符号并挂到包上，返回 ID。
func (x *indexer) addSymbol(kind schema.NodeKind, fs *fileScan, name, recv string, exported bool, pos schema.Position) string {
	id := symID(kind, fs.pkg, fs.rel, recv, name)
	x.b.Add(schema.Node{ID: id, Kind: kind, Name: name, Pkg: fs.pkg, Position: pos, Exported: exported, Recv: recv})
	if recv == "" {
		x.b.Edge(fs.pkgID, id, schema.EdgeContains, 1)
	}
	return id
}

// scanClass 登记一个类和它的方法。类字段如果直接赋了个函数，用起来就是方法，也当方法。
func (x *indexer) scanClass(n *treelang.Node, fs *fileScan, name string, exported bool, ns string) {
	id := x.addSymbol(schema.KindType, fs, ns+name, "", exported, treelang.Pos(fs.rel, n))
	fs.syms[ns+name] = id
	x.classes[id] = &classInfo{file: fs.rel, pkg: fs.pkg, recv: ns + name}
	x.scanMembers(id, n.ChildByFieldName("body"), fs, ns+name, exported, false)

	// class_heritage 和 type_parameters 不是字段，只能按节点种类找
	for _, h := range named(n) {
		if h.Kind() != "class_heritage" {
			continue
		}
		for _, c := range named(h) {
			if c.Kind() != "extends_clause" {
				continue
			}
			if base := simpleTypeName(c, fs.src); base != "" {
				x.parentOf[id] = nameRef{file: fs.rel, name: base}
			}
		}
	}
}

// scanMembers 扫类体或接口体。isInterface 为 true 时方法签名也算方法节点，调用才有落点。
func (x *indexer) scanMembers(typeID string, body *treelang.Node, fs *fileScan, recv string, exported bool, isInterface bool) {
	if body == nil {
		return
	}
	for _, m := range named(body) {
		switch m.Kind() {
		case "method_definition", "method_signature", "abstract_method_signature":
			nm := m.ChildByFieldName("name")
			if nm == nil || (nm.Kind() != "property_identifier" && nm.Kind() != "private_property_identifier") {
				continue // 计算属性名、字符串名：叫不出稳定名字，不建节点
			}
			mid := x.addSymbol(schema.KindMethod, fs, txt(nm, fs.src), recv, exported && !hasModifier(m, fs.src), treelang.Pos(fs.rel, nm))
			x.b.Edge(typeID, mid, schema.EdgeContains, 1)
		case "field_definition", "public_field_definition":
			v := m.ChildByFieldName("value")
			nm := m.ChildByFieldName("name")
			if v == nil || nm == nil || !isFunctionValue(v) {
				continue
			}
			mid := x.addSymbol(schema.KindMethod, fs, txt(nm, fs.src), recv, exported && !hasModifier(m, fs.src), treelang.Pos(fs.rel, nm))
			x.b.Edge(typeID, mid, schema.EdgeContains, 1)
		}
	}
}

// isFunctionValue 判断一个初始化表达式是不是函数：箭头函数、函数表达式，
// 或者 memo(forwardRef(...)) 这类把函数包了一层的高阶调用。
func isFunctionValue(v *treelang.Node) bool {
	switch v.Kind() {
	case "arrow_function", "function_expression":
		return true
	case "call_expression":
		args := v.ChildByFieldName("arguments")
		if args == nil {
			return false
		}
		for _, a := range named(args) {
			if a.Kind() == "arrow_function" || a.Kind() == "function_expression" {
				return true
			}
		}
	}
	return false
}

// simpleTypeName 取 extends 后面的名字，只认不带点的简单名字；带点的是别人的名字空间，解析不了。
func simpleTypeName(n *treelang.Node, src []byte) string {
	for _, c := range named(n) {
		switch c.Kind() {
		case "identifier", "type_identifier":
			return txt(c, src)
		case "generic_type":
			return simpleTypeName(c, src)
		}
		return ""
	}
	return ""
}

// hasModifier 看方法或字段是不是 private 或 protected：类外不可见，就不算导出。
// 修饰关键字是匿名子节点，访问修饰符是一个叫 accessibility_modifier 的具名节点。
func hasModifier(n *treelang.Node, src []byte) bool {
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c.Kind() == "private" || c.Kind() == "protected" ||
			(c.Kind() == "accessibility_modifier" && (txt(c, src) == "private" || txt(c, src) == "protected")) {
			return true
		}
	}
	return false
}

// named 列出具名子节点，跳过标点、关键字和注释。
func named(n *treelang.Node) []*treelang.Node {
	if n == nil {
		return nil
	}
	var out []*treelang.Node
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c.IsNamed() && c.Kind() != "comment" {
			out = append(out, c)
		}
	}
	return out
}

func txt(n *treelang.Node, src []byte) string {
	if n == nil {
		return ""
	}
	return n.Text(src)
}

// parseImportClause 把 import 语句的子句拆成本地名字和对方的导出名。副作用导入没有子句，返回空。
func parseImportClause(n *treelang.Node, spec string, src []byte) []importSpec {
	var out []importSpec
	for _, c := range named(n) {
		switch c.Kind() {
		case "import_clause":
			for _, part := range named(c) {
				switch part.Kind() {
				case "identifier":
					out = append(out, importSpec{local: txt(part, src), spec: spec, imported: "default"})
				case "namespace_import":
					for _, id := range named(part) {
						out = append(out, importSpec{local: txt(id, src), spec: spec, imported: "*"})
					}
				case "named_imports":
					for _, sp := range named(part) {
						if sp.Kind() != "import_specifier" {
							continue
						}
						local := txt(sp.ChildByFieldName("name"), src)
						if a := sp.ChildByFieldName("alias"); a != nil {
							local = txt(a, src)
						}
						out = append(out, importSpec{local: local, spec: spec, imported: txt(sp.ChildByFieldName("name"), src)})
					}
				case "import_require_clause":
					for _, id := range named(part) {
						if id.Kind() == "identifier" {
							out = append(out, importSpec{local: txt(id, src), spec: unquote(part.ChildByFieldName("source"), src), imported: "default"})
						}
					}
				}
			}
		}
	}
	return out
}

// unquote 去掉字符串两边的引号。
func unquote(n *treelang.Node, src []byte) string {
	s := txt(n, src)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'' || s[0] == '`') {
		return s[1 : len(s)-1]
	}
	return s
}

// ---------- 说明符解析 ----------

// resolveSpec 把 import 的说明符解析成仓库里的源码文件；解析不到返回空。
// 相对路径按当前文件算；裸包名先看是不是工作区里的子包；别名按离 from 最近的 tsconfig / jsconfig 的 paths 换算；
// 都不是就是外部依赖，不归这里管。
func (x *indexer) resolveSpec(from, spec string) string {
	var base string
	switch {
	case strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../"):
		base = path.Join(dirOf(from), spec)
	case strings.HasPrefix(spec, "/"):
		base = strings.TrimPrefix(spec, "/")
	case x.wsByName[extPkgName(spec)] != nil:
		if t := x.resolveWorkspace(spec); t != "" {
			return t
		}
		// 是工作区子包但没解析出文件（比如引用的是子包的子路径、源码又在 src/ 里）：接着看别名
		t, ok := x.aliasTarget(dirOf(from), spec)
		if !ok || t == "" {
			return ""
		}
		base = t
	default:
		t, ok := x.aliasTarget(dirOf(from), spec)
		if !ok {
			return ""
		}
		if t == "" {
			return ""
		}
		base = t
	}
	base = path.Clean(base)
	if strings.HasPrefix(base, "../") {
		return ""
	}
	return x.candidate(base)
}

// resolveWorkspace 解析对工作区子包的引用：@scope/pkg 指向子包的入口，@scope/pkg/sub 指向子包里的子路径。
func (x *indexer) resolveWorkspace(spec string) string {
	ws := x.wsByName[extPkgName(spec)]
	rest := strings.TrimPrefix(strings.TrimPrefix(spec, ws.name), "/")
	if rest != "" {
		return x.candidate(path.Join(ws.dir, rest))
	}
	for _, in := range ws.inputs {
		if in == "" {
			continue
		}
		if c := x.candidate(path.Join(ws.dir, in)); c != "" {
			return c
		}
	}
	return ""
}

// aliasTarget 按别名规则换算说明符，规则取自离 dir 最近的配置，挑法照 TS（见 aliases）。
// 第二个返回值表示这个说明符是不是命中了某条规则（命中了但目标文件不在仓库里也算）。
func (x *indexer) aliasTarget(dir, spec string) (string, bool) {
	a := x.aliasesFor(dir)
	if a == nil {
		return "", false
	}
	if r, ok := a.exact[spec]; ok {
		return x.tryAlias(r, ""), true
	}
	// 前缀最长的模式说了算，一样长的先写的说了算
	var best *pathAlias
	for i := range a.patterns {
		if p := &a.patterns[i]; p.match(spec) && (best == nil || len(p.prefix) > len(best.prefix)) {
			best = p
		}
	}
	if best == nil {
		return "", false
	}
	return x.tryAlias(*best, spec[len(best.prefix):len(spec)-len(best.suffix)]), true
}

// tryAlias 依次试一条规则的目标：带 * 的键把目标里第一个 * 换成匹配到的文本，再补后缀找文件。
func (x *indexer) tryAlias(p pathAlias, matched string) string {
	for _, t := range p.targets {
		if p.star {
			t = strings.Replace(t, "*", matched, 1)
		}
		if c := x.candidate(path.Clean(path.Join(p.anchor, t))); c != "" {
			return c
		}
	}
	return ""
}

// candidate 给一个不带后缀的路径依次补后缀，返回第一个存在的源码文件。
// 说明符自己带了 .js 的，TS 项目里实际指向同名的 .ts，所以先换后缀再试原样。
func (x *indexer) candidate(p string) string {
	if x.set[p] {
		return p
	}
	if ext := path.Ext(p); ext != "" {
		stemP := strings.TrimSuffix(p, ext)
		for _, e := range resolveExts {
			if x.set[stemP+e] {
				return stemP + e
			}
		}
	}
	for _, e := range resolveExts {
		if x.set[p+e] {
			return p + e
		}
	}
	for _, e := range resolveExts {
		if idx := path.Join(p, "index"+e); x.set[idx] {
			return idx
		}
	}
	return ""
}

// extPkgName 把裸包名规整成外部包的名字：@scope/pkg/sub 取 @scope/pkg，lodash/fp 取 lodash，node:fs 取 fs。
func extPkgName(spec string) string {
	spec = strings.TrimPrefix(spec, "node:")
	parts := strings.Split(spec, "/")
	if parts[0] == "" {
		return ""
	}
	if strings.HasPrefix(parts[0], "@") && len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// importedID 解析一条导入子句指向的符号 ID。外部依赖、名字空间导入、找不到的名字都返回空。
func (x *indexer) importedID(from string, im importSpec) string {
	target := x.resolveSpec(from, im.spec)
	if target == "" {
		return ""
	}
	switch im.imported {
	case "default":
		return x.def[target]
	case "*":
		return ""
	}
	return x.syms[target][im.imported]
}

// lookupImportedName 在一个文件里按名字找符号：先看本文件声明，再看 import 进来的。
func (x *indexer) lookupImportedName(file, name string) (string, bool) {
	if id, ok := x.syms[file][name]; ok {
		return id, true
	}
	for _, im := range x.imports[file] {
		if im.local == name {
			if id := x.importedID(file, im); id != "" {
				return id, true
			}
		}
	}
	return "", false
}

// ---------- 第二遍：边 ----------

// linker 是给一个文件连边时的状态。
type linker struct {
	x      *indexer
	rel    string
	src    []byte
	pkg    string
	fileID string
}

// state 是走到语法树某个位置时的上下文，决定边的起点和名字怎么解析。
type state struct {
	owner string // 边的起点：最内层的函数、方法、类，都不在就是文件
	scope *treelang.Scope
	class string // this 所在的类；不在类里为空
	ns    string // 所在 namespace 的名字前缀，比如 NS.
}

// child 由当前状态派生一个子状态，只换需要换的字段。
func (s *state) child(owner string, scope *treelang.Scope) *state {
	return &state{owner: owner, scope: scope, class: s.class, ns: s.ns}
}

func (l *linker) edge(from, to string, kind schema.EdgeKind) { l.x.b.Edge(from, to, kind, 1) }

// linkFile 给一个文件连所有边：先是 import 语句落到包之间的导入边，再是代码里的调用和引用。
func (x *indexer) linkFile(rel string, src []byte, tree *treelang.Tree) error {
	l := &linker{x: x, rel: rel, src: src, pkg: x.pkgPath(dirOf(rel)), fileID: "file:" + rel}
	scope := treelang.NewScope(nil)
	// 文件级作用域：import 进来的名字和本文件的模块级声明。
	// 解析不到的 import 也要占位，否则同名的本地符号会被误认成它。
	for _, im := range x.imports[rel] {
		if im.local == "" {
			continue
		}
		if id := x.importedID(rel, im); id != "" {
			scope.Declare(im.local, treelang.Binding{ID: id})
		} else {
			scope.Declare(im.local, treelang.Binding{Local: true})
		}
	}
	for name, id := range x.syms[rel] {
		if name != "default" && !scope.Declared(name) {
			scope.Declare(name, treelang.Binding{ID: id})
		}
	}
	st := &state{owner: l.fileID, scope: scope}
	for _, c := range named(tree.Root()) {
		l.visit(c, st)
	}
	return nil
}

// importIsTypeOnly 报告一条 import 语句是不是只为了类型：import type …，或者所有具名导入都带 type。
// 只要有一个导入是值（默认导入、* as、不带 type 的具名导入、不带子句的副作用导入、import x = require）就算运行时的导入。
func importIsTypeOnly(n *treelang.Node) bool {
	if hasKeyword(n, "type") { // 语句级的 type：import type X from、import type * as T from
		return true
	}
	saw := false
	for _, c := range named(n) {
		if c.Kind() != "import_clause" {
			continue
		}
		for _, part := range named(c) {
			if part.Kind() != "named_imports" {
				return false
			}
			for _, sp := range named(part) {
				if sp.Kind() != "import_specifier" {
					continue
				}
				saw = true
				if !hasKeyword(sp, "type") {
					return false
				}
			}
		}
	}
	return saw
}

// exportIsTypeOnly 报告一条带 source 的 export 语句是不是只为了类型：export type { A } from，
// 或者 export { type A } from。export * from、export * as 和不带 type 的 export { A } 都是运行时的导入。
func exportIsTypeOnly(n *treelang.Node) bool {
	if hasKeyword(n, "type") {
		return true
	}
	saw := false
	for _, c := range named(n) {
		if c.Kind() != "export_clause" {
			continue
		}
		for _, sp := range named(c) {
			if sp.Kind() != "export_specifier" {
				continue
			}
			saw = true
			if !hasKeyword(sp, "type") {
				return false
			}
		}
	}
	return saw
}

// hasKeyword 报告节点的匿名子节点里有没有这个关键字（type、public 这类修饰关键字在语法树里不具名）。
func hasKeyword(n *treelang.Node, keyword string) bool {
	for i := 0; i < n.ChildCount(); i++ {
		if c := n.Child(i); !c.IsNamed() && c.Kind() == keyword {
			return true
		}
	}
	return false
}

// importEdge 把一条模块说明符落成包之间的导入边：解析到仓库里的文件就指向它所在的目录，
// 裸包名指向外部依赖的包节点，样式图片这类非源码的相对导入不建边。
// 只为了类型的导入记成 TypeOnly 的边，和同一对包之间的值导入各记一条。
func (l *linker) importEdge(spec string, typeOnly bool) {
	from := packageID(l.pkg)
	if target := l.x.resolveSpec(l.rel, spec); target != "" {
		to := packageID(l.x.pkgPath(dirOf(target)))
		if typeOnly {
			l.x.b.TypeEdge(from, to, 1)
		} else {
			l.edge(from, to, schema.EdgeImports)
		}
		return
	}
	if strings.HasPrefix(spec, ".") {
		return
	}
	if _, ok := l.x.aliasTarget(dirOf(l.rel), spec); ok {
		return
	}
	if l.x.wsByName[extPkgName(spec)] != nil {
		return // 是工作区子包但入口没解析出来，不能记成外部依赖
	}
	name := extPkgName(spec)
	if name == "" {
		return
	}
	id := packageID(name)
	l.x.b.Package(id, name, name, nil, schema.Position{}, true)
	if typeOnly {
		l.x.b.TypeEdge(from, id, 1)
		return
	}
	l.edge(from, id, schema.EdgeImports)
}

// sym 取本文件里一个模块级符号的 ID。
func (l *linker) sym(st *state, name string) string { return l.x.syms[l.rel][st.ns+name] }

// methodID 拼出类上某个方法的 ID，不存在返回空。
func (l *linker) methodID(classID, name string) string {
	c := l.x.classes[classID]
	if c == nil {
		return ""
	}
	id := symID(schema.KindMethod, c.pkg, c.file, c.recv, name)
	if l.x.b.Has(id) {
		return id
	}
	return ""
}

// callMethod 沿继承链找方法并连调用边，找到返回 true。
func (l *linker) callMethod(classID, name string, st *state) bool {
	seen := map[string]bool{}
	for c := classID; c != "" && !seen[c]; c = l.x.superOf[c] {
		seen[c] = true
		if m := l.methodID(c, name); m != "" {
			l.edge(st.owner, m, schema.EdgeCalls)
			return true
		}
	}
	return false
}

// declaredType 解析变量声明里写的类型，能落到仓库内类型节点的返回它的 ID。
// 只认简单类型名和泛型；联合类型、数组、字面量类型说不清是哪个，不解析。
func (l *linker) declaredType(ann *treelang.Node, scope *treelang.Scope) string {
	if ann == nil {
		return ""
	}
	ts := named(ann)
	if len(ts) == 0 {
		return ""
	}
	return l.typeNodeID(ts[0], scope)
}

// typeNodeID 把一个类型节点解析成类型 ID。
func (l *linker) typeNodeID(t *treelang.Node, scope *treelang.Scope) string {
	switch t.Kind() {
	case "type_identifier":
		b, ok := scope.Lookup(txt(t, l.src))
		if !ok || b.Local || b.ID == "" {
			return ""
		}
		if n, ok := l.x.b.Get(b.ID); ok && n.Kind == schema.KindType {
			return b.ID
		}
	case "generic_type":
		for _, c := range named(t) {
			return l.typeNodeID(c, scope)
		}
	}
	return ""
}

// visit 遍历一个语法节点，遇到能解析的调用和引用就连边。
// 能认出来的节点类型单独处理，认不出的默认递归进子节点。
func (l *linker) visit(n *treelang.Node, st *state) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "comment", "string", "nested_type_identifier",
		"property_identifier", "statement_identifier", "private_property_identifier",
		"property_identifier_pattern", "shorthand_property_identifier_pattern":
		return

	case "import_statement":
		if src := n.ChildByFieldName("source"); src != nil {
			l.importEdge(unquote(src, l.src), importIsTypeOnly(n))
		}

	case "export_statement":
		if src := n.ChildByFieldName("source"); src != nil {
			l.importEdge(unquote(src, l.src), exportIsTypeOnly(n))
			return
		}
		if d := n.ChildByFieldName("declaration"); d != nil {
			l.visit(d, st)
			return
		}
		v := n.ChildByFieldName("value")
		switch {
		case v == nil:
		case v.Kind() == "class":
			l.visitClass(v, "default", st)
		case v.Kind() == "arrow_function" || v.Kind() == "function_expression":
			l.functionValue(v, l.x.def[l.rel], st)
		}

	case "function_declaration", "generator_function_declaration":
		l.functionValue(n, l.sym(st, txt(n.ChildByFieldName("name"), l.src)), st)

	case "class_declaration", "abstract_class_declaration":
		l.visitClass(n, txt(n.ChildByFieldName("name"), l.src), st)

	case "internal_module":
		// namespace 里的名字在它内部可以直接用，进去时把成员放进一层作用域
		nm := txt(n.ChildByFieldName("name"), l.src)
		if nm == "" {
			return
		}
		prefix := st.ns + nm + "."
		inner := treelang.NewScope(st.scope)
		for name, id := range l.x.syms[l.rel] {
			if strings.HasPrefix(name, prefix) && !strings.Contains(strings.TrimPrefix(name, prefix), ".") {
				inner.Declare(strings.TrimPrefix(name, prefix), treelang.Binding{ID: id})
			}
		}
		body := &state{owner: st.owner, scope: inner, ns: prefix}
		for _, c := range named(n.ChildByFieldName("body")) {
			l.visit(c, body)
		}

	case "ambient_declaration":
		for _, c := range named(n) {
			switch c.Kind() {
			case "module", "function_signature":
				// 模块扩充没有运行时符号；函数签名没有函数体
			default:
				l.visit(c, st)
			}
		}

	case "lexical_declaration", "var_declaration":
		for _, d := range named(n) {
			if d.Kind() == "variable_declarator" {
				l.declarator(d, st)
			}
		}

	case "variable_declarator":
		l.declarator(n, st)

	case "method_definition":
		id := ""
		if st.class != "" {
			if nm := n.ChildByFieldName("name"); nm != nil {
				id = l.methodID(st.class, txt(nm, l.src))
			}
		}
		l.functionValue(n, id, st)

	case "field_definition", "public_field_definition":
		v := n.ChildByFieldName("value")
		if v == nil {
			return
		}
		if isFunctionValue(v) && st.class != "" {
			if nm := n.ChildByFieldName("name"); nm != nil {
				if id := l.methodID(st.class, txt(nm, l.src)); id != "" {
					l.functionValue(v, id, st)
					return
				}
			}
		}
		l.visit(v, st)

	case "arrow_function", "function_expression":
		// 当值传的匿名函数：没有自己的节点，边记在所在的函数上
		l.functionValue(n, "", st)

	case "call_expression":
		l.call(n, st)

	case "new_expression":
		l.newExpr(n, st)

	case "member_expression":
		l.member(n, st)

	case "identifier", "shorthand_property_identifier":
		l.ref(st, txt(n, l.src))

	case "type_identifier":
		l.typeRef(st, txt(n, l.src))

	case "catch_clause":
		if p := n.ChildByFieldName("parameter"); p != nil {
			for _, name := range l.patternNames(p, st) {
				st.scope.Declare(name, treelang.Binding{Local: true})
			}
		}
		l.visit(n.ChildByFieldName("body"), st)

	case "template_string":
		for _, c := range named(n) {
			if c.Kind() == "template_substitution" {
				l.visit(c, st)
			}
		}

	case "pair":
		// 键不递归：它是属性名不是变量；计算属性的键是表达式，要看
		if k := n.ChildByFieldName("key"); k != nil && k.Kind() == "computed_property_name" {
			l.visit(k, st)
		}
		l.visit(n.ChildByFieldName("value"), st)

	default:
		for _, c := range named(n) {
			l.visit(c, st)
		}
	}
}

// functionValue 处理一个有函数体的节点：参数进新作用域，函数体里的边记在 id 上。
// id 为空表示这个函数没有自己的节点，边继续记在外层。
// 值是 memo(fn) 这类调用时没有函数体，直接看参数里的函数。
func (l *linker) functionValue(n *treelang.Node, id string, st *state) {
	owner := id
	if owner == "" {
		owner = st.owner
	}
	inner := st.child(owner, treelang.NewScope(st.scope))
	if params := n.ChildByFieldName("parameters"); params != nil {
		l.bindParams(params, inner)
	}
	if body := n.ChildByFieldName("body"); body != nil {
		l.visit(body, inner)
	}
	if n.Kind() == "call_expression" {
		l.visitArgs(n, inner)
	}
}

// bindParams 把形参登记成局部变量，顺带解析参数默认值和类型标注里的引用。
func (l *linker) bindParams(params *treelang.Node, st *state) {
	for _, c := range named(params) {
		pat := c
		switch c.Kind() {
		case "required_parameter", "optional_parameter":
			if p := c.ChildByFieldName("pattern"); p != nil {
				pat = p
			}
			l.visit(c.ChildByFieldName("value"), st)
		case "rest_pattern":
			if ps := named(c); len(ps) > 0 {
				pat = ps[0]
			}
		default:
			continue
		}
		l.visit(c.ChildByFieldName("type_annotation"), st)
		tid := l.declaredType(c.ChildByFieldName("type_annotation"), st.scope)
		for _, name := range l.patternNames(pat, st) {
			st.scope.Declare(name, treelang.Binding{Local: true, Type: tid})
		}
	}
}

// patternNames 收集一个解构模式里声明的所有名字。模式里带的默认值是表达式，顺手访问。
func (l *linker) patternNames(p *treelang.Node, st *state) []string {
	var names []string
	var walk func(n *treelang.Node)
	walk = func(n *treelang.Node) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "identifier", "shorthand_property_identifier_pattern":
			names = append(names, txt(n, l.src))
		case "assignment_pattern":
			walk(n.ChildByFieldName("left"))
			l.visit(n.ChildByFieldName("right"), st)
		default:
			for _, c := range named(n) {
				walk(c)
			}
		}
	}
	walk(p)
	return names
}

// declarator 处理 const x = ... / let { a, b } = ...：声明进作用域，初始化表达式里的引用连边。
func (l *linker) declarator(d *treelang.Node, st *state) {
	nm := d.ChildByFieldName("name")
	ann := d.ChildByFieldName("type_annotation")
	l.visit(ann, st)
	tid := l.declaredType(ann, st.scope)
	v := d.ChildByFieldName("value")
	// 没写类型但初始化是 new Foo() 的，变量类型就是 Foo：TS 里这是最常见的拿到一个对象的方式
	if tid == "" && v != nil && v.Kind() == "new_expression" {
		if c := v.ChildByFieldName("constructor"); c != nil && c.Kind() == "identifier" {
			if b, ok := st.scope.Lookup(txt(c, l.src)); ok && !b.Local && b.ID != "" {
				if nt, _ := l.x.b.Get(b.ID); nt.Kind == schema.KindType {
					tid = b.ID
				}
			}
		}
	}
	for _, name := range l.patternNames(nm, st) {
		// 文件级作用域里已经登记过的模块级符号不能被局部声明盖掉
		if !st.scope.Declared(name) {
			st.scope.Declare(name, treelang.Binding{Local: true, Type: tid})
		}
	}
	if v == nil {
		return
	}
	if isFunctionValue(v) && nm != nil && nm.Kind() == "identifier" {
		if id := l.sym(st, txt(nm, l.src)); id != "" {
			l.functionValue(v, id, st)
			return
		}
		if v.Kind() == "arrow_function" || v.Kind() == "function_expression" {
			l.functionValue(v, "", st)
			return
		}
	}
	l.visit(v, st)
}

// visitClass 走一遍类：继承关系里的引用、每个方法的参数和函数体、字段的初始化表达式。
func (l *linker) visitClass(n *treelang.Node, name string, st *state) {
	id := l.sym(st, name)
	owner := id
	if owner == "" {
		owner = st.owner
	}
	cs := &state{owner: owner, scope: treelang.NewScope(st.scope), class: id, ns: st.ns}
	for _, c := range named(n) {
		if c.Kind() == "class_heritage" || c.Kind() == "type_parameters" {
			l.visit(c, cs)
		}
	}
	body := n.ChildByFieldName("body")
	if body == nil {
		return
	}
	for _, m := range named(body) {
		if m.Kind() == "class_static_block" {
			l.visit(m.ChildByFieldName("body"), cs)
			continue
		}
		l.visit(m, cs)
	}
}

// call 处理一个调用表达式：先看被调用的名字能不能解析，再看参数里的引用。
func (l *linker) call(n *treelang.Node, st *state) {
	fn := n.ChildByFieldName("function")
	args := n.ChildByFieldName("arguments")
	switch fn.Kind() {
	case "identifier":
		name := txt(fn, l.src)
		if spec := l.stringArg(args); name == "require" && spec != "" {
			l.importEdge(spec, false)
		} else {
			l.callName(name, st)
		}
	case "member_expression":
		l.memberCall(fn, st)
	case "super":
		if c := st.class; c != "" {
			if s := l.x.superOf[c]; s != "" {
				if m := l.methodID(s, "constructor"); m != "" {
					l.edge(st.owner, m, schema.EdgeCalls)
				}
			}
		}
	case "import":
		// import('…') 是运行时才加载的动态导入，不可能是只为了类型
		if spec := l.stringArg(args); spec != "" {
			l.importEdge(spec, false)
		}
	default:
		// (0, foo)()、arr[0]()、foo()() 这类：把被调用者当普通表达式走一遍
		l.visit(fn, st)
	}
	l.visitArgs(n, st)
}

// callName 解析一个裸名字调用 foo()。foo 若是个类，那是在调构造函数。
func (l *linker) callName(name string, st *state) {
	b, ok := st.scope.Lookup(name)
	if !ok || b.Local || b.ID == "" {
		return
	}
	nt, _ := l.x.b.Get(b.ID)
	if nt.Kind != schema.KindType {
		l.edge(st.owner, b.ID, schema.EdgeCalls)
		return
	}
	l.edge(st.owner, b.ID, schema.EdgeReferences)
	if c := l.methodID(b.ID, "constructor"); c != "" {
		l.edge(st.owner, c, schema.EdgeCalls)
	}
}

// memberCall 处理 a.b()：this 上的方法、super 上的方法、类型名上的静态方法、
// 声明了类型的变量上的方法。对象本身是表达式时，把它当表达式走一遍。
func (l *linker) memberCall(fn *treelang.Node, st *state) {
	obj := fn.ChildByFieldName("object")
	prop := txt(fn.ChildByFieldName("property"), l.src)
	switch obj.Kind() {
	case "this":
		l.callMethod(st.class, prop, st)
	case "super":
		if c := st.class; c != "" {
			l.callMethod(l.x.superOf[c], prop, st)
		}
	case "identifier":
		b, ok := st.scope.Lookup(txt(obj, l.src))
		if !ok {
			return // 全局对象（console、Math、JSON），不建边
		}
		if b.Local {
			if b.Type != "" {
				l.callMethod(b.Type, prop, st)
			}
			return
		}
		if nt, _ := l.x.b.Get(b.ID); b.ID != "" && nt.Kind == schema.KindType {
			if !l.callMethod(b.ID, prop, st) {
				l.edge(st.owner, b.ID, schema.EdgeReferences)
			}
		}
	default:
		l.visit(obj, st)
	}
}

// newExpr 处理 new Foo()：引用类型，构造函数存在就连调用边。
func (l *linker) newExpr(n *treelang.Node, st *state) {
	ctor := n.ChildByFieldName("constructor")
	switch ctor.Kind() {
	case "identifier":
		l.callName(txt(ctor, l.src), st)
	case "member_expression":
		l.member(ctor, st)
	default:
		l.visit(ctor, st)
	}
	l.visitArgs(n, st)
}

// member 处理不是被调用的成员访问 Point.origin、Foo.BAR：对象是类时连引用边。
func (l *linker) member(n *treelang.Node, st *state) {
	obj := n.ChildByFieldName("object")
	switch obj.Kind() {
	case "this", "super":
	case "identifier":
		b, ok := st.scope.Lookup(txt(obj, l.src))
		if ok && !b.Local && b.ID != "" {
			if nt, _ := l.x.b.Get(b.ID); nt.Kind == schema.KindType {
				l.edge(st.owner, b.ID, schema.EdgeReferences)
			}
		}
	default:
		l.visit(obj, st)
	}
}

// ref 处理一个标识符：它指向函数或类型时连引用边（把函数当值传也是引用）。
func (l *linker) ref(st *state, name string) {
	b, ok := st.scope.Lookup(name)
	if !ok || b.Local || b.ID == "" {
		return
	}
	if nt, _ := l.x.b.Get(b.ID); nt.Kind == schema.KindType || nt.Kind == schema.KindFunc {
		l.edge(st.owner, b.ID, schema.EdgeReferences)
	}
}

// typeRef 处理类型标注里的一个类型名。
func (l *linker) typeRef(st *state, name string) {
	b, ok := st.scope.Lookup(name)
	if !ok || b.Local || b.ID == "" {
		return
	}
	if nt, _ := l.x.b.Get(b.ID); nt.Kind == schema.KindType {
		l.edge(st.owner, b.ID, schema.EdgeReferences)
	}
}

// visitArgs 访问实参和显式类型实参里的表达式。
func (l *linker) visitArgs(n *treelang.Node, st *state) {
	if args := n.ChildByFieldName("arguments"); args != nil {
		for _, a := range named(args) {
			l.visit(a, st)
		}
	}
	if ta := n.ChildByFieldName("type_arguments"); ta != nil {
		for _, a := range named(ta) {
			l.visit(a, st)
		}
	}
}

// stringArg 取调用唯一的字符串实参，require 和 import() 用。
func (l *linker) stringArg(args *treelang.Node) string {
	if args == nil || args.NamedChildCount() != 1 || args.NamedChild(0).Kind() != "string" {
		return ""
	}
	return unquote(args.NamedChild(0), l.src)
}

// ---------- 启动入口 ----------

// entryExts 是把入口路径换算回源码时依次补的后缀。
var entryExts = []string{".ts", ".tsx", ".mts", ".js", ".jsx", ".mjs", ".cjs", ".cts"}

// outputDirs 是构建产物的目录名。入口指到这些目录里的文件时，要换算回源码。
var outputDirs = map[string]bool{"dist": true, "build": true, "out": true, "lib": true, "release": true}

// scriptSrcRe 认 html 里的 <script … src="…">，双引号、单引号都认。
var scriptSrcRe = regexp.MustCompile(`(?i)<script\b[^>]*\bsrc\s*=\s*(?:"([^"]*)"|'([^']*)')`)

// entries 找出两种入口所在的包，各自去重、按包 ID 排序：第一个是程序入口，第二个是库入口。
// 程序入口找不到返回 nil，引擎会退回「没人导入的算入口」；库入口找不到也是 nil。
//
// 程序入口是程序的起点，不是库对外的门面。范围是根包和所有工作区成员的 package.json。
//
// 一个包是「程序」，当且仅当满足下面任意一条：
//   - 它是仓库的根包；
//   - package.json 里有 bin（命令行程序）；
//   - 包根目录或者它下一层的 html 里有 <script src="…"> 指到本包的脚本；
//   - scripts 里有一个用来把它跑起来的脚本（见 hasRunScript）。
//
// main、module、browser、exports 指到的文件，包是程序时算程序入口；包不是程序时算库入口（Graph.LibEntries）：
// 要发布的库，它的 main 是别的代码 import 它的时候进来的地方，不是程序的起点。
// 下面这些不用看上面四条，永远算程序入口：bin 指到的文件；scripts 的命令里对得上仓库里真实文件的路径；
// html 里的脚本；React Native 的约定（包根目录有 index.js、index.ts 或 index.tsx，并且依赖里有 react-native）。
//
// 指到构建产物的路径先换算回源码（见 sourceOfEntry），对不上源码的忽略。入口文件所在的目录就是入口包。
// 一个包只报一种入口：库包的 main 和它的 scripts 指到的文件落在同一个包里时，按程序入口算，不再报成库入口。
// 代码里另起的进程（utilityProcess、worker_threads 这一类）这一版不找。
func (x *indexer) entries() (programs, libs []string) {
	dirs := []string{"."}
	for d := range x.wsByDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)

	// pkgOf 是入口文件所在的包；路径没对上源码、或者包不在图里时返回空
	pkgOf := func(file string) string {
		if file == "" {
			return ""
		}
		id := packageID(x.pkgPath(dirOf(file)))
		if !x.b.Has(id) {
			return ""
		}
		return id
	}
	found, libFound := map[string]bool{}, map[string]bool{}
	add := func(file string) {
		if id := pkgOf(file); id != "" {
			found[id] = true
		}
	}
	for _, dir := range dirs {
		ws := readPackage(x.root, filepath.Join(x.root, filepath.FromSlash(dir)))
		if ws == nil {
			continue
		}
		htmls := x.htmlEntries(dir)
		program := dir == "." || len(ws.binPaths) > 0 || len(htmls) > 0 || hasRunScript(ws.scripts)
		for _, p := range ws.entryPaths {
			id := pkgOf(x.sourceOfEntry(dir, p))
			if id == "" {
				continue
			}
			if program {
				found[id] = true
			} else {
				libFound[id] = true
			}
		}
		for _, p := range ws.binPaths {
			add(x.sourceOfEntry(dir, p))
		}
		if ws.reactNative {
			for _, name := range []string{"index.js", "index.ts", "index.tsx"} {
				if f := x.entryFile(path.Join(dir, name)); f != "" {
					add(f)
					break
				}
			}
		}
		names := make([]string, 0, len(ws.scripts))
		for name := range ws.scripts {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			for _, p := range scriptPaths(ws.scripts[name]) {
				add(x.entryFile(path.Join(dir, p)))
			}
		}
		for _, f := range htmls {
			add(f)
		}
	}
	// 已经是程序入口的包不再报成库入口
	for id := range libFound {
		if !found[id] {
			libs = append(libs, id)
		}
	}
	sort.Strings(libs)
	if len(found) == 0 {
		return nil, libs
	}
	programs = make([]string, 0, len(found))
	for id := range found {
		programs = append(programs, id)
	}
	sort.Strings(programs)
	return programs, libs
}

// runScriptNames 是「把包跑起来」的脚本名：start、dev、serve、run、launch、preview。
// build、test、lint、typecheck、check 这些是开发和检查，不算。
var runScriptNames = []string{"start", "dev", "serve", "run", "launch", "preview"}

// hasRunScript 报告 scripts 里有没有一个用来把包跑起来的脚本。名字要正好是 start、dev 这类词，
// 或者以它开头、后面紧跟分隔符（dev:web、start-super-agent、preview.foo）；
// 光是前缀一样的不算（runtime:x 不是 run）。
func hasRunScript(scripts map[string]string) bool {
	for name := range scripts {
		for _, kw := range runScriptNames {
			if name == kw || strings.HasPrefix(name, kw) && len(name) > len(kw) && strings.ContainsRune(":-_./", rune(name[len(kw)])) {
				return true
			}
		}
	}
	return false
}

// sourceOfEntry 把 package.json、html 指到的路径换算回仓库里的源码文件；对不上返回空。p 相对包目录。
//
// 指到的是构建产物时（dist、build、out、lib、release 这些目录，以及 dist-xxx 目录）要换算回源码：
// dist-xxx 按去掉 dist- 的同名目录算（dist-electron/main.js 对 electron/main.ts），
// 或者去掉产物目录（dist/index.js 对 index.ts）；去掉后缀后依次补 .ts .tsx .mts .js .jsx .mjs，
// 再在前面加 src/ 试一遍（tsc 这类打包器把 src/ 编译到产物根上）。
func (x *indexer) sourceOfEntry(pkgDir, p string) string {
	// 规整掉 ./ 和重复的斜杠，下面的分段才对得上
	p = path.Clean(filepath.ToSlash(p))
	if p == "" || p == "." || strings.Contains(p, "*") || strings.HasPrefix(p, "..") {
		return ""
	}
	stems := []string{p}
	if segs := strings.Split(p, "/"); len(segs) > 1 {
		head, rest := segs[0], strings.Join(segs[1:], "/")
		if stripped := strings.TrimPrefix(head, "dist-"); stripped != head && stripped != "" {
			stems = append(stems, stripped+"/"+rest)
		}
		if outputDirs[head] || strings.HasPrefix(head, "dist-") {
			stems = append(stems, rest)
		}
	}
	for _, stem := range stems {
		for _, prefix := range []string{"", "src/"} {
			if f := x.entryFile(path.Join(pkgDir, prefix, stem)); f != "" {
				return f
			}
		}
	}
	return ""
}

// entryFile 报告一个仓库里的路径是不是被索引的源码文件；带后缀而原样对不上、或者不带后缀的，依次补后缀再找。
func (x *indexer) entryFile(p string) string {
	p = path.Clean(filepath.ToSlash(p))
	if strings.HasPrefix(p, "../") {
		return ""
	}
	if ext := path.Ext(p); ext != "" {
		if x.set[p] && srcExts[ext] {
			return p
		}
		p = strings.TrimSuffix(p, ext)
	}
	for _, e := range entryExts {
		if x.set[p+e] {
			return p + e
		}
	}
	return ""
}

// htmlEntries 读一个包根目录和它下一层的 html 文件，找出 <script src="…"> 指到、并且能对上源码的文件。
// 以 / 开头的地址按包根算（Vite 这类打包器的约定），别的按 html 自己所在的目录算；外链不认。
func (x *indexer) htmlEntries(dir string) []string {
	abs := filepath.Join(x.root, filepath.FromSlash(dir))
	htmls := htmlFilesIn(abs)
	for _, sub := range childDirs(x.root, dir) {
		htmls = append(htmls, htmlFilesIn(filepath.Join(abs, filepath.FromSlash(sub)))...)
	}
	var out []string
	for _, hp := range htmls {
		data, err := os.ReadFile(hp)
		if err != nil {
			continue
		}
		for _, m := range scriptSrcRe.FindAllStringSubmatch(string(data), -1) {
			src := m[1]
			if src == "" {
				src = m[2]
			}
			if src == "" || strings.HasPrefix(src, "#") || strings.Contains(src, ":") {
				continue // 空的、页内锚点、http: data: 这类外链
			}
			if i := strings.IndexAny(src, "?#"); i >= 0 {
				src = src[:i]
			}
			rel := src
			if strings.HasPrefix(src, "/") {
				rel = path.Join(dir, strings.TrimPrefix(src, "/"))
			} else {
				rel = path.Join(x.relDir(filepath.Dir(hp)), src)
			}
			// 只认这个包里面的文件
			if dir == "." {
				if rel == ".." || strings.HasPrefix(rel, "../") {
					continue
				}
			} else if !strings.HasPrefix(rel, dir+"/") {
				continue
			} else {
				rel = strings.TrimPrefix(rel, dir+"/")
			}
			out = append(out, x.sourceOfEntry(dir, rel))
		}
	}
	return out
}

// htmlFilesIn 列出一个目录直接的 html 文件（不往下找）。
func htmlFilesIn(abs string) []string {
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".html") {
			out = append(out, filepath.Join(abs, e.Name()))
		}
	}
	return out
}

// relDir 把一个绝对路径换回相对仓库根的目录，斜杠分隔。
func (x *indexer) relDir(abs string) string {
	rel, err := filepath.Rel(x.root, abs)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}

// scriptPaths 从一条 npm script 命令里取出像文件路径的片段：按空白和 shell 的连接符切开，去掉引号，
// --config=x 这类取等号后面的。只是取出候选，对不对得上仓库里的文件由调用方判断。
func scriptPaths(cmd string) []string {
	fields := strings.FieldsFunc(cmd, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("&|;<>()", r)
	})
	var out []string
	for _, f := range fields {
		f = strings.Trim(f, "\"'`")
		// 前面的 --xxx=、KEY= 不是路径的一部分
		if i := strings.IndexByte(f, '='); i >= 0 && i < len(f)-1 {
			f = f[i+1:]
		}
		f = strings.Trim(f, "\"'`,:")
		if f == "" || strings.HasPrefix(f, "-") || strings.HasPrefix(f, "$") || strings.HasPrefix(f, "~") {
			continue
		}
		// 既没有目录也没有后缀的词不是路径（vite、jest、pnpm 这些命令名）
		if !strings.Contains(f, "/") && path.Ext(f) == "" {
			continue
		}
		out = append(out, strings.TrimPrefix(f, "./"))
	}
	return out
}

// packageName 读 package.json 的 name；没有或者解析不了就当没有包名。
func packageName(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(stripJSONExtras(data), &pkg) != nil {
		return ""
	}
	return pkg.Name
}

// stripJSONExtras 去掉注释和尾逗号。tsconfig 允许写注释，标准 JSON 不认。
func stripJSONExtras(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		c := b[i]
		switch {
		case c == '"':
			j := i + 1
			for j < len(b) && b[j] != '"' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			j++
			out = append(out, b[i:j]...)
			i = j
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
				i++
			}
			i += 2
		default:
			out = append(out, c)
			i++
		}
	}
	return trailing1.ReplaceAll(out, []byte("$1"))
}
