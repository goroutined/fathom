package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/index"
	"github.com/goroutined/fathom/engine/internal/store"
)

// post 发一个 POST 请求，返回响应。
func post(s *Server, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, nil))
	return rec
}

// withRemoteRepo 建一个带远端的仓库，再用固定图的插件起一个服务。
// 仓库里只有 git 信息是真的，图由插件给，这样不用等真插件索引。
func withRemoteRepo(t *testing.T) (s *Server, bare, repo string) {
	t.Helper()
	root := t.TempDir()
	bare = filepath.Join(root, "remote.git")
	repo = filepath.Join(root, "clone")
	gitDo(t, root, "init", "-q", "--bare", bare)
	gitDo(t, root, "clone", "-q", bare, repo)
	putFile(t, repo, "a.txt", "1\n")
	gitDo(t, repo, "add", ".")
	gitDo(t, repo, "commit", "-q", "-m", "init")
	gitDo(t, repo, "push", "-q", "-u", "origin", "HEAD")
	t.Setenv("FATHOM_CACHE_DIR", filepath.Join(root, "cache"))
	pick := func(string) (index.Source, error) { return dirPlugin{}, nil }
	return New(pick), bare, repo
}

// remoteNames 取 /api/repo 给出的远端分支名。
func remoteNames(t *testing.T, s *Server, repo string) []string {
	t.Helper()
	var info struct {
		Remote []struct{ Name string } `json:"remote"`
	}
	if err := json.Unmarshal(get(t, s, "/api/repo"+repoQuery(repo)).Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range info.Remote {
		names = append(names, r.Name)
	}
	return names
}

func repoQuery(repo string) string {
	return "?repo=" + strings.ReplaceAll(repo, " ", "%20")
}

// 拉取前后 /api/repo 的远端分支列表应该变：远端新开的分支拉完才出现。
func TestFetchThroughServer(t *testing.T) {
	s, bare, repo := withRemoteRepo(t)
	if names := remoteNames(t, s, repo); len(names) != 1 {
		t.Fatalf("拉取前应该只有一个远端分支，拿到 %v", names)
	}

	// 远端多了一个分支
	other := filepath.Join(t.TempDir(), "other")
	gitDo(t, filepath.Dir(other), "clone", "-q", bare, other)
	gitDo(t, other, "checkout", "-q", "-b", "topic")
	putFile(t, other, "b.txt", "b\n")
	gitDo(t, other, "add", ".")
	gitDo(t, other, "commit", "-q", "-m", "topic")
	gitDo(t, other, "push", "-q", "origin", "topic")

	rec := post(s, "/api/fetch"+repoQuery(repo))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/fetch 状态 %d：%s", rec.Code, rec.Body.String())
	}
	var res struct {
		Ok      bool `json:"ok"`
		Fetched *int `json:"fetched"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("/api/fetch 返回的不是 JSON：%v（%s）", err, rec.Body.String())
	}
	if !res.Ok || res.Fetched == nil || *res.Fetched != 1 {
		t.Errorf("/api/fetch 返回 %s，想要 ok 和 fetched=1", strings.TrimSpace(rec.Body.String()))
	}
	if names := remoteNames(t, s, repo); len(names) != 2 {
		t.Errorf("拉取后应该有两个远端分支，拿到 %v", names)
	}

	// 远端没变时再拉一次：成功，fetched 是 0（不是 null）
	rec = post(s, "/api/fetch"+repoQuery(repo))
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Fetched == nil || *res.Fetched != 0 {
		t.Errorf("远端没变时 /api/fetch 返回 %s，想要 fetched=0", strings.TrimSpace(rec.Body.String()))
	}
}

// 拉取失败时分清楚原因：不是 git 仓库、没配远端回 400；连不上回 500。每句都带原因。
func TestFetchErrorsThroughServer(t *testing.T) {
	s, _, repo := withRemoteRepo(t)
	plain := t.TempDir()
	cases := []struct {
		name   string
		target string
		code   int
		want   string
	}{
		{"不是 git 仓库", "/api/fetch?repo=" + plain, http.StatusBadRequest, "不是 git 仓库"},
		{"没配远端", "/api/fetch?repo=" + newRepoNoRemote(t), http.StatusBadRequest, "没有配置远端地址"},
		{"目录不存在", "/api/fetch?repo=/nonexistent-dir/x", http.StatusBadRequest, "仓库目录不存在"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := post(s, c.target)
			if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("应该回 %d 并说明「%s」，实际 %d：%s", c.code, c.want, rec.Code, rec.Body.String())
			}
		})
	}

	// 远端地址指向一个没人监听的端口
	gitDo(t, repo, "config", "http.proxy", "")
	gitDo(t, repo, "remote", "set-url", "origin", "http://127.0.0.1:1/x.git")
	rec := post(s, "/api/fetch"+repoQuery(repo))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "连不上远端") {
		t.Errorf("连不上远端时应该回 500 并说明原因，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

// 两个接口只收 POST，而且必须说清楚是哪个仓库。
func TestFetchAndForgetOnlyPostWithRepo(t *testing.T) {
	s, _, repo := withRemoteRepo(t)
	for _, path := range []string{"/api/fetch", "/api/recent/forget"} {
		if rec := post(s, path); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "缺少 repo 参数") {
			t.Errorf("POST %s 应该回 400 并说明缺 repo，实际 %d：%s", path, rec.Code, rec.Body.String())
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+repoQuery(repo), nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s 应该回 405，实际 %d", path, rec.Code)
		}
	}
}

// newRepoNoRemote 建一个没有远端的 git 仓库。
func newRepoNoRemote(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitDo(t, repo, "init", "-q")
	putFile(t, repo, "a.txt", "1\n")
	gitDo(t, repo, "add", ".")
	gitDo(t, repo, "commit", "-q", "-m", "init")
	return repo
}

// 打开过的仓库出现在最近打开里；去掉以后首页上没有了，缓存里的快照还在，下次打开不用重新索引。
func TestForgetRemovesFromRecent(t *testing.T) {
	s, _, repo := withRemoteRepo(t)
	// 打开一次：页面会把它记进最近打开
	get(t, s, "/?"+repoQuery(repo)[1:])
	if !recentHas(t, repo) {
		t.Fatal("打开过的仓库应该在最近打开里")
	}
	if !strings.Contains(get(t, s, "/").Body.String(), repo) {
		t.Fatal("首页上应该列出这个仓库")
	}
	cacheDir, _ := store.RepoDir(repo)
	if _, err := os.Stat(cacheDir); err != nil {
		t.Fatalf("打开以后应该有这个仓库的缓存目录：%v", err)
	}

	rec := post(s, "/api/recent/forget"+repoQuery(repo))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("/api/recent/forget 状态 %d：%s", rec.Code, rec.Body.String())
	}
	if recentHas(t, repo) {
		t.Error("去掉以后最近打开里不该再有这个仓库")
	}
	if strings.Contains(get(t, s, "/").Body.String(), repo) {
		t.Error("去掉以后首页上不该再列出这个仓库")
	}
	// 快照没删：目录还在，里面还有库文件
	des, err := os.ReadDir(cacheDir)
	if err != nil || len(des) == 0 {
		t.Errorf("从最近打开里去掉不该删缓存快照，目录里现在有 %d 项（错误 %v）", len(des), err)
	}

	// 本来就没有这一条，再删一次也算成功
	if rec := post(s, "/api/recent/forget"+repoQuery(repo)); rec.Code != http.StatusOK {
		t.Errorf("重复去掉应该还是成功，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func recentHas(t *testing.T, repo string) bool {
	t.Helper()
	metas, err := store.Repos()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metas {
		if m.Path == repo {
			return true
		}
	}
	return false
}
