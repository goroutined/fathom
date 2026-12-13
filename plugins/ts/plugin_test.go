package tsplugin

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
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

// TestTestsBelongToTestedPackage 锁定测试代码的规矩：测试文件不算包、不建符号、不产生依赖，
// 只建一个带 test 标记的文件节点，挂在最近的那个有主代码的包下。
func TestTestsBelongToTestedPackage(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":                  "{\u0022name\u0022:\u0022demo\u0022,\u0022workspaces\u0022:[\u0022packages/*\u0022]}",
		"vite.config.ts":                "export default {};",
		"vitest.e2e.config.ts":          "export default {};", // 测试的配置文件不是测试代码
		"src/app.ts":                    "import { helper } from './__tests__/helpers';\nexport function app() { return helper(); }",
		"src/app.test.ts":               "import { app } from './app';\nimport { render } from '@testing-library/react';\ntest('app', () => { app(); render(1); });",
		"src/__tests__/helpers.ts":      "export function helper() {}",
		"src/__tests__/deep/a.spec.tsx": "test('a', () => {});",
		"src/other/b.ts":                "import { helper } from '../__tests__/helpers';\nexport const b = () => helper();",
		"src/Button.stories.tsx":        "export default { title: 'Button' };",
		// 叫 test 的目录自己有入口文件：是真的包，不整棵算测试；里面的测试文件照常按文件名归并
		"src/test/index.ts":     "export function util() {}",
		"src/test/util.test.ts": "test('util', () => {});",
		// 叫 tests 的目录里确实有测试：整棵算测试代码，脚手架也在内；往上归到根目录这个包
		"tests/e2e/flow.spec.ts":  "test('flow', () => {});",
		"tests/e2e/login.e2e.ts":  "test('login', () => {});",
		"tests/support/server.ts": "export function serve() {}",
		// 测试放在子包根上、源码在 src/ 里：归到子包入口所在的目录
		"packages/im-adapter-core/package.json":        "{\u0022name\u0022:\u0022@demo/im-adapter-core\u0022,\u0022main\u0022:\u0022dist/index.js\u0022}",
		"packages/im-adapter-core/src/index.ts":        "export function core() {}",
		"packages/im-adapter-core/__tests__/a.test.ts": "test('a', () => {});",
		// 子包根上没声明入口、源码在同级的 scripts/ 里：归这一层里离测试目录最近的包
		"packages/tool/package.json":        "{\u0022name\u0022:\u0022@demo/tool\u0022}",
		"packages/tool/scripts/run.ts":      "export function run() {}",
		"packages/tool/__tests__/t.test.ts": "test('t', () => {});",
		// 仓库根上的测试：根目录自己有主代码（vite.config.ts），就归根目录这个包
		"__tests__/root.test.ts": "test('root', () => {});",
		// 子包里没有主代码：测试文件找不到能归的包，不进地图
		"packages/orphan/package.json":        "{\u0022name\u0022:\u0022@demo/orphan\u0022}",
		"packages/orphan/__tests__/b.test.ts": "test('b', () => {});",
	}))
	// 测试文件挂在被测的包下，带 test 标记
	for file, pkg := range map[string]string{
		"src/app.test.ts":                              "demo/src",
		"src/__tests__/helpers.ts":                     "demo/src", // 在 __tests__ 目录里，名字不像测试也算
		"src/__tests__/deep/a.spec.tsx":                "demo/src",
		"src/Button.stories.tsx":                       "demo/src",
		"src/test/util.test.ts":                        "demo/src/test",
		"tests/e2e/flow.spec.ts":                       "demo",
		"tests/e2e/login.e2e.ts":                       "demo",
		"tests/support/server.ts":                      "demo",
		"packages/im-adapter-core/__tests__/a.test.ts": "demo/packages/im-adapter-core/src",
		"packages/tool/__tests__/t.test.ts":            "demo/packages/tool/scripts",
		"__tests__/root.test.ts":                       "demo",
	} {
		n := gr.want("file:" + file)
		if n.Pkg != pkg || n.Attrs["test"] != "true" {
			t.Errorf("%s 应该挂在 %s 下并带 test 标记: %+v", file, pkg, n)
		}
		gr.edge("package:"+pkg, "contains", "file:"+file)
	}
	// 测试目录不成包；子包里没有主代码时，测试文件不成节点也不成包
	for _, id := range []string{
		"package:demo/src/__tests__", "package:demo/src/__tests__/deep",
		"package:demo/tests", "package:demo/tests/e2e", "package:demo/tests/support",
		"package:demo/packages/im-adapter-core/__tests__",
		"package:demo/packages/orphan", "file:packages/orphan/__tests__/b.test.ts",
	} {
		gr.wantNot(id)
	}
	// 真的包照旧
	if n := gr.want("file:vitest.e2e.config.ts"); n.Attrs["test"] == "true" {
		t.Errorf("测试的配置文件不该标成测试: %+v", n)
	}
	index := gr.want("file:src/test/index.ts")
	if index.Attrs["test"] == "true" {
		t.Errorf("有入口的 test 目录是真的包，里面的实现文件不该标成测试: %+v", index)
	}
	gr.want("func:demo/src/test/index.util")
	// 测试里的东西不建符号，也不产生任何依赖：外部依赖、别的包都不建
	for _, id := range []string{
		"func:demo/src/__tests__/helpers.helper",
		"func:demo/src/app.test.app", "func:demo/src/app.test.test",
		"package:@testing-library/react",
	} {
		gr.wantNot(id)
	}
	gr.noEdge("package:demo", "imports", "package:demo/src")
	gr.noEdge("package:demo/src", "imports", "package:demo/src/test")
	// 主代码 import 了测试文件：也不建依赖
	gr.noEdge("package:demo/src/other", "imports", "package:demo/src")
	gr.want("func:demo/src/app.app")
	gr.want("func:demo/packages/im-adapter-core/src/index.core")
}

// TestNotProductDirsLeftOut 锁定名单：示例、基准、固定数据目录整棵不进地图。
func TestNotProductDirsLeftOut(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":       "{\u0022name\u0022:\u0022demo\u0022}",
		"src/a.ts":           "export const a = 1;",
		"examples/demo/x.ts": "export const x = 1;",
		"benchmarks/b.ts":    "export const b = 1;",
		"__fixtures__/f.ts":  "export const f = 1;",
		"src/fixtures/f.ts":  "export const f = 1;",
		"__mocks__/m.ts":     "export const m = 1;",
		"stories/s.ts":       "export const s = 1;",
		// 叫 test、tests 的目录不在名单里
		"tests/helper.ts": "export const h = 1;",
	}))
	gr.want("file:src/a.ts")
	gr.want("file:tests/helper.ts")
	for _, id := range []string{
		"file:examples/demo/x.ts", "file:benchmarks/b.ts", "file:__fixtures__/f.ts",
		"file:src/fixtures/f.ts", "file:__mocks__/m.ts", "file:stories/s.ts",
		"package:demo/examples/demo", "package:demo/benchmarks", "package:demo/src/fixtures",
	} {
		gr.wantNot(id)
	}
}

// TestAliasMatchingFollowsTS 锁定 paths 的匹配规矩，和 TS 一致：
// 键里没有 * 的先看，一字不差才算；带 * 的里面前缀最长的说了算，一样长的先写的说了算；
// 模式后面还能带一段后缀；键里匹配到的文本替换目标里的第一个 *。
func TestAliasMatchingFollowsTS(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json": "{\"name\":\"demo\"}",
		"tsconfig.json": "{\n  \"compilerOptions\": { \"paths\": {\n" +
			"    \"@app/*/deep\": [\"./src/deep/*\"],\n" +
			"    \"@app/*\": [\"./src/star/*\"],\n" +
			"    \"@app/exact\": [\"./src/exact/mod.ts\"],\n" +
			"    \"@app/x*\": [\"./src/first/*\"],\n" +
			"    \"@app/x-long-*\": [\"./src/long/*\"]\n" +
			"  } }\n}",
		"src/main.ts":               "import a from '@app/a';\nimport d from '@app/foo/deep';\nimport e from '@app/exact';\nimport l from '@app/x-long-thing';\nexport const all = () => [a, d, e, l];",
		"src/star/a.ts":             "export function a() {}\nexport default a;",
		"src/deep/foo.ts":           "export function d() {}\nexport default d;",
		"src/exact/mod.ts":          "export function e() {}\nexport default e;",
		"src/long/thing.ts":         "export function l() {}\nexport default l;",
		"src/first/x-long-thing.ts": "export function wrong() {}\nexport default wrong;",
	}))
	// 符号级：main 里引用的四个默认导出都能落到按规矩挑出来的那个文件
	gr.edge("func:demo/src/main.all", "references", "func:demo/src/star/a.a")
	gr.edge("func:demo/src/main.all", "references", "func:demo/src/deep/foo.d")
	gr.edge("func:demo/src/main.all", "references", "func:demo/src/exact/mod.e")
	gr.edge("func:demo/src/main.all", "references", "func:demo/src/long/thing.l")
	gr.noEdge("func:demo/src/main.all", "references", "func:demo/src/first/x-long-thing.wrong")
}

// TestExtendsBaseConfig 锁定 extends 的规矩：子包的 tsconfig 继承根上的 base 配置，paths 写在 base 里。
// baseUrl 相对定义它的那份配置算；paths 相对 baseUrl，没有 baseUrl 时相对写 paths 的那份配置所在的目录。
// 所以子包里 @/ 指向的是根上的 src，不是子包自己的 src。
func TestExtendsBaseConfig(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json": "{\"name\":\"demo\"}",
		// base 里只写 paths：相对 base 自己所在的目录（仓库根）
		"tsconfig.base.json":            "{\n  // 带注释\n  \"compilerOptions\": { \"paths\": { \"@/*\": [\"./src/*\"] } },\n}",
		"src/util/shared.ts":            "export function shared() {}",
		"packages/a/tsconfig.json":      "{\"extends\":\"../../tsconfig.base.json\"}",
		"packages/a/src/x.ts":           "import { shared } from '@/util/shared';\nexport const x = () => shared();",
		"packages/a/src/util/shared.ts": "export function shared() {}",
		// 再嵌一层：b 继承 a 的配置，a 的配置又继承 base
		"packages/b/tsconfig.json": "{\"extends\":\"../../tsconfig.a.json\"}",
		"packages/b/src/y.ts":      "import { shared } from '@/util/shared';\nexport const y = () => shared();",
		"tsconfig.a.json":          "{\"extends\":\"./tsconfig.base.json\"}",
		// baseUrl 写在另一份配置里：相对那份配置所在的目录（这里是 config/）
		"config/base2.json":        "{\"compilerOptions\":{\"baseUrl\":\".\",\"paths\":{\"@c/*\":[\"../src/c/*\"]}}}",
		"src/c/util.ts":            "export function cutil() {}",
		"packages/c/tsconfig.json": "{\"extends\":\"../../config/base2.json\"}",
		"packages/c/src/z.ts":      "import { cutil } from '@c/util';\nexport const z = () => cutil();",
		// 子包自己写了 paths 就盖掉继承来的
		"packages/d/tsconfig.json":      "{\"extends\":\"../../tsconfig.base.json\",\"compilerOptions\":{\"paths\":{\"@/*\":[\"./src/*\"]}}}",
		"packages/d/src/w.ts":           "import { shared } from '@/util/shared';\nexport const w = () => shared();",
		"packages/d/src/util/shared.ts": "export function shared() {}",
	}))
	gr.edge("package:demo/packages/a/src", "imports", "package:demo/src/util")
	gr.noEdge("package:demo/packages/a/src", "imports", "package:demo/packages/a/src/util")
	gr.edge("package:demo/packages/b/src", "imports", "package:demo/src/util")
	gr.edge("package:demo/packages/c/src", "imports", "package:demo/src/c")
	gr.edge("package:demo/packages/d/src", "imports", "package:demo/packages/d/src/util")
	gr.noEdge("package:demo/packages/d/src", "imports", "package:demo/src/util")
}

// extends 可以指向装进来的包里的配置：按 package.json 的 tsconfig 字段找，没有这个字段就用 tsconfig.json。
func TestExtendsInstalledPackage(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":                 "{\"name\":\"demo\"}",
		"packages/app/tsconfig.json":   "{\"extends\":\"@demo/base\"}",
		"packages/app/src/main.ts":     "import { lib } from '@pkg/lib';\nexport const main = () => lib();",
		"packages/other/tsconfig.json": "{\"extends\":\"@demo/bases/strict.json\"}",
		"packages/other/src/main.ts":   "import { lib } from '@pkg/lib';\nexport const main = () => lib();",
		// 带 tsconfig 字段的包
		"node_modules/@demo/base/package.json":      "{\"name\":\"@demo/base\",\"tsconfig\":\"configs/base.json\"}",
		"node_modules/@demo/base/configs/base.json": "{\"compilerOptions\":{\"paths\":{\"@pkg/*\":[\"../../../../packages/*/src\"]}}}",
		// 没有 tsconfig 字段：用包里的 tsconfig.json；按子路径 extends 时直接用那个文件
		"node_modules/@demo/bases/tsconfig.json": "{\"compilerOptions\":{\"paths\":{\"@pkg/*\":[\"../../../packages/*/src\"]}}}",
		"node_modules/@demo/bases/strict.json":   "{\"extends\":\"./tsconfig.json\"}",
		"node_modules/@demo/bases/package.json":  "{\"name\":\"@demo/bases\"}",
		"packages/lib/src/index.ts":              "export function lib() {}",
	}))
	gr.edge("package:demo/packages/app/src", "imports", "package:demo/packages/lib/src")
	gr.edge("package:demo/packages/other/src", "imports", "package:demo/packages/lib/src")
}

// 循环 extends 不会卡死：A 继承 B、B 又继承 A，用到它们的配置照常得到 A 里的 paths。
func TestExtendsCycle(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":             "{\"name\":\"demo\"}",
		"tsconfig.a.json":          "{\"extends\":\"./tsconfig.b.json\",\"compilerOptions\":{\"paths\":{\"@/*\":[\"./src/*\"]}}}",
		"tsconfig.b.json":          "{\"extends\":\"./tsconfig.a.json\",\"compilerOptions\":{\"baseUrl\":\".\"}}",
		"tsconfig.self.json":       "{\"extends\":\"./tsconfig.self.json\",\"compilerOptions\":{\"baseUrl\":\".\",\"paths\":{\"@/*\":[\"./src/*\"]}}}",
		"src/util/shared.ts":       "export function shared() {}",
		"packages/a/tsconfig.json": "{\"extends\":\"../../tsconfig.a.json\"}",
		"packages/a/src/x.ts":      "import { shared } from '@/util/shared';\nexport const x = () => shared();",
		// 直接 extends 自己
		"packages/s/tsconfig.json": "{\"extends\":\"../../tsconfig.self.json\"}",
		"packages/s/src/x.ts":      "import { shared } from '@/util/shared';\nexport const x = () => shared();",
	}))
	gr.edge("package:demo/packages/a/src", "imports", "package:demo/src/util")
	gr.edge("package:demo/packages/s/src", "imports", "package:demo/src/util")
}

// TestPnpmWorkspace 锁定 pnpm 的工作区声明：pnpm-workspace.yaml 的 packages 也要认，glob 支持 * 和 **。
// 根上的 package.json 没写 workspaces。
func TestPnpmWorkspace(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":                      "{\"name\":\"demo\"}",
		"pnpm-workspace.yaml":               "packages:\n  # 一层的用 *\n  - 'apps/*'\n  - packages/**   # 任意深\n\nlinkWorkspacePackages: true\n",
		"apps/web/src/main.ts":              "import { a } from '@demo/lib';\nimport { deep } from '@demo/deep';\nexport function main() { return a() + deep(); }",
		"packages/lib/package.json":         "{\"name\":\"@demo/lib\",\"main\":\"dist/index.js\"}",
		"packages/lib/src/index.ts":         "export function a() {}",
		"packages/nested/deep/package.json": "{\"name\":\"@demo/deep\"}",
		"packages/nested/deep/src/index.ts": "export function deep() {}",
		// 没被声明进工作区的目录不算子包：按包名引用它照旧是外部依赖
		"vendor/x/package.json": "{\"name\":\"@demo/outside\"}",
		"vendor/x/index.ts":     "export const outside = 1;",
		"apps/web/src/other.ts": "import { outside } from '@demo/outside';\nexport const o = () => outside;",
	}))
	gr.edge("package:demo/apps/web/src", "imports", "package:demo/packages/lib/src")
	gr.edge("package:demo/apps/web/src", "imports", "package:demo/packages/nested/deep/src")
	gr.wantNot("package:@demo/lib")
	gr.wantNot("package:@demo/deep")
	gr.want("package:@demo/outside")
	// 子包整体一组，组名是子包目录
	if n := gr.want("package:demo/packages/nested/deep/src"); len(n.Group) != 1 || n.Group[0] != "packages/nested/deep" {
		t.Errorf("子包应该自成一组: %v", n.Group)
	}
}

// packages 写在一行方括号里也要认；根 package.json 的 workspaces 和 pnpm-workspace.yaml 同时有时取并集。
func TestWorkspaceBothDeclarations(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":        "{\"name\":\"demo\",\"workspaces\":[\"./libs/*\"]}",
		"pnpm-workspace.yaml": "packages: [apps/*]\n",
		"apps/cli/main.mjs":   "import { a } from '@demo/a';\nimport { b } from '@demo/b';\nconsole.log(a(), b());",
		"libs/a/package.json": "{\"name\":\"@demo/a\"}",
		"libs/a/index.js":     "export function a() {}",
		"apps/b/package.json": "{\"name\":\"@demo/b\"}",
		"apps/b/index.js":     "export function b() {}",
	}))
	gr.edge("package:demo/apps/cli", "imports", "package:demo/libs/a")
	gr.edge("package:demo/apps/cli", "imports", "package:demo/apps/b")
	gr.wantNot("package:@demo/a")
	gr.wantNot("package:@demo/b")
}

// TestSubPackagePathsEachOwn 锁定 monorepo 里别名的取法：按离导入方文件最近的 tsconfig 算。
// 根上没有 tsconfig，两个子包各写各的 paths，同一个别名在两个子包里指向各自的源码；
// 没有自己的 tsconfig 的子包解析不到，照旧当外部依赖，不报错。
func TestSubPackagePathsEachOwn(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":                   "{\"name\":\"demo\"}",
		"apps/web/tsconfig.json":         "{\"compilerOptions\":{\"baseUrl\":\".\",\"paths\":{\"@/*\":[\"./src/*\"]}}}",
		"apps/web/src/main.ts":           "import { shared } from '@/util/shared';\nexport function main() { return shared(); }",
		"apps/web/src/util/shared.ts":    "export function shared() {}",
		"apps/server/tsconfig.json":      "{\n  // 子包自己的别名：同名，指向自己的目录\n  \"compilerOptions\": { \"baseUrl\": \".\", \"paths\": { \"@/*\": [\"./lib/*\"] } },\n}",
		"apps/server/lib/entry.ts":       "import { shared } from '@/util/shared';\nexport function entry() { return shared(); }",
		"apps/server/lib/util/shared.ts": "export function shared() {}",
		// 这一层没有 tsconfig，往上一路到根也没有：别名用不上
		"apps/bare/x.ts": "import { shared } from '@/util/shared';\nexport const x = () => shared();",
	}))
	gr.edge("package:demo/apps/web/src", "imports", "package:demo/apps/web/src/util")
	gr.edge("package:demo/apps/server/lib", "imports", "package:demo/apps/server/lib/util")
	// 同名别名各归各：web 不会指到 server 的 lib，server 不会指到 web 的 src
	gr.noEdge("package:demo/apps/web/src", "imports", "package:demo/apps/server/lib/util")
	gr.noEdge("package:demo/apps/server/lib", "imports", "package:demo/apps/web/src/util")
	// 解析不到的照旧是外部依赖
	gr.want("package:@/util")
	gr.edge("package:demo/apps/bare", "imports", "package:@/util")
}

// TestSubPackagePathsInheritRoot 锁定另一头：根上有 tsconfig 时它对所有文件生效，
// 子包自己写了 paths 的只对自己目录下的文件生效，没写的沿用根上的。
func TestSubPackagePathsInheritRoot(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json":       "{\"name\":\"demo\"}",
		"tsconfig.json":      "{\"compilerOptions\":{\"baseUrl\":\".\",\"paths\":{\"@/*\":[\"./src/*\"]}}}",
		"src/util/shared.ts": "export function shared() {}",
		// 没有 tsconfig 的子包：用根上的别名，指到根的 src
		"packages/plain/src/a.ts": "import { shared } from '@/util/shared';\nexport const a = () => shared();",
		// 自己写了 paths 的子包：指到自己的 src
		"packages/own/tsconfig.json":      "{\"compilerOptions\":{\"paths\":{\"@/*\":[\"./src/*\"]}}}",
		"packages/own/src/b.ts":           "import { shared } from '@/util/shared';\nexport const b = () => shared();",
		"packages/own/src/util/shared.ts": "export function shared() {}",
	}))
	gr.edge("package:demo/packages/plain/src", "imports", "package:demo/src/util")
	gr.edge("package:demo/packages/own/src", "imports", "package:demo/packages/own/src/util")
	gr.noEdge("package:demo/packages/own/src", "imports", "package:demo/src/util")
}

// TestTypeOnlyImports 锁定「只为了类型的导入」的认法：import type、全带 type 的具名导入、export type 算；
// 只要有一个导入是值（默认导入、* as、不带 type 的具名导入、副作用导入、export { A }、export *、require、动态 import）就是运行时的边。
// 同一对包之间两种边各记一条，互不吞并。
func TestTypeOnlyImports(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json": "{\"name\":\"demo\"}",
		"a/types.ts": "import type { T } from '../b/value';\nimport { type U } from '../b/value';\nimport type * as NS from '../b/value';\n" +
			"import { type A as B } from '../b/value';\nexport type { W } from '../b/value';\nexport { type C } from '../b/value';\nimport type Def from '../b/value';\n" +
			"import type { type X } from 'ext';\nexport let t: T | undefined;",
		"a/values.ts": "import X, { type T } from '../b/value';\nimport { V, type T2 } from '../b/value';\nimport '../b/value';\nimport * as NS from '../b/value';\n" +
			"export { A } from '../b/value';\nexport * from '../b/value';\nconst r = require('../b/value');\nexport const go = () => [X, V, T, T2, NS, r, import('../b/value')];",
		"b/value.ts": "export class A {}\nexport class V {}\nexport class X {}\nexport type T = number;\nexport type U = string;\nexport type W = boolean;\nexport type C = never;\nexport default class Def {}",
	}))
	a, b := "package:demo/a", "package:demo/b"
	var typeOnly, value int
	for _, e := range gr.g.Edges {
		if e.Kind != schema.EdgeImports || e.From != a || e.To != b {
			continue
		}
		if e.TypeOnly {
			typeOnly += e.Count
		} else {
			value += e.Count
		}
	}
	if typeOnly != 7 {
		t.Errorf("a → b 只为了类型的导入应该有 7 条，实际 %d", typeOnly)
	}
	if value != 8 {
		t.Errorf("a → b 运行时的导入应该有 8 条，实际 %d", value)
	}
	// 外部依赖也分两种
	for _, e := range gr.g.Edges {
		if e.To == "package:ext" && !e.TypeOnly {
			t.Errorf("只为了类型的外部导入不该记成运行时的边: %+v", e)
		}
	}
}

// TestEntries 锁定入口的找法：入口是程序的起点，不是库对外的门面。
//
// 一个包是程序，当且仅当：它是根包；或者有 bin；或者包根目录、它下一层的 html 里有指到本包的脚本；
// 或者 scripts 里有 start、dev、serve、run、launch、preview 这类把它跑起来的脚本（build、test 不算，runtime:x 也不算）。
// 只有程序的 main、module、browser、exports 才算入口。bin、scripts 指到的文件、html 里的脚本、React Native 的约定不用看这些，永远算。
// 指到构建产物的换算回源码，对不上的忽略。结果去重、按路径排。
// 不是程序、但 main、exports 指到源码的包报成库入口（LibEntries），两种入口不重复。
func TestEntries(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		// 根包是程序：main 算；scripts 里的真实文件、html 里的渲染进程入口永远算
		"package.json":     "{\"name\":\"demo\",\"workspaces\":[\"packages/*\"],\"main\":\"./app-root/main.ts\",\"scripts\":{\"dev\":\"node ./scripts/dev.mjs --watch\",\"build\":\"vite build --config vite.config.ts\",\"noop\":\"eslint src/ && jest\",\"bad\":\"node ./scripts/missing.mjs\",\"t\":\"vitest src/a.test.ts\"}}",
		"app-root/main.ts": "export const root = 1;",
		"scripts/dev.mjs":  "console.log(1);",
		"vite.config.ts":   "export default {};",
		"index.html":       "<html><script type=\"module\" src=\"/src/main.tsx\"></script><script src=\"https://cdn.example.com/x.js\"></script></html>",
		"src/main.tsx":     "export const main = 1;",
		"src/a.test.ts":    "test('a', () => {});",
		// 下一层的 html：按 html 自己的目录算
		"web/index.html": "<script src='./app.ts'></script>",
		"web/app.ts":     "export const app = 1;",
		// 有 bin 就是程序：bin 指到的文件永远算，main 也算；scripts 里的 ../../ 也认
		"packages/app/package.json":     "{\"name\":\"@demo/app\",\"main\":\"dist-electron/main.js\",\"bin\":{\"app\":\"dist/cli.js\"},\"scripts\":{\"start\":\"node ../../scripts/dev.mjs\"}}",
		"packages/app/electron/main.ts": "export const main = 1;",
		"packages/app/src/cli.ts":       "export const cli = 1;",
		// bin 落在 bin/ 下，main 落在 src/ 下：两个包都是入口
		"packages/cli-lib/package.json": "{\"name\":\"@demo/cli-lib\",\"bin\":{\"x\":\"bin/tool.js\"},\"main\":\"./src/index.ts\"}",
		"packages/cli-lib/bin/tool.js":  "console.log(1);",
		"packages/cli-lib/src/index.ts": "export const a = 1;",
		// html 里有指到本包的脚本就是程序：脚本所在的包和 main 指到的包都是入口（main 不指到 lib/ 下，那是 tsc 的产物目录，被跳过）
		"packages/site/package.json":  "{\"name\":\"@demo/site\",\"main\":\"./core/index.ts\",\"scripts\":{\"build\":\"vite build\"}}",
		"packages/site/index.html":    "<script src='./app.ts'></script>",
		"packages/site/app.ts":        "export const app = 1;",
		"packages/site/core/index.ts": "export const b = 1;",
		// 有把它跑起来的脚本就是程序：start:prod、preview 都算
		"packages/svc/package.json":       "{\"name\":\"@demo/svc\",\"main\":\"./src/index.ts\",\"scripts\":{\"build\":\"tsc\",\"start:prod\":\"node ./dist/index.js\"}}",
		"packages/svc/src/index.ts":       "export const c = 1;",
		"packages/previewer/package.json": "{\"name\":\"@demo/previewer\",\"main\":\"./src/index.ts\",\"scripts\":{\"preview\":\"vite preview\"}}",
		"packages/previewer/src/index.ts": "export const d = 1;",
		// 不是程序的几种：只有 build、test 的；脚本名只是前缀像的（runtime:x）；只有 main、exports 的；根目录有 index 但不是 React Native
		"packages/lib/package.json":       "{\"name\":\"@demo/lib\",\"exports\":{\".\":\"./dist/index.js\",\"./util\":\"./dist/util.js\"},\"scripts\":{\"build\":\"tsc\",\"test\":\"vitest\"}}",
		"packages/lib/src/index.ts":       "export const e = 1;",
		"packages/lib/src/util.ts":        "export const f = 1;",
		"packages/plainlib/package.json":  "{\"name\":\"@demo/plainlib\",\"main\":\"./src/index.ts\"}",
		"packages/plainlib/src/index.ts":  "export const g = 1;",
		"packages/devtools/package.json":  "{\"name\":\"@demo/devtools\",\"main\":\"./src/index.ts\",\"scripts\":{\"build\":\"tsc\",\"test\":\"vitest\",\"runtime:x\":\"node ./dist/y.js\"}}",
		"packages/devtools/src/index.ts":  "export const h = 1;",
		"packages/withindex/package.json": "{\"name\":\"@demo/withindex\"}",
		"packages/withindex/index.ts":     "export const i = 1;",
		// React Native 的约定：根目录的 index.js，依赖里有 react-native
		"packages/rnapp/package.json": "{\"name\":\"rnapp\",\"dependencies\":{\"react-native\":\"^0.74.0\"}}",
		"packages/rnapp/index.js":     "import './src/app';",
		"packages/rnapp/src/app.tsx":  "export const app = 1;",
		// 对不上源码的忽略
		"packages/noise/package.json": "{\"name\":\"@demo/noise\",\"private\":true,\"main\":\"./dist/missing.js\"}",
	}))
	want := []string{
		"package:demo",
		"package:demo/app-root",
		"package:demo/packages/app/electron",
		"package:demo/packages/app/src",
		"package:demo/packages/cli-lib/bin",
		"package:demo/packages/cli-lib/src",
		"package:demo/packages/previewer/src",
		"package:demo/packages/rnapp",
		"package:demo/packages/site",
		"package:demo/packages/site/core",
		"package:demo/packages/svc/src",
		"package:demo/scripts",
		"package:demo/src",
		"package:demo/web",
	}
	if got := gr.g.Entries; !reflect.DeepEqual(got, want) {
		t.Errorf("入口不对:\n得到 %v\n应为 %v", got, want)
	}
	for _, id := range gr.g.Entries {
		gr.want(id)
	}
	// 第 7 件里从入口里拿掉的那几个：exports、main 指到了源码，包不是程序，报成库入口
	wantLibs := []string{
		"package:demo/packages/devtools/src",
		"package:demo/packages/lib/src",
		"package:demo/packages/plainlib/src",
	}
	if got := gr.g.LibEntries; !reflect.DeepEqual(got, wantLibs) {
		t.Errorf("库入口不对:\n得到 %v\n应为 %v", got, wantLibs)
	}
	for _, id := range []string{"package:demo/packages/lib/src", "package:demo/packages/plainlib/src", "package:demo/packages/devtools/src", "package:demo/packages/withindex"} {
		if contains(gr.g.Entries, id) {
			t.Errorf("不是程序的包，它的 main 不该报成入口: %s", id)
		}
	}
	for _, id := range gr.g.LibEntries {
		gr.want(id)
		if contains(gr.g.Entries, id) {
			t.Errorf("同一个包不该既报程序入口又报库入口: %s", id)
		}
	}
}

// contains 报告一个字符串在不在切片里。
func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// hasRunScript 单独锁一下脚本名的认法：正好是 start、dev 这类词，或者以它开头、后面紧跟分隔符。
func TestHasRunScript(t *testing.T) {
	yes := []string{"start", "dev", "dev:web", "start-super-agent", "serve.foo", "preview", "launch_ci", "run/build"}
	no := []string{"build", "test", "lint", "typecheck", "check", "runtime:x", "prebuild", "devtools", "publish"}
	for _, name := range yes {
		if !hasRunScript(map[string]string{name: ""}) {
			t.Errorf("%s 该算把它跑起来的脚本", name)
		}
	}
	for _, name := range no {
		if hasRunScript(map[string]string{name: ""}) {
			t.Errorf("%s 不该算把它跑起来的脚本", name)
		}
	}
}

// 没有任何入口线索时两份都留空，引擎对程序入口会退回「没人导入的算入口」。
func TestEntriesNone(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json": "{\"name\":\"demo\"}",
		"src/a.ts":     "export const a = 1;",
	}))
	if gr.g.Entries != nil {
		t.Errorf("没有入口线索时不该报入口: %v", gr.g.Entries)
	}
	if gr.g.LibEntries != nil {
		t.Errorf("没有指到源码的库时不该报库入口: %v", gr.g.LibEntries)
	}
}

// 库入口是另一种根：包不是程序（程序的四条判据一条都不满足），但 main、module、browser、exports 指到了仓库里的源码。
// 别的代码 import 这个库的时候从这里进来。它只进 libEntries；程序包的 main 只进 entries，两份不重复。
// 指到产物的换算回源码，对不上源码的、没有任何入口字段的包，两种入口都不报。
func TestLibEntries(t *testing.T) {
	gr := build(t, writeFile(t, map[string]string{
		"package.json": "{\"name\":\"demo\",\"workspaces\":[\"packages/*\"]}",
		// 库：exports 的几个子路径、module、browser 各指到一处；只有 build、test 脚本，不是程序
		"packages/sdk/package.json":         "{\"name\":\"@demo/sdk\",\"module\":\"./src/es/runtime.mjs\",\"browser\":{\"./src/node.ts\":\"./src/browser/index.ts\"},\"exports\":{\".\":\"./dist/index.js\",\"./util\":\"./dist/util/index.js\",\"./gone\":\"./dist/missing.js\"},\"scripts\":{\"build\":\"tsc\",\"test\":\"vitest\"}}",
		"packages/sdk/src/index.ts":         "export const a = 1;",
		"packages/sdk/src/node.ts":          "export const b = 1;",
		"packages/sdk/src/browser/index.ts": "export const c = 1;",
		"packages/sdk/src/es/runtime.mjs":   "export const d = 1;",
		"packages/sdk/src/util/index.ts":    "export const e = 1;",
		// 程序：有 start 脚本，main 只进 entries
		"packages/app/package.json": "{\"name\":\"@demo/app\",\"private\":true,\"main\":\"./src/index.ts\",\"scripts\":{\"start\":\"node ./dist/index.js\"}}",
		"packages/app/src/index.ts": "export const f = 1;",
		// 两种都不是：没有入口字段；main 指到的产物对不上源码
		"packages/bare/package.json":  "{\"name\":\"@demo/bare\"}",
		"packages/bare/src/a.ts":      "export const g = 1;",
		"packages/noise/package.json": "{\"name\":\"@demo/noise\",\"main\":\"./dist/missing.js\"}",
		// 库的 scripts 指到的文件和 main 落在同一个包里：这个包已经是程序入口，不再报成库入口
		"packages/tooling/package.json":        "{\"name\":\"@demo/tooling\",\"main\":\"./src/index.ts\",\"scripts\":{\"build\":\"vite build --config src/build.config.ts\"}}",
		"packages/tooling/src/index.ts":        "export const h = 1;",
		"packages/tooling/src/build.config.ts": "export default {};",
	}))
	want := []string{
		"package:demo/packages/sdk/src",
		"package:demo/packages/sdk/src/browser",
		"package:demo/packages/sdk/src/es",
		"package:demo/packages/sdk/src/util",
	}
	if got := gr.g.LibEntries; !reflect.DeepEqual(got, want) {
		t.Errorf("库入口不对:\n得到 %v\n应为 %v", got, want)
	}
	for _, id := range want {
		gr.want(id)
		if contains(gr.g.Entries, id) {
			t.Errorf("库入口不该同时出现在 entries 里: %s", id)
		}
	}
	if !contains(gr.g.Entries, "package:demo/packages/app/src") || contains(gr.g.LibEntries, "package:demo/packages/app/src") {
		t.Errorf("程序包的 main 只该进 entries: entries=%v libEntries=%v", gr.g.Entries, gr.g.LibEntries)
	}
	if !contains(gr.g.Entries, "package:demo/packages/tooling/src") || contains(gr.g.LibEntries, "package:demo/packages/tooling/src") {
		t.Errorf("已经是程序入口的包不该再报成库入口: entries=%v libEntries=%v", gr.g.Entries, gr.g.LibEntries)
	}
	if contains(gr.g.Entries, "package:demo/packages/bare/src") || contains(gr.g.LibEntries, "package:demo/packages/bare/src") {
		t.Errorf("没有入口字段的包不该报成任何入口: entries=%v libEntries=%v", gr.g.Entries, gr.g.LibEntries)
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
	if v.RuleVersion() != 5 {
		t.Errorf("规则版本应该是 5（测试归并、排除目录、子包 paths、工作区、extends、仅类型的边、程序入口、库入口），实际 %d", v.RuleVersion())
	}
}
