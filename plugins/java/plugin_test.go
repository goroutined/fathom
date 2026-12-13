package javaplugin

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/goroutined/fathom/schema"
)

func writeFile(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// graph 是测试里查图的小工具。
type graph struct {
	t *testing.T
	g *schema.Graph
	n map[string]schema.Node
	e map[string]int // "from kind to" -> count
}

func build(t *testing.T, dir string) *graph {
	t.Helper()
	g, err := New().Index(context.Background(), dir)
	if err != nil {
		t.Fatalf("索引失败: %v", err)
	}
	gr := &graph{t: t, g: g, n: map[string]schema.Node{}, e: map[string]int{}}
	for _, n := range g.Nodes {
		gr.n[n.ID] = n
	}
	for _, e := range g.Edges {
		gr.e[e.From+" "+string(e.Kind)+" "+e.To] += e.Count
	}
	return gr
}

func (gr *graph) want(id string) schema.Node {
	gr.t.Helper()
	n, ok := gr.n[id]
	if !ok {
		gr.t.Errorf("缺少节点 %s", id)
	}
	return n
}

func (gr *graph) wantNot(id string) {
	gr.t.Helper()
	if _, ok := gr.n[id]; ok {
		gr.t.Errorf("不该有节点 %s", id)
	}
}

func (gr *graph) edge(from, kind, to string) {
	gr.t.Helper()
	if gr.e[from+" "+kind+" "+to] == 0 {
		gr.t.Errorf("缺少边 %s -%s-> %s", from, kind, to)
	}
}

func (gr *graph) noEdge(from, kind, to string) {
	gr.t.Helper()
	if gr.e[from+" "+kind+" "+to] != 0 {
		gr.t.Errorf("不该有边 %s -%s-> %s", from, kind, to)
	}
}

func TestMatch(t *testing.T) {
	dir := writeFile(t, map[string]string{"src/A.java": "class A {}"})
	if New().Match(dir) {
		t.Fatal("没有构建文件不该认领")
	}
	if err := os.WriteFile(filepath.Join(dir, "build.gradle"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if !New().Match(dir) {
		t.Fatal("有 build.gradle 该认领")
	}
}

// 一个多包的小项目：覆盖导入、嵌套类型、重载、继承链、静态导入、字段和局部变量的类型解析。
func demoProject() map[string]string {
	return map[string]string{
		"pom.xml": "<project><groupId>com.example</groupId><artifactId>demo</artifactId></project>",
		"src/main/java/com/example/demo/App.java": `
package com.example.demo;

import java.util.List;
import com.example.demo.model.Foo;
import com.example.demo.service.Bar;
import static com.example.demo.util.Log.info;

public class App {
  private final Foo foo = new Foo();
  private final Bar bar;
  public App() { this(new Bar()); info("boot"); }
  public App(Bar bar) { this.bar = bar; }
  public void run(String[] args) {
    foo.bar(); this.help(); bar.work(); new Foo().baz(); Foo.staticM(); info("x");
    for (String a : args) { a.length(); }
    Runnable r = () -> help();
    Object o = new Object() { void inner() { help(); } };
    List<String> names = null;
  }
  void help() { Foo f = foo; f.bar(); }
  void viaThis() { this.foo.bar(); }
  static class Inner { void im() { help(); } }
}
`,
		"src/main/java/com/example/demo/model/Foo.java": `
package com.example.demo.model;
public class Foo { public void bar() {} public void baz() {} public static void staticM() {} }
`,
		"src/main/java/com/example/demo/service/Bar.java": `
package com.example.demo.service;
import com.example.demo.model.Foo;
public class Bar extends Base {
  public void work() { new Foo(); m2(1); m2("a"); super.work(); }
  void m2(int a) {}
  void m2(String a) {}
}
class Base { public void work() {} }
`,
		"src/main/java/com/example/demo/util/Log.java": `
package com.example.demo.util;
public final class Log { public static void info(String m) {} }
`,
		"target/generated/Gen.java":                   "class Gen {}",
		"src/test/java/com/example/demo/AppTest.java": "package com.example.demo;\nclass AppTest {}",
	}
}

func TestIndex(t *testing.T) {
	gr := build(t, writeFile(t, demoProject()))
	if gr.g.Lang != "java" || gr.g.Module != "com.example:demo" {
		t.Fatalf("语言或模块不对: %q %q", gr.g.Lang, gr.g.Module)
	}
	gr.wantNot("file:target/generated/Gen.java")

	// 包：分组去掉所有包共有的前缀 com.example.demo；类直接放在根包里的那个包用完整根包名当组名
	for id, c := range map[string]struct {
		group []string
		name  string
	}{
		"package:com.example.demo":         {[]string{"com.example.demo"}, "demo"},
		"package:com.example.demo.model":   {[]string{"model"}, "model"},
		"package:com.example.demo.service": {[]string{"service"}, "service"},
		"package:com.example.demo.util":    {[]string{"util"}, "util"},
	} {
		n := gr.want(id)
		if len(n.Group) != len(c.group) || n.Group[0] != c.group[0] || n.External || n.Name != c.name {
			t.Errorf("包 %s 的分组或名字不对: %v %q", id, n.Group, n.Name)
		}
	}
	if n := gr.want("package:com.example.demo"); n.Position.File != "src/main/java/com/example/demo" {
		t.Errorf("包的位置应该是它的目录: %+v", n.Position)
	}
	if n := gr.want("package:java.util"); !n.External || n.Group != nil || n.Name != "util" {
		t.Errorf("java.util 该是外部依赖: %+v", n)
	}
	// 测试文件也挂在包下
	gr.edge("package:com.example.demo", "contains", "file:src/test/java/com/example/demo/AppTest.java")

	// 导入边：普通导入、静态导入都算；同包的不算
	gr.edge("package:com.example.demo", "imports", "package:java.util")
	gr.edge("package:com.example.demo", "imports", "package:com.example.demo.model")
	gr.edge("package:com.example.demo", "imports", "package:com.example.demo.service")
	gr.edge("package:com.example.demo", "imports", "package:com.example.demo.util")
	gr.edge("package:com.example.demo.service", "imports", "package:com.example.demo.model")
	gr.noEdge("package:com.example.demo.model", "imports", "package:com.example.demo.service")

	// 类型：嵌套类型挂在外围类型下，包私有的不算导出
	app := gr.want("type:com.example.demo.App")
	if !app.Exported || app.Kind != schema.KindType {
		t.Errorf("App 该是导出的类型: %+v", app)
	}
	gr.edge("package:com.example.demo", "contains", app.ID)
	gr.edge(app.ID, "contains", "type:com.example.demo.App.Inner")
	if n := gr.want("type:com.example.demo.service.Base"); n.Exported {
		t.Error("Base 是包私有的，不该导出")
	}

	// 方法：重载带参数类型，构造器叫 constructor
	gr.want("method:com.example.demo.service.Bar.m2(int)")
	gr.want("method:com.example.demo.service.Bar.m2(String)")
	ctor0 := gr.want("method:com.example.demo.App.constructor()")
	ctor1 := gr.want("method:com.example.demo.App.constructor(Bar)")
	if ctor0.Recv != "App" || ctor1.Position.Line != 13 {
		t.Errorf("构造器的属性不对: %+v %+v", ctor0, ctor1)
	}
	if n := gr.want("method:com.example.demo.App.help"); n.Exported {
		t.Error("包私有的方法不该导出")
	}
	gr.edge(app.ID, "contains", "method:com.example.demo.App.help")

	// 调用边
	foo := "type:com.example.demo.model.Foo"
	logInfo := "method:com.example.demo.util.Log.info"
	gr.edge(ctor0.ID, "calls", ctor1.ID) // this(new Bar())
	gr.edge(ctor0.ID, "calls", logInfo)
	gr.edge(ctor0.ID, "references", "type:com.example.demo.service.Bar") // new Bar()

	run := "method:com.example.demo.App.run"
	gr.edge(run, "calls", "method:com.example.demo.model.Foo.bar") // foo.bar()：字段声明的类型
	gr.edge(run, "calls", "method:com.example.demo.App.help")      // this.help()、lambda 里、匿名类里的 help()
	gr.edge(run, "calls", "method:com.example.demo.service.Bar.work")
	gr.edge(run, "calls", "method:com.example.demo.model.Foo.baz") // new Foo().baz()
	gr.edge(run, "calls", "method:com.example.demo.model.Foo.staticM")
	gr.edge(run, "calls", logInfo) // 静态导入的方法不带限定名
	gr.edge(run, "references", foo)
	if gr.e[run+" calls method:com.example.demo.App.help"] != 3 {
		t.Errorf("run 里调了 help 三次（this、lambda、匿名类），实际 %d", gr.e[run+" calls method:com.example.demo.App.help"])
	}
	gr.edge("method:com.example.demo.App.help", "calls", "method:com.example.demo.model.Foo.bar")    // f.bar()：局部变量声明的类型
	gr.edge("method:com.example.demo.App.viaThis", "calls", "method:com.example.demo.model.Foo.bar") // this.foo.bar()：字段链
	gr.edge("method:com.example.demo.App.Inner.im", "calls", "method:com.example.demo.App.help")     // 嵌套类里不带限定调外围类的方法

	work := "method:com.example.demo.service.Bar.work"
	gr.edge(work, "calls", "method:com.example.demo.service.Bar.m2(int)")
	gr.edge(work, "calls", "method:com.example.demo.service.Bar.m2(String)")
	gr.edge(work, "calls", "method:com.example.demo.service.Base.work") // super.work()
	gr.edge(work, "references", foo)
	gr.noEdge(work, "calls", "method:com.example.demo.service.Bar.work")
}

// 全限定名引用不带 import，也要有包依赖；接口的 default 方法和记录的组件也算数。
func TestQualifiedNamesAndRecords(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"build.gradle": "",
		"src/a/Node.java": `
package a;
public class Node {
  public b.Leaf leaf() { return new b.Leaf(); }
  public a.tree.Root root() { return null; }
}
`,
		"src/b/Leaf.java": `
package b;
import a.tree.Shape;
public record Leaf(int size, a.tree.Root owner) implements Shape {
  public int area() { return size; }
}
`,
		"src/a/tree/Shape.java": `
package a.tree;
public interface Shape { int area(); default String describe() { return area() > 0 ? "big" : "small"; } }
`,
		"src/a/tree/Root.java": "package a.tree;\npublic class Root {}",
	}))
	// a 和 b 没有公共前缀，分组就是完整的包名段
	if n := gr.want("package:a.tree"); len(n.Group) != 2 || n.Group[0] != "a" || n.Group[1] != "tree" {
		t.Errorf("a.tree 的分组不对: %v", n.Group)
	}
	gr.edge("package:a", "imports", "package:b")      // 全限定名 new b.Leaf()
	gr.edge("package:a", "imports", "package:a.tree") // 全限定返回类型
	gr.edge("package:b", "imports", "package:a.tree") // import a.tree.Shape
	gr.edge("method:a.Node.leaf", "references", "type:b.Leaf")
	gr.edge("type:b.Leaf", "contains", "method:b.Leaf.constructor")              // 记录的规范构造器
	gr.edge("type:b.Leaf", "references", "type:a.tree.Root")                     // 记录组件的类型
	gr.edge("method:a.tree.Shape.describe", "calls", "method:a.tree.Shape.area") // 接口 default 方法里的调用
	gr.want("method:a.tree.Shape.area")
}

// TestTestSources 锁定测试代码的规矩：src/test 下的源码只建文件节点、带上 test 标记，挂在同名的主包下；
// 测试里的 import 不产生包依赖，测试里的类不建符号；主代码里没有的包名（只有测试才有）不成包。
func TestTestSources(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"pom.xml":                              "<project><groupId>com.example</groupId><artifactId>demo</artifactId></project>",
		"src/main/java/com/x/App.java":         "package com.x;\npublic class App { public int run() { return 1; } }\n",
		"src/main/java/com/x/other/Thing.java": "package com.x.other;\npublic class Thing {}",
		// 测试引用了别的包、也引用了测试工具：这些都不能变成包依赖
		"src/test/java/com/x/AppTest.java": "package com.x;\nimport org.junit.Test;\nimport com.x.other.Thing;\npublic class AppTest {\n  @Test public void t() { new Thing(); new App().run(); }\n}\n",
		// 多模块布局：src/test 不在第一层也要认
		"svc/src/main/java/com/x/Svc.java":     "package com.x;\npublic class Svc {}",
		"svc/src/test/java/com/x/SvcTest.java": "package com.x;\npublic class SvcTest {}",
		// 只有测试才有的包名：不成包、不进地图
		"src/test/java/com/x/only/HelperTest.java": "package com.x.only;\npublic class HelperTest {}",
		"src/test/java/com/x/only/Support.java":    "package com.x.only;\npublic class Support {}",
	}))
	app := "package:com.x"
	for _, f := range []string{
		"file:src/test/java/com/x/AppTest.java",
		"file:svc/src/test/java/com/x/SvcTest.java",
	} {
		n := gr.want(f)
		if n.Pkg != "com.x" || n.Attrs["test"] != "true" {
			t.Errorf("测试文件 %s 应该挂在 com.x 下并带 test 标记: %+v", f, n)
		}
		gr.edge(app, "contains", f)
	}
	gr.noEdge(app, "imports", "package:org.junit")
	gr.noEdge(app, "imports", "package:com.x.other")
	for _, id := range []string{
		"type:com.x.AppTest", "method:com.x.AppTest.t",
		"type:com.x.SvcTest",
		"package:com.x.only",
		"file:src/test/java/com/x/only/HelperTest.java",
		"file:src/test/java/com/x/only/Support.java",
	} {
		gr.wantNot(id)
	}
	// 实现文件不带标记；包的位置是主代码的目录
	if n := gr.want("file:src/main/java/com/x/App.java"); n.Attrs != nil {
		t.Errorf("实现文件不该带属性: %+v", n)
	}
	if n := gr.want(app); n.Position.File != "src/main/java/com/x" {
		t.Errorf("包的位置应该是主代码的目录: %+v", n.Position)
	}
}

// TestNotProductDirsOnlyOutsidePackagePath 锁定名单在 Java 里的用法：
// 示例、基准目录不进地图，但包名映出来的目录段（com.example.app 里的 example）不能被误伤。
func TestNotProductDirsOnlyOutsidePackagePath(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"pom.xml": "<project><groupId>com.example</groupId><artifactId>demo</artifactId></project>",
		// 包名里就带着 example：这是最常见的 Maven 默认包名，必须照常进地图
		"src/main/java/com/example/app/Real.java": "package com.example.app;\npublic class Real {}",
		// Eclipse 风格的布局：源码根下直接是包路径
		"lib/src/com/example/lib/Util.java":         "package com.example.lib;\npublic class Util {}",
		"examples/src/main/java/com/x/Sample.java":  "package com.x;\npublic class Sample {}",
		"benchmarks/src/main/java/com/x/Bench.java": "package com.x;\npublic class Bench {}",
	}))
	gr.want("package:com.example.app")
	gr.want("type:com.example.app.Real")
	gr.want("package:com.example.lib")
	gr.want("type:com.example.lib.Util")
	for _, id := range []string{
		"type:com.x.Sample", "type:com.x.Bench",
		"file:examples/src/main/java/com/x/Sample.java",
		"file:benchmarks/src/main/java/com/x/Bench.java",
	} {
		gr.wantNot(id)
	}
}

// 下面两个接口和引擎里的方法集一样。插件不许 import 引擎，所以就地声明：方法同名、签名相同，内核那边就认。
// 插件在内核眼里是 source 这个类型，可选能力要靠类型断言拿，所以这里也从 source 断言，不从 *Plugin 断言。
type source interface {
	Index(ctx context.Context, root string) (*schema.Graph, error)
	Lang() string
}

// ruleVersioned 对应 engine/internal/index 里的 RuleVersioned。
type ruleVersioned interface{ RuleVersion() int }

// TestRuleVersion 锁定插件报了规则版本：快照库只认同一个版本下生成的快照，不报的话旧缓存永远不会作废。
func TestRuleVersion(t *testing.T) {
	var src source = New()
	v, ok := src.(ruleVersioned)
	if !ok {
		t.Fatal("插件没有实现 RuleVersion")
	}
	if v.RuleVersion() != 2 {
		t.Errorf("规则版本应该是 2（测试只建文件节点、排除目录、含 main 的包报成入口），实际 %d", v.RuleVersion())
	}
}

// TestEntries 锁定入口的报法：含 public static void main(String[] args) 的类所在的包，可变参数也算；
// 修饰符、返回类型、形参对不上的重载不算，测试源码里的 main 也不算。结果按包名排序。
func TestEntries(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"pom.xml": "<project><groupId>com.example</groupId><artifactId>demo</artifactId></project>",
		"src/main/java/com/x/App.java": `
package com.x;
public class App {
  public static void main(String[] args) {}
  public void main(String[] args) {}
  public static int main(String[] args) { return 1; }
  public static void main(String x[], int y) {}
  public static void main(int[] x) {}
}
`,
		"src/main/java/com/y/Tool.java":        "package com.y;\npublic class Tool { static public void main(String... a) {} }\n",
		"src/main/java/com/z/NotMain.java":     "package com.z;\npublic class NotMain { public static void helper(String[] args) {} }\n",
		"src/main/java/com/w/Outer.java":       "package com.w;\npublic class Outer { public static class Inner { public static void main(String[] args) {} } }\n",
		"src/test/java/com/x/AppTest.java":     "package com.x;\npublic class AppTest { public static void main(String[] args) {} }\n",
		"examples/src/main/java/e/Sample.java": "package e;\npublic class Sample { public static void main(String[] args) {} }\n",
	}))
	want := []string{"package:com.w", "package:com.x", "package:com.y"}
	if !reflect.DeepEqual(gr.g.Entries, want) {
		t.Errorf("入口不对: %v，应为 %v", gr.g.Entries, want)
	}
}

// 没有 main 方法的仓库留空，引擎会退回「没人导入的算入口」。
func TestEntriesNone(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"pom.xml":                "<project></project>",
		"src/main/java/a/A.java": "package a;\npublic class A { public void run() {} }\n",
	}))
	if gr.g.Entries != nil {
		t.Errorf("没有 main 方法时不该报入口: %v", gr.g.Entries)
	}
}
