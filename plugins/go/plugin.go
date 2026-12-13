// Package goplugin 把 Go 仓库解析成 schema.Graph。
//
// 边界约定：这个包只能 import schema 和 plugins/internal 下的公共辅助包，不得 import 引擎的任何包。
// Go 的语法和类型概念（ast、types）不允许越过这个包。
//
// 索引策略是分层的：
//   - 包图用 import 关系，精确、便宜、无歧义，架构理解主要靠它。
//   - 符号图只覆盖主模块内的符号，外部包只保留包节点。
//   - 调用边来自类型检查后的静态解析，接口调用会落到接口方法的声明上，
//     不做动态派发推断——宁可少一条边，也不要一条错的边。
//
// 测试代码和另两种语言一个规矩：目录下的 _test.go 算这个包的测试文件，只建文件节点，
// 不加载、不建符号、不产生依赖（开 Tests 加载会把测试变体整个再加载一遍，太贵）。
package goplugin

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/goroutined/fathom/plugins/internal/treelang"
	"github.com/goroutined/fathom/schema"
)

// Plugin 是 Go 语言插件。
type Plugin struct{}

// New 创建 Go 插件。
func New() *Plugin { return &Plugin{} }

// Lang 返回语言名，写进 Graph.Lang。
func (p *Plugin) Lang() string { return "go" }

// RuleVersion 返回插件的规则版本，内核靠它让旧快照自动作废（接口是 engine/internal/index 里的 RuleVersioned，这里不用 import）。
// 每改一次会影响产出的规则就加一：哪些目录跳过、测试代码怎么算、导入和引用怎么解析；
// plugins/internal/treelang 里影响产出的改动（比如共用的排除名单）也一样。只修问题、改性能而不改产出的不用动。
// 现在的规则（版本 2）：_test.go 只建文件节点，示例等目录不进地图，package main 所在的包报成入口。
func (p *Plugin) RuleVersion() int { return 2 }

// Match 让插件自己认领仓库：根目录有 go.mod 就是 Go。
// 判断放在插件里，内核不认识 go.mod 是什么东西。
func (p *Plugin) Match(root string) bool {
	_, err := os.Stat(filepath.Join(root, "go.mod"))
	return err == nil
}

// Index 解析 root 下的 Go 模块并返回整张图。
func (p *Plugin) Index(ctx context.Context, root string) (*schema.Graph, error) {
	g, _, err := p.index(ctx, root, fullMode, false)
	return g, err
}

// fullMode 是正常索引用的加载模式。
//
// 刻意不开 NeedDeps：依赖的类型走导出数据，比把依赖全部加载进来便宜得多。
// M0 实测里这是内存只有 117MB 的主要原因。
const fullMode = packages.NeedName | packages.NeedFiles |
	packages.NeedCompiledGoFiles | packages.NeedImports |
	packages.NeedTypes | packages.NeedTypesInfo |
	packages.NeedSyntax | packages.NeedModule | packages.NeedTypesSizes

// driverMode 只跑驱动（go list），不解析也不做类型检查。
// 用来把「go list 的固定开销」从总耗时里拆出来。
const driverMode = packages.NeedName | packages.NeedFiles |
	packages.NeedImports | packages.NeedModule

type indexTiming struct {
	Load  time.Duration
	Build time.Duration
}

func (p *Plugin) index(ctx context.Context, root string, mode packages.LoadMode, withDeps bool) (*schema.Graph, indexTiming, error) {
	var it indexTiming

	root, err := filepath.Abs(root)
	if err != nil {
		return nil, it, fmt.Errorf("解析仓库路径失败: %w", err)
	}
	module, err := readModulePath(root)
	if err != nil {
		return nil, it, err
	}

	if withDeps {
		mode |= packages.NeedDeps
	}
	fset := token.NewFileSet()
	cfg := &packages.Config{
		Context: ctx,
		Mode:    mode,
		Dir:     root,
		Fset:    fset,
		Tests:   false,
	}

	start := time.Now()
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, it, fmt.Errorf("加载 Go 包失败: %w", err)
	}
	it.Load = time.Since(start)

	b := &builder{
		fset:   fset,
		root:   root,
		module: module,
		nodeID: map[string]bool{},
		edgeIx: map[edgeKey]int{},
	}
	start = time.Now()
	b.collect(pkgs)
	it.Build = time.Since(start)

	g := b.graph()
	g.Lang = p.Lang()
	return g, it, nil
}

// Timing 是分阶段耗时，用来判断瓶颈在驱动、类型检查还是建图。
type Timing struct {
	// Cold 是首次完整索引，含冷缓存。
	Cold time.Duration
	// Warm 是紧接着再跑一次，最接近「保存后重算」的真实开销。
	Warm time.Duration
	// Driver 是只跑 go list 的时间，属于固定开销。
	Driver time.Duration
	// Build 是建图本身的时间。
	Build time.Duration
	// WithDeps 是打开 NeedDeps、把依赖的类型信息也加载进来的耗时，
	// 用来判断「全依赖图」这个方案贵不贵。
	WithDeps time.Duration
}

// IndexWithTiming 同 Index，但额外跑几遍量出分阶段耗时。只用于诊断。
func (p *Plugin) IndexWithTiming(ctx context.Context, root string) (*schema.Graph, Timing, error) {
	var t Timing

	g, it, err := p.index(ctx, root, fullMode, false)
	if err != nil {
		return nil, t, err
	}
	t.Cold = it.Load + it.Build
	t.Build = it.Build

	start := time.Now()
	if _, _, err := p.index(ctx, root, fullMode, false); err != nil {
		return nil, t, err
	}
	t.Warm = time.Since(start)

	start = time.Now()
	if _, _, err := p.index(ctx, root, driverMode, false); err != nil {
		return nil, t, err
	}
	t.Driver = time.Since(start)

	start = time.Now()
	if _, _, err := p.index(ctx, root, fullMode, true); err != nil {
		return nil, t, err
	}
	t.WithDeps = time.Since(start)

	return g, t, nil
}

// readModulePath 读 go.mod 里的 module 声明。
// 不引 modfile，是为了少一个依赖，这里的格式足够稳定。
func readModulePath(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("读取 go.mod 失败: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", fmt.Errorf("go.mod 里没有 module 声明")
}

// edgeKey 是边的聚合键，同一条边在源码里出现多次会累加 Count。
type edgeKey struct {
	from string
	to   string
	kind schema.EdgeKind
}

type builder struct {
	fset   *token.FileSet
	root   string
	module string

	nodes  []schema.Node
	edges  []schema.Edge
	nodeID map[string]bool
	edgeIx map[edgeKey]int
	mains  []string // package main 的包 ID，启动入口

	// skip 记录本次 inspect 里已经处理过的表达式节点，避免重复计边。
	skip map[ast.Node]bool
}

func (b *builder) collect(pkgs []*packages.Package) {
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].PkgPath < pkgs[j].PkgPath })

	// 第一遍：包节点。外部包也要建，import 边才有落点。
	for _, p := range pkgs {
		b.addPackage(p.PkgPath, p.Name)
	}
	// 只出现在 Imports 里、没被单独加载的依赖，这里补齐。
	for _, p := range pkgs {
		if b.excluded(p.PkgPath) {
			continue
		}
		for _, imp := range p.Imports {
			b.addPackage(imp.PkgPath, imp.Name)
		}
	}

	// 第二遍：文件、符号，以及符号级边。
	for _, p := range pkgs {
		if b.isExternal(p.PkgPath) || b.excluded(p.PkgPath) {
			continue
		}
		// package main 是启动入口。不开 Tests 加载，_test.go 里的 package main 进不来
		if p.Name == "main" {
			b.mains = append(b.mains, packageID(p.PkgPath))
		}
		b.addFiles(p)
		b.addSymbols(p)
	}

	// 第三遍：import 边。
	for _, p := range pkgs {
		if b.isExternal(p.PkgPath) || b.excluded(p.PkgPath) {
			continue
		}
		from := packageID(p.PkgPath)
		for _, imp := range p.Imports {
			// 指向不进地图的目录的依赖跟着消失：那些包在图上不存在，留着边也是悬空的
			if !b.excluded(imp.PkgPath) {
				b.addEdge(from, packageID(imp.PkgPath), schema.EdgeImports, 1)
			}
		}
	}
}

func (b *builder) addPackage(pkgPath, name string) {
	id := packageID(pkgPath)
	if b.nodeID[id] {
		return
	}
	if b.excluded(pkgPath) {
		return
	}
	if name == "" {
		name = path.Base(pkgPath)
	}
	b.nodeID[id] = true
	b.nodes = append(b.nodes, schema.Node{
		ID:       id,
		Kind:     schema.KindPackage,
		Name:     name,
		Pkg:      pkgPath,
		Group:    b.groupOf(pkgPath),
		Position: schema.Position{File: b.relPkg(pkgPath)},
		External: b.isExternal(pkgPath),
	})
}

// excluded 报告主模块里的一个包是不是落在不进地图的目录里（示例、基准、固定数据，名单在 treelang）。
// 模块根和外部包永远不算：模块路径自己带着 example 这种段是常事，不能因此把根包丢掉。
func (b *builder) excluded(pkgPath string) bool {
	rel, ok := strings.CutPrefix(pkgPath, b.module+"/")
	if !ok {
		return false
	}
	return treelang.HasNotProductDir(rel)
}

// groupOf 把包路径切成层级段，供视图分组。
//
// 这是 Go 插件对「分组」的解释：按目录切。别的语言会有别的解释，
// 内核只按前缀树分组，不关心段是怎么来的。
// 外部依赖不参与分组，返回 nil。
func (b *builder) groupOf(pkgPath string) []string {
	if b.isExternal(pkgPath) {
		return nil
	}
	rel := b.relPkg(pkgPath)
	if rel == "" || rel == pkgPath {
		return []string{"."}
	}
	return strings.Split(rel, "/")
}

func (b *builder) addFiles(p *packages.Package) {
	pkgID := packageID(p.PkgPath)
	// 测试文件也要挂到包上：只改了测试、没改实现时，这个包在地图上也该亮。
	// 不开 Tests 加载，那会把测试变体整个再加载一遍，太贵；直接扫包目录。
	// Go 里目录就是包，目录下的 _test.go 都算这个包的测试，外部测试包（xxx_test）也一并算进来。
	var files []string
	if dir := b.pkgDir(p.PkgPath); dir != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), "_test.go") {
					files = append(files, filepath.Join(dir, e.Name()))
				}
			}
		}
	}
	for _, f := range p.Syntax {
		tokFile := b.fset.File(f.Pos())
		if tokFile == nil {
			continue
		}
		files = append(files, tokFile.Name())
	}
	for _, f := range files {
		rel := b.relFile(f)
		id := "file:" + rel
		if !b.nodeID[id] {
			var attrs map[string]string
			if strings.HasSuffix(f, "_test.go") {
				attrs = treelang.TestAttrs()
			}
			b.nodeID[id] = true
			b.nodes = append(b.nodes, schema.Node{
				ID:       id,
				Kind:     schema.KindFile,
				Name:     filepath.Base(rel),
				Pkg:      p.PkgPath,
				Position: schema.Position{File: rel, Line: 1, Column: 1},
				Attrs:    attrs,
			})
		}
		b.addEdge(pkgID, id, schema.EdgeContains, 1)
	}
}

func (b *builder) addSymbols(p *packages.Package) {
	if p.TypesInfo == nil {
		return
	}
	info := p.TypesInfo
	pkgID := packageID(p.PkgPath)

	for _, f := range p.Syntax {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				b.addFuncDecl(pkgID, p.PkgPath, info, d)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok {
						b.addTypeSpec(pkgID, p.PkgPath, info, ts)
					}
				}
			}
		}
	}
}

func (b *builder) addFuncDecl(pkgID, pkgPath string, info *types.Info, d *ast.FuncDecl) {
	kind := schema.KindFunc
	recv := ""
	if d.Recv != nil {
		kind = schema.KindMethod
		recv = recvTypeName(d.Recv)
		if recv == "" {
			// 接收者类型解析不出来，退化成包级函数，至少不丢符号
			kind = schema.KindFunc
		}
	}

	id := symbolID(kind, pkgPath, recv, d.Name.Name)
	exported := d.Name.IsExported()
	if recv != "" && !ast.IsExported(recv) {
		exported = false
	}

	b.addSymbolNode(id, kind, d.Name.Name, pkgPath, b.position(d.Pos()), exported, recv)
	b.addEdge(pkgID, id, schema.EdgeContains, 1)

	b.inspect(id, d, info, false)
}

func (b *builder) addTypeSpec(pkgID, pkgPath string, info *types.Info, ts *ast.TypeSpec) {
	id := symbolID(schema.KindType, pkgPath, "", ts.Name.Name)
	b.addSymbolNode(id, schema.KindType, ts.Name.Name, pkgPath, b.position(ts.Pos()), ts.Name.IsExported(), "")
	b.addEdge(pkgID, id, schema.EdgeContains, 1)

	// 接口里的方法也是符号。不建这些节点，接口调用就没有落点。
	if it, ok := ts.Type.(*ast.InterfaceType); ok {
		for _, field := range it.Methods.List {
			ft, ok := field.Type.(*ast.FuncType)
			if !ok || len(field.Names) == 0 {
				continue
			}
			for _, name := range field.Names {
				mid := symbolID(schema.KindMethod, pkgPath, ts.Name.Name, name.Name)
				b.addSymbolNode(mid, schema.KindMethod, name.Name, pkgPath, b.position(name.Pos()), name.IsExported(), ts.Name.Name)
				b.addEdge(id, mid, schema.EdgeContains, 1)
				b.inspect(mid, ft, info, false)
			}
		}
	}

	// 类型本身的引用：结构体字段、嵌入、泛型约束。
	// 跳过接口体，避免把接口方法的签名算到类型头上。
	b.inspect(id, ts.Type, info, true)
}

func (b *builder) addSymbolNode(id string, kind schema.NodeKind, name, pkgPath string, pos schema.Position, exported bool, recv string) {
	if b.nodeID[id] {
		return
	}
	b.nodeID[id] = true
	b.nodes = append(b.nodes, schema.Node{
		ID:       id,
		Kind:     kind,
		Name:     name,
		Pkg:      pkgPath,
		Position: pos,
		Exported: exported,
		Recv:     recv,
	})
}

// inspect 遍历一个声明，收集调用边和引用边。
// skipInterface 为 true 时不下钻接口体，那些方法已经单独建过节点。
func (b *builder) inspect(cur string, n ast.Node, info *types.Info, skipInterface bool) {
	b.skip = map[ast.Node]bool{}

	ast.Inspect(n, func(x ast.Node) bool {
		if skipInterface {
			if _, ok := x.(*ast.InterfaceType); ok {
				return false
			}
		}

		switch v := x.(type) {
		case *ast.CallExpr:
			switch fun := v.Fun.(type) {
			case *ast.Ident:
				b.addCall(cur, info.Uses[fun])
				b.skip[fun] = true
			case *ast.SelectorExpr:
				b.addCall(cur, info.Uses[fun.Sel])
				b.addRef(cur, info.Uses[fun.Sel])
				b.skip[fun.Sel] = true
			case *ast.IndexExpr:
				if id, ok := fun.X.(*ast.Ident); ok {
					b.addCall(cur, info.Uses[id])
					b.skip[id] = true
				}
			case *ast.IndexListExpr:
				if id, ok := fun.X.(*ast.Ident); ok {
					b.addCall(cur, info.Uses[id])
					b.skip[id] = true
				}
			}
			return true

		case *ast.SelectorExpr:
			if b.skip[v.Sel] {
				return false
			}
			b.addRef(cur, info.Uses[v.Sel])
			return false

		case *ast.Ident:
			if b.skip[v] {
				return false
			}
			b.addRef(cur, info.Uses[v])
			return false
		}

		return true
	})
}

// addCall 只对主模块内的函数和方法建边。
func (b *builder) addCall(from string, obj types.Object) {
	f, ok := obj.(*types.Func)
	if !ok || f.Pkg() == nil || b.isExternal(f.Pkg().Path()) {
		return
	}
	id, ok := funcID(f, b)
	if !ok {
		return
	}
	b.addEdge(from, id, schema.EdgeCalls, 1)
}

// addRef 对类型名建引用边；函数值（把函数当参数传）也算引用。
func (b *builder) addRef(from string, obj types.Object) {
	switch o := obj.(type) {
	case *types.TypeName:
		if o.Pkg() == nil || b.isExternal(o.Pkg().Path()) {
			// 内建类型（error、int）和外部依赖不建节点
			return
		}
		b.addEdge(from, symbolID(schema.KindType, o.Pkg().Path(), "", o.Name()), schema.EdgeReferences, 1)
	case *types.Func:
		if o.Pkg() == nil || b.isExternal(o.Pkg().Path()) {
			return
		}
		if id, ok := funcID(o, b); ok {
			b.addEdge(from, id, schema.EdgeReferences, 1)
		}
	}
}

func funcID(f *types.Func, b *builder) (string, bool) {
	if f.Signature().Recv() == nil {
		return symbolID(schema.KindFunc, f.Pkg().Path(), "", f.Name()), true
	}
	recv := namedRecv(f)
	if recv == "" {
		return "", false
	}
	return symbolID(schema.KindMethod, f.Pkg().Path(), recv, f.Name()), true
}

// namedRecv 取出接收者的类型名，去掉指针和泛型参数。
func namedRecv(f *types.Func) string {
	t := f.Signature().Recv().Type()
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok {
		return ""
	}
	return named.Obj().Name()
}

func (b *builder) addEdge(from, to string, kind schema.EdgeKind, n int) {
	if from == "" || to == "" || from == to {
		return
	}
	k := edgeKey{from: from, to: to, kind: kind}
	if i, ok := b.edgeIx[k]; ok {
		b.edges[i].Count += n
		return
	}
	b.edgeIx[k] = len(b.edges)
	b.edges = append(b.edges, schema.Edge{From: from, To: to, Kind: kind, Count: n})
}

// graph 收尾：丢掉落点不存在的边，并按 ID 排序保证输出稳定。
func (b *builder) graph() *schema.Graph {
	kept := b.edges[:0]
	for _, e := range b.edges {
		if b.nodeID[e.From] && b.nodeID[e.To] {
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
		return b.edges[i].Kind < b.edges[j].Kind
	})

	g := &schema.Graph{
		Root:   b.root,
		Module: b.module,
		Nodes:  b.nodes,
		Edges:  b.edges,
	}
	// 入口按包路径排序；pkgs 已经按路径排过，这里只是保险
	if len(b.mains) > 0 {
		g.Entries = append([]string(nil), b.mains...)
		sort.Strings(g.Entries)
	}
	return g
}

func (b *builder) position(pos token.Pos) schema.Position {
	p := b.fset.Position(pos)
	return schema.Position{
		File:   b.relFile(p.Filename),
		Offset: p.Offset,
		Line:   p.Line,
		Column: p.Column,
	}
}

func (b *builder) isExternal(pkgPath string) bool {
	if b.module == "" {
		return true
	}
	return pkgPath != b.module && !strings.HasPrefix(pkgPath, b.module+"/")
}

func (b *builder) relPkg(pkgPath string) string {
	if rest, ok := strings.CutPrefix(pkgPath, b.module+"/"); ok {
		return rest
	}
	return pkgPath
}

func (b *builder) relFile(abs string) string {
	rel, err := filepath.Rel(b.root, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(rel)
}

// pkgDir 返回主模块内一个包的目录；外部包或没有 go.mod 时返回空。
func (b *builder) pkgDir(pkgPath string) string {
	if b.isExternal(pkgPath) {
		return ""
	}
	if pkgPath == b.module {
		return b.root
	}
	return filepath.Join(b.root, filepath.FromSlash(b.relPkg(pkgPath)))
}

func packageID(pkgPath string) string {
	return "package:" + pkgPath
}

// symbolID 是符号的身份。刻意不包含文件路径，
// 这样把函数在同包内挪个文件，图上是零变化。
func symbolID(kind schema.NodeKind, pkgPath, recv, name string) string {
	if recv != "" {
		return string(kind) + ":" + pkgPath + "." + recv + "." + name
	}
	return string(kind) + ":" + pkgPath + "." + name
}

func recvTypeName(fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	return baseTypeName(fl.List[0].Type)
}

// baseTypeName 剥掉指针、泛型参数和限定符，只留类型名。
func baseTypeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return baseTypeName(t.X)
	case *ast.IndexExpr:
		return baseTypeName(t.X)
	case *ast.IndexListExpr:
		return baseTypeName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	}
	return ""
}
