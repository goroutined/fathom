package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/goroutined/fathom/engine/internal/git"
)

// forkedRepo 建一个临时仓库：主干提交一次，从这里分出一条分支，两边再各往前走。
// 返回仓库目录、主干名、分支名和分叉点的完整哈希。
func forkedRepo(t *testing.T) (repo, main, topic, fork string) {
	t.Helper()
	repo = t.TempDir()
	gitDo(t, repo, "init", "-q")
	putFile(t, repo, "a.txt", "1\n")
	gitDo(t, repo, "add", ".")
	gitDo(t, repo, "commit", "-q", "-m", "the fork")
	fork, err := git.Resolve(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	main = git.CurrentBranch(repo)
	topic = "topic"
	gitDo(t, repo, "checkout", "-q", "-b", topic)
	for _, f := range []string{"t1.txt", "t2.txt"} {
		putFile(t, repo, f, f)
		gitDo(t, repo, "add", ".")
		gitDo(t, repo, "commit", "-q", "-m", f)
	}
	gitDo(t, repo, "checkout", "-q", main)
	for _, f := range []string{"m1.txt", "m2.txt", "m3.txt"} {
		putFile(t, repo, f, f)
		gitDo(t, repo, "add", ".")
		gitDo(t, repo, "commit", "-q", "-m", f)
	}
	return repo, main, topic, fork
}

// GET /api/mergebase 给出分叉点这一次提交：完整哈希、短哈希、标题、时间。
func TestMergeBaseThroughServer(t *testing.T) {
	_, s, _ := newServers(t)
	repo, main, topic, fork := forkedRepo(t)
	q := repoQuery(repo) + "&a=" + main + "&b=" + topic

	body := get(t, s, "/api/mergebase"+q).Body.String()
	var res struct {
		Hash    string `json:"hash"`
		Short   string `json:"short"`
		Subject string `json:"subject"`
		Time    int64  `json:"time"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("/api/mergebase 返回的不是 JSON：%v（%s）", err, body)
	}
	if res.Hash != fork || !strings.HasPrefix(fork, res.Short) || res.Subject != "the fork" || res.Time == 0 {
		t.Errorf("/api/mergebase 返回 %s，想要分叉点 %s（标题 the fork）", strings.TrimSpace(body), fork)
	}
	// time 和 /api/log 里同一次提交的 time 是同一种写法（unix 秒）
	var log struct {
		Commits []struct {
			Hash string `json:"hash"`
			Time int64  `json:"time"`
		} `json:"commits"`
	}
	logBody := get(t, s, "/api/log"+repoQuery(repo)+"&ref="+topic).Body.String()
	if err := json.Unmarshal([]byte(logBody), &log); err != nil {
		t.Fatal(err)
	}
	for _, c := range log.Commits {
		if c.Hash == fork && c.Time != res.Time {
			t.Errorf("分叉点的 time 是 %d，/api/log 里是 %d", res.Time, c.Time)
		}
	}
}

// 没有共同的祖先时回 {"hash":""}；引用写错、不是 git 仓库、缺参数时回 400 并说明原因。
func TestMergeBaseEdgeCasesThroughServer(t *testing.T) {
	_, s, _ := newServers(t)
	repo, main, _, _ := forkedRepo(t)

	// 一条从零建起来的分支，和主干不相干
	gitDo(t, repo, "checkout", "-q", "--orphan", "lonely")
	for _, f := range []string{"a.txt", "m1.txt", "m2.txt", "m3.txt"} {
		gitDo(t, repo, "rm", "-q", "-f", f)
	}
	putFile(t, repo, "fresh.txt", "fresh")
	gitDo(t, repo, "add", ".")
	gitDo(t, repo, "commit", "-q", "-m", "from scratch")
	if body := get(t, s, "/api/mergebase"+repoQuery(repo)+"&a="+main+"&b=lonely").Body.String(); strings.TrimSpace(body) != `{"hash":""}` {
		t.Errorf("不相干的两个版本应该回 {\"hash\":\"\"}，得到 %s", body)
	}

	cases := []struct {
		name, query, want string
	}{
		{"引用写错", "&a=nosuchbranch&b=" + main, "没有叫 nosuchbranch 的提交、分支或标签"},
		{"另一头写错", "&a=" + main + "&b=v-nosuchtag", "没有叫 v-nosuchtag 的提交、分支或标签"},
		{"缺参数", "&a=" + main, "缺少 a 或 b 参数"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/mergebase"+repoQuery(repo)+c.query, nil))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("应该回 400 并说明「%s」，实际 %d：%s", c.want, rec.Code, rec.Body.String())
			}
		})
	}

	// 不是 git 仓库：说清楚是仓库的问题，不报 git 的原话
	plain := t.TempDir()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/mergebase"+repoQuery(plain)+"&a=main&b=topic", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不是 git 仓库") {
		t.Errorf("不是 git 仓库时应该回 400 并说明，实际 %d：%s", rec.Code, rec.Body.String())
	}
}
