package annotate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readAnno(t *testing.T, repo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".fathom", "architecture.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// 自定义分组的增、删、改名：只动自己那一块，手写的注释和格式原样保留，没东西可改时文件一个字节都不动。
func TestSplitEditsTouchOnlyTheirOwnBlock(t *testing.T) {
	before := "# 架构标注：团队共享，进版本库\n" +
		"bands:\n  \"0\": 进程入口\n" +
		"groups:\n" +
		"  # 这个分组的职责\n" +
		"  \"#会话状态\":\n    role: 管一次会话\n"
	repo := repoWith(t, before)

	// 加第一个包：新建分组，写在文件末尾
	if err := AddSplitPackage(repo, "会话状态", "internal/app/session"); err != nil {
		t.Fatal(err)
	}
	got := readAnno(t, repo)
	want := before + "splits:\n  会话状态:\n    - internal/app/session\n"
	if got != want {
		t.Fatalf("加包之后文件应该是：\n%s\n实际：\n%s", want, got)
	}

	// 同一个包再加一次：没有东西要改，文件不动
	if err := AddSplitPackage(repo, "会话状态", "internal/app/session"); err != nil {
		t.Fatal(err)
	}
	if readAnno(t, repo) != got {
		t.Fatalf("重复加同一个包不该改文件")
	}

	// 再加一个包
	if err := AddSplitPackage(repo, "会话状态", "internal/tool/skill_list"); err != nil {
		t.Fatal(err)
	}
	got = readAnno(t, repo)
	if !strings.HasSuffix(got, "    - internal/app/session\n    - internal/tool/skill_list\n") {
		t.Fatalf("第二个包应该接在第一个后面：\n%s", got)
	}

	// 改名：splits 里的键和 groups 里的职责、备注一起换，键上的注释还在
	if err := RenameSplit(repo, "会话状态", "会话"); err != nil {
		t.Fatal(err)
	}
	got = readAnno(t, repo)
	for _, s := range []string{"  # 这个分组的职责\n  \"#会话\":\n    role: 管一次会话\n", "  会话:\n"} {
		if !strings.Contains(got, s) {
			t.Errorf("改名后应该有 %q，实际：\n%s", s, got)
		}
	}
	if strings.Contains(got, "会话状态") {
		t.Errorf("改名后旧名字不该再出现：\n%s", got)
	}

	// 移走一个包，分组还在
	if err := RemoveSplitPackage(repo, "会话", "internal/tool/skill_list"); err != nil {
		t.Fatal(err)
	}
	got = readAnno(t, repo)
	if strings.Contains(got, "skill_list") || !strings.Contains(got, "internal/app/session") {
		t.Fatalf("移走一个包后另一个应该还在：\n%s", got)
	}

	// 移走最后一个包：分组和它的职责、备注一起删掉
	if err := RemoveSplitPackage(repo, "会话", "internal/app/session"); err != nil {
		t.Fatal(err)
	}
	got = readAnno(t, repo)
	if got != "# 架构标注：团队共享，进版本库\nbands:\n  \"0\": 进程入口\n" {
		t.Fatalf("移走最后一个包后只剩层名，实际：\n%s", got)
	}
}

// 删除分组：包列表和它在 groups 里的标注一起没了，别的模块的标注不动。
func TestDeleteSplit(t *testing.T) {
	repo := repoWith(t, canonical)
	if err := AddSplitPackage(repo, "核心", "internal/app"); err != nil {
		t.Fatal(err)
	}
	if err := AddSplitPackage(repo, "边角", "cmd/x"); err != nil {
		t.Fatal(err)
	}
	if err := SetGroupField(repo, SplitKey("核心"), FieldRole, "最核心的部分"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSplit(repo, "核心"); err != nil {
		t.Fatal(err)
	}
	got := readAnno(t, repo)
	if strings.Contains(got, "核心") || !strings.Contains(got, "边角") || !strings.Contains(got, "服务入口") {
		t.Fatalf("删掉「核心」后，「边角」和别的模块的标注应该还在：\n%s", got)
	}
	if err := DeleteSplit(repo, "核心"); err == nil {
		t.Fatalf("再删一次应该报错：它已经没有了")
	}
}

// 名字会进模块路径和 YAML 的键，不合法的名字直接拒绝，不动文件。
func TestSplitNameIsChecked(t *testing.T) {
	repo := repoWith(t, canonical)
	before := readAnno(t, repo)
	for _, bad := range []string{"", "a/b", "a#b", " 两头有空格"} {
		if err := AddSplitPackage(repo, bad, "internal/app"); err == nil {
			t.Errorf("名字 %q 应该被拒绝", bad)
		}
	}
	if readAnno(t, repo) != before {
		t.Fatalf("被拒绝的请求不该动文件")
	}
	if err := AddSplitPackage(repo, "甲", "internal/app"); err != nil {
		t.Fatal(err)
	}
	if err := AddSplitPackage(repo, "乙", "internal/app"); err != nil {
		t.Fatal(err)
	}
	if err := RenameSplit(repo, "甲", "乙"); err == nil {
		t.Fatalf("改成已经存在的名字应该报错")
	}
	// 名字读起来像数字或布尔值时，键要加引号，免得别的解析器读错类型
	if err := AddSplitPackage(repo, "2024", "internal/app"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readAnno(t, repo), "  \"2024\":\n") {
		t.Fatalf("像数字的名字应该写成带引号的键：\n%s", readAnno(t, repo))
	}
}

// 自定义分组只认仓库级文件里的：个人备注文件里写了不生效。
func TestSplitsLoadFromRepoFileOnly(t *testing.T) {
	repo := repoWith(t, canonical)
	if err := AddSplitPackage(repo, "核心", "internal/app"); err != nil {
		t.Fatal(err)
	}
	f, err := Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Splits["核心"]) != 1 || f.Splits["核心"][0] != "internal/app" {
		t.Fatalf("读回来的分组不对：%v", f.Splits)
	}
	if f.Groups["cmd/server"].Label != "服务入口" || f.Groups[SplitKey("核心")].Role != "" {
		t.Fatalf("别的标注不该受影响：%v", f.Groups)
	}
}
