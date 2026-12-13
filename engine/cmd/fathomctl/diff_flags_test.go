package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/git"
)

// diff 的参数翻译成对比的两端：两个开关都不带是全部未提交的改动；-staged 等于 -target index，
// -unstaged 等于 -base index。开关和 -base、-target 是同一件事的两种写法，一起给要报错，并说清该用哪个。
func TestDiffEnds(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		base, target string
		err          string // 非空时是报错里要有的一句话
	}{
		{"都不带", nil, "", "", ""},
		{"显式关掉的开关等于没带", []string{"-staged=false", "-unstaged=false"}, "", "", ""},
		{"只看已暂存", []string{"-staged"}, "", "index", ""},
		{"只看未暂存", []string{"-unstaged"}, "index", "", ""},
		{"两端照原样交给后端", []string{"-base", "main", "-target", "feat/x"}, "main", "feat/x", ""},
		{"target 写 index", []string{"-base", "main", "-target", "index"}, "main", "index", ""},
		{"base 写 index", []string{"-base", "index"}, "index", "", ""},
		{"两个开关一起给", []string{"-staged", "-unstaged"}, "", "", "-staged 和 -unstaged 不能一起用"},
		{"-staged 和 -base 一起给", []string{"-staged", "-base", "main"}, "", "", "-staged 不能和 -base、-target 一起用"},
		{"-staged 和 -target 一起给", []string{"-staged", "-target", "feat/x"}, "", "", "-staged 不能和 -base、-target 一起用"},
		{"-unstaged 和 -base 一起给", []string{"-unstaged", "-base", "main"}, "", "", "-unstaged 不能和 -base、-target 一起用"},
		{"-unstaged 和 -target 一起给", []string{"-unstaged", "-target", "feat/x"}, "", "", "-unstaged 不能和 -base、-target 一起用"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := newFlagSet(diffCommand)
			if ok, code := parseFlags(io.Discard, io.Discard, diffCommand, fs, c.args); !ok || code != 0 {
				t.Fatalf("这些参数应该解析得过: ok=%v code=%d", ok, code)
			}
			base, target, err := diffEnds(fs)
			if c.err == "" {
				if err != nil || base != c.base || target != c.target {
					t.Fatalf("得到 (%q, %q, %v)，想要 (%q, %q, 没有错误)", base, target, err, c.base, c.target)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("应该报「%s」，实际 (%q, %q, %v)", c.err, base, target, err)
			}
		})
	}
}

// 不是 git 仓库就没有暂存区：-staged、-unstaged 翻译出的两端带着 index，报出来的是后端那句能看懂的话，
// 而不是去解析一个叫 index 的版本。
func TestDiffIndexOutsideAGitRepo(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FATHOM_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))
	write(t, root, "go.mod", "module "+diffModule+"\n\ngo 1.21\n")
	write(t, root, "a/a.go", "package a\n\nfunc Common() {}\n")
	// 故意不 git init：这是一个普通的 Go 目录

	// 和真命令行走同一条路：参数翻译成两端，再交给 compareAt
	fs := newFlagSet(diffCommand)
	if ok, code := parseFlags(io.Discard, io.Discard, diffCommand, fs, []string{"-staged"}); !ok || code != 0 {
		t.Fatalf("-staged 应该解析得过: ok=%v code=%d", ok, code)
	}
	base, target, err := diffEnds(fs)
	if err != nil || target != git.IndexRef {
		t.Fatalf("-staged 应该翻译成目标 %q，实际 (%q, %q, %v)", git.IndexRef, base, target, err)
	}
	for _, ends := range [][2]string{{base, target}, {git.IndexRef, ""}} {
		if _, err := compareAt(root, ends[0], ends[1]); err == nil || !strings.Contains(err.Error(), "不是 git 仓库，没有暂存区") {
			t.Errorf("两端 %v 应该说明不是 git 仓库、没有暂存区，实际 %v", ends, err)
		}
	}
	if _, err := compareAt(root, "", ""); err == nil || !strings.Contains(err.Error(), "不是 git 仓库，没有基线可比") {
		t.Errorf("不带 index 时还是原来那句话，实际 %v", err)
	}
}
