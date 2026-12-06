package annotate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const canonical = `# 架构标注：团队共享，进版本库
bands:
  "0": 进程入口
  "11": 领域基础 # 最底下那层
groups:
  # 命令行的入口
  cmd/server:
    label: "服务入口"
    role: 启动常驻服务
  internal/app:
    label: 应用编排
    note: |
      多行
      备注
  "internal/app#5":
    label: 轮次编排
`

func repoWith(t *testing.T, content string) string {
	t.Helper()
	repo := t.TempDir()
	path := filepath.Join(repo, ".fathom", "architecture.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

func repoFile(t *testing.T, repo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".fathom", "architecture.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// 页面上改一处名字，git diff 里就该只有这一行：注释、键的顺序、引号写法、块写法的多行备注都原样保留。
func TestEditOnlyTouchesTheChangedLine(t *testing.T) {
	repo := repoWith(t, canonical)
	if err := SetGroupField(repo, "cmd/server", FieldLabel, "服务总入口"); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(canonical, `"服务入口"`, `"服务总入口"`, 1)
	if got := repoFile(t, repo); got != want {
		t.Errorf("除了被改的那一行，文件应该一字不变。\n得到：\n%s\n想要：\n%s", got, want)
	}
}

// 已经是四格缩进的文件保持四格，不被重新排成两格。
func TestEditKeepsTheFilesOwnIndent(t *testing.T) {
	// 每行原来的缩进乘二，得到一份规整的四格缩进文件
	var sb strings.Builder
	for _, line := range strings.Split(canonical, "\n") {
		n := 0
		for n < len(line) && line[n] == ' ' {
			n++
		}
		sb.WriteString(strings.Repeat(" ", n*2) + line[n:] + "\n")
	}
	four := strings.TrimSuffix(sb.String(), "\n")
	repo := repoWith(t, four)
	if err := SetGroupField(repo, "internal/app", FieldLabel, "用例编排"); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(four, "label: 应用编排", "label: 用例编排", 1)
	if got := repoFile(t, repo); got != want {
		t.Errorf("应该沿用四格缩进，只改一行。\n得到：\n%s", got)
	}
}

// 文件还不存在时新建：两格缩进，层的键带引号，模块按第一次写入的先后排。
func TestEditCreatesFile(t *testing.T) {
	repo := t.TempDir()
	if err := SetBandLabel(repo, "0", "进程入口"); err != nil {
		t.Fatal(err)
	}
	if err := SetGroupField(repo, "cmd/server", "", "服务入口"); err != nil {
		t.Fatal(err)
	}
	want := "bands:\n  \"0\": 进程入口\ngroups:\n  cmd/server:\n    label: 服务入口\n"
	if got := repoFile(t, repo); got != want {
		t.Errorf("新建的文件不对。\n得到：\n%s\n想要：\n%s", got, want)
	}
	f, err := Load(repo)
	if err != nil || f.Bands["0"] != "进程入口" || f.Groups["cmd/server"].Label != "服务入口" {
		t.Errorf("写完应该能原样读回: %+v %v", f, err)
	}
}

// 在页面上把名字清空，等于把这个字段删掉；一个模块的名字全清了，连这一项一起删，不留空壳和空字符串。
func TestClearRemovesFieldAndEmptyGroup(t *testing.T) {
	repo := repoWith(t, "groups:\n  a:\n    label: 甲\n    role: 旧角色\n  b:\n    label: 乙\n")
	if err := SetGroupField(repo, "a", FieldRole, ""); err != nil {
		t.Fatal(err)
	}
	if got := repoFile(t, repo); got != "groups:\n  a:\n    label: 甲\n  b:\n    label: 乙\n" {
		t.Fatalf("清掉 role 后应该只剩 label: %q", got)
	}
	if err := SetGroupField(repo, "a", FieldLabel, ""); err != nil {
		t.Fatal(err)
	}
	got := repoFile(t, repo)
	if got != "groups:\n  b:\n    label: 乙\n" {
		t.Fatalf("名字全清的模块应该整项删掉: %q", got)
	}
	if strings.Contains(got, `""`) {
		t.Errorf("不该往文件里写空字符串: %q", got)
	}
}

// 看起来像布尔、数字、日期的名字要带引号写，读回来还是原来的字符串。
func TestAmbiguousValuesGetQuoted(t *testing.T) {
	repo := t.TempDir()
	for i, v := range []string{"123", "no", "2026-01-01", "1.5", "null"} {
		if err := SetBandLabel(repo, strings.Repeat("1", i+1), v); err != nil {
			t.Fatal(err)
		}
	}
	got := repoFile(t, repo)
	for _, q := range []string{`"123"`, `"no"`, `"2026-01-01"`, `"1.5"`, `"null"`} {
		if !strings.Contains(got, ": "+q+"\n") {
			t.Errorf("%q 应该带引号写入:\n%s", q, got)
		}
	}
	f, err := Load(repo)
	if err != nil || f.Bands["1"] != "123" || f.Bands["11"] != "no" || f.Bands["111"] != "2026-01-01" {
		t.Errorf("读回来应该还是字符串: %+v %v", f.Bands, err)
	}
}

// 多行备注换成一行后，块写法的标记也要跟着去掉。
func TestBlockScalarBecomesPlainLine(t *testing.T) {
	repo := repoWith(t, canonical)
	if err := SetGroupField(repo, "internal/app", FieldNote, "一行备注"); err != nil {
		t.Fatal(err)
	}
	got := repoFile(t, repo)
	if strings.Contains(got, "note: |") || !strings.Contains(got, "note: 一行备注\n") {
		t.Errorf("多行备注换成一行后不该再是块写法:\n%s", got)
	}
}

// 个人备注不能因为改了一处名字就被写进团队共享的文件；反过来，个人对同一字段的覆盖要清掉，不然页面上看到的还是旧值。
func TestUserOverrideIsClearedAndNeverLeaksIntoRepoFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := repoWith(t, "groups:\n  cmd/server:\n    label: 团队原来的叫法\n")
	up, err := UserPath(repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(up), 0o755); err != nil {
		t.Fatal(err)
	}
	personal := "groups:\n  cmd/server:\n    label: 我自己的叫法\n  other/pkg:\n    note: 个人备注\n"
	if err := os.WriteFile(up, []byte(personal), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SetGroupField(repo, "cmd/server", FieldLabel, "团队的新叫法"); err != nil {
		t.Fatal(err)
	}
	if got := repoFile(t, repo); got != "groups:\n  cmd/server:\n    label: 团队的新叫法\n" {
		t.Errorf("仓库文件里不该出现个人备注: %q", got)
	}
	if strings.Contains(repoFile(t, repo), "个人") {
		t.Errorf("个人备注泄漏进了团队共享的文件")
	}
	userData, _ := os.ReadFile(up)
	if strings.Contains(string(userData), "cmd/server") {
		t.Errorf("个人对同一字段的覆盖应该被清掉: %q", userData)
	}
	if !strings.Contains(string(userData), "个人备注") {
		t.Errorf("个人对别的模块的备注不该受影响: %q", userData)
	}
	f, err := Load(repo)
	if err != nil || f.Groups["cmd/server"].Label != "团队的新叫法" || f.Groups["other/pkg"].Note != "个人备注" {
		t.Errorf("读回来的合并结果不对: %+v %v", f.Groups, err)
	}
}

// 解析不了的文件要报错并保持原样，不能被盖掉；最外层不是键值对的也一样。
func TestBrokenOrOddFilesAreLeftAlone(t *testing.T) {
	for name, content := range map[string]string{
		"语法错误":   "bands: [没有闭合\n",
		"最外层是列表": "- 甲\n- 乙\n",
	} {
		t.Run(name, func(t *testing.T) {
			repo := repoWith(t, content)
			if err := SetBandLabel(repo, "0", "入口"); err == nil {
				t.Fatalf("应该报错")
			}
			if got := repoFile(t, repo); got != content {
				t.Errorf("出错的文件不该被改动: %q", got)
			}
		})
	}
}

// 只有注释的文件解出来是空值，要能当成空文件接着写，不能写出一个 null。
func TestCommentOnlyFileStartsFresh(t *testing.T) {
	repo := repoWith(t, "# 还没有任何标注\n")
	if err := SetBandLabel(repo, "0", "入口"); err != nil {
		t.Fatal(err)
	}
	got := repoFile(t, repo)
	if strings.Contains(got, "null") || got != "bands:\n  \"0\": 入口\n" {
		t.Errorf("应该按空文件新建: %q", got)
	}
}

func TestDetectIndent(t *testing.T) {
	cases := map[string]int{
		"a:\n  b: 1\n":         2,
		"a:\n    b: 1\n":       4,
		"\n\na:\n      b: 1\n": 6,
		"a: 1\n":               2,
		"":                     2,
		"a:\n          b: 1\n": 2, // 缩进太深的当异常，回到两格
	}
	for in, want := range cases {
		if got := detectIndent([]byte(in)); got != want {
			t.Errorf("%q 的缩进得到 %d，想要 %d", in, got, want)
		}
	}
}
