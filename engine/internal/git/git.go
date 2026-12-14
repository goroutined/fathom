// Package git 读取仓库的版本状态，用来判断快照还有没有效。
//
// 除了 Fetch（更新远端跟踪分支）以外都是只读操作，不改工作区也不动索引。
package git

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Info 是仓库当前的版本状态。
type Info struct {
	// IsRepo 为 false 表示不是 git 仓库，此时所有快照都当无效。
	IsRepo bool
	// Head 是 HEAD 的 commit hash。
	Head string
	// Clean 表示工作区没有未提交改动（含未跟踪文件）。
	Clean bool
	// Fingerprint 是工作区内容指纹。Clean 时等于 Head，
	// 否则是 Head 加上所有变更文件的路径、大小、修改时间。
	Fingerprint string
	// SnapshotKey 是工作区快照的键，算法同 Fingerprint，但不把 fathom 自己的配置目录（.fathom/）算进去。
	// 标注文件每改一次名字都会变，它不影响源码的图；算进去的话，每改一处标注都要把整个仓库重新索引一遍。
	SnapshotKey string
	// SnapshotClean 表示从索引的角度看工作区和 HEAD 一样：没有改动，或者只有 .fathom/ 下的文件不同。
	SnapshotClean bool
}

// Inspect 读取 root 的版本状态。任何错误都不外抛，退化成「不是仓库」。
func Inspect(root string) Info {
	var info Info

	if _, err := exec.LookPath("git"); err != nil {
		return info
	}

	out, err := gitOut(root, "rev-parse", "HEAD")
	if err != nil {
		return info
	}
	info.IsRepo = true
	info.Head = strings.TrimSpace(string(out))

	status, err := gitOut(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		// 拿不到状态就当脏的，宁可多算一次也不要用错的快照
		info.Clean = false
		info.Fingerprint = info.Head + "-unknown"
		info.SnapshotKey = info.Fingerprint
		return info
	}

	if len(bytes.TrimRight(status, "\x00")) == 0 {
		info.Clean = true
		info.Fingerprint = info.Head
		info.SnapshotClean = true
		info.SnapshotKey = info.Head
		return info
	}

	info.Clean = false
	info.Fingerprint = fingerprint(root, info.Head, status)

	// 索引快照不看 .fathom/ 下的改动：那里的文件不参与建图，变了也不该让快照失效
	indexed := withoutDir(status, ".fathom/")
	if len(bytes.TrimRight(indexed, "\x00")) == 0 {
		info.SnapshotClean = true
		info.SnapshotKey = info.Head
		return info
	}
	info.SnapshotKey = fingerprint(root, info.Head, indexed)
	return info
}

// withoutDir 从 git status --porcelain=v1 -z 的输出里去掉某个目录下的条目，其余条目和顺序原样保留。
// 正常条目形如 "XY path"；改名的旧路径是一个裸的 "path"。两种都按路径判断。
func withoutDir(status []byte, dir string) []byte {
	var out [][]byte
	for _, tok := range bytes.Split(status, []byte("\x00")) {
		if len(tok) == 0 {
			continue
		}
		p := tok
		if len(tok) > 3 && tok[2] == ' ' {
			p = tok[3:]
		}
		if bytes.HasPrefix(p, []byte(dir)) {
			continue
		}
		out = append(out, tok)
	}
	if len(out) == 0 {
		return nil
	}
	return bytes.Join(out, []byte("\x00"))
}

// fingerprint 把变更文件的路径、大小、修改时间揉进一个哈希。
//
// 只用 git status 的输出当键是不够的：改了文件内容，status 那一行不变，
// 指纹却必须变。所以还要 stat 一遍。变更文件通常只有几个，成本可以忽略。
func fingerprint(root, head string, status []byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s;", head)

	for _, tok := range strings.Split(string(status), "\x00") {
		if tok == "" {
			continue
		}
		// 正常条目形如 "XY path"，rename 的旧路径是裸的 "path"
		p := tok
		if len(tok) > 3 && tok[2] == ' ' {
			p = tok[3:]
		}
		if st, err := os.Stat(filepath.Join(root, p)); err == nil {
			fmt.Fprintf(h, "%s|%d|%d;", p, st.Size(), st.ModTime().UnixNano())
		} else {
			fmt.Fprintf(h, "%s|missing;", p)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func gitOut(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s 失败: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}

// FileChange 是一次对比里改过的一个文件。
type FileChange struct {
	// Path 相对仓库根，斜杠分隔。
	Path string
	// Status 是 A 新增、M 修改、D 删除。改名不算一种状态，拆成删除加新增。
	Status string
	// Add 和 Del 是新增、删除的行数，二进制文件为 -1。
	Add int
	Del int
}

// Changes 列出 base 和 target 之间改过的文件，按路径排序。
// target 为空表示和当前工作区比。base、target 都可以写 git.IndexRef，表示暂存区（见 diffSides）。
//
// 工作区模式下未跟踪的新文件也算进来：git diff 不显示它们，
// 但对 review 来说，新文件恰恰是最需要看的。暂存区里没有没 add 的新文件，所以到暂存区为止的对比不带它们。
func Changes(root, base, target string) ([]FileChange, error) {
	s, ok := diffSides(root, base, target)
	if !ok {
		return nil, nil
	}

	statusOut, err := gitOut(root, s.diffArgs("--name-status")...)
	if err != nil {
		return nil, err
	}
	numOut, err := gitOut(root, s.diffArgs("--numstat")...)
	if err != nil {
		return nil, err
	}

	// numstat 一条记录是「新增行数<TAB>删除行数<TAB>路径」，记录之间用 NUL 分开
	lines := map[string][2]int{}
	for _, rec := range splitZ(numOut) {
		f := strings.Split(rec, "\t")
		if len(f) != 3 {
			continue
		}
		a, _ := strconv.Atoi(f[0])
		d, _ := strconv.Atoi(f[1])
		if f[0] == "-" {
			a, d = -1, -1
		}
		lines[f[2]] = [2]int{a, d}
	}

	byPath := map[string]FileChange{}
	tok := splitZ(statusOut)
	for i := 0; i+1 < len(tok); i += 2 {
		c := FileChange{Path: tok[i+1], Status: tok[i]}
		if n, ok := lines[c.Path]; ok {
			c.Add, c.Del = n[0], n[1]
		}
		byPath[c.Path] = c
	}

	if s.toWorktree {
		untracked, err := gitOut(root, "ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, err
		}
		for _, p := range splitZ(untracked) {
			c := FileChange{Path: p, Status: "A"}
			if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p))); err == nil {
				c.Add = bytes.Count(data, []byte{'\n'})
				if len(data) > 0 && data[len(data)-1] != '\n' {
					c.Add++
				}
			}
			byPath[p] = c
		}
	}

	out := make([]FileChange, 0, len(byPath))
	for _, c := range byPath {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Diff 返回 path 在 base 和 target 之间的 unified diff。target 为空表示和工作区比。
// base、target 都可以写 git.IndexRef，表示暂存区（见 diffSides）。
//
// 上下文给 5 行而不是默认的 3 行：从符号跳过来时，多两行更容易看到函数签名。
func Diff(root, base, target, path string) (string, error) {
	s, ok := diffSides(root, base, target)
	if !ok {
		return "", nil
	}
	// 引用的顺序是「从 base 到 target」，diffSides 已经排好
	args := append([]string{"diff", "--no-color", "--no-ext-diff", "--unified=5"}, s.flags...)
	args = append(args, s.refs...)
	out, err := gitDiffOut(root, append(args, "--", path)...)
	if err != nil {
		return "", err
	}
	if len(out) > 0 || target != "" {
		return string(out), nil
	}

	// 工作区模式下未跟踪的新文件 git diff 不显示，拿 /dev/null 当旧版本合成一份。
	// 已跟踪但没改动的不走这条路，ls-files 能查到就说明是没变化。
	if _, err := gitOut(root, "ls-files", "--error-unmatch", "--", path); err == nil {
		return "", nil
	}
	out, err = gitDiffOut(root, "diff", "--no-color", "--no-index", "--unified=5", "/dev/null", path)
	return string(out), err
}

// Show 返回文件在 ref 时的内容。ref 为空当作 HEAD；写成 git.IndexRef 是暂存区里的版本（git show :路径）。
// 用来读「删除的符号」所在的旧版本文件。
func Show(root, ref, path string) ([]byte, error) {
	if ref == "" {
		ref = "HEAD"
	}
	if IsStaging(root, ref) {
		return gitOut(root, "show", ":"+path)
	}
	return gitOut(root, "show", ref+":"+path)
}

// gitDiffOut 跑一条会产出 diff 的 git 命令。
// --no-index 模式下有差异时退出码是 1，这不是错误。
func gitDiffOut(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		return nil, fmt.Errorf("git %s 失败: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}

// splitZ 切开 -z 输出的 NUL 分隔列表，去掉空项。
func splitZ(b []byte) []string {
	var out []string
	for _, s := range strings.Split(string(b), "\x00") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// UnknownRefError 是「这个名字在仓库里指不到任何提交」：分支、tag、提交名写错了。
// 单独成一个类型，调用方要用 errors.As 认它，不用去猜 git 的原话。
type UnknownRefError struct{ Ref string }

func (e *UnknownRefError) Error() string {
	return "没有叫 " + e.Ref + " 的提交、分支或标签"
}

// Resolve 把 ref 解析成 commit hash。支持分支名、tag、HEAD~1 这类写法。
//
// 名字不存在时返回 *UnknownRefError，不带 git 的原话：
// 同一件事各个版本的 git 说法不一样（Not a valid object name、Needed a single revision），
// 调用方没法靠原话认出来。git 的原话只留给别的毛病，比如这个目录根本不是 git 仓库。
func Resolve(root, ref string) (string, error) {
	if ref == "" {
		ref = "HEAD"
	}
	out, err := gitOut(root, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		if refMissing(root, ref) {
			return "", &UnknownRefError{Ref: ref}
		}
		return "", fmt.Errorf("解析 ref %q 失败: %w", ref, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// refMissing 报告一个名字在仓库里是不是指不到一个提交。只看退出码，不看 git 说了什么：
// 带 --quiet 时名字不存在是一条提示都不打、直接退出 1；别的毛病（不是 git 仓库）退出码是 128。
func refMissing(root, ref string) bool {
	cmd := exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	var ee *exec.ExitError
	return errors.As(cmd.Run(), &ee) && ee.ExitCode() == 1
}

// Checkout 在临时 worktree 里检出 ref，返回目录和清理函数。
//
// 用 worktree 而不是 checkout，是为了完全不碰调用方的工作区——
// 预判 PR 的时候工作区往往有未提交的改动，不能动。
func Checkout(root, ref string) (dir string, cleanup func(), err error) {
	hash, err := Resolve(root, ref)
	if err != nil {
		return "", nil, err
	}
	dir, err = os.MkdirTemp("", "fathom-ref-")
	if err != nil {
		return "", nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	// MkdirTemp 会先建出目录，worktree add 要求目标不存在
	if err := os.Remove(dir); err != nil {
		return "", nil, fmt.Errorf("准备临时目录失败: %w", err)
	}

	if _, err := gitOut(root, "worktree", "add", "--detach", dir, hash); err != nil {
		return "", nil, err
	}

	cleanup = func() {
		_, _ = gitOut(root, "worktree", "remove", "--force", dir)
		_ = os.RemoveAll(dir)
	}
	return dir, cleanup, nil
}

// MergeBase 返回两个 ref 的最近公共祖先。
//
// 预判 PR 时基线应该是它而不是 base 分支的 tip：base 在分叉后自己也会往前走，
// 直接拿两个 tip 比，会把 base 后来的改动算成本分支「删掉的」。
// 求不出来时先把两头的名字各解析一遍：名字不存在就照 Resolve 的说法报，不带 git 的原话。
func MergeBase(root, a, b string) (string, error) {
	if a == "" {
		a = "HEAD"
	}
	if b == "" {
		b = "HEAD"
	}
	out, err := gitOut(root, "merge-base", a, b)
	if err != nil {
		for _, ref := range []string{a, b} {
			if _, err := Resolve(root, ref); err != nil {
				return "", err
			}
		}
		return "", fmt.Errorf("求 %s 和 %s 的分叉点失败: %w", a, b, err)
	}
	return strings.TrimSpace(string(out)), nil
}
