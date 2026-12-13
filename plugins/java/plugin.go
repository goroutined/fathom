// Package javaplugin 把 Java 仓库解析成 schema.Graph。
//
// 边界约定：这个包只能 import schema 和 plugins/internal 下的公共辅助包，不得 import 引擎的任何包。
// 语法树是 tree-sitter 的，它一个字都进不了内核。
//
// 概念对照：
//   - 包就是 package，分组按包名段切，但会先去掉所有包共有的前缀（com.example.app 这一段），
//     否则整个仓库会被分进同一个组。
//   - 类、接口、枚举、记录、注解都是类型；嵌套类型的身份带外围类型（Outer.Inner）。
//   - 导入边来自 import 语句，另外对别的包里类型的引用也会补一条，全限定名不用 import 也能引用。
//   - Java 是静态类型的，参数、局部变量、字段上写的类型足够解析绝大多数 x.m() 调用，
//     沿 extends/implements 链找方法；推断类型（var、泛型推断、链式调用）解析不了，不建边。
//
// 测试代码和另两种语言一个规矩：src/test 下的源码算被测包的测试文件，只建文件节点，
// 不建符号、不产生依赖。包名在主代码里不存在（只有测试才有的包名）时不进地图。
// 示例、基准、固定数据目录也和另两种语言一样不进地图；名单在 treelang，这里只拿它对包路径以外的目录段。
package javaplugin

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	javagrammar "github.com/odvcencio/gotreesitter/grammars/java"

	"github.com/goroutined/fathom/plugins/internal/treelang"
	"github.com/goroutined/fathom/schema"
)

// Plugin 是 Java 插件。
type Plugin struct{}

// New 创建插件。
func New() *Plugin { return &Plugin{} }

// Lang 返回语言名，写进 Graph.Lang，页面按它挑语法高亮规则。
func (p *Plugin) Lang() string { return "java" }

// RuleVersion 返回插件的规则版本，内核靠它让旧快照自动作废（接口是 engine/internal/index 里的 RuleVersioned，这里不用 import）。
// 每改一次会影响产出的规则就加一：哪些目录跳过、测试代码怎么算、导入和引用怎么解析；
// plugins/internal/treelang 里影响 java、ts 产出的改动，两个插件都要加。只修问题、改性能而不改产出的不用动。
// 现在的规则（版本 2）：src/test 下的源码只建文件节点，示例等目录不进地图，含 main 方法的类所在的包报成入口。
func (p *Plugin) RuleVersion() int { return 2 }

// Match 让插件自己认领仓库：根目录有 Maven 或 Gradle 的构建文件就是 Java 项目。
func (p *Plugin) Match(root string) bool {
	for _, f := range []string{"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			return true
		}
	}
	return false
}

var (
	javaExts = map[string]bool{".java": true}
	javaSkip = map[string]bool{"build": true, "out": true, "target": true, "bin": true, "node_modules": true}
)

// isTestSource 报告一个源码文件是不是在测试源码根 src/test 下（Maven 和 Gradle 的约定）。
func isTestSource(rel string) bool {
	parts := strings.Split(rel, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "src" && parts[i+1] == "test" {
			return true
		}
	}
	return false
}

// inNotProductDir 报告一个源码文件是不是落在「不是产品」的目录里（示例、基准、固定数据，名单在 treelang）。
//
// 只拿名单去对包路径以外的目录段。Java 的包名会映成目录，com.example.app 的目录里就有一个叫 example 的段，
// 按整条路径匹配会把这类包整个误伤。包路径的段数就是包名里的段数，从目录末尾数出来，
// 剩下的前缀才是模块和源码根。目录不比包路径长（包名和目录对不上）时没有前缀可查，不排除。
func inNotProductDir(rel, pkg string) bool {
	segs := strings.Split(path.Dir(rel), "/")
	n := 0
	if pkg != "(default)" {
		n = strings.Count(pkg, ".") + 1
	}
	if n >= len(segs) {
		return false
	}
	return treelang.HasNotProductDir(strings.Join(segs[:len(segs)-n], "/"))
}

// constructorName 是构造器在图里的名字；重载时后面会带参数类型。
const constructorName = "constructor"

// Index 解析 root 下的 Java 项目并返回整张图。
func (p *Plugin) Index(ctx context.Context, root string) (*schema.Graph, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("解析仓库路径失败: %w", err)
	}
	parser := treelang.NewParser(javagrammar.Language)

	x := &indexer{
		ctx: ctx, root: root, parser: parser,
		b:           treelang.NewBuilder(root, mavenModule(root)),
		pkgOfFile:   map[string]string{},
		pkgDir:      map[string]string{},
		testFiles:   map[string]string{},
		top:         map[string]map[string]string{},
		nested:      map[string]map[string]string{},
		parentType:  map[string]string{},
		typeFile:    map[string]string{},
		isInterface: map[string]bool{},
		fields:      map[string]map[string]string{},
		methods:     map[string]map[string][]methodInfo{},
		imports:     map[string]*fileImports{},
		superNames:  map[string][]superRef{},
		supers:      map[string][]string{},
		methodAt:    map[string]map[int]string{},
		entryPkgs:   map[string]bool{},
	}
	if err := x.run(); err != nil {
		return nil, err
	}
	g := x.b.Graph(p.Lang())
	g.Entries = x.entries()
	return g, nil
}

// methodInfo 是一个方法或构造器。
type methodInfo struct {
	id     string
	arity  int    // 形参个数，可变参数算一个
	params string // 形参类型文本，只有重载的方法才带在名字里
}

// fileImports 是一个编译单元的 import 语句。
type fileImports struct {
	single         map[string]string // 单类型导入：简单名 -> 完整名
	wildcard       []string          // 按需导入的包：a.b.*
	staticSingle   map[string]string // 静态导入的单个成员：方法名 -> a.b.C
	staticWildcard []string          // 静态按需导入：a.b.C.*
}

// superRef 是一个父类型的名字，等所有类型都登记完再解析成 ID。
type superRef struct {
	file string
	name string
}

type indexer struct {
	ctx    context.Context
	root   string
	parser *treelang.Parser
	b      *treelang.Builder

	files     []string
	pkgOfFile map[string]string // 文件 -> 包名
	pkgDir    map[string]string // 包 -> 第一次见到它的目录
	testFiles map[string]string // 测试源码 -> 包名，等主代码的包都见齐了再决定挂到哪

	top         map[string]map[string]string // 包 -> 顶层类型名 -> 类型 ID
	nested      map[string]map[string]string // 外围类型 ID -> 嵌套类型名 -> 类型 ID
	parentType  map[string]string            // 类型 ID -> 外围类型 ID
	typeFile    map[string]string            // 类型 ID -> 所在文件
	isInterface map[string]bool
	fields      map[string]map[string]string       // 类型 ID -> 字段名 -> 类型文本
	methods     map[string]map[string][]methodInfo // 类型 ID -> 方法名 -> 方法
	imports     map[string]*fileImports            // 文件 -> import
	superNames  map[string][]superRef
	supers      map[string][]string       // 类型 ID -> 父类型 ID
	methodAt    map[string]map[int]string // 文件 -> 方法声明起始字节 -> 方法 ID
	prefix      []string                  // 所有包共有的前缀，分组时去掉
	entryPkgs   map[string]bool           // 含 main 方法的类所在的包，启动入口
}

func (x *indexer) run() error {
	files, err := treelang.WalkFiles(x.root, javaExts, javaSkip, nil)
	if err != nil {
		return err
	}
	// 第一遍：包、文件、类型、方法，记下导入和继承。树处理完就释放，不攒到第二遍。
	// 测试源码和不是产品的目录里的文件只在第一遍里看一眼，不登记，第二遍不用再解析。
	if err := treelang.EachFile(x.ctx, x.root, files, x.parserFor, nil, x.scanFile); err != nil {
		return err
	}
	// 登记过包名的才是主代码
	var main []string
	for _, f := range files {
		if _, ok := x.pkgOfFile[f]; ok {
			main = append(main, f)
		}
	}

	// 包节点这时候才能建：分组要去掉公共前缀，前缀得看齐所有包才知道。
	x.prefix = commonPrefix(x.pkgOfFile)
	pkgs := make([]string, 0, len(x.pkgDir))
	for p := range x.pkgDir {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	for _, p := range pkgs {
		name := p
		if i := strings.LastIndexByte(p, '.'); i >= 0 {
			name = p[i+1:]
		}
		x.b.Package(packageID(p), name, p, groupUnder(p, x.prefix), schema.Position{File: x.pkgDir[p]}, false)
	}
	x.addTestFiles()

	// 父类型名字解析成 ID：方法查找要沿继承链走，链必须先连好。
	ids := make([]string, 0, len(x.superNames))
	for id := range x.superNames {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, ref := range x.superNames[id] {
			if sid := resolveDotted(x, x.scopeOf(ref.file, x.parentType[id]), ref.name); sid != "" {
				x.supers[id] = append(x.supers[id], sid)
			}
		}
	}

	// 第二遍：类型头、字段、方法体里的引用和调用。树是重新解析的。
	return treelang.EachFile(x.ctx, x.root, main, x.parserFor, nil, x.linkFile)
}

// parserFor 只有一种语法，返回同一个解析器。
func (x *indexer) parserFor(rel string) *treelang.Parser { return x.parser }

// methodID 取一个方法声明在第一遍里登记的 ID；没登记过返回空。
func (x *indexer) methodID(rel string, decl *treelang.Node) string {
	if decl == nil {
		return ""
	}
	return x.methodAt[rel][decl.StartByte()]
}

// ---------- 身份 ----------

func packageID(pkg string) string { return "package:" + pkg }

// typeID 是类型的身份：包加嵌套路径。文件名在 Java 里就是公共类名，不需要进身份。
func typeID(pkg, full string) string { return "type:" + pkg + "." + full }

// groupUnder 把包名切成段并去掉公共前缀。前缀本身的包（类直接放在根包里）单独成一组，
// 组名用完整的根包名，不然它只是一个点，看不出是什么。
func groupUnder(pkg string, prefix []string) []string {
	segs := strings.Split(pkg, ".")
	if len(segs) == len(prefix) {
		if len(prefix) > 0 {
			return []string{strings.Join(prefix, ".")}
		}
		return []string{"."}
	}
	return segs[len(prefix):]
}

// commonPrefix 求所有包名段的公共前缀。包都长在 com.example.app 下面时，
// 不去掉它，整个仓库就会按前两段被分成一个组。
func commonPrefix(pkgOfFile map[string]string) []string {
	var prefix []string
	first := true
	for _, pkg := range pkgOfFile {
		segs := strings.Split(pkg, ".")
		if first {
			prefix, first = segs, false
			continue
		}
		n := 0
		for n < len(prefix) && n < len(segs) && prefix[n] == segs[n] {
			n++
		}
		prefix = prefix[:n]
	}
	return prefix
}

// mavenModule 读 pom.xml 的坐标，只用来展示。
func mavenModule(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "pom.xml"))
	if err != nil {
		return ""
	}
	group := xmlTag(data, "groupId")
	artifact := xmlTag(data, "artifactId")
	if artifact == "" {
		return ""
	}
	if group != "" {
		return group + ":" + artifact
	}
	return artifact
}

var xmlTagRe = regexp.MustCompile(`(?s)<([A-Za-z][\w.-]*)\s*>\s*([^<]*?)\s*</`)
var xmlParentRe = regexp.MustCompile(`(?s)<parent>.*?</parent>`)
var xmlProjectRe = regexp.MustCompile(`(?s)<project[^>]*>(.*)</project>`)

// xmlTag 取第一个同名标签的文本。先去掉 parent 块：Maven 项目常从父 POM 继承坐标，那不是它自己的。
func xmlTag(data []byte, tag string) string {
	s := string(data)
	if m := xmlProjectRe.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	s = xmlParentRe.ReplaceAllString(s, "")
	for _, m := range xmlTagRe.FindAllStringSubmatch(s, -1) {
		if m[1] == tag {
			return m[2]
		}
	}
	return ""
}

// named 列出具名子节点，跳过标点、关键字和注释。
func named(n *treelang.Node) []*treelang.Node {
	if n == nil {
		return nil
	}
	var out []*treelang.Node
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c.IsNamed() && c.Kind() != "line_comment" && c.Kind() != "block_comment" {
			out = append(out, c)
		}
	}
	return out
}

func txt(n *treelang.Node, src []byte) string { return treelang.Text(n, src) }

// dotted 把 scoped_identifier / scoped_type_identifier 这种嵌套点号节点拼成一个字符串。
func dotted(n *treelang.Node, src []byte) string {
	switch n.Kind() {
	case "scoped_identifier", "scoped_type_identifier":
		var b strings.Builder
		for _, c := range named(n) {
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(dotted(c, src))
		}
		return b.String()
	}
	return txt(n, src)
}

// hasModifier 看声明是不是 public 或 protected：类外可见就算导出。
func isExported(decl *treelang.Node, src []byte) bool {
	for _, c := range named(decl) {
		if c.Kind() != "modifiers" {
			continue
		}
		for i := 0; i < c.ChildCount(); i++ {
			k := c.Child(i).Kind()
			if k == "public" || k == "protected" {
				return true
			}
		}
	}
	return false
}

// ---------- 第一遍：类型和方法 ----------

// scanFile 建一个文件里的文件节点、导入表和所有类型。
func (x *indexer) scanFile(rel string, src []byte, tree *treelang.Tree) error {
	root := tree.Root()
	pkg := ""
	fi := &fileImports{single: map[string]string{}, staticSingle: map[string]string{}}
	var types []*treelang.Node
	for _, c := range named(root) {
		switch c.Kind() {
		case "package_declaration":
			for _, p := range named(c) {
				pkg = dotted(p, src)
			}
		case "import_declaration":
			x.scanImport(c, fi, src)
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
			types = append(types, c)
		}
	}
	if pkg == "" {
		pkg = "(default)"
	}
	if inNotProductDir(rel, pkg) {
		return nil
	}
	if isTestSource(rel) {
		// 测试源码不成包、不建符号：只记下包名，等主代码的包都见齐了再挂到同名的包上
		x.testFiles[rel] = pkg
		return nil
	}
	x.pkgOfFile[rel] = pkg
	if _, ok := x.pkgDir[pkg]; !ok {
		x.pkgDir[pkg] = path.Dir(rel)
	}
	x.imports[rel] = fi

	fileID := "file:" + rel
	x.b.Add(schema.Node{ID: fileID, Kind: schema.KindFile, Name: path.Base(rel), Pkg: pkg, Position: schema.Position{File: rel, Line: 1, Column: 1}})
	x.b.Edge(packageID(pkg), fileID, schema.EdgeContains, 1)
	for _, t := range types {
		x.collectType(t, pkg, "", "", rel, src)
	}
	return nil
}

// addTestFiles 把测试源码挂到同名的包上，只建文件节点和一条包含边。
// 主代码里没有这个包名（只有测试才有的包）时不进地图，也不为它建包。
// 顺序固定，两个快照之间节点的登记顺序才一致。
func (x *indexer) addTestFiles() {
	files := make([]string, 0, len(x.testFiles))
	for rel := range x.testFiles {
		files = append(files, rel)
	}
	sort.Strings(files)
	for _, rel := range files {
		pkg := x.testFiles[rel]
		if _, ok := x.pkgDir[pkg]; !ok {
			continue
		}
		x.b.Add(schema.Node{
			ID: "file:" + rel, Kind: schema.KindFile, Name: path.Base(rel), Pkg: pkg,
			Position: schema.Position{File: rel, Line: 1, Column: 1}, Attrs: treelang.TestAttrs(),
		})
		x.b.Edge(packageID(pkg), "file:"+rel, schema.EdgeContains, 1)
	}
}

// scanImport 解析一条 import 语句。static 和 * 是匿名节点，得挨个子节点看，不能只看具名的。
func (x *indexer) scanImport(n *treelang.Node, fi *fileImports, src []byte) {
	static := false
	wildcard := false
	var name string
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		switch c.Kind() {
		case "static":
			static = true
		case "asterisk":
			wildcard = true
		case "identifier", "scoped_identifier":
			name = dotted(c, src)
		}
	}
	parts := strings.Split(name, ".")
	switch {
	case static && wildcard:
		fi.staticWildcard = append(fi.staticWildcard, name)
	case static:
		// import static a.b.C.m：C 是类型，m 是成员
		if len(parts) >= 2 {
			fi.staticSingle[parts[len(parts)-1]] = strings.Join(parts[:len(parts)-1], ".")
		}
	case wildcard:
		fi.wildcard = append(fi.wildcard, strings.TrimSuffix(name, ".*"))
	default:
		if len(parts) >= 2 {
			fi.single[parts[len(parts)-1]] = name
		}
	}
}

// collectType 登记一个类型、它的成员和嵌套类型。outer 是嵌套路径（Outer），outerID 是外围类型的 ID。
func (x *indexer) collectType(n *treelang.Node, pkg, outer, outerID, rel string, src []byte) {
	name := txt(n.ChildByFieldName("name"), src)
	if name == "" {
		return
	}
	full := name
	if outer != "" {
		full = outer + "." + name
	}
	id := typeID(pkg, full)
	pos := treelang.Pos(rel, n)
	exported := isExported(n, src) || (outerID != "" && x.isExportedType(outerID))
	x.b.Add(schema.Node{ID: id, Kind: schema.KindType, Name: name, Pkg: pkg, Position: pos, Exported: exported})
	if outerID == "" {
		if x.top[pkg] == nil {
			x.top[pkg] = map[string]string{}
		}
		x.top[pkg][name] = id
		x.b.Edge(packageID(pkg), id, schema.EdgeContains, 1)
	} else {
		if x.nested[outerID] == nil {
			x.nested[outerID] = map[string]string{}
		}
		x.nested[outerID][name] = id
		x.parentType[id] = outerID
		x.b.Edge(outerID, id, schema.EdgeContains, 1)
	}
	x.typeFile[id] = rel
	x.isInterface[id] = n.Kind() == "interface_declaration" || n.Kind() == "annotation_type_declaration"

	// 父类型：extends 的类、implements/extends 的接口。permit 子句不影响方法查找。
	if sc := n.ChildByFieldName("superclass"); sc != nil {
		if t := typeName(sc, src); t != "" {
			x.superNames[id] = append(x.superNames[id], superRef{file: rel, name: t})
		}
	}
	if ifs := n.ChildByFieldName("interfaces"); ifs != nil {
		for _, tl := range named(ifs) {
			for _, t := range named(tl) {
				if nm := typeName(t, src); nm != "" {
					x.superNames[id] = append(x.superNames[id], superRef{file: rel, name: nm})
				}
			}
		}
	}

	// 成员
	body := n.ChildByFieldName("body")
	if n.Kind() == "record_declaration" {
		// 记录组件就是字段
		if ps := n.ChildByFieldName("parameters"); ps != nil {
			for _, p := range named(ps) {
				if nm := p.ChildByFieldName("name"); nm != nil {
					x.addField(id, txt(nm, src), fieldTypeName(p.ChildByFieldName("type"), src))
				}
			}
		}
	}
	if body != nil {
		x.collectMembers(body, pkg, full, id, n.Kind(), rel, src)
		// 枚举常量后面还能再声明成员
		for _, m := range named(body) {
			if m.Kind() == "enum_body_declarations" {
				x.collectMembers(m, pkg, full, id, "class", rel, src)
			}
		}
	}
	// 记录没写规范构造器时，语法树里没有它；但 new Leaf(...) 是在调构造器，给它补一个节点
	if n.Kind() == "record_declaration" && len(x.methods[id][constructorName]) == 0 {
		cnt := len(named(n.ChildByFieldName("parameters")))
		mid := "method:" + pkg + "." + full + "." + constructorName
		pos := treelang.Pos(rel, n)
		if nameNode := n.ChildByFieldName("name"); nameNode != nil {
			pos = treelang.Pos(rel, nameNode)
		}
		x.b.Add(schema.Node{ID: mid, Kind: schema.KindMethod, Name: constructorName, Pkg: pkg, Position: pos, Exported: exported, Recv: full})
		x.b.Edge(id, mid, schema.EdgeContains, 1)
		if x.methods[id] == nil {
			x.methods[id] = map[string][]methodInfo{}
		}
		x.methods[id][constructorName] = []methodInfo{{id: mid, arity: cnt, params: paramTypes(n, src)}}
	}
}

func (x *indexer) isExportedType(id string) bool {
	n, ok := x.b.Get(id)
	return ok && n.Exported
}

func (x *indexer) addField(typeID, name, typ string) {
	if x.fields[typeID] == nil {
		x.fields[typeID] = map[string]string{}
	}
	x.fields[typeID][name] = typ
}

// fieldTypeName 取字段声明类型的名字，用来解析 x.m() 里的 x：
// 泛型只取基础类型（List<Foo> 的 x 能调的是 List 的方法）；数组解析不了，返回空。
func fieldTypeName(n *treelang.Node, src []byte) string {
	if n == nil {
		return ""
	}
	switch n.Kind() {
	case "generic_type":
		for _, c := range named(n) {
			return fieldTypeName(c, src)
		}
	case "scoped_type_identifier", "type_identifier":
		return dotted(n, src)
	}
	return ""
}

// typeName 取类型节点的文本：泛型只取基础类型，数组取元素类型；
// superclass 这种包了一层的节点往下找第一个具名子节点。
func typeName(n *treelang.Node, src []byte) string {
	switch n.Kind() {
	case "generic_type":
		for _, c := range named(n) {
			return typeName(c, src)
		}
	case "array_type":
		return typeName(n.ChildByFieldName("element"), src)
	case "scoped_type_identifier", "type_identifier":
		return dotted(n, src)
	case "superclass", "type_list", "super_interfaces", "implements_clause", "extends_clause":
		for _, c := range named(n) {
			return typeName(c, src)
		}
	}
	return ""
}

// collectMembers 扫一个类型体的字段、方法和嵌套类型。
// 方法先收集再登记：同一个类里同名的方法要带上参数类型才能区分。
func (x *indexer) collectMembers(body *treelang.Node, pkg, full, id string, ownerKind, rel string, src []byte) {
	type pending struct {
		decl *treelang.Node
		name string
	}
	var methods []pending
	count := map[string]int{}
	for _, m := range named(body) {
		switch m.Kind() {
		case "field_declaration", "constant_declaration":
			typ := fieldTypeName(m.ChildByFieldName("type"), src)
			for _, d := range named(m) {
				if d.Kind() == "variable_declarator" {
					x.addField(id, txt(d.ChildByFieldName("name"), src), typ)
				}
			}
		case "method_declaration", "constructor_declaration", "compact_constructor_declaration":
			name := txt(m.ChildByFieldName("name"), src)
			if m.Kind() != "method_declaration" {
				name = constructorName
			}
			if name == "" {
				continue
			}
			methods = append(methods, pending{decl: m, name: name})
			count[name]++
		case "generic_method_declaration":
			for _, d := range named(m) {
				if d.Kind() == "method_declaration" {
					name := txt(d.ChildByFieldName("name"), src)
					methods = append(methods, pending{decl: d, name: name})
					count[name]++
				}
			}
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
			x.collectType(m, pkg, full, id, rel, src)
		}
	}
	for _, pm := range methods {
		if x.methods[id] == nil {
			x.methods[id] = map[string][]methodInfo{}
		}
		final := pm.name
		params := paramTypes(pm.decl, src)
		if count[pm.name] > 1 {
			final = pm.name + "(" + params + ")"
		}
		mid := "method:" + pkg + "." + full + "." + final
		nameNode := pm.decl.ChildByFieldName("name")
		pos := treelang.Pos(rel, pm.decl)
		if nameNode != nil {
			pos = treelang.Pos(rel, nameNode)
		}
		// 接口成员默认就是 public；类成员看修饰符
		exported := x.isInterface[id] || isExported(pm.decl, src)
		x.b.Add(schema.Node{ID: mid, Kind: schema.KindMethod, Name: final, Pkg: pkg, Position: pos, Exported: exported, Recv: full})
		x.b.Edge(id, mid, schema.EdgeContains, 1)
		x.methods[id][pm.name] = append(x.methods[id][pm.name], methodInfo{
			id: mid, arity: arity(pm.decl), params: params,
		})
		// 程序入口：public static void main(String[] args)。测试源码不收集方法，测试里的 main 进不来
		if isMainMethod(pm.decl, src) {
			x.entryPkgs[pkg] = true
		}
		// 声明节点的起始字节在文件内唯一，第二遍重新解析后位置不变，靠它找回方法 ID
		if x.methodAt[rel] == nil {
			x.methodAt[rel] = map[int]string{}
		}
		x.methodAt[rel][pm.decl.StartByte()] = mid
	}
}

// isMainMethod 报告一个方法声明是不是 Java 的程序入口：public static void main(String[] args)，
// 可变参数的 main(String... args) 也算。返回类型、修饰符、形参类型都要对上，重载出别的 main 不算。
func isMainMethod(decl *treelang.Node, src []byte) bool {
	if txt(decl.ChildByFieldName("name"), src) != "main" || txt(decl.ChildByFieldName("type"), src) != "void" {
		return false
	}
	if !hasModifier(decl, src, "public") || !hasModifier(decl, src, "static") {
		return false
	}
	ps := decl.ChildByFieldName("parameters")
	if ps == nil || ps.NamedChildCount() != 1 {
		return false
	}
	switch p := ps.NamedChild(0); p.Kind() {
	case "formal_parameter":
		return txt(p.ChildByFieldName("type"), src) == "String[]"
	case "spread_parameter":
		// 可变参数没有 type 字段，第一个具名子节点就是类型
		for _, c := range named(p) {
			return c.Kind() == "type_identifier" && txt(c, src) == "String"
		}
	}
	return false
}

// hasModifier 看声明有没有某个修饰关键字（public、static 这些）。
func hasModifier(decl *treelang.Node, src []byte, keyword string) bool {
	for _, c := range named(decl) {
		if c.Kind() != "modifiers" {
			continue
		}
		for i := 0; i < c.ChildCount(); i++ {
			if c.Child(i).Kind() == keyword {
				return true
			}
		}
	}
	return false
}

// entries 把含 main 方法的类所在的包列成启动入口，去重、按包 ID 排序；没有就返回 nil，引擎退回「没人导入的算入口」。
func (x *indexer) entries() []string {
	if len(x.entryPkgs) == 0 {
		return nil
	}
	out := make([]string, 0, len(x.entryPkgs))
	for pkg := range x.entryPkgs {
		out = append(out, packageID(pkg))
	}
	sort.Strings(out)
	return out
}

// arity 数形参个数。
func arity(decl *treelang.Node) int {
	ps := decl.ChildByFieldName("parameters")
	if ps == nil {
		return 0
	}
	n := 0
	for _, p := range named(ps) {
		switch p.Kind() {
		case "formal_parameter", "spread_parameter":
			n++
		}
	}
	return n
}

// paramTypes 把形参类型拼成文本，重载的方法靠它区分。
func paramTypes(decl *treelang.Node, src []byte) string {
	ps := decl.ChildByFieldName("parameters")
	if ps == nil {
		return ""
	}
	var out []string
	for _, p := range named(ps) {
		switch p.Kind() {
		case "formal_parameter":
			if t := p.ChildByFieldName("type"); t != nil {
				out = append(out, txt(t, src))
			}
		case "spread_parameter":
			if t := p.ChildByFieldName("type"); t != nil {
				out = append(out, txt(t, src)+"...")
			}
		}
	}
	return strings.Join(out, ",")
}

// ---------- 名字解析 ----------

// nscope 是名字解析的上下文：在哪个文件、哪个包、哪个外围类型里。
type nscope struct {
	file      string
	pkg       string
	enclosing string // 最内层的外围类型 ID；不在类型里为空
	fi        *fileImports
}

func (x *indexer) scopeOf(file, enclosing string) *nscope {
	return &nscope{file: file, pkg: x.pkgOfFile[file], enclosing: enclosing, fi: x.imports[file]}
}

// resolveSimple 按一个简单名字找类型，顺序照 Java 的可见性规则：
// 外围类型的嵌套类型 → 单类型导入 → 同包（含同文件）→ 按需导入的包。找不到返回空（外部依赖或 java.lang）。
func resolveSimple(x *indexer, sc *nscope, name string) string {
	for e := sc.enclosing; e != ""; {
		if id, ok := x.nested[e][name]; ok {
			return id
		}
		e = x.parentType[e]
	}
	if sc.fi != nil {
		if full, ok := sc.fi.single[name]; ok {
			return lookupFull(x, full)
		}
	}
	if id, ok := x.top[sc.pkg][name]; ok {
		return id
	}
	if sc.fi != nil {
		for _, p := range sc.fi.wildcard {
			if id, ok := x.top[p][name]; ok {
				return id
			}
		}
	}
	return ""
}

// lookupFull 按完整名 a.b.C 或 a.b.C.Inner 找类型。
func lookupFull(x *indexer, full string) string {
	parts := strings.Split(full, ".")
	for k := len(parts) - 1; k >= 1; k-- {
		pkg := strings.Join(parts[:k], ".")
		id, ok := x.top[pkg][parts[k]]
		if !ok {
			continue
		}
		for _, seg := range parts[k+1:] {
			nid, ok := x.nested[id][seg]
			if !ok {
				return ""
			}
			id = nid
		}
		return id
	}
	return ""
}

// resolveDotted 解析带点的类型名：先当完整名试，再当「外围类型.嵌套类型」试。
func resolveDotted(x *indexer, sc *nscope, name string) string {
	if id := lookupFull(x, name); id != "" {
		return id
	}
	parts := strings.Split(name, ".")
	id := resolveSimple(x, sc, parts[0])
	for _, seg := range parts[1:] {
		if id == "" {
			return ""
		}
		nid, ok := x.nested[id][seg]
		if !ok {
			return ""
		}
		id = nid
	}
	return id
}

// resolveTypeNode 把一个类型节点解析成类型 ID。数组、基本类型、通配符解析不了。
func resolveTypeNode(x *indexer, sc *nscope, n *treelang.Node, src []byte) string {
	if n == nil {
		return ""
	}
	switch n.Kind() {
	case "type_identifier":
		return resolveSimple(x, sc, txt(n, src))
	case "scoped_type_identifier":
		return resolveDotted(x, sc, dotted(n, src))
	case "generic_type":
		for _, c := range named(n) {
			return resolveTypeNode(x, sc, c, src)
		}
	}
	return ""
}
