package javaplugin

// 第二遍：给文件连边。import 语句落成包之间的导入边，再逐个类型、逐个方法走成员，
// 把调用和类型引用解析成符号级的边。名字解析靠第一遍建好的类型表、方法表和继承链。

import (
	"sort"
	"strings"

	"github.com/goroutined/fathom/plugins/internal/treelang"
	"github.com/goroutined/fathom/schema"
)

// linker 是给一个文件连边时的状态。
type linker struct {
	x   *indexer
	rel string
	src []byte
}

// state 是访问到语法树某个位置时的上下文，决定边的起点和名字怎么解析。
type state struct {
	owner string // 边的起点：最内层的方法，不在方法里就是类型或文件
	scope *treelang.Scope
	class string // this 所指的类型 ID；匿名类里是被实例化的类型
	sc    *nscope
	// local 是匿名类、局部类自己声明的方法名和形参数，它们没有节点，调用时不建边
	local map[string][]int
	// fallback 是外围的具名类型：嵌套类、匿名类里不带限定调用方法，自己这条链上找不到时去它那儿找
	fallback string
}

func (l *linker) edge(from, to string, kind schema.EdgeKind) { l.x.b.Edge(from, to, kind, 1) }

// linkFile 给一个文件连所有边。
func (x *indexer) linkFile(rel string, src []byte, tree *treelang.Tree) error {
	l := &linker{x: x, rel: rel, src: src}
	l.importEdges()
	pkg := x.pkgOfFile[rel]
	for _, c := range named(tree.Root()) {
		switch c.Kind() {
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
			l.walkType(c, typeID(pkg, txt(c.ChildByFieldName("name"), src)))
		}
	}
	return nil
}

// importEdges 把 import 语句落成包之间的导入边。引用的是仓库里的包就指向它，
// 否则建一个外部依赖的包节点。java.lang 不用 import，这里不会出现它。
func (l *linker) importEdges() {
	fi := l.x.imports[l.rel]
	cur := l.x.pkgOfFile[l.rel]
	from := packageID(cur)
	var singles, statics []string
	for _, full := range fi.single {
		singles = append(singles, full)
	}
	for _, t := range fi.staticSingle {
		statics = append(statics, t)
	}
	sort.Strings(singles)
	sort.Strings(statics)
	all := append(append(append(singles, fi.wildcard...), statics...), fi.staticWildcard...)
	for _, name := range all {
		pkg := ""
		if t := lookupFull(l.x, name); t != "" {
			n, _ := l.x.b.Get(t)
			pkg = n.Pkg
		} else if i := strings.LastIndexByte(name, '.'); i > 0 {
			pkg = name[:i]
		}
		if pkg == "" || pkg == cur {
			continue
		}
		id := packageID(pkg)
		if l.x.top[pkg] == nil {
			l.x.b.Package(id, pkg[strings.LastIndexByte(pkg, '.')+1:], pkg, nil, schema.Position{}, true)
		}
		l.edge(from, id, schema.EdgeImports)
	}
}

// classScope 建一个类型的作用域：字段按名字登记，带上声明的类型。
func (l *linker) classScope(id, enclosing string) *treelang.Scope {
	sc := treelang.NewScope(nil)
	for name, typ := range l.x.fields[id] {
		tid := l.typeIDOfTypeText(typ, l.x.scopeOf(l.rel, enclosing))
		sc.Declare(name, treelang.Binding{Local: true, Type: tid})
	}
	return sc
}

// typeIDOfTypeText 把字段的声明类型（文本）解析成类型 ID。
func (l *linker) typeIDOfTypeText(typ string, sc *nscope) string {
	if typ == "" {
		return ""
	}
	return resolveDotted(l.x, sc, typ)
}

// fieldType 沿继承链找一个字段的声明类型，this.x.m() 这种调用要用。
func (l *linker) fieldType(classID, name string, st *state) string {
	seen := map[string]bool{}
	queue := []string{classID}
	for len(queue) > 0 {
		t := queue[0]
		queue = queue[1:]
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		if typ, ok := l.x.fields[t][name]; ok {
			return l.typeIDOfTypeText(typ, st.sc)
		}
		queue = append(queue, l.x.supers[t]...)
		queue = append(queue, l.x.parentType[t])
	}
	return ""
}

// walkType 走一个类型的所有成员。嵌套类型递归。
func (l *linker) walkType(n *treelang.Node, id string) {
	sc := l.x.scopeOf(l.rel, id)
	st := &state{owner: id, scope: l.classScope(id, id), class: id, sc: sc, fallback: l.x.parentType[id]}
	// 类型头上的引用：extends、implements、permits、类型参数
	for _, c := range named(n) {
		switch c.Kind() {
		case "type_parameters", "superclass", "super_interfaces", "permits":
			l.visit(c, st)
		case "formal_parameters":
			// 记录的组件：类型要连引用，名字在类里可以直接用
			for _, p := range named(c) {
				l.parameter(p, st)
			}
		}
	}
	body := n.ChildByFieldName("body")
	if body == nil {
		return
	}
	if n.Kind() == "enum_declaration" {
		l.enumBody(body, id, st)
		return
	}
	for _, m := range named(body) {
		l.member(m, id, st)
	}
}

// member 处理类型的一个成员。
func (l *linker) member(m *treelang.Node, id string, st *state) {
	switch m.Kind() {
	case "field_declaration", "constant_declaration", "annotation_type_element_declaration":
		l.visit(m.ChildByFieldName("type"), st)
		for _, d := range named(m) {
			if d.Kind() == "variable_declarator" {
				l.visit(d.ChildByFieldName("value"), st)
			}
		}
	case "method_declaration", "constructor_declaration", "compact_constructor_declaration":
		l.method(m, l.x.methodID(l.rel, m), st)
	case "generic_method_declaration":
		for _, d := range named(m) {
			if d.Kind() == "method_declaration" {
				l.method(d, l.x.methodID(l.rel, d), st)
			}
		}
	case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
		if nid, ok := l.x.nested[id][txt(m.ChildByFieldName("name"), l.src)]; ok {
			l.walkType(m, nid)
		}
	case "static_initializer", "block":
		for _, c := range named(m) {
			l.visit(c, st)
		}
	}
}

// enumBody 处理枚举体：常量的参数、常量后面匿名类体，以及 enum_body_declarations 里的成员。
func (l *linker) enumBody(body *treelang.Node, id string, st *state) {
	for _, c := range named(body) {
		switch c.Kind() {
		case "enum_constant":
			for _, a := range named(c) {
				if a.Kind() == "arguments" || a.Kind() == "class_body" {
					l.visit(a, st)
				}
			}
		case "enum_body_declarations":
			for _, m := range named(c) {
				l.member(m, id, st)
			}
		}
	}
}

// method 走一个方法或构造器：形参进新作用域，返回类型、throws、类型参数里的引用，然后是方法体。
// mid 为空表示这个方法没有自己的节点（匿名类、局部类的成员），边继续记在外层方法的节点上。
func (l *linker) method(decl *treelang.Node, mid string, st *state) {
	if mid == "" {
		mid = st.owner
	}
	st = &state{owner: mid, scope: treelang.NewScope(st.scope), class: st.class, sc: st.sc, local: st.local, fallback: st.fallback}
	if ps := decl.ChildByFieldName("parameters"); ps != nil {
		for _, p := range named(ps) {
			l.parameter(p, st)
		}
	}
	for _, c := range named(decl) {
		switch c.Kind() {
		case "identifier", "formal_parameters", "block", "constructor_body", "modifiers":
			continue
		default:
			l.visit(c, st)
		}
	}
	l.visit(decl.ChildByFieldName("body"), st)
}

// parameter 把一个形参、资源或 catch 参数登记成局部变量，顺带连类型上的引用。
func (l *linker) parameter(p *treelang.Node, st *state) {
	switch p.Kind() {
	case "formal_parameter", "spread_parameter", "resource":
		tid := l.typeRef(p.ChildByFieldName("type"), st)
		name := ""
		if nm := p.ChildByFieldName("name"); nm != nil {
			name = txt(nm, l.src)
		} else {
			for _, d := range named(p) {
				if d.Kind() == "variable_declarator" {
					name = txt(d.ChildByFieldName("name"), l.src)
				}
			}
		}
		st.scope.Declare(name, treelang.Binding{Local: true, Type: tid})
		l.visit(p.ChildByFieldName("value"), st)
		for _, m := range named(p) {
			if m.Kind() == "modifiers" {
				l.visit(m, st)
			}
		}
	case "catch_formal_parameter":
		// catch (A | B e)：每种异常都是引用
		for _, c := range named(p) {
			if c.Kind() == "catch_type" {
				for _, t := range named(c) {
					l.typeRef(t, st)
				}
			}
		}
		if nm := p.ChildByFieldName("name"); nm != nil {
			st.scope.Declare(txt(nm, l.src), treelang.Binding{Local: true})
		}
	}
}

// typeRef 解析一个类型节点：引用边从当前的 owner 出发；跨包的引用顺手补一条包之间的导入边，
// 全限定名不用 import 也能引用，光看 import 语句会漏掉这种依赖。
// 解析不了的（数组、通配符、泛型实参）递归看子节点里的类型。
func (l *linker) typeRef(t *treelang.Node, st *state) string {
	if t == nil {
		return ""
	}
	if id := resolveTypeNode(l.x, st.sc, t, l.src); id != "" {
		l.edge(st.owner, id, schema.EdgeReferences)
		l.ref(id, st)
		for _, c := range named(t) {
			if c.Kind() == "type_arguments" {
				l.visit(c, st)
			}
		}
		return id
	}
	for _, c := range named(t) {
		l.visit(c, st)
	}
	return ""
}

// ref 给一个已解析的类型补包依赖：它和当前文件不在一个包里，当前包就依赖它所在的包。
func (l *linker) ref(id string, st *state) {
	n, ok := l.x.b.Get(id)
	if !ok || n.Pkg == st.sc.pkg {
		return
	}
	l.edge(packageID(st.sc.pkg), packageID(n.Pkg), schema.EdgeImports)
}

// lookupCall 沿 extends/implements 链找方法并连调用边，找到返回 true。
// 嵌套类里不带限定调用外围类的方法是合法的，所以链走完再往外层类型找。
// fromSuper 为 true 时跳过起始类型自己，super.m() 用。匿名类自己声明的方法没有节点，命中就算找到。
func (l *linker) lookupCall(classID, name string, args []*treelang.Node, st *state, fromSuper bool) bool {
	nargs := -1
	if args != nil {
		nargs = len(args)
	}
	// 外围类型只兜底一次：进去之前把 fallback 清掉，免得绕回来
	fallback := st.fallback
	rest := *st
	rest.fallback = ""
	st = &rest
	var queue []string
	if fromSuper {
		queue = append(queue, l.x.supers[classID]...)
	} else {
		queue = append(queue, classID)
		if _, ok := st.local[name]; ok {
			return true
		}
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		t := queue[0]
		queue = queue[1:]
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		if list, ok := l.x.methods[t][name]; ok {
			if m, ok := l.pickOverload(list, nargs, args); ok {
				l.edge(st.owner, m.id, schema.EdgeCalls)
				return true
			}
		}
		queue = append(queue, l.x.supers[t]...)
		queue = append(queue, l.x.parentType[t])
	}
	if fallback != "" && fallback != classID {
		return l.lookupCall(fallback, name, args, st, false)
	}
	return false
}

// pickMethod 按实参个数挑重载，nargs 为 -1 时不挑取第一个。
func pickMethod(list []methodInfo, nargs int) (methodInfo, bool) {
	if len(list) == 0 {
		return methodInfo{}, false
	}
	if nargs >= 0 {
		for _, m := range list {
			if m.arity == nargs {
				return m, true
			}
		}
	}
	return list[0], true
}

// pickOverload 在形参个数一样的重载里，按实参长什么样再挑一次。
// 只认字面量和 new 出来的对象：字符串对 String，整数对整型，new Foo() 对 Foo。挑不出就取第一个。
func (l *linker) pickOverload(list []methodInfo, nargs int, args []*treelang.Node) (methodInfo, bool) {
	best, ok := pickMethod(list, nargs)
	if !ok || len(list) < 2 || args == nil {
		return best, ok
	}
	bestScore := -1
	for _, m := range list {
		if m.arity != nargs || m.params == "" {
			continue
		}
		score := 0
		params := strings.Split(m.params, ",")
		if len(params) != len(args) {
			continue
		}
		for i, a := range args {
			switch a.Kind() {
			case "string_literal":
				if p := params[i]; p == "String" || p == "CharSequence" || p == "Object" {
					score++
				}
			case "decimal_integer_literal", "hex_integer_literal", "octal_integer_literal", "binary_integer_literal":
				switch params[i] {
				case "int", "long", "short", "byte", "Integer", "Long", "Short", "Byte":
					score++
				}
			case "true", "false":
				if p := params[i]; p == "boolean" || p == "Boolean" {
					score++
				}
			case "decimal_floating_point_literal", "hex_floating_point_literal":
				switch params[i] {
				case "double", "float", "Double", "Float":
					score++
				}
			case "character_literal":
				if p := params[i]; p == "char" || p == "Character" {
					score++
				}
			case "object_creation_expression":
				if t := typeName(a.ChildByFieldName("type"), l.src); t != "" && (params[i] == t || params[i] == t[strings.LastIndexByte(t, '.')+1:]) {
					score++
				}
			}
		}
		if score > bestScore {
			best, bestScore = m, score
		}
	}
	return best, true
}

// invocation 处理 a.b() 和 b()。
func (l *linker) invocation(n *treelang.Node, st *state) {
	obj := n.ChildByFieldName("object")
	name := txt(n.ChildByFieldName("name"), l.src)
	var args []*treelang.Node
	if a := n.ChildByFieldName("arguments"); a != nil {
		args = named(a)
	}
	switch {
	case obj == nil:
		if !l.lookupCall(st.class, name, args, st, false) {
			l.staticImportCall(name, args, st)
		}
	case obj.Kind() == "this":
		l.lookupCall(st.class, name, args, st, false)
	case obj.Kind() == "super":
		l.lookupCall(st.class, name, args, st, true)
	case obj.Kind() == "field_access":
		// this.field.m()、super.field.m()：字段的声明类型就是对象的类型；别的表达式对象走一遍
		o := obj.ChildByFieldName("object")
		f := obj.ChildByFieldName("field")
		if o != nil && f != nil && (o.Kind() == "this" || o.Kind() == "super") {
			if tid := l.fieldType(st.class, txt(f, l.src), st); tid != "" {
				l.lookupCall(tid, name, args, st, false)
				break
			}
		}
		l.visit(obj, st)
	case obj.Kind() == "identifier":
		nm := txt(obj, l.src)
		if b, ok := st.scope.Lookup(nm); ok {
			if b.Type != "" {
				l.lookupCall(b.Type, name, args, st, false)
			}
		} else if id := resolveSimple(l.x, st.sc, nm); id != "" {
			// 类名上的静态方法；找不到方法也至少引用了这个类
			if !l.lookupCall(id, name, args, st, false) {
				l.edge(st.owner, id, schema.EdgeReferences)
				l.ref(id, st)
			}
		}
	case obj.Kind() == "object_creation_expression":
		// new Foo().bar()：对象的类型就是 new 出来的类型
		l.lookupCall(l.typeRef(obj.ChildByFieldName("type"), st), name, args, st, false)
	default:
		l.visit(obj, st)
	}
	l.visitArgs(n, st)
}

// staticImportCall 处理不带对象名的静态导入方法：import static a.b.C.m 之后的 m()。
func (l *linker) staticImportCall(name string, args []*treelang.Node, st *state) {
	fi := st.sc.fi
	if fi == nil {
		return
	}
	if t, ok := fi.staticSingle[name]; ok {
		if id := lookupFull(l.x, t); id != "" {
			l.lookupCall(id, name, args, st, false)
		}
	}
	for _, t := range fi.staticWildcard {
		if id := lookupFull(l.x, t); id != "" {
			if l.lookupCall(id, name, args, st, false) {
				return
			}
		}
	}
}

// creation 处理 new Foo(...)：引用类型，构造函数存在就连调用边，匿名类体按类成员走。
func (l *linker) creation(n *treelang.Node, st *state) {
	id := l.typeRef(n.ChildByFieldName("type"), st)
	if id != "" {
		if list, ok := l.x.methods[id][constructorName]; ok {
			var args []*treelang.Node
			if a := n.ChildByFieldName("arguments"); a != nil {
				args = named(a)
			}
			if m, ok := l.pickOverload(list, len(args), args); ok {
				l.edge(st.owner, m.id, schema.EdgeCalls)
			}
		}
	}
	l.visitArgs(n, st)
	// 匿名类体不是字段，只能按节点种类找
	for _, c := range named(n) {
		if c.Kind() == "class_body" {
			l.anonBody(c, id, st)
		}
	}
}

// anonBody 走匿名类体。它的方法没有节点，但方法体里的调用照样要连边；
// this 在这里指匿名类，查找方法时先看自己声明的，再走被实例化类型的链。
func (l *linker) anonBody(body *treelang.Node, created string, st *state) {
	sc := &nscope{file: st.sc.file, pkg: st.sc.pkg, enclosing: created, fi: st.sc.fi}
	inner := &state{owner: st.owner, scope: treelang.NewScope(st.scope), class: created, sc: sc, local: map[string][]int{}, fallback: st.class}
	for _, m := range named(body) {
		if m.Kind() == "method_declaration" {
			nm := txt(m.ChildByFieldName("name"), l.src)
			inner.local[nm] = append(inner.local[nm], arity(m))
		}
	}
	for _, m := range named(body) {
		switch m.Kind() {
		case "field_declaration", "constant_declaration":
			l.member(m, created, inner)
		case "method_declaration", "constructor_declaration", "generic_method_declaration":
			l.method(m, "", inner)
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration":
			l.localType(m, sc, inner)
		case "block":
			l.visit(m, inner)
		}
	}
}

// localType 走局部类：不建节点，方法体里的边记在外层方法上。
func (l *linker) localType(n *treelang.Node, outer *nscope, st *state) {
	sc := &nscope{file: st.sc.file, pkg: st.sc.pkg, enclosing: outer.enclosing, fi: st.sc.fi}
	inner := &state{owner: st.owner, scope: treelang.NewScope(st.scope), sc: sc, local: map[string][]int{}, fallback: st.class}
	body := n.ChildByFieldName("body")
	if body == nil {
		return
	}
	for _, m := range named(body) {
		if m.Kind() == "method_declaration" {
			nm := txt(m.ChildByFieldName("name"), l.src)
			inner.local[nm] = append(inner.local[nm], arity(m))
		}
	}
	for _, m := range named(body) {
		switch m.Kind() {
		case "field_declaration", "constant_declaration":
			l.member(m, "", inner)
		case "method_declaration", "constructor_declaration", "generic_method_declaration":
			l.method(m, "", inner)
		default:
			l.visit(m, inner)
		}
	}
}

// ctorCall 处理构造器里的 this(...) 和 super(...)。
func (l *linker) ctorCall(n *treelang.Node, st *state) {
	fromSuper := false
	for i := 0; i < n.ChildCount(); i++ {
		if n.Child(i).Kind() == "super" {
			fromSuper = true
		}
	}
	var args []*treelang.Node
	if a := n.ChildByFieldName("arguments"); a != nil {
		args = named(a)
	}
	l.lookupCall(st.class, constructorName, args, st, fromSuper)
	l.visitArgs(n, st)
}

// fieldAccess 处理 X.field：X 是类名时引用这个类；this.x、super.x 是字段，不建边。
func (l *linker) fieldAccess(n *treelang.Node, st *state) {
	obj := n.ChildByFieldName("object")
	switch obj.Kind() {
	case "this", "super":
	case "identifier":
		nm := txt(obj, l.src)
		if _, ok := st.scope.Lookup(nm); ok {
			return
		}
		if id := resolveSimple(l.x, st.sc, nm); id != "" {
			l.edge(st.owner, id, schema.EdgeReferences)
			l.ref(id, st)
		}
	default:
		l.visit(obj, st)
	}
}

// methodRef 处理 Foo::bar、this::bar、x::bar、Foo::new。
func (l *linker) methodRef(n *treelang.Node, st *state) {
	parts := named(n)
	if len(parts) == 0 {
		return
	}
	target := parts[0]
	name := ""
	if len(parts) >= 2 && parts[1].Kind() == "identifier" {
		name = txt(parts[1], l.src)
	}
	resolve := func(id string) {
		if id == "" {
			return
		}
		if name == "" {
			l.lookupCall(id, constructorName, nil, st, false)
			return
		}
		if !l.lookupCall(id, name, nil, st, false) {
			l.edge(st.owner, id, schema.EdgeReferences)
		}
	}
	switch target.Kind() {
	case "this":
		if name != "" {
			l.lookupCall(st.class, name, nil, st, false)
		}
	case "super":
		if name != "" {
			l.lookupCall(st.class, name, nil, st, true)
		}
	case "identifier", "type_identifier":
		nm := txt(target, l.src)
		if b, ok := st.scope.Lookup(nm); ok {
			resolve(b.Type)
			return
		}
		resolve(resolveSimple(l.x, st.sc, nm))
	}
}

func (l *linker) visitArgs(n *treelang.Node, st *state) {
	if args := n.ChildByFieldName("arguments"); args != nil {
		for _, a := range named(args) {
			l.visit(a, st)
		}
	}
}

// visit 遍历一个语法节点，能解析的调用和引用就连边；认不出的默认递归。
func (l *linker) visit(n *treelang.Node, st *state) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "line_comment", "block_comment", "string_literal", "character_literal", "null_literal",
		"true", "false", "decimal_integer_literal", "decimal_floating_point_literal", "hex_integer_literal",
		"octal_integer_literal", "binary_integer_literal", "hex_floating_point_literal", "annotation_type_identifier",
		"scoped_identifier", "modifier", "void_type", "integral_type", "floating_point_type", "boolean_type",
		"dimensions", "asterisk", "type_list":
		return

	case "method_invocation":
		l.invocation(n, st)
	case "object_creation_expression":
		l.creation(n, st)
	case "method_reference":
		l.methodRef(n, st)
	case "explicit_constructor_invocation":
		l.ctorCall(n, st)
	case "field_access":
		l.fieldAccess(n, st)

	case "identifier":
		// 裸标识符用到类名的地方：Foo.class、枚举常量的类名前缀等。局部变量和字段都挡在前面。
		nm := txt(n, l.src)
		if _, ok := st.scope.Lookup(nm); ok {
			return
		}
		if id := resolveSimple(l.x, st.sc, nm); id != "" {
			l.edge(st.owner, id, schema.EdgeReferences)
			l.ref(id, st)
		}

	case "type_identifier", "scoped_type_identifier":
		l.typeRef(n, st)

	case "marker_annotation", "annotation":
		for _, c := range named(n) {
			if c.Kind() == "identifier" {
				if id := resolveSimple(l.x, st.sc, txt(c, l.src)); id != "" {
					l.edge(st.owner, id, schema.EdgeReferences)
					l.ref(id, st)
				}
			} else {
				l.visit(c, st)
			}
		}

	case "local_variable_declaration":
		tid := l.typeRef(n.ChildByFieldName("type"), st)
		for _, d := range named(n) {
			switch d.Kind() {
			case "variable_declarator":
				if nm := d.ChildByFieldName("name"); nm != nil {
					st.scope.Declare(txt(nm, l.src), treelang.Binding{Local: true, Type: tid})
				}
				l.visit(d.ChildByFieldName("value"), st)
			case "modifiers":
				l.visit(d, st)
			}
		}

	case "formal_parameter", "spread_parameter", "resource", "catch_formal_parameter":
		l.parameter(n, st)

	case "catch_clause":
		for _, c := range named(n) {
			if c.Kind() == "catch_formal_parameter" {
				l.parameter(c, st)
			} else {
				l.visit(c, st)
			}
		}

	case "enhanced_for_statement":
		tid := l.typeRef(n.ChildByFieldName("type"), st)
		if nm := n.ChildByFieldName("name"); nm != nil {
			st.scope.Declare(txt(nm, l.src), treelang.Binding{Local: true, Type: tid})
		}
		l.visit(n.ChildByFieldName("value"), st)
		l.visit(n.ChildByFieldName("body"), st)

	case "instanceof_expression":
		l.visit(n.ChildByFieldName("left"), st)
		tid := l.typeRef(n.ChildByFieldName("right"), st)
		if nm := n.ChildByFieldName("name"); nm != nil {
			st.scope.Declare(txt(nm, l.src), treelang.Binding{Local: true, Type: tid})
		}

	case "cast_expression":
		l.typeRef(n.ChildByFieldName("type"), st)
		l.visit(n.ChildByFieldName("value"), st)

	case "type_pattern":
		tid := l.typeRef(n.ChildByFieldName("type"), st)
		if nm := n.ChildByFieldName("name"); nm != nil {
			st.scope.Declare(txt(nm, l.src), treelang.Binding{Local: true, Type: tid})
		}

	case "lambda_expression":
		if ps := n.ChildByFieldName("parameters"); ps != nil {
			for _, p := range named(ps) {
				switch p.Kind() {
				case "identifier":
					st.scope.Declare(txt(p, l.src), treelang.Binding{Local: true})
				case "formal_parameter", "spread_parameter":
					l.parameter(p, st)
				default:
					for _, id := range named(p) {
						st.scope.Declare(txt(id, l.src), treelang.Binding{Local: true})
					}
				}
			}
		}
		l.visit(n.ChildByFieldName("body"), st)

	case "method_declaration", "constructor_declaration", "compact_constructor_declaration":
		l.method(n, "", st)
	case "generic_method_declaration":
		for _, d := range named(n) {
			if d.Kind() == "method_declaration" {
				l.method(d, "", st)
			}
		}
	case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration":
		l.localType(n, st.sc, st)

	case "variable_declarator":
		l.visit(n.ChildByFieldName("value"), st)

	case "array_creation_expression":
		l.typeRef(n.ChildByFieldName("type"), st)
		for _, d := range named(n) {
			if d.Kind() == "dimensions_expr" {
				l.visit(d, st)
			}
		}

	default:
		for _, c := range named(n) {
			l.visit(c, st)
		}
	}
}
