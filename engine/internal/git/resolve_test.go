package git

import (
	"errors"
	"strings"
	"testing"
)

// unknownRef 从错误里认出「名字不存在」，认不出返回 nil。
func unknownRef(err error) *UnknownRefError {
	var u *UnknownRefError
	errors.As(err, &u)
	return u
}

// 名字写错了要报一句人话，不带 git 的原话：同一件事各个版本的 git 说法不一样
// （Not a valid object name、Needed a single revision），靠原话认迟早会漏。
func TestResolveUnknownName(t *testing.T) {
	root := newRepo(t)
	for _, ref := range []string{"nosuchbranch", "HEAD~99", "not-a-tag", "index"} {
		_, err := Resolve(root, ref)
		u := unknownRef(err)
		if u == nil {
			t.Errorf("%s：应该报 UnknownRefError，拿到 %v", ref, err)
			continue
		}
		if u.Ref != ref || err.Error() != "没有叫 "+ref+" 的提交、分支或标签" {
			t.Errorf("%s：报错应该是「没有叫 %s 的提交、分支或标签」，拿到 %q（Ref %q）", ref, ref, err, u.Ref)
		}
		for _, raw := range []string{"fatal", "Needed a single revision", "Not a valid object name"} {
			if strings.Contains(err.Error(), raw) {
				t.Errorf("%s：不该带 git 的原话 %q，拿到 %q", ref, raw, err)
			}
		}
	}
}

// index 在这里是暂存区的保留值，不是一个提交：仓库里没有叫 index 的分支或 tag 时它指不到任何提交。
func TestResolveStagingIsNotARef(t *testing.T) {
	root := newRepo(t)
	if u := unknownRef(func() error { _, err := Resolve(root, IndexRef); return err }()); u == nil {
		t.Fatalf("没有叫 index 的分支或 tag 时，index 指不到提交，Resolve 应该报 UnknownRefError")
	}
	run(t, root, "branch", IndexRef)
	head, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(root, IndexRef)
	if err != nil || got != head {
		t.Fatalf("有叫 index 的分支时应该解析到它：拿到 %q（应为 %q），err=%v", got, head, err)
	}
}

// 写对的名字照旧解析得到：不写是 HEAD，分支、tag、提交哈希、HEAD~n 都行。
func TestResolveKnownNames(t *testing.T) {
	root := newRepo(t)
	head, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.txt", "second\n")
	run(t, root, "commit", "-q", "-am", "second")
	run(t, root, "branch", "feat")
	run(t, root, "tag", "v1.0")
	second, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	for ref, want := range map[string]string{
		"":       second,
		"HEAD":   second,
		"feat":   second,
		"v1.0":   second,
		"HEAD~1": head,
		second:   second,
	} {
		got, err := Resolve(root, ref)
		if err != nil || got != want {
			t.Errorf("%q：应该解析到 %.8s，拿到 %.8s，err=%v", ref, want, got, err)
		}
	}
}

// 不是 git 仓库时保留真实的原因，不能说成「没有叫 xxx 的提交」。
func TestResolveOutsideGitKeepsRealCause(t *testing.T) {
	_, err := Resolve(t.TempDir(), "nosuchbranch")
	if err == nil {
		t.Fatal("不是 git 仓库应该报错")
	}
	if u := unknownRef(err); u != nil {
		t.Errorf("不是 git 仓库时不该说成名字不存在: %v", u)
	}
	if !strings.Contains(err.Error(), "解析 ref") {
		t.Errorf("别的毛病照旧报「解析 ref 失败」，拿到 %q", err)
	}
}

// 分叉点求不出来时也先分清是不是名字写错了：是就报名字，不是才带 git 的原话。
func TestMergeBaseUnknownName(t *testing.T) {
	root := newRepo(t)
	head, err := Resolve(root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := MergeBase(root, "", ""); err != nil || got != head {
		t.Fatalf("两头都不写就是 HEAD 和 HEAD 的分叉点：拿到 %q，err=%v", got, err)
	}
	write(t, root, "a.txt", "second\n")
	run(t, root, "commit", "-q", "-am", "second")
	if got, err := MergeBase(root, "HEAD~1", ""); err != nil || got != head {
		t.Fatalf("HEAD~1 和 HEAD 的分叉点应该是头上那个提交：拿到 %q，err=%v", got, err)
	}

	_, err = MergeBase(root, "nosuchbase", "")
	if u := unknownRef(err); u == nil || u.Ref != "nosuchbase" {
		t.Errorf("基线的名字写错：应该报没有叫 nosuchbase 的提交…，拿到 %v", err)
	}
	_, err = MergeBase(root, "", "nosuchtarget")
	if u := unknownRef(err); u == nil || u.Ref != "nosuchtarget" {
		t.Errorf("目标的名字写错：应该报没有叫 nosuchtarget 的提交…，拿到 %v", err)
	}
	if strings.Contains(err.Error(), "Needed a single revision") || strings.Contains(err.Error(), "Not a valid object name") {
		t.Errorf("不该带 git 的原话，拿到 %q", err)
	}
}
