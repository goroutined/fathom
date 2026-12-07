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
