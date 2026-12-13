// Package schema 定义 fathom 的数据契约。
//
// 这是插件和内核之间唯一的耦合点：插件产出 Graph，内核只消费 Graph。
// 插件不得 import 引擎的任何包，引擎也不得 import 语言插件的包。
// 契约靠类型隔离，不靠进程隔离。
package schema

// NodeKind 是节点的种类。第一版刻意只保留五种，因为加比删容易。
type NodeKind string

const (
	// KindFile 是源码文件。
	KindFile NodeKind = "file"
	// KindPackage 是语言的模块单位，Go 的 package、TS 的 module。
	KindPackage NodeKind = "package"
	// KindType 是类型声明。
	KindType NodeKind = "type"
	// KindFunc 是包级函数。
	KindFunc NodeKind = "func"
	// KindMethod 是类型上的方法，接口里声明的方法也算。
	KindMethod NodeKind = "method"
)

// EdgeKind 是边的种类。
type EdgeKind string

const (
	// EdgeContains 表示包含：包 → 文件、包 → 符号、类型 → 接口方法。
	EdgeContains EdgeKind = "contains"
	// EdgeImports 表示导入：包 → 包。
	EdgeImports EdgeKind = "imports"
	// EdgeCalls 表示调用：函数或方法 → 函数或方法。
	EdgeCalls EdgeKind = "calls"
	// EdgeReferences 表示引用：符号 → 类型，以及函数值的传递。
	EdgeReferences EdgeKind = "references"
)

// Position 是源码中的一个位置。
//
// File 是相对仓库根的路径，用斜杠分隔。Offset 是文件内的字节偏移，
// 宿主拿到后可以直接跳转，不需要再解析行号。
type Position struct {
	File   string `json:"file"`
	Offset int    `json:"offset"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

// Node 是图里的一个节点。
//
// ID 的规则由插件决定，内核把它当成不透明字符串。唯一的硬约束是：
// 同一个符号在两个快照里必须拿到同一个 ID，否则图 diff 无从谈起。
type Node struct {
	ID   string   `json:"id"`
	Kind NodeKind `json:"kind"`
	Name string   `json:"name"`
	Pkg  string   `json:"pkg,omitempty"`

	// Group 是分组用的层级路径，由插件决定含义。
	// Go 是目录段，Java 是包名段，Rust 是 crate 加模块段。
	// 内核不解释，只按前缀树分组；为空表示这个节点不参与分组。
	//
	// 用数组而不是字符串，因为分隔符是语言相关的：Go 用 /、Java 用 .，
	// 让内核去猜分隔符一定会错。插件切好再给，内核只认层级。
	Group []string `json:"group,omitempty"`

	// Position 对包节点是目录、对符号节点是声明处、对文件节点是行首。
	Position Position `json:"position"`

	// External 表示这个节点不在主模块内，只作为依赖出现。
	External bool `json:"external,omitempty"`
	// Exported 表示这个符号在包外可见。
	Exported bool `json:"exported,omitempty"`
	// Recv 是方法所属的类型名，仅方法节点有值。
	Recv string `json:"recv,omitempty"`

	// Attrs 是语言特定的属性包，内核不解释、只透传。
	// Go 的接口实现关系、构建标签，TS 的路径别名，都放这里。
	Attrs map[string]string `json:"attrs,omitempty"`
}

// Edge 是图里的一条有向边。
type Edge struct {
	From string   `json:"from"`
	To   string   `json:"to"`
	Kind EdgeKind `json:"kind"`
	// Count 是这条边在源码里出现的次数，用于权重和排序。
	Count int `json:"count"`
	// TypeOnly 表示这条导入只是为了类型：编译以后不存在，运行时并不依赖对方。
	// 只对 EdgeImports 有意义；语言里没有这种写法的（Go、Java）不设。
	TypeOnly bool `json:"typeOnly,omitempty"`
}

// Graph 是一次索引的完整结果。
type Graph struct {
	// Lang 是产出这张图的语言插件名，例如 "go"。
	Lang string `json:"lang"`
	// Root 是仓库根目录的绝对路径。
	Root string `json:"root"`
	// Module 是主模块路径，用来区分内外部包。
	Module string `json:"module,omitempty"`
	Nodes  []Node `json:"nodes"`
	Edges  []Edge `json:"edges"`
	// Entries 是启动入口所在的包，用包的 ID。分层从这些包出发算「离入口多远」；
	// 插件报不出来就留空，引擎退回「没人导入的算入口」。
	// Go 是 package main 所在的目录，TS 是 package.json 的 main、bin 和 scripts 指到的文件所在的包，
	// Java 是含 main 方法的类所在的包。
	Entries []string `json:"entries,omitempty"`
	// LibEntries 是库对外的入口所在的包，用包的 ID：它不是程序的起点，但别的仓库使用它的时候从这里进来，
	// 例如 TS 里库包的 main、exports 指到源码的那个文件所在的包。它和 Entries 一样算「根」：
	// 从它走得到的代码不算「未连到入口」。Go、Java 的插件不报。
	LibEntries []string `json:"libEntries,omitempty"`
}
