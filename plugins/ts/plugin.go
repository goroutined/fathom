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
package tsplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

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
		aliases:  loadAliases(root),
	}
	x.wsByName, x.wsByDir = loadWorkspaces(root)
	if err := x.run(); err != nil {
		return nil, err
	}
	return x.b.Graph(p.Lang()), nil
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

	parentOf map[string]nameRef // 类 ID -> 父类名字
	superOf  map[string]string  // 类 ID -> 父类 ID
	aliases  []pathAlias

	// 工作区：monorepo 里的子包之间用包名互相引用（@scope/pkg），不走相对路径。
	// 不认识工作区，这些引用就全成了「外部依赖」，架构图上内部边所剩无几。
	wsByName map[string]*workspace
	wsByDir  map[string]*workspace
}

func (x *indexer) run() error {
	all, err := treelang.WalkFiles(x.root, allExts, skipDir, x.skipOutputDir)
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
}

// loadWorkspaces 读根 package.json 的 workspaces，把每个子包的包名和目录记下来。
// 根目录自己不算子包：单包项目里所有文件都在根下，它不是一个「分组」。
func loadWorkspaces(root string) (map[string]*workspace, map[string]*workspace) {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return nil, nil
	}
	var pkg struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal(data, &pkg) != nil || len(pkg.Workspaces) == 0 {
		return nil, nil
	}
	var globs []string
	var asList []string
	var asObj struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(pkg.Workspaces, &asList) == nil {
		globs = asList
	} else if json.Unmarshal(pkg.Workspaces, &asObj) == nil {
		globs = asObj.Packages
	}

	byName := map[string]*workspace{}
	byDir := map[string]*workspace{}
	for _, g := range globs {
		matches, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(g)))
		for _, m := range matches {
			st, err := os.Stat(m)
			if err != nil || !st.IsDir() {
				continue
			}
			ws := readWorkspace(root, m)
			if ws == nil {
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

// readWorkspace 读一个子包目录的 package.json：名字和可能的入口。
func readWorkspace(root, dir string) *workspace {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Name    string          `json:"name"`
		Main    string          `json:"main"`
		Module  string          `json:"module"`
		Browser json.RawMessage `json:"browser"`
		Types   string          `json:"types"`
		Typings string          `json:"typings"`
		Exports json.RawMessage `json:"exports"`
	}
	if json.Unmarshal(stripJSONExtras(data), &pkg) != nil || pkg.Name == "" {
		return nil
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return nil
	}
	ws := &workspace{name: pkg.Name, dir: filepath.ToSlash(rel)}
	ws.inputs = append(ws.inputs, cleanEntry(pkg.Types), cleanEntry(pkg.Typings), cleanEntry(pkg.Main), cleanEntry(pkg.Module))
	var b string
	if json.Unmarshal(pkg.Browser, &b) == nil {
		ws.inputs = append(ws.inputs, cleanEntry(b))
	}
	ws.inputs = append(ws.inputs, exportEntries(pkg.Exports)...)
	// 构建产物不在仓库里时，入口就退回到约定位置
	ws.inputs = append(ws.inputs, "index", "src/index", "main", "src/main", "src/mod")
	return ws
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

// pathAlias 是 tsconfig / jsconfig 里 paths 的一条别名规则。
// 比如 "@/*": ["src/*"] 记成前缀 @ 和目标前缀 src。
type pathAlias struct {
	prefix  string // 匹配的说明符前缀（去掉 * 号以后）
	targets []string
	base    string // 相对仓库根的目录
}

// loadAliases 读根目录的 tsconfig.json / jsconfig.json 里的路径别名。
// 只看根目录这一份：monorepo 里每个子包各有一份，第一版不做。
func loadAliases(root string) []pathAlias {
	var out []pathAlias
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		var cfg struct {
			CompilerOptions struct {
				BaseURL string              `json:"baseUrl"`
				Paths   map[string][]string `json:"paths"`
			} `json:"compilerOptions"`
		}
		if json.Unmarshal(stripJSONExtras(data), &cfg) != nil {
			continue
		}
		keys := make([]string, 0, len(cfg.CompilerOptions.Paths))
		for k := range cfg.CompilerOptions.Paths {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, pathAlias{
				prefix:  strings.TrimSuffix(k, "*"),
				targets: cfg.CompilerOptions.Paths[k],
				base:    cfg.CompilerOptions.BaseURL,
			})
		}
		if len(out) > 0 {
			break
		}
	}
	return out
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
// 相对路径按当前文件算；裸包名先看是不是工作区里的子包；别名按 tsconfig 的 paths 换算；
// 都不是就是外部依赖，不归这里管。
func (x *indexer) resolveSpec(from, spec string) string {
	var base string
	switch {
	case strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../"):
		base = path.Join(dirOf(from), spec)
	case strings.HasPrefix(spec, "/"):
		base = strings.TrimPrefix(spec, "/")
	case x.wsByName[extPkgName(spec)] != nil:
		return x.resolveWorkspace(spec)
	default:
		t, ok := x.aliasTarget(spec)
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

// aliasTarget 按别名规则换算说明符。第二个返回值表示这个说明符是不是命中了某条别名。
func (x *indexer) aliasTarget(spec string) (string, bool) {
	for _, a := range x.aliases {
		if a.prefix == "" || !strings.HasPrefix(spec, a.prefix) {
			continue
		}
		rest := spec[len(a.prefix):]
		for _, t := range a.targets {
			repl := strings.ReplaceAll(t, "*", rest)
			p := path.Clean(path.Join(a.base, repl))
			if c := x.candidate(p); c != "" {
				return c, true
			}
		}
		return "", true
	}
	return "", false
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

// importEdge 把一条模块说明符落成包之间的导入边：解析到仓库里的文件就指向它所在的目录，
// 裸包名指向外部依赖的包节点，样式图片这类非源码的相对导入不建边。
func (l *linker) importEdge(spec string) {
	from := packageID(l.pkg)
	if target := l.x.resolveSpec(l.rel, spec); target != "" {
		l.edge(from, packageID(l.x.pkgPath(dirOf(target))), schema.EdgeImports)
		return
	}
	if strings.HasPrefix(spec, ".") {
		return
	}
	if _, ok := l.x.aliasTarget(spec); ok {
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
			l.importEdge(unquote(src, l.src))
		}

	case "export_statement":
		if src := n.ChildByFieldName("source"); src != nil {
			l.importEdge(unquote(src, l.src))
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
			l.importEdge(spec)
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
		if spec := l.stringArg(args); spec != "" {
			l.importEdge(spec)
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
