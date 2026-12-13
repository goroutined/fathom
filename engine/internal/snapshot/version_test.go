package snapshot

import (
	"errors"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/git"
)

// gitRawWords 是各个版本的 git 对「名字不存在」说过的原话。报错里出现哪一句都说明还在靠原话认。
var gitRawWords = []string{"fatal", "Needed a single revision", "Not a valid object name"}

// assertUnknownRef 检查一个错误说的就是「没有叫 ref 的提交、分支或标签」，而且不带 git 的原话。
func assertUnknownRef(t *testing.T, err error, ref, what string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s：应该报错", what)
		return
	}
	var unknown *git.UnknownRefError
	if !errors.As(err, &unknown) || unknown.Ref != ref {
		t.Errorf("%s：应该报没有叫 %s 的提交、分支或标签，拿到 %v", what, ref, err)
	}
	for _, raw := range gitRawWords {
		if strings.Contains(err.Error(), raw) {
			t.Errorf("%s：不该带 git 的原话 %q，拿到 %q", what, raw, err)
		}
	}
}

// 版本名写错时，对比结果里写的是一句人话，哪一头写错都一样。
// 靠 git 的原话来认是不行的：同一个「名字不存在」，有的版本说 Not a valid object name，有的说 Needed a single revision。
func TestCompareUnknownVersionName(t *testing.T) {
	repo := newRepo(t)
	ld := New(&dirPlugin{calls: new(int32)})
	gitDo(t, repo, "branch", "feat")
	putFile(t, repo, "staged.txt", "staged\n")
	gitDo(t, repo, "add", "staged.txt")
	const why = "找不到这个版本，没有叫 nosuchbranch 的提交、分支或标签"

	c, err := ld.Compare(repo, "", "nosuchbranch")
	if err != nil {
		t.Fatal(err)
	}
	if c.CompareError != "目标建不起来："+why || c.TargetRef != "" {
		t.Errorf("目标写错：应该写「%s」并且不建目标，拿到 %q，目标 %q", "目标建不起来："+why, c.CompareError, c.TargetRef)
	}
	assertUnknownRef(t, c.TargetErr, "nosuchbranch", "目标写错")

	c, err = ld.Compare(repo, "nosuchbranch", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.BaselineError != "基线建不起来："+why || c.BaseRef != "" || c.Diff != nil {
		t.Errorf("基线写错：应该写「%s」并且不建基线，拿到 %q，基线 %q", "基线建不起来："+why, c.BaselineError, c.BaseRef)
	}
	assertUnknownRef(t, c.BaselineErr, "nosuchbranch", "基线写错")

	// 写对的名字和暂存区照常：最近一次提交、分支、提交、暂存区的三种模式
	for _, sides := range [][2]string{
		{"", ""}, {"", "HEAD"}, {"", "feat"}, {"feat", ""}, {"HEAD~0", "HEAD"}, {"", "HEAD~0"},
		{"", git.IndexRef}, {git.IndexRef, ""}, {git.IndexRef, git.IndexRef},
	} {
		c, err := ld.Compare(repo, sides[0], sides[1])
		if err != nil || c.CompareError != "" || c.BaselineError != "" {
			t.Errorf("%q → %q：两端都写对了，不该报错：%v，%q，%q", sides[0], sides[1], err, c.CompareError, c.BaselineError)
		}
	}
}

// Fork、AtRef、At 直接把错误交给调用方（fathomctl view 就是这么用的），报的也是同一句。
func TestUnknownVersionNameFromForkAndAt(t *testing.T) {
	repo := newRepo(t)
	ld := New(&dirPlugin{calls: new(int32)})

	_, _, err := Fork(repo, "nosuchbranch", "")
	assertUnknownRef(t, err, "nosuchbranch", "Fork 的基线")
	_, _, err = Fork(repo, "", "nosuchbranch")
	assertUnknownRef(t, err, "nosuchbranch", "Fork 的目标")

	_, _, err = ld.AtRef(repo, "nosuchbranch")
	assertUnknownRef(t, err, "nosuchbranch", "AtRef")
	_, err = ld.At(repo, "nosuchbranch")
	assertUnknownRef(t, err, "nosuchbranch", "At")
}
