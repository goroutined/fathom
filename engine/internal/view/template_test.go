package view

import (
	"strings"
	"testing"
)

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
