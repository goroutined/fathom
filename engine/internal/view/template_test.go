package view

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// 语法高亮曾经被改坏过一次：hlLang 原来返回语言名，有一次被改成返回编译好的规则对象，
// highlight 还是拿它当语言名去 HL 里取，取不到就整页不高亮。这里把两件事钉住：
// hlLang('a.go') 返回 "go"；highlight 一行 Go 代码会产出 tk- 开头的 span。
// 先按源码静态检查一遍（任何时候都跑）；机器上有 node 时再把这几段脚本真的跑一遍。
func TestSyntaxHighlightKeepsWorking(t *testing.T) {
	i := strings.Index(template, "const HL_RULES = {")
	j := strings.Index(template, "function codePart(")
	k := strings.Index(template, "function highlight(line, lang) {")
	if i < 0 || j < 0 || k < 0 || !(i < j && j < k) {
		t.Fatalf("页面里找不到语法高亮的规则和函数（HL_RULES=%d codePart=%d highlight=%d）", i, j, k)
	}
	end := k + strings.Index(template[k:], "\n}\n") + 3
	rules, hl, hi := template[i:j], template[strings.Index(template, "function hlLang(file) {"):j], template[k:end]
	// hlLang 只负责挑语言名：从扩展名表里取，不去碰编译好的规则
	if !strings.Contains(hl, "return EXT_LANG[") || strings.Contains(hl, "HL[") {
		t.Errorf("hlLang 应该返回语言名（从 EXT_LANG 里取），现在是：\n%s", hl)
	}
	if !strings.Contains(hi, "HL[lang]") {
		t.Errorf("highlight 应该拿语言名去 HL 里取规则，现在是：\n%s", hi)
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("这台机器上没有 node，只做了静态检查")
	}
	// highlight 用到 esc；测试的输入里没有需要转义的字符，给一个原样返回的就够
	harness := rules + "\nconst esc = s => String(s);\n" + hi + `
const has = (file, line) => /class="tk-/.test(highlight(line, hlLang(file)));
console.log(JSON.stringify({
	lang: hlLang('a.go'),
	go: has('a.go', 'func main() { return 1 }'),
	ts: has('a.ts', 'export const x: number = 1;'),
	java: has('A.java', 'public class A { private int x = 1; }'),
	md: has('a.md', '# Title and *text*'),
}));
`
	out, err := exec.Command(node, "-e", harness).Output()
	if err != nil {
		t.Fatalf("跑语法高亮的脚本失败：%v", err)
	}
	var got struct {
		Lang             string `json:"lang"`
		Go, Ts, Java, Md bool
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("脚本的输出不是预期的 JSON：%v（%s）", err, out)
	}
	if got.Lang != "go" {
		t.Errorf("hlLang('a.go') 应该返回 go，实际是 %q", got.Lang)
	}
	for name, ok := range map[string]bool{"Go": got.Go, "TypeScript": got.Ts, "Java": got.Java} {
		if !ok {
			t.Errorf("%s 代码没有被高亮（没有产出 tk- 开头的 span）", name)
		}
	}
	if got.Md {
		t.Errorf("Markdown 不应该被高亮")
	}
}

// 制表符要原样留在页面里，停靠位从代码的起点算、固定 4 格。
// 浏览器默认从整行最左边算停靠位，行号占七八个字符，一级缩进就只剩不到一格；所以代码要单独包进内联块。
func TestTabsKeepCharacterAndFixedWidth(t *testing.T) {
	// 代码统一经 codeHtml 包进 .code：源码栏一行一次，diff 栏去掉行首的 +、- 或空格后一次
	if !strings.Contains(template, "function codeHtml(line, lang) {") ||
		!strings.Contains(template, "'<span class=\"code\">' + highlight(line, lang) + '</span>'") {
		t.Fatalf("页面里找不到把代码包进 .code 的 codeHtml")
	}
	for _, needle := range []string{
		"</span>${codeHtml(l, hlLang(code.file))}",
		"esc(l[0]) + codeHtml(l.slice(1), hlLang(code && code.file))",
	} {
		if !strings.Contains(template, needle) {
			t.Errorf("源码栏或 diff 栏没有用 codeHtml（找不到 %s）", needle)
		}
	}
	// 旧做法留下的痕迹不能回来：把制表符换成空格
	if strings.Contains(template[:strings.Index(template, "function highlight(line, lang) {")], "replace(/\\t/g") {
		t.Errorf("制表符又被程序改写成了空格")
	}
	// 样式：内联块（停靠位从它自己的左边算）、保留空白、4 格
	css, err := os.ReadFile("parts/20-style-code.css")
	if err != nil {
		t.Fatalf("读不到样式文件：%v", err)
	}
	rule := string(css)
	k := strings.Index(rule, ".col-body .code {")
	if k < 0 {
		t.Fatalf("样式里没有 .col-body .code")
	}
	rule = rule[k:]
	rule = rule[:strings.Index(rule, "}")]
	for _, want := range []string{"display: inline-block", "white-space: pre", "tab-size: 4"} {
		if !strings.Contains(rule, want) {
			t.Errorf(".col-body .code 缺少 %s", want)
		}
	}
}

// 拼页面的片段清单要和 parts/ 目录一一对应：新加了片段忘了登记，页面会悄悄少一块，
// 而且不会报错。清单里写了、文件却不在的，是编译期就嵌不进去，这里一并查。
func TestEveryPartIsListed(t *testing.T) {
	entries, err := partDir.ReadDir("parts")
	if err != nil {
		t.Fatal(err)
	}
	listed := make(map[string]bool, len(pageParts))
	for _, n := range pageParts {
		listed[n] = true
		if _, err := partDir.ReadFile("parts/" + n); err != nil {
			t.Errorf("清单里的 parts/%s 读不出来：%v", n, err)
		}
	}
	for _, e := range entries {
		if !listed[e.Name()] {
			t.Errorf("parts/%s 没有登记在 pageParts 里，它不会出现在页面上", e.Name())
		}
	}
	if len(entries) != len(pageParts) {
		t.Fatalf("parts/ 里有 %d 个文件，清单里有 %d 个", len(entries), len(pageParts))
	}
}

// 拼出来的页面得是一个完整的自包含页面：一份样式、一份主脚本、一个放数据的占位。
func TestAssembledPageIsWhole(t *testing.T) {
	for _, want := range []string{"<style>\n", "</style>\n</head>\n<body>\n", "<script>\n", "</script>\n</body>\n</html>\n"} {
		if !strings.Contains(template, want) {
			t.Errorf("拼出来的页面里缺少 %q", want)
		}
	}
	if strings.Count(template, "__DATA__") != 1 || strings.Count(template, "<script>") != 1 {
		t.Fatalf("数据的占位应该恰好一个（实际 %d），主脚本应该恰好一份（实际 %d）",
			strings.Count(template, "__DATA__"), strings.Count(template, "<script>"))
	}
	// 脚本片段的最后一片是启动：它必须在最后，前面的片段定义的东西它都要用
	if n := len(pageParts); pageParts[n-1] != "99-hover-init.js" {
		t.Fatalf("清单的最后一片应该是启动那一段，实际是 %s", pageParts[n-1])
	}
	if !strings.HasSuffix(strings.TrimSpace(template), "</html>") {
		t.Fatalf("页面应该以 </html> 结尾")
	}
}

// 说明书是新加的一组片段：壳子在骨架里，样式和脚本各一片。这里钉住它们接好的几件事，
// 免得以后加片段时把顺序挪坏：样式排在所有别的样式之后（它是盖在最上面的弹框），
// 脚本排在骨架之后、启动那一段之前；页面上真的有问号指向「长线」，openManual 只定义一次。
func TestManualIsWired(t *testing.T) {
	for _, want := range []string{`id="manual"`, `data-manual="长线"`, `function openManual(`} {
		if got := strings.Count(template, want); got != 1 {
			t.Errorf("拼出来的页面里 %q 应该恰好出现一次，实际 %d 次", want, got)
		}
	}
	pos := make(map[string]int, len(pageParts))
	lastCSS := ""
	for i, n := range pageParts {
		pos[n] = i
		if strings.HasSuffix(n, ".css") {
			lastCSS = n
		}
	}
	if lastCSS != "21-style-manual.css" {
		t.Errorf("说明书的样式应该是最后一片样式，实际最后一片是 %s", lastCSS)
	}
	if !(pos["22-body.html"] < pos["75-manual.js"] && pos["75-manual.js"] < pos["99-hover-init.js"]) {
		t.Errorf("说明书的脚本应该排在骨架之后、启动之前，实际排在第 %d 片", pos["75-manual.js"])
	}
}

// 左侧文件树是后加的一组片段：样式一片、脚本一片、骨架里的两个元素。这里钉住它们接好的样子，
// 顺便钉住页头的对比已经是静态文字（两个下拉和三段切换都不在了），免得以后改片段时退回去。
func TestTreeAndStaticCompareAreWired(t *testing.T) {
	for _, want := range []string{`id="tree"`, `id="treeResize"`, `id="pickBtn"`, `id="cmpText"`, "function renderTree(", "function treeHover("} {
		if got := strings.Count(template, want); got != 1 {
			t.Errorf("拼出来的页面里 %q 应该恰好出现一次，实际 %d 次", want, got)
		}
	}
	for _, gone := range []string{`id="baseSel"`, `id="targetSel"`, `id="inlineInput"`, "seg-btn"} {
		if got := strings.Count(template, gone); got != 0 {
			t.Errorf("拼出来的页面里不该再有 %q，实际出现 %d 次", gone, got)
		}
	}
	pos := make(map[string]int, len(pageParts))
	for i, n := range pageParts {
		pos[n] = i
	}
	if !(pos["18-style-focus.css"] < pos["19-style-tree.css"] && pos["19-style-tree.css"] < pos["20-style-code.css"]) {
		t.Errorf("文件树的样式应该排在模块视图之后、文件窗口之前，实际排在第 %d 片", pos["19-style-tree.css"])
	}
	if !(pos["22-body.html"] < pos["79-tree.js"] && pos["79-tree.js"] < pos["99-hover-init.js"]) {
		t.Errorf("文件树的脚本应该排在骨架之后、启动之前，实际排在第 %d 片", pos["79-tree.js"])
	}
}

// 文件窗口有两种看法，顶上切换：diff 对照（.code-cols）和左右并排（.code-side）。
// 这里钉住开关、两种模式各自的容器和偏好键的名字都在页面上，免得以后改片段时丢掉哪一个
func TestCodeModeSwitchIsWired(t *testing.T) {
	for _, want := range []string{
		`id="codeMode"`, `data-mode="diff"`, `data-mode="side"`,
		`class="code-cols"`, `id="sideView"`, `id="sideBody"`,
		"const CODE_MODE_KEY = 'fathom.code.mode'",
		".code-pane.side-mode .code-side",
	} {
		if got := strings.Count(template, want); got != 1 {
			t.Errorf("拼出来的页面里 %q 应该恰好出现一次，实际 %d 次", want, got)
		}
	}
}

// 文件窗口开着时右栏跟着文件走：从文件树点开文件，右栏换成这个文件所在的包；
// 包详情里的类型和函数按文件分组，文件名那一行能把文件窗口切到那个文件。这里钉住这几处都在页面上
func TestPanelFollowsOpenFile(t *testing.T) {
	for _, want := range []string{
		"function showFilePkg(file) {",
		"function syncPanelFile() {",
		"function fileGroups(syms, render) {",
		"data-file-group=",
		"showFilePkg(file.dataset.file);",
	} {
		if got := strings.Count(template, want); got != 1 {
			t.Errorf("拼出来的页面里 %q 应该恰好出现一次，实际 %d 次", want, got)
		}
	}
}
