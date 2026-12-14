package git

import (
	"errors"
	"strings"
	"testing"
)

// forkedRepo 建一个临时仓库：主干上先提交一次，从这里分出一条分支，然后两边各往前走几步。
// 返回仓库目录、主干名、分支名和分叉点那一次提交的哈希。
func forkedRepo(t *testing.T) (repo, main, topic, fork string) {
	t.Helper()
	repo = newRepo(t) // 已经有一次提交，它就是分叉点
	fork, _ = Resolve(repo, "HEAD")
	main = CurrentBranch(repo)
	topic = "topic"

	run(t, repo, "checkout", "-q", "-b", topic)
	for _, f := range []string{"t1.txt", "t2.txt"} {
		write(t, repo, f, f+"\n")
		run(t, repo, "add", ".")
		run(t, repo, "commit", "-q", "-m", f)
	}
	run(t, repo, "checkout", "-q", main)
	for _, f := range []string{"m1.txt", "m2.txt", "m3.txt"} {
		write(t, repo, f, f+"\n")
		run(t, repo, "add", ".")
		run(t, repo, "commit", "-q", "-m", f)
	}
	return repo, main, topic, fork
}

// 两边各往前走了几步，分叉点还是它们分开之前的那一次提交，不是任何一边最新的提交。
func TestMergeBaseInfo(t *testing.T) {
	repo, main, topic, fork := forkedRepo(t)
	// 给分支的最新提交打一个 tag，顺便验证 tag 和哈希也能当参数
	run(t, repo, "tag", "v-topic", topic)
	tip, _ := Resolve(repo, topic)

	cases := []struct{ name, a, b string }{
		{"两个分支", main, topic},
		{"换个顺序", topic, main},
		{"一边是 tag", main, "v-topic"},
		{"一边是提交哈希", main, tip},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			info, found, err := MergeBaseInfo(repo, c.a, c.b)
			if err != nil || !found {
				t.Fatalf("得到「找到=%v，错误=%v」，想要找到分叉点", found, err)
			}
			if info.Hash != fork || info.Short != fork[:len(info.Short)] {
				t.Errorf("分叉点是 %s（短 %s），想要 %s", info.Hash, info.Short, fork)
			}
			if info.Subject != "init" || info.Time == 0 {
				t.Errorf("分叉点提交的信息不对：%+v", info)
			}
		})
	}

	// 同一个版本和自己：分叉点就是它自己
	if info, found, err := MergeBaseInfo(repo, topic, topic); err != nil || !found || info.Hash != tip {
		t.Errorf("自己和自己的分叉点应该是自己，得到 %+v、找到=%v、错误=%v", info, found, err)
	}

	// 字段和 /api/log 给的是同一套：同一次提交，两边取到的短哈希、标题、时间一样
	page, err := LogPage(repo, fork, 0, 1)
	if err != nil || len(page) != 1 {
		t.Fatalf("列不出分叉点这次提交：%v", err)
	}
	if info, _, _ := MergeBaseInfo(repo, main, topic); info != page[0] {
		t.Errorf("分叉点的信息是 %+v，/api/log 给的是 %+v", info, page[0])
	}
}

// 一条分支是从零建起来的，和主干没有共同的祖先：这时不算错，只是找不到。
func TestMergeBaseInfoUnrelated(t *testing.T) {
	repo, main, _, _ := forkedRepo(t)
	run(t, repo, "checkout", "-q", "--orphan", "lonely")
	for _, f := range []string{"a.txt", "b.txt", "m1.txt", "m2.txt", "m3.txt"} {
		run(t, repo, "rm", "-q", "-f", f)
	}
	write(t, repo, "fresh.txt", "fresh\n")
	run(t, repo, "add", ".")
	run(t, repo, "commit", "-q", "-m", "from scratch")
	run(t, repo, "checkout", "-q", main)

	if _, found, err := MergeBaseInfo(repo, main, "lonely"); err != nil || found {
		t.Errorf("不相干的两个版本应该「找不到、没有错」，得到 找到=%v、错误=%v", found, err)
	}
}

// 名字写错：说「没有叫 xxx 的提交、分支或标签」，不带 git 的原话。
func TestMergeBaseInfoUnknownRef(t *testing.T) {
	repo, main, _, _ := forkedRepo(t)
	for _, c := range [][2]string{{"nosuchbranch", main}, {main, "v-nosuchtag"}, {"nosuch", "also-nosuch"}} {
		_, _, err := MergeBaseInfo(repo, c[0], c[1])
		var unknown *UnknownRefError
		if !errors.As(err, &unknown) || !strings.Contains(err.Error(), "没有叫 ") {
			t.Errorf("%s 和 %s 应该报「没有叫 …」，得到 %v", c[0], c[1], err)
		}
	}
}
