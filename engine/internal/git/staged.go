package git

// 暂存区：git add 过、还没提交的内容。对比的两端都可以写 index 来选它。
//
// 暂存区不是一个提交，git 里没有名字可以直接引用它，所以这里的事都绕着走：
// 看内容用 git show :<路径>，看改动用 git diff --cached，建图用 checkout-index 导出到别处再索引。
// 全程不往用户的仓库里写任何东西。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// IndexRef 是对比两端的一个保留值，表示暂存区：HEAD 加上已经 git add 的改动，不含没 add 的新文件。
// 仓库里真有一个叫 index 的分支或 tag 时，它指的是那个引用（见 IsStaging）。
const IndexRef = "index"

// IsStaging 判断对比的一端是不是暂存区。
// 只有恰好写成 index、并且仓库里没有同名的分支或 tag 时才算；有同名引用的那种情况极少，按普通引用算。
// 写法不是 index 时直接返回，不跑 git：平常的对比一次都不用为它多花时间。
func IsStaging(root, side string) bool {
	if side != IndexRef {
		return false
	}
	out, err := gitOut(root, "for-each-ref", "--format=%(refname)", "refs/heads/"+IndexRef, "refs/tags/"+IndexRef)
	return err == nil && strings.TrimSpace(string(out)) == ""
}

// StagedEmpty 报告暂存区是不是和最近一次提交一样，也就是没有 git add 过的改动。
// 这时暂存区的图就是 HEAD 的图，不用导出再索引一遍。
// 只读暂存区和 HEAD 的树，不碰工作区，也不刷新 .git/index。
func StagedEmpty(root string) (bool, error) {
	cmd := exec.Command("git", "-C", root, "diff", "--cached", "--quiet")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("看暂存区有没有改动失败: %w: %s", err, stderr.String())
}

// StagedKey 是暂存区的内容指纹：HEAD 加上 .git/index 文件的内容。
// git add 一定会改 .git/index，指纹跟着变；暂存区没动，指纹就不变，快照可以接着用。
// 光有 .git/index 不够：提交以后它往往一个字节都没变，变的只是 HEAD。
func StagedKey(root, head string) (string, error) {
	p, err := gitOut(root, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	file := strings.TrimSpace(string(p))
	if !filepath.IsAbs(file) {
		// 仓库是关联的工作区时 .git/index 在别处，路径由 git 报；相对路径是相对仓库根的
		file = filepath.Join(root, filepath.FromSlash(file))
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("读暂存区失败: %w", err)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s;", head)
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ExportIndex 把暂存区的内容导出到一个临时目录，返回目录和清理函数。
// 暂存区是 HEAD 加上已经 git add 的改动，没有没 add 的新文件。
// 用 checkout-index 导出到别处，用户的仓库一个字节都不动。
func ExportIndex(root string) (dir string, cleanup func(), err error) {
	// 有没解决的冲突时 checkout-index 不报错、却什么也不导出，所以先自己查
	unmerged, err := gitOut(root, "ls-files", "-u", "-z")
	if err != nil {
		return "", nil, err
	}
	if len(unmerged) > 0 {
		return "", nil, errors.New("暂存区有未解决的冲突，没法对比")
	}
	dir, err = os.MkdirTemp("", "fathom-index-")
	if err != nil {
		return "", nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	// --prefix 要求以斜杠结尾
	if _, err := gitOut(root, "checkout-index", "-a", "--prefix="+filepath.ToSlash(dir)+"/"); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, fmt.Errorf("导出暂存区失败: %w", err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// sides 是对比两端翻译成 git diff 参数以后的样子。
type sides struct {
	flags []string // --cached 这样的开关，插在 diff 后面
	refs  []string // 给 git diff 的引用，可以是 0 个、1 个或 2 个
	// toWorktree 表示终点是工作区。这时未跟踪的新文件也算改动，要另外补上
	toWorktree bool
}

// diffSides 把对比的两端翻译成 git diff 的写法，Changes 和 Diff 共用。
//
// 暂存区在 git diff 里是两种写法：到暂存区用 --cached，从暂存区出发不带引用。
// 两端都是暂存区时没有东西可比，ok 为 false。
//
// base 不写就是最近一次提交，target 不写就是工作区；git diff <提交> 比的本来就是工作区。
func diffSides(root, base, target string) (s sides, ok bool) {
	if base == "" {
		base = "HEAD"
	}
	fromStaged, toStaged := IsStaging(root, base), IsStaging(root, target)
	if fromStaged && toStaged {
		return sides{}, false
	}
	switch {
	case toStaged:
		// 从 base 到暂存区
		return sides{flags: []string{"--cached"}, refs: []string{base}}, true
	case fromStaged && target == "":
		// 从暂存区到工作区：不带引用
		return sides{toWorktree: true}, true
	case fromStaged:
		// 从暂存区到另一个版本：git diff --cached <版本> 比的是「从版本到暂存区」，反过来才是要的方向
		return sides{flags: []string{"--cached", "-R"}, refs: []string{target}}, true
	}
	refs := []string{base}
	if target != "" {
		refs = append(refs, target)
	}
	return sides{refs: refs, toWorktree: target == ""}, true
}

// diffArgs 拼出一条 git diff：flags 在前，format 是 --name-status 或 --numstat，后面是两端的引用。
func (s sides) diffArgs(format string) []string {
	args := append([]string{"diff"}, s.flags...)
	args = append(args, format, "--no-renames", "-z")
	args = append(args, s.refs...)
	return append(args, "--")
}
