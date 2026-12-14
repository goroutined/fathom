package git

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// remoteAndClone 建一个裸仓库当远端，再克隆一份，返回裸仓库和克隆的目录。
// 测 fetch 要的正是「远端有、本地还没有」的提交。
func remoteAndClone(t *testing.T) (bare, clone string) {
	t.Helper()
	bare = filepath.Join(t.TempDir(), "remote.git")
	clone = filepath.Join(t.TempDir(), "clone")
	gitIn(t, filepath.Dir(bare), "init", "-q", "--bare", bare)
	run(t, filepath.Dir(clone), "clone", "-q", bare, clone)
	write(t, clone, "a.txt", "1\n")
	run(t, clone, "add", ".")
	run(t, clone, "commit", "-q", "-m", "init")
	run(t, clone, "push", "-q", "-u", "origin", "HEAD")
	return bare, clone
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// 远端多了一个分支、原来那个分支往前走了，再拉一次应该数出 2 个；远端没变时是 0。
// 拉完只多出远端跟踪分支，本地分支和工作区都不能动。
func TestFetchCountsUpdatedRefs(t *testing.T) {
	bare, repo := remoteAndClone(t)
	branch := CurrentBranch(repo)
	head, _ := Resolve(repo, "HEAD")

	// 另一个人往远端推：当前分支多一次提交，另外开一个分支
	other := filepath.Join(t.TempDir(), "other")
	run(t, filepath.Dir(other), "clone", "-q", bare, other)
	write(t, other, "a.txt", "2\n")
	run(t, other, "add", ".")
	run(t, other, "commit", "-q", "-m", "next")
	run(t, other, "push", "-q", "origin", "HEAD")
	run(t, other, "checkout", "-q", "-b", "topic")
	write(t, other, "b.txt", "b\n")
	run(t, other, "add", ".")
	run(t, other, "commit", "-q", "-m", "topic")
	run(t, other, "push", "-q", "origin", "topic")

	n, ok, err := Fetch(repo)
	if err != nil || !ok || n != 2 {
		t.Fatalf("第一次拉取得到 %d、可数=%v、错误=%v，想要 2、true、nil", n, ok, err)
	}
	refs, _ := RemoteRefs(repo)
	if len(refs) != 2 {
		t.Fatalf("拉完应该有两个远端分支，拿到 %+v", refs)
	}
	// 本地什么都没变：还在原来的提交上，工作区是干净的，分支只有一条
	if h, _ := Resolve(repo, "HEAD"); h != head {
		t.Errorf("拉取以后 HEAD 变了：%s → %s", head, h)
	}
	if b := CurrentBranch(repo); b != branch {
		t.Errorf("拉取以后当前分支变了：%s → %s", branch, b)
	}
	if bs, _ := Branches(repo); len(bs) != 1 {
		t.Errorf("拉取不该在本地多出分支，拿到 %+v", bs)
	}
	if i := Inspect(repo); !i.Clean {
		t.Errorf("拉取不该改工作区")
	}

	// 远端没变时再拉一次：成功，0 个
	if n, ok, err := Fetch(repo); err != nil || !ok || n != 0 {
		t.Errorf("没有更新时拉取得到 %d、可数=%v、错误=%v，想要 0、true、nil", n, ok, err)
	}
}

// 远端删掉一个分支，拉取后本地还留着它：不带 --prune，不做删除。
func TestFetchDoesNotPrune(t *testing.T) {
	bare, repo := remoteAndClone(t)
	other := filepath.Join(t.TempDir(), "other")
	run(t, filepath.Dir(other), "clone", "-q", bare, other)
	run(t, other, "checkout", "-q", "-b", "topic")
	write(t, other, "b.txt", "b\n")
	run(t, other, "add", ".")
	run(t, other, "commit", "-q", "-m", "topic")
	run(t, other, "push", "-q", "origin", "topic")
	if _, _, err := Fetch(repo); err != nil {
		t.Fatal(err)
	}
	gitIn(t, bare, "branch", "-q", "-D", "topic")
	if _, _, err := Fetch(repo); err != nil {
		t.Fatal(err)
	}
	for _, r := range refsNamed(t, repo) {
		if r == "origin/topic" {
			return
		}
	}
	t.Errorf("不带 --prune 的拉取不该删掉 origin/topic，现在只剩 %+v", refsNamed(t, repo))
}

func refsNamed(t *testing.T, repo string) []string {
	t.Helper()
	refs, err := RemoteRefs(repo)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range refs {
		names = append(names, r.Name)
	}
	return names
}

// 不是 git 仓库、没配远端：说清楚是这个仓库没法拉，而不是报 git 的原话。
func TestFetchNotFetchable(t *testing.T) {
	cases := []struct {
		name string
		repo func(t *testing.T) string
		want string
	}{
		{"不是 git 仓库", func(t *testing.T) string { return t.TempDir() }, "不是 git 仓库"},
		{"没有配置远端", newRepo, "没有配置远端地址"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Fetch(c.repo(t))
			var nf *NotFetchableError
			if !errors.As(err, &nf) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("得到 %v，想要一条说明「%s」的 NotFetchableError", err, c.want)
			}
		})
	}
}

// 远端要登录而没有凭据、连不上：各说一句人话，后面带上 git 的原话。
func TestFetchFailures(t *testing.T) {
	// 远端一律回「要先登录」，这台机器上又没有存凭据
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer auth.Close()
	// 一个确定没人监听的端口
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	l.Close()

	cases := []struct {
		name string
		url  string
		want string
	}{
		{"没有凭据", auth.URL + "/x.git", "凭据"},
		{"连不上", "http://" + closed + "/x.git", "连不上远端"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := newRepo(t)
			// 本机如果配了代理，访问 127.0.0.1 也会绕出去，测试里不用代理
			run(t, repo, "config", "http.proxy", "")
			run(t, repo, "remote", "add", "origin", c.url)
			_, _, err := Fetch(repo)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("得到 %v，想要一句说明「%s」的报错", err, c.want)
			}
			var nf *NotFetchableError
			if errors.As(err, &nf) {
				t.Errorf("开始了但失败的拉取不该算成「仓库没法拉」: %v", err)
			}
		})
	}
}

// 远端一直不回话：到时间就放弃，不一直等下去。
func TestFetchTimesOut(t *testing.T) {
	old := fetchTimeout
	fetchTimeout = 300 * time.Millisecond
	defer func() { fetchTimeout = old }()

	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		<-block
	}))
	// 先放行卡住的请求，再关服务：反过来的话 Close 会一直等那个请求结束
	defer slow.Close()
	defer close(block)

	repo := newRepo(t)
	run(t, repo, "config", "http.proxy", "")
	run(t, repo, "remote", "add", "origin", slow.URL+"/x.git")
	start := time.Now()
	_, _, err := Fetch(repo)
	if err == nil || !strings.Contains(err.Error(), "还没完成，已放弃") {
		t.Fatalf("得到 %v，想要一句说明「等太久已放弃」的报错", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("超时以后没有及时返回，用了 %s", time.Since(start))
	}
}
