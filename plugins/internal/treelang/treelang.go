// Package treelang 是三个语言插件共用的基础设施。
//
// 只有「和语言无关」的东西放这里：解析器的创建、源码文件的收集（包括哪些目录不进地图）、
// 测试文件的标记、语法树节点的薄封装、节点和边的去重、作用域链。
// 语法树里节点的含义（哪个节点是函数、哪个是导入）各语言插件自己解释，这个包不认识任何语法。
// Go 插件不用这里的解析器（它走 go list），只和另外两个插件共用「哪些目录不进地图」和测试文件的标记。
//
// 解析引擎是 gotreesitter：tree-sitter 的纯 Go 运行时。它加载的语法表和官方 C 运行时是同一份，
// 解析出来的树一致，但不需要 cgo，fathom 因此能关掉 cgo 构建、直接交叉编译。
// 它和插件一样只能 import schema，不许 import 引擎。
package treelang

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/odvcencio/gotreesitter"

	"github.com/goroutined/fathom/schema"
)

// Grammar 返回一种语法的语言对象。各语法是一个独立的包，用到的才链进二进制。
type Grammar func() *gotreesitter.Language

// Parser 是绑定了一种语法的解析器。不能跨 goroutine 并发使用；
// 索引是单线程的，所以一种语法建一个、反复用就行。
type Parser struct {
	p    *gotreesitter.Parser
	lang *gotreesitter.Language
}

// NewParser 建一个绑定了语法的解析器。
func NewParser(g Grammar) *Parser {
	lang := g()
	return &Parser{p: gotreesitter.NewParser(lang), lang: lang}
}

// Parse 解析一份源码。语法分析器有纠错能力，写错的代码也能得到树，不会因为语法错误整体失败；
// 返回错误只可能是上下文被取消。调用方用完必须 Release 返回的树，
// 否则树和它引用的源码缓冲区都留在内存里。
func (p *Parser) Parse(ctx context.Context, src []byte) (*Tree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	t, err := p.p.Parse(src)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("解析失败: %w", err)
	}
	return &Tree{t: t, lang: p.lang}, nil
}

// Tree 是一棵语法树。
type Tree struct {
	t    *gotreesitter.Tree
	lang *gotreesitter.Language
}

// Root 返回根节点。
func (t *Tree) Root() *Node {
	if t == nil {
		return nil
	}
	return wrap(t.t.RootNode(), t.lang)
}

// Release 释放树占的内存。
func (t *Tree) Release() {
	if t != nil {
		t.t.Release()
	}
}

// Node 是语法树节点。它带着所属的语言，调用处取种类、取字段时不用到处传语言。
// 指针为空表示「没有这个节点」，所有方法都对空指针安全。
type Node struct {
	n    *gotreesitter.Node
	lang *gotreesitter.Language
}

func wrap(n *gotreesitter.Node, lang *gotreesitter.Language) *Node {
	if n == nil {
		return nil
	}
	return &Node{n: n, lang: lang}
}

// Kind 是节点种类，比如 function_declaration。
func (n *Node) Kind() string { return n.n.Type(n.lang) }

// IsNamed 报告节点是不是具名节点；标点和关键字不是。
func (n *Node) IsNamed() bool { return n.n.IsNamed() }

// ChildCount 是子节点总数，含不具名的。
func (n *Node) ChildCount() int { return n.n.ChildCount() }

// Child 取第 i 个子节点。
func (n *Node) Child(i int) *Node { return wrap(n.n.Child(i), n.lang) }

// NamedChildCount 是具名子节点数。
func (n *Node) NamedChildCount() int { return n.n.NamedChildCount() }

// NamedChild 取第 i 个具名子节点。
func (n *Node) NamedChild(i int) *Node { return wrap(n.n.NamedChild(i), n.lang) }

// ChildByFieldName 按字段名取子节点，没有返回空。
func (n *Node) ChildByFieldName(name string) *Node {
	return wrap(n.n.ChildByFieldName(name, n.lang), n.lang)
}

// StartByte 是节点在文件里的字节偏移。
func (n *Node) StartByte() int { return int(n.n.StartByte()) }

// StartPoint 是节点起始的行和列，都从 0 起数。
func (n *Node) StartPoint() (row, col int) {
	p := n.n.StartPoint()
	return int(p.Row), int(p.Column)
}

// Text 是节点的文本。
func (n *Node) Text(src []byte) string { return n.n.Text(src) }

// NotProductDirs 是「不是产品」的目录名：示例、基准、固定数据、故事书。
//
// 这些目录里的代码没有谁依赖，进了地图只会浮到最上面被当成入口，所以默认整棵不进地图。
// 叫 test、tests 的目录故意不在这里：那种目录里经常是真的辅助包；测试代码另有归并规则
// （算被测包的测试文件，见 AttrTest）。
//
// 名单在这里，怎么对路径由各插件定：JS/TS 和 Go 直接对目录段；Java 的包名会映成目录
// （com.example.app 的目录里就有一个叫 example 的段），所以 Java 只拿它对包路径以外的目录段。
var NotProductDirs = map[string]bool{
	"examples":     true,
	"example":      true,
	"benchmarks":   true,
	"benchmark":    true,
	"__fixtures__": true,
	"fixtures":     true,
	"__mocks__":    true,
	".storybook":   true,
	"stories":      true,
}

// HasNotProductDir 报告相对路径里有没有「不是产品」的目录段。
// JS/TS 插件把它并进 WalkFiles 的跳过名单，Go 插件不走 WalkFiles（包列表来自 go list），靠它排除包。
func HasNotProductDir(rel string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if NotProductDirs[seg] {
			return true
		}
	}
	return false
}

// AttrTest 是测试文件节点上的属性键，值固定为 "true"。
//
// 三个插件一个规矩：测试代码不单独成包、不产生依赖，只建一个文件节点挂在被它测试的那个包下
// （Go 是目录下的 _test.go，JS/TS 是 __tests__ 目录和 *.test.* 这类文件，Java 是 src/test 下的源码）。
// 内核不解释这个属性，页面以后靠它给文件打「测试」的标记。
const AttrTest = "test"

// TestAttrs 返回测试文件节点该带的属性。
func TestAttrs() map[string]string { return map[string]string{AttrTest: "true"} }

// WalkFiles 收集 root 下扩展名在 exts 里的源码文件，返回相对仓库根的路径（斜杠分隔、已排序）。
//
// skipDir 里的目录、以点开头的目录、被 git 忽略的目录整棵跳过；
// skipExtra 让插件按位置再排除一些目录，可以为空。仓库根目录本身永远不跳过。
// 符号链接也不进，依赖目录里的环走不出来。
// 顺序固定是为了让后面「先到先得」的去重结果在两次索引间保持一致。
func WalkFiles(root string, exts, skipDir map[string]bool, skipExtra func(relDir string) bool) ([]string, error) {
	var out []string
	ignored := ignoredDirs(root)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != root {
				if skipDir[name] || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
				rel, err := filepath.Rel(root, p)
				if err != nil {
					return nil
				}
				rel = filepath.ToSlash(rel)
				if ignored[rel] {
					return filepath.SkipDir
				}
				if skipExtra != nil && skipExtra(rel) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !exts[strings.ToLower(filepath.Ext(d.Name()))] {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("遍历源码文件失败: %w", err)
	}
	sort.Strings(out)
	return out, nil
}

// ignoredDirs 问 git：root 下哪些目录是被忽略的。
//
// 打包和编译出来的目录（release/win-unpacked、dist-electron、bundle……）名字五花八门，按名字列不全；
// 按名字猜又会误伤源码，有的仓库 scripts/release 是发版脚本。它们稳定的共同点是「不进版本库」，
// 所以直接问 git，而不是猜名字。只取整个目录被忽略的条目；单个被忽略的文件由扩展名规则去管。
// root 不在 git 仓库里（一路往上都没有 .git）、没装 git、或者命令失败时返回空表，这时只靠名字规则。
func ignoredDirs(root string) map[string]bool {
	if !underGit(root) {
		return nil
	}
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory").Output()
	if err != nil {
		return nil
	}
	var dirs map[string]bool
	for _, entry := range strings.Split(string(out), "\x00") {
		// 目录条目以斜杠结尾；空串来自结尾的分隔符
		if !strings.HasSuffix(entry, "/") {
			continue
		}
		if dirs == nil {
			dirs = map[string]bool{}
		}
		dirs[filepath.ToSlash(strings.TrimSuffix(entry, "/"))] = true
	}
	return dirs
}

// underGit 报告 root 是不是在某个 git 仓库里：从 root 往上找 .git，找到就算。
// 不在仓库里就不去起 git 进程。
func underGit(root string) bool {
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		if parent := filepath.Dir(dir); parent == dir {
			return false
		}
	}
}

// EachFile 把每个源码文件读出来、解析成树交给 handle，处理完立刻释放树。
//
// 树不跨文件驻留。索引要扫两遍，要是把所有树攒到第二遍，上千个文件的仓库光语法树就要几百 MB；
// 逐个文件用完就还回去，任何时刻内存里只有一个文件的树。第二遍重新解析一次，换的是内存。
// 读不了的文件跳过。prepare 可以改写源码（比如去掉 BOM）或者让这个文件跳过，
// 两遍必须用同一个 prepare，否则同一文件在两遍里的位置对不上。
func EachFile(ctx context.Context, root string, files []string, parserFor func(rel string) *Parser,
	prepare func(rel string, src []byte) ([]byte, bool), handle func(rel string, src []byte, tree *Tree) error) error {
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		if prepare != nil {
			var ok bool
			if src, ok = prepare(rel, src); !ok {
				continue
			}
		}
		tree, err := parserFor(rel).Parse(ctx, src)
		if err != nil {
			return err
		}
		err = handle(rel, src, tree)
		tree.Release()
		if err != nil {
			return err
		}
	}
	return nil
}

// Pos 把语法节点变成契约里的位置。行和列从 1 起数，偏移是文件内字节偏移。
func Pos(file string, n *Node) schema.Position {
	row, col := n.StartPoint()
	return schema.Position{
		File:   file,
		Offset: n.StartByte(),
		Line:   row + 1,
		Column: col + 1,
	}
}

// Text 取节点文本，节点为空时返回空串。
func Text(n *Node, src []byte) string {
	if n == nil {
		return ""
	}
	return n.Text(src)
}

type edgeKey struct {
	from     string
	to       string
	kind     schema.EdgeKind
	typeOnly bool
}

// Builder 收集一次索引里的节点和边。
//
// 同一个 ID 只留第一个节点：名字冲突时靠声明顺序决定谁留下，索引之间不会抖动。
// 同一条边多次出现只累加 Count，不重复建。
type Builder struct {
	root   string
	module string

	nodes []schema.Node
	ix    map[string]int
	edges []schema.Edge
	eix   map[edgeKey]int
}

// NewBuilder 建一个收集器。module 是主模块名，只用来展示和区分内外。
func NewBuilder(root, module string) *Builder {
	return &Builder{
		root:   root,
		module: module,
		ix:     map[string]int{},
		eix:    map[edgeKey]int{},
	}
}

// Add 登记一个节点；ID 已存在就什么都不做，返回是否真的加进去了。
func (b *Builder) Add(n schema.Node) bool {
	if _, ok := b.ix[n.ID]; ok {
		return false
	}
	b.ix[n.ID] = len(b.nodes)
	b.nodes = append(b.nodes, n)
	return true
}

// Get 按 ID 取节点。
func (b *Builder) Get(id string) (schema.Node, bool) {
	i, ok := b.ix[id]
	if !ok {
		return schema.Node{}, false
	}
	return b.nodes[i], true
}

// Has 报告一个节点 ID 是否已经登记。
func (b *Builder) Has(id string) bool {
	_, ok := b.ix[id]
	return ok
}

// Update 改一个已有节点，比如事后把符号标成导出。节点不存在就什么都不做。
func (b *Builder) Update(id string, f func(*schema.Node)) {
	if i, ok := b.ix[id]; ok {
		f(&b.nodes[i])
	}
}

// Edge 加一条边；同一条边重复出现只累加 Count。自己指向自己的边丢掉，那是噪声。
func (b *Builder) Edge(from, to string, kind schema.EdgeKind, n int) {
	if from == "" || to == "" || from == to {
		return
	}
	k := edgeKey{from: from, to: to, kind: kind}
	if i, ok := b.eix[k]; ok {
		b.edges[i].Count += n
		return
	}
	b.eix[k] = len(b.edges)
	b.edges = append(b.edges, schema.Edge{From: from, To: to, Kind: kind, Count: n})
}

// TypeEdge 加一条只为类型的导入边（Edge.TypeOnly）：编译以后不存在，运行时并不依赖对方。
//
// 同一对包之间值导入和仅类型导入各记一条，互不吞并：值的那条照旧走 Edge，次数分开数，
// 看运行时依赖的把 TypeOnly 的边去掉，剩下的就是完整的值依赖。只有语言里有这种写法的插件会调用（现在是 JS/TS）。
func (b *Builder) TypeEdge(from, to string, n int) {
	if from == "" || to == "" || from == to {
		return
	}
	k := edgeKey{from: from, to: to, kind: schema.EdgeImports, typeOnly: true}
	if i, ok := b.eix[k]; ok {
		b.edges[i].Count += n
		return
	}
	b.eix[k] = len(b.edges)
	b.edges = append(b.edges, schema.Edge{From: from, To: to, Kind: schema.EdgeImports, Count: n, TypeOnly: true})
}

// Package 登记一个包节点。已存在就什么都不做：内部包和外部包可能都只建一次，
// 谁先到不重要，但后来者不能把先到的分组冲掉。
func (b *Builder) Package(id, name, pkg string, group []string, pos schema.Position, external bool) {
	b.Add(schema.Node{
		ID: id, Kind: schema.KindPackage, Name: name, Pkg: pkg, Group: group,
		Position: pos, External: external,
	})
}

// Graph 收尾：丢掉落点不存在的边（比如引用了没建节点的外部符号），按 ID 排序保证输出稳定。
func (b *Builder) Graph(lang string) *schema.Graph {
	kept := b.edges[:0]
	for _, e := range b.edges {
		_, okFrom := b.ix[e.From]
		_, okTo := b.ix[e.To]
		if okFrom && okTo {
			kept = append(kept, e)
		}
	}
	b.edges = kept

	sort.Slice(b.nodes, func(i, j int) bool { return b.nodes[i].ID < b.nodes[j].ID })
	sort.Slice(b.edges, func(i, j int) bool {
		if b.edges[i].From != b.edges[j].From {
			return b.edges[i].From < b.edges[j].From
		}
		if b.edges[i].To != b.edges[j].To {
			return b.edges[i].To < b.edges[j].To
		}
		if b.edges[i].Kind != b.edges[j].Kind {
			return b.edges[i].Kind < b.edges[j].Kind
		}
		// 同一对包之间值的边排在仅类型的边前面
		return !b.edges[i].TypeOnly && b.edges[j].TypeOnly
	})
	return &schema.Graph{Lang: lang, Root: b.root, Module: b.module, Nodes: b.nodes, Edges: b.edges}
}

// Binding 是作用域里一个名字绑定到的目标。
type Binding struct {
	// Local 为 true 表示这是局部变量或参数：同名的外层符号被它挡住，引用它不算引用模块符号。
	Local bool
	// ID 是它指向的符号节点；没有对应节点时为空。
	ID string
	// Type 是变量声明类型的节点 ID，用来解析 x.m() 这种调用；只有局部变量才有。
	Type string
}

// Scope 是一层作用域。查找从内往外，先找到的算。
type Scope struct {
	parent *Scope
	names  map[string]Binding
}

// NewScope 建一层作用域，parent 为 nil 时是文件级。
func NewScope(parent *Scope) *Scope {
	return &Scope{parent: parent, names: map[string]Binding{}}
}

// Declare 在当前层登记一个名字。
func (s *Scope) Declare(name string, b Binding) {
	if name != "" {
		s.names[name] = b
	}
}

// Lookup 由内向外找名字。
func (s *Scope) Lookup(name string) (Binding, bool) {
	for ; s != nil; s = s.parent {
		if b, ok := s.names[name]; ok {
			return b, true
		}
	}
	return Binding{}, false
}

// Declared 报告当前这一层作用域有没有这个名字。只看本层，不看外层。
func (s *Scope) Declared(name string) bool {
	_, ok := s.names[name]
	return ok
}
