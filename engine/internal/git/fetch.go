package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// fetchTimeout 是一次 git fetch 最多等多久。远端不通或者要人输入时不能让请求一直挂着。
var fetchTimeout = 60 * time.Second

// NotFetchableError 表示这个仓库根本没法更新远端信息：不是 git 仓库，或者没有配置远端。
// 它和「开始了但没成功」不同，是仓库自己的问题，再试多少次都一样。
type NotFetchableError struct {
	Reason string
}

func (e *NotFetchableError) Error() string { return e.Reason }

// Fetch 在仓库里跑一次 git fetch，更新远端的信息。
//
// 它只下载远端已有的提交，并挪动远端跟踪分支（origin/main 这一种）；
// 不改工作区、不 merge、不动本地分支，也不删远端已经去掉的分支（不带 --prune）。
// 远端要登录而这台机器上没有凭据时直接失败，不等人在终端里输入。
//
// 返回这次收到更新的远端分支数（新出现的和指向变了的都算）。
// 数不出来时 ok 为 false，这时 fetch 本身是成功的。
func Fetch(root string) (fetched int, ok bool, err error) {
	out, err := gitOut(root, "remote")
	if err != nil {
		return 0, false, &NotFetchableError{Reason: "这个目录不是 git 仓库，没有远端信息可更新"}
	}
	if len(strings.Fields(string(out))) == 0 {
		return 0, false, &NotFetchableError{Reason: "这个仓库没有配置远端地址（git remote 是空的），没有东西可拉取"}
	}
	// 更新了几个分支，靠前后各数一次远端跟踪分支来比，不依赖 git 输出的文字
	before, beforeErr := RemoteRefs(root)

	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "fetch", "--quiet")
	// 没有凭据时 git 会到终端里要账号密码；关掉它，让它直接失败
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// 超时以后被结束的是 git 自己，替它连远端的子进程（git-remote-https、ssh）可能还活着、还攥着输出管道。
	// 给它们 2 秒自己退出，再不退就不等了，否则「超时」之后请求还是会一直挂着。
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		return 0, false, fmt.Errorf("更新远端信息等了 %s 还没完成，已放弃。多半是网络不通，或者远端很慢", fetchTimeout)
	}
	if err != nil {
		return 0, false, fmt.Errorf("%s：%s", fetchWhy(stderr.String()), firstLine(stderr.String()))
	}

	after, afterErr := RemoteRefs(root)
	if beforeErr != nil || afterErr != nil {
		return 0, false, nil
	}
	old := map[string]string{}
	for _, r := range before {
		old[r.Name] = r.Hash
	}
	for _, r := range after {
		if h, seen := old[r.Name]; !seen || h != r.Hash {
			fetched++
		}
	}
	return fetched, true, nil
}

// fetchWhy 根据 git 的输出说一句人话，判断错了也不要紧：git 的原话会跟在后面。
func fetchWhy(stderr string) string {
	for _, mark := range []string{"could not read Username", "Authentication failed", "terminal prompts disabled", "Permission denied"} {
		if strings.Contains(stderr, mark) {
			return "远端要登录，但这台机器上没有可用的凭据（或者凭据不对）"
		}
	}
	return "连不上远端，或者远端出了问题"
}

// firstLine 取输出的第一行：报错里用一行就够了。
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
