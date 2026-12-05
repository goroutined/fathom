package tsplugin

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/goroutined/fathom/schema"
)

// writeFile 在临时目录里铺一个项目。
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

type graph struct {
	t *testing.T
	g *schema.Graph
	n map[string]schema.Node
	e map[string]bool // "from kind to"
}

func build(t *testing.T, dir string) *graph {
	t.Helper()
	g, err := New().Index(context.Background(), dir)
	if err != nil {
		t.Fatalf("索引失败: %v", err)
	}
	gr := &graph{t: t, g: g, n: map[string]schema.Node{}, e: map[string]bool{}}
	for _, n := range g.Nodes {
		if _, dup := gr.n[n.ID]; dup {
			t.Errorf("节点 ID 重复登记失败，图里出现了两份: %s", n.ID)
		}
		gr.n[n.ID] = n
	}
	for _, e := range g.Edges {
		gr.e[e.From+" "+string(e.Kind)+" "+e.To] = true
	}
	return gr
}

func (gr *graph) has(id string) bool {
	_, ok := gr.n[id]
	return ok
}

// want 断言一个节点存在，并返回它。
func (gr *graph) want(id string) schema.Node {
	gr.t.Helper()
	n, ok := gr.n[id]
	if !ok {
		var ids []string
		for k := range gr.n {
			ids = append(ids, k)
		}
		sort.Strings(ids)
		gr.t.Fatalf("缺少节点 %s\n现有节点:\n  %s", id, strings.Join(ids, "\n  "))
	}
	return n
}

func (gr *graph) wantNot(id string) {
	gr.t.Helper()
	if gr.has(id) {
		gr.t.Fatalf("不该有节点 %s", id)
	}
}

func (gr *graph) edge(from, kind, to string) {
	gr.t.Helper()
	if !gr.e[from+" "+kind+" "+to] {
		gr.t.Errorf("缺少边 %s -%s-> %s", from, kind, to)
	}
}

func (gr *graph) noEdge(from, kind, to string) {
	gr.t.Helper()
	if gr.e[from+" "+kind+" "+to] {
		gr.t.Errorf("不该有边 %s -%s-> %s", from, kind, to)
	}
}

// match 检查 Match 的认领规则。
func TestMatch(t *testing.T) {
	dir := writeFile(t, map[string]string{"src/a.ts": "export const a = 1;"})
	if New().Match(dir) {
		t.Fatal("没有 package.json 不该认领")
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !New().Match(dir) {
		t.Fatal("有 package.json 该认领")
	}
}

// 一个带工作区子包的小项目，覆盖导入解析的各条路径和符号级的边。
func demoProject() map[string]string {
	return map[string]string{
		"package.json": `{"name":"demo","workspaces":["packages/*"]}`,
		"tsconfig.json": `{ // 带注释
  "compilerOptions": {"baseUrl": ".", "paths": {"@/*": ["src/*"]}},
}`,
		"src/util/format.ts": `
import { pad } from './pad';
import { config } from '@/config';
import type { Options } from './types';
import { helper } from 'demo-lib';
export function formatDate(d: Date, o?: Options): string {
  return pad(String(d), config.width) + d.toISOString() + helper();
}
export default formatDate;
export const formatPair = (a: string, b: string) => a + b;
const internal = () => formatDate(new Date());
export const wrapped = memo(() => internal());
`,
		"src/util/pad.ts":   "export function pad(s: string, n: number) { return s.padStart(n); }",
		"src/util/pad.d.ts": "export declare function pad(s: string, n: number): string;",
		"src/util/types.ts": "export interface Options { locale: string }",
		"src/util/index.ts": "export * from './format';\nexport { pad } from './pad';",
		"src/config.ts":     "export const config = { width: 10 };",
		"src/app.ts": `
import fmt from './util/format';
import { pad as padding } from './util/pad';
import * as formatNs from './util/format';
import { Widget } from './widget';
import { helper } from 'demo-lib';
import './side.css';
export class Base { run() {} }
export class App extends Base {
  run() {
    fmt(new Date());
    padding('x', 1);
    helper();
    Widget.create();
    new Widget();
    this.init();
    super.run();
  }
  init() {}
}
export function main(): void {
  const w = new Widget();
  const o: Options = { locale: 'zh' };
  w.render();
  App.run();
  fmt(new Date());
  return o.locale;
}
`,
		"src/widget.ts": `
export class Widget {
  static create() { return new Widget(); }
  render() { return this.draw(); }
  private draw() { return 1; }
  onClick = () => { this.render(); };
}
`,
		"src/legacy.js":             "const { helper } = require('demo-lib');\nfunction run() { helper(); }\nmodule.exports = { run };",
		"packages/lib/package.json": `{"name":"demo-lib","main":"index.js"}`,
		"packages/lib/index.ts":     "export function helper() {}\nexport const VERSION = 1;",
		"node_modules/dep/index.ts": "export const x = 1;",
		"build/out.ts":              "export const y = 1;",
	}
}

func TestIndex(t *testing.T) {
	gr := build(t, writeFile(t, demoProject()))

	if gr.g.Lang != "ts" || gr.g.Module != "demo" {
		t.Fatalf("语言或模块名不对: %q %q", gr.g.Lang, gr.g.Module)
	}
	// 跳过依赖和产物
	gr.wantNot("file:node_modules/dep/index.ts")
	gr.wantNot("file:build/out.ts")
	gr.wantNot("file:src/util/pad.d.ts")

	// 包：目录就是包，子包整体一组
	util := gr.want("package:demo/src/util")
	if util.Group[0] != "src" || util.Group[1] != "util" || util.External {
		t.Errorf("src/util 的分组不对: %v external=%v", util.Group, util.External)
	}
	lib := gr.want("package:demo/packages/lib")
	if len(lib.Group) != 1 || lib.Group[0] != "packages/lib" {
		t.Errorf("子包应该自成一组: %v", lib.Group)
	}

	// 导入边：相对路径、别名、工作区子包、默认导出都不影响边的落点；样式不是源码，不建边
	gr.edge("package:demo/src", "imports", "package:demo/src/util")
	gr.edge("package:demo/src/util", "imports", "package:demo/src")
	gr.edge("package:demo/src/util", "imports", "package:demo/packages/lib")
	gr.edge("package:demo/src", "imports", "package:demo/packages/lib")

	formatDate := "func:demo/src/util/format.formatDate"
	gr.want(formatDate)
	if n := gr.want(formatDate); !n.Exported || n.Pkg != "demo/src/util" || n.Position.Line != 6 || n.Position.File != "src/util/format.ts" {
		t.Errorf("formatDate 的属性不对: %+v", n)
	}
	// 函数值、高阶调用包出来的函数也是节点；没导出的内部函数也是节点
	gr.want("func:demo/src/util/format.formatPair")
	gr.want("func:demo/src/util/format.wrapped")
	if n := gr.want("func:demo/src/util/format.internal"); n.Exported {
		t.Error("internal 没有 export，不该是导出")
	}

	// 调用边：同文件声明、import 进来的名字、默认导出、别名导入
	gr.edge(formatDate, "calls", "func:demo/src/util/pad.pad")
	gr.edge(formatDate, "calls", "func:demo/packages/lib/index.helper")
	gr.edge("func:demo/src/util/format.internal", "calls", formatDate)
	gr.edge("func:demo/src/app.main", "calls", formatDate)
	gr.edge("func:demo/src/app.main", "calls", "method:demo/src/widget.Widget.render")
	gr.edge("func:demo/src/app.main", "calls", "method:demo/src/app.App.run")

	appRun := "method:demo/src/app.App.run"
	gr.edge(appRun, "calls", "method:demo/src/app.App.init")
	gr.edge(appRun, "calls", "method:demo/src/app.Base.run") // super.run()
	gr.edge(appRun, "calls", "method:demo/src/widget.Widget.create")
	gr.edge(appRun, "references", "type:demo/src/widget.Widget") // new Widget()
	gr.edge("method:demo/src/widget.Widget.render", "calls", "method:demo/src/widget.Widget.draw")
	gr.edge("method:demo/src/widget.Widget.onClick", "calls", "method:demo/src/widget.Widget.render")

	// 方法挂在类上，类挂在包上
	widget := gr.want("type:demo/src/widget.Widget")
	if widget.Kind != schema.KindType || !widget.Exported {
		t.Errorf("Widget 应该是导出的类型: %+v", widget)
	}
	gr.edge(widget.ID, "contains", "method:demo/src/widget.Widget.render")
	gr.edge("package:demo/src", "contains", widget.ID)
	if n := gr.want("method:demo/src/widget.Widget.draw"); n.Exported || n.Recv != "Widget" {
		t.Errorf("private 方法不该导出，Recv 应该是 Widget: %+v", n)
	}

	// CommonJS 的 require 也算导入
	gr.want("func:demo/src/legacy.run")
	for _, e := range gr.g.Edges {
		if e.Kind == schema.EdgeImports && e.From == "package:demo/src" && e.To == "package:demo/packages/lib" && e.Count != 2 {
			t.Errorf("src 对子包的导入应该来自 app.ts 的 import 和 legacy.js 的 require，实际 Count=%d", e.Count)
		}
	}
}

// 没有包名、没有工作区的普通项目，以及外部依赖节点。
func TestExternalAndPlain(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json": `{"name":"plain"}`,
		"index.tsx": `
import { debounce } from 'lodash/fp';
import { Btn } from '@scope/ui/sub';
import fs from 'node:fs';
import { Inner } from './inner';
export const App = () => <Btn onClick={() => { debounce(() => fs.readFile('x'), 1); new Inner(); }} />;
`,
		"inner.tsx": "export class Inner {}",
	}))
	gr.want("package:lodash")
	gr.want("package:@scope/ui")
	gr.want("package:fs")
	for _, id := range []string{"package:lodash", "package:@scope/ui", "package:fs"} {
		if n := gr.want(id); !n.External || n.Group != nil {
			t.Errorf("外部依赖 %s 不该有分组，且该标 external: %+v", id, n)
		}
		gr.edge("package:plain", "imports", id)
	}
	// new 出来的类型是引用
	gr.edge("func:plain/index.App", "references", "type:plain/inner.Inner")
}

// 同名导出在两个文件里是两个符号，靠文件区分。
func TestSameNameInTwoFiles(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json": `{"name":"dup"}`,
		"a.ts":         "export function util() {}",
		"b.ts":         "import { util as aUtil } from './a';\nexport function util() { return aUtil(); }",
		"c.ts":         "import { util } from './b';\nexport const run = () => util();",
	}))
	gr.want("func:dup/a.util")
	gr.want("func:dup/b.util")
	gr.edge("func:dup/c.run", "calls", "func:dup/b.util")
	gr.edge("func:dup/b.util", "calls", "func:dup/a.util")
	gr.noEdge("func:dup/c.run", "calls", "func:dup/a.util")
}
