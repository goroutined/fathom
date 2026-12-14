package git

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// MergeBaseInfo 求两个版本最近的公共祖先，并带回这个提交的信息，给首页「两边不一致时选中分叉点」用。
//
// a、b 可以是分支名、tag、提交哈希、HEAD~1 这类写法，含义和 Resolve 一样；为空按 HEAD 算。
// 找得到时返回提交信息和 true。两个版本没有共同的祖先（比如一条分支是从零建起来的）时返回 false，不算错。
// 名字不存在时返回 *UnknownRefError，说法和 Resolve 一致。
func MergeBaseInfo(root, a, b string) (CommitInfo, bool, error) {
	// 先各自解析成哈希再求分叉点：名字写错在这里就能说清楚，也不用担心名字被 git 当成参数
	ha, err := Resolve(root, a)
	if err != nil {
		return CommitInfo{}, false, err
	}
	hb, err := Resolve(root, b)
	if err != nil {
		return CommitInfo{}, false, err
	}
	cmd := exec.Command("git", "-C", root, "merge-base", ha, hb)
	out, err := cmd.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		// 退出码 1、什么都没输出：没有共同的祖先
		return CommitInfo{}, false, nil
	}
	if err != nil {
		return CommitInfo{}, false, fmt.Errorf("求 %s 和 %s 的分叉点失败: %w", a, b, err)
	}
	hash := strings.TrimSpace(string(out))
	if hash == "" {
		return CommitInfo{}, false, nil
	}
	info, err := oneCommit(root, hash)
	if err != nil {
		return CommitInfo{}, false, err
	}
	return info, true, nil
}

// oneCommit 取一个提交的标题和时间，字段和 LogPage 一样。
func oneCommit(root, hash string) (CommitInfo, error) {
	out, err := gitOut(root, "log", "-1", "--format=%H%x00%h%x00%at%x00%an%x00%s", hash)
	if err != nil {
		return CommitInfo{}, err
	}
	f := strings.Split(strings.TrimRight(string(out), "\n"), "\x00")
	if len(f) < 5 {
		return CommitInfo{}, fmt.Errorf("读不到提交 %s 的信息", hash)
	}
	t, _ := strconv.ParseInt(f[2], 10, 64)
	return CommitInfo{Hash: f[0], Short: f[1], Time: t, Author: f[3], Subject: f[4]}, nil
}
