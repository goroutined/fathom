package git

import (
	"fmt"
	"strconv"
	"strings"
)

// Ref 是一个带指向的引用：分支或 tag。
type Ref struct {
	Name string `json:"name"` // 短名，比如 main、origin/main、v1.0.0
	Hash string `json:"hash"` // 指向的 commit
}

// LocalRefs 列出本地分支。
func LocalRefs(root string) ([]Ref, error) {
	return refs(root, "refs/heads", "%(objectname)%00%(refname:short)")
}

// RemoteRefs 列出远端分支，去掉 origin/HEAD 这种指针。
func RemoteRefs(root string) ([]Ref, error) {
	// 用完整的引用名再自己截短：%(refname:short) 会把 refs/remotes/origin/HEAD 缩成「origin」，
	// 看着像一个分支，按「以 /HEAD 结尾」也筛不掉
	all, err := refs(root, "refs/remotes", "%(objectname)%00%(refname)")
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, r := range all {
		if strings.HasSuffix(r.Name, "/HEAD") {
			continue
		}
		r.Name = strings.TrimPrefix(r.Name, "refs/remotes/")
		out = append(out, r)
	}
	return out, nil
}

// Tags 列出 tag，一律指向它们最终标到的那个 commit。
// 附注 tag（打过说明的）本身是一个对象，要用 %(*objectname) 剥到 commit；轻量 tag 直接就是 commit。
func Tags(root string) ([]Ref, error) {
	out, err := gitOut(root, "for-each-ref", "--format=%(*objectname)%00%(objectname)%00%(refname:short)", "refs/tags")
	if err != nil {
		return nil, err
	}
	var refs []Ref
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, l := range lines {
		f := strings.Split(l, "\x00")
		if len(f) < 3 {
			continue
		}
		h := f[0]
		if h == "" {
			h = f[1]
		}
		refs = append(refs, Ref{Name: f[2], Hash: h})
	}
	return refs, nil
}

func refs(root, prefix, format string) ([]Ref, error) {
	out, err := gitOut(root, "for-each-ref", "--format="+format, prefix)
	if err != nil {
		return nil, err
	}
	var rs []Ref
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(l, "\x00")
		if len(f) < 2 || f[0] == "" {
			continue
		}
		rs = append(rs, Ref{Name: f[1], Hash: f[0]})
	}
	return rs, nil
}

// CommitInfo 是提交列表里的一条，字段比 Log 的多，给首页的对比选择用。
type CommitInfo struct {
	Hash    string
	Short   string
	Subject string
	Author  string
	Time    int64 // 提交时间，unix 秒
}

// LogPage 按 ref 列提交，跳过前 skip 条，最多 n 条。ref 为空就是 HEAD。
func LogPage(root, ref string, skip, n int) ([]CommitInfo, error) {
	if ref == "" {
		ref = "HEAD"
	}
	out, err := gitOut(root, "log", ref, fmt.Sprintf("--skip=%d", skip), fmt.Sprintf("-n%d", n),
		"--format=%H%x00%h%x00%at%x00%an%x00%s")
	if err != nil {
		return nil, err
	}
	var cs []CommitInfo
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(l, "\x00")
		if len(f) < 5 {
			continue
		}
		t, _ := strconv.ParseInt(f[2], 10, 64)
		cs = append(cs, CommitInfo{Hash: f[0], Short: f[1], Time: t, Author: f[3], Subject: f[4]})
	}
	return cs, nil
}

// ChangedFiles 数工作区里有多少文件还没提交（含已暂存和未跟踪）。
func ChangedFiles(root string) int {
	out, err := gitOut(root, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return 0
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return 0
	}
	return len(strings.Split(text, "\n"))
}

// CurrentBranch 返回当前检出的分支名；游离 HEAD 返回空。
func CurrentBranch(root string) string {
	bs, err := Branches(root)
	if err != nil {
		return ""
	}
	for _, b := range bs {
		if b.Current {
			return b.Name
		}
	}
	return ""
}

// Branch 是一个本地分支。
type Branch struct {
	Name    string // 短名，比如 main
	Current bool   // 是不是当前检出的那个
}

// Branches 列出本地分支，按最近提交时间倒序。页面上选基线用。
func Branches(root string) ([]Branch, error) {
	out, err := gitOut(root, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)%00%(HEAD)", "refs/heads")
	if err != nil {
		return nil, err
	}
	// for-each-ref 每条记录后带一个换行，所以先按行切，再按 NUL 切字段
	var bs []Branch
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\x00")
		if len(f) < 2 || f[0] == "" {
			continue
		}
		bs = append(bs, Branch{Name: f[0], Current: strings.TrimSpace(f[1]) == "*"})
	}
	return bs, nil
}

// Commit 是历史里的一个提交，只带页面上要显示的字段。
type Commit struct {
	Ref     string // HEAD~1 这种相对写法，可以直接当 ref 用
	Hash    string
	Subject string
}

// Log 返回 HEAD 之前最近的 n 个提交，第 i 个是 HEAD~(i+1)。
// HEAD 本身不算：它是默认基线，不需要出现在「更早的提交」列表里。
func Log(root string, n int) ([]Commit, error) {
	out, err := gitOut(root, "log", "-n", strconv.Itoa(n+1), "--format=%h%x00%s")
	if err != nil {
		return nil, err
	}
	var cs []Commit
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i, l := range lines {
		if i == 0 || l == "" {
			continue
		}
		h, s, _ := strings.Cut(l, "\x00")
		cs = append(cs, Commit{Ref: "HEAD~" + strconv.Itoa(i), Hash: h, Subject: s})
	}
	return cs, nil
}
