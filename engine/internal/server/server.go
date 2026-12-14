// Package server 把引擎变成一个本地 HTTP 服务。
//
// 变成服务的理由有三个：
//   - 页面要能读本地文件，才能「点符号看代码」
//   - 页面每次刷新都检查仓库有没有变，模型改完代码刷新就能看到，不用重启
//   - 一个服务能打开任意仓库，Agent 只要会开一个 URL，不用管进程
//
// 仓库和基线都在 URL 里：/?repo=<路径>&base=<ref>&target=<ref>。
// 任何一个状态都能当书签，也能直接交给 Agent 打开。
// 只监听 127.0.0.1。这个服务读的是本地代码，不该暴露到网络上。
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/goroutined/fathom/engine/internal/annotate"
	"github.com/goroutined/fathom/engine/internal/arch"
	"github.com/goroutined/fathom/engine/internal/diff"
	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/engine/internal/index"
	"github.com/goroutined/fathom/engine/internal/snapshot"
	"github.com/goroutined/fathom/engine/internal/store"
	"github.com/goroutined/fathom/engine/internal/view"
	"github.com/goroutined/fathom/schema"
)

// Server 是本地的 fathom 服务，可以打开任意仓库。
type Server struct {
	// DefaultRepo 是 -repo 指定的仓库。有它时 "/" 直接打开这个仓库；
	// 没有时 "/" 是选仓库的首页。
	DefaultRepo string
	// StartDir 是服务启动时所在的目录，首页上当「当前目录」候选。
	StartDir string
	// DefaultBase 和 DefaultTarget 是 URL 没带 base、target 时用的对比。
	DefaultBase   string
	DefaultTarget string
	// Langs 是登记过的所有语言，首页的语言下拉列它。
	Langs []string
	// BandCount 是架构视图分几条带
	BandCount int
	// PinEntries 对应启动参数 -pin-entries：用旧排法，入口固定在第 0 层（见 arch.Options）。
	// 默认关着，入口照普通规则排；只影响架构图怎么算，不影响索引。页面和 /api/arch 的 pin 参数按请求覆盖它。
	PinEntries bool

	// Pick 按仓库挑插件：一个服务能开任意仓库，语言可能各不相同。
	// Pick 按仓库挑插件，配置里写了语言就听配置。
	Pick PluginPicker
	// PickAuto 不管配置，只按自动认领。下拉里「自动识别 → go」的那个结果靠它。
	PickAuto PluginPicker

	// Version 和 Addr 由 /api/version 报出去。fathomctl start / stop / status 靠这个接口
	// 认出「这个地址上是不是自己的服务」，不去猜进程号，也不按端口找人。
	Version string
	Addr    string

	mu      sync.Mutex
	locks   map[string]*sync.Mutex      // 每个仓库一把锁：同一个仓库同时只索引一次
	loaders map[string]*snapshot.Loader // 每个仓库一个加载器，锁里面建
	// 正在更新远端信息的仓库。它只写远端跟踪分支，和索引互不影响，所以不占上面的仓库锁；
	// 单独记一笔只是为了让同一次更新不要被重复点出来两次。
	fetching map[string]bool
}

// New 用指定的语言插件建服务。
// PluginPicker 给一个仓库挑语言插件。命令行在编译时登记了所有插件，这里按仓库认领。
type PluginPicker func(repo string) (index.Source, error)

// New 建服务。插件按仓库挑：一个服务能开任意仓库，语言可能各不相同。
func New(pick PluginPicker) *Server {
	return &Server{
		Pick:      pick,
		BandCount: 5,
		locks:     map[string]*sync.Mutex{},
		loaders:   map[string]*snapshot.Loader{},
		fetching:  map[string]bool{},
	}
}

// Handler 返回路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/file", s.file)
	mux.HandleFunc("/api/diff", s.diff)
	mux.HandleFunc("/api/annotate", s.annotate)
	mux.HandleFunc("/api/arch", s.archJSON)
	mux.HandleFunc("/api/repo", s.repoInfo)
	mux.HandleFunc("/api/log", s.log)
	mux.HandleFunc("/api/mergebase", s.mergeBase)
	mux.HandleFunc("/api/listdir", s.listdir)
	mux.HandleFunc("/api/config", s.config)
	mux.HandleFunc("/api/fetch", s.fetchRemote)
	mux.HandleFunc("/api/recent/forget", s.forgetRecent)
	mux.HandleFunc("/api/version", s.version)
	mux.HandleFunc("/", s.page)
	return mux
}

// repoOf 解析请求里的 repo 参数，没带就用默认仓库。
// repoParam 读请求里必须带的 repo 参数。和 repoOf 不同，缺了就是缺了，不拿默认仓库顶上：
// 「更新哪个仓库的远端信息」「把哪个仓库从最近打开里去掉」必须说清楚是哪一个。
func (s *Server) repoParam(r *http.Request) (string, error) {
	if r.URL.Query().Get("repo") == "" {
		return "", fmt.Errorf("缺少 repo 参数")
	}
	return s.repoOf(r)
}

func (s *Server) repoOf(r *http.Request) (string, error) {
	p := r.URL.Query().Get("repo")
	if p == "" {
		p = s.DefaultRepo
	}
	if p == "" {
		p = "."
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("仓库目录不存在: %s", abs)
	}
	return abs, nil
}

// lock 给仓库上锁。索引是 CPU 密集的，同一个仓库同时只做一次，
// 否则浏览器预取两个页面就会索引两遍、写两份同样的快照。
func (s *Server) lock(repo string) func() {
	s.mu.Lock()
	m, ok := s.locks[repo]
	if !ok {
		m = &sync.Mutex{}
		s.locks[repo] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// loaderFor 给仓库拿它的加载器，第一次用时挑插件。要在仓库锁里面调。
func (s *Server) loaderFor(repo string) (*snapshot.Loader, error) {
	if l, ok := s.loaders[repo]; ok {
		return l, nil
	}
	src, err := s.Pick(repo)
	if err != nil {
		return nil, err
	}
	l := snapshot.New(src)
	s.loaders[repo] = l
	return l, nil
}

// page 渲染页面。数据内联，只有文件内容走 API。
// 每次请求都重新加载：工作区的图按指纹缓存，文件没变就是读库，变了才重新索引。
// 页面里内嵌的架构图按地址里的 pin 参数算（见 pinOf），所以在同一个服务上改一下地址就能切换两种排法。
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	// 没指定仓库、或者明确写了 repo= 空值，就是首页。启动时给了 -repo 的除外。
	// 带 pick 参数的是「首页上选中了仓库、正在选对比」，也是首页
	if q.Has("pick") || (q.Get("repo") == "" && (q.Has("repo") || s.DefaultRepo == "")) {
		s.home(w, r, q.Get("err"))
		return
	}
	abs, err := s.repoOf(r)
	if err != nil {
		// 仓库路径不对就回首页，把原因带过去，别给人看一个光秃秃的 400
		http.Redirect(w, r, "/?repo=&err="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}
	// URL 里没带的参数用启动参数；带了（哪怕是空的）以 URL 为准
	base := q.Get("base")
	if !q.Has("base") {
		base = s.DefaultBase
	}
	target := q.Get("target")
	if !q.Has("target") {
		target = s.DefaultTarget
	}
	// 入口固不固定在第 0 层：地址里带了 pin 就听地址的，没带用启动参数，和 /api/arch 同一个规矩
	pin, err := s.pinOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	unlock := s.lock(abs)
	defer unlock()
	ld, err := s.load(abs, base, target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	opt := ld.opt
	opt.PinEntries = pin
	opt.Refs = baseEntries(abs, target)
	opt.Targets = targetEntries(abs)
	opt.Repos = repoEntries(abs)
	opt.Compare = compareText(abs, base, target, opt.BaseRef, ld.isRepo)
	if dir, err := store.CacheDir(); err == nil {
		opt.Cache = view.CacheInfo{Path: dir, Size: store.HumanSize(store.DirSize(dir))}
	}

	html, err := view.Render(abs, ld.graph, ld.diff, opt)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 开发期页面经常改，禁掉缓存，否则改完刷新还是旧的
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	fmt.Fprint(w, html)
}

// loaded 是一个仓库在一次对比下准备好的东西。
type loaded struct {
	graph  *schema.Graph // 地图用的图：目标版本的；没指定目标就是工作区
	diff   *diff.Result  // 结构层面的比较；基线建不起来时为空
	opt    view.Options  // 对比两端的信息、文件级的变更、哪个版本建不起来及原因
	isRepo bool          // 这个目录是不是 git 仓库
}

// load 按对比的两端把图准备好。
// 哪个版本建不起来都不算失败，原因写在 Options 里，页面照常显示，只是少一层对比。
//
// 页面和 /api/arch 共用。调用方负责给仓库加锁（同一个仓库同时只索引一次）。
func (s *Server) load(abs, base, target string) (*loaded, error) {
	loader, err := s.loaderFor(abs)
	if err != nil {
		return nil, err
	}
	// 两端怎么解析、基线取分叉点、哪个版本建不起来，都由 snapshot 统一决定：
	// 页面和 fathomctl diff 必须对同一个 base/target 算出同一个结果。
	cmp, err := loader.Compare(abs, base, target)
	if err != nil {
		return nil, err
	}
	ld := &loaded{
		graph:  cmp.Graph,
		diff:   cmp.Diff,
		isRepo: cmp.IsRepo,
		opt: view.Options{
			Params:        view.Params{Repo: abs, Base: base, Target: target},
			BaseRef:       cmp.BaseRef,
			TargetRef:     cmp.TargetRef,
			BaselineError: cmp.BaselineError,
			CompareError:  cmp.CompareError,
		},
	}
	if cmp.TargetErr != nil {
		fmt.Fprintf(os.Stderr, "目标版本建不起来: %v\n", cmp.TargetErr)
	}
	if cmp.BaselineErr != nil {
		fmt.Fprintf(os.Stderr, "基线建不起来: %v\n", cmp.BaselineErr)
	}

	// 文件级变化拿不到不该挡住页面：只是少一层信息，符号级和地图都还在
	if ld.opt.BaseRef != "" {
		if changes, err := git.Changes(abs, ld.opt.BaseRef, ld.opt.TargetRef); err == nil {
			ld.opt.Changes = changes
		} else {
			fmt.Fprintf(os.Stderr, "列变更文件失败: %v\n", err)
		}
	}
	return ld, nil
}

// 基线下拉的候选，用大白话写，git 术语放括号里。
//
//	""            最近一次提交（HEAD）。目标不是工作区时它只是「当前提交」，按分叉点比
//	index         暂存区，已经 git add、还没提交的改动
//	其他分支       「main 分支」，从它和当前分支的分叉点算
//	HEAD~1..5      上一次提交、上两次提交……
//
// 当前检出的分支不列：拿它当基线和自己比，永远是空的。
func baseEntries(repo string, target string) []view.RefEntry {
	head, err := git.Resolve(repo, "HEAD")
	if err != nil {
		return []view.RefEntry{{Label: "不是 git 仓库，没有对比"}}
	}
	var out []view.RefEntry
	// 目标是暂存区时基线不写就是最近一次提交本身，不是「当前分支的分叉点」：暂存区是从 HEAD 出发的
	if target == "" || git.IsStaging(repo, target) {
		out = append(out, view.RefEntry{Label: "最近一次提交 · " + shortHash(head)})
	} else {
		name := "当前分支"
		if cur := currentBranch(repo); cur != "" {
			name = cur + "（当前分支）"
		}
		out = append(out, view.RefEntry{Ref: "HEAD", Label: name + " · 从分叉点算"})
	}
	// 能走到这里就是 git 仓库，暂存区才存在
	out = append(out, view.RefEntry{Ref: git.IndexRef, Label: stagedLabel})
	branches, _ := git.Branches(repo)
	for _, b := range branches {
		// 上限多留一格：暂存区那一项是自己加的，不该挤掉一个分支
		if b.Current || len(out) >= 10 {
			continue
		}
		out = append(out, view.RefEntry{Ref: b.Name, Label: b.Name + " 分支 · 从分叉点算"})
	}
	for _, c := range commits(repo, 5) {
		out = append(out, view.RefEntry{Ref: c.ref, Label: c.name + " · " + c.subject})
	}
	return out
}

// 目标下拉的候选：工作区、暂存区、当前提交、其他分支。不是 git 仓库时没有候选，暂存区也就不列。
func targetEntries(repo string) []view.RefEntry {
	head, err := git.Resolve(repo, "HEAD")
	if err != nil {
		return nil
	}
	out := []view.RefEntry{
		{Label: "工作区 · 含未提交的改动"},
		{Ref: git.IndexRef, Label: stagedLabel},
		{Ref: "HEAD", Label: "当前提交 · " + shortHash(head)},
	}
	branches, _ := git.Branches(repo)
	for _, b := range branches {
		// 上限多留一格：暂存区那一项是自己加的，不该挤掉一个分支
		if b.Current || len(out) >= 10 {
			continue
		}
		out = append(out, view.RefEntry{Ref: b.Name, Label: b.Name + " · 分支"})
	}
	return out
}

// commitLabel 是一次提交在下拉里的写法：第几次、标题是什么。
type commitLabel struct {
	ref, name, subject string
}

func commits(repo string, n int) []commitLabel {
	cs, err := git.Log(repo, n)
	if err != nil {
		return nil
	}
	out := make([]commitLabel, 0, len(cs))
	for _, c := range cs {
		name := "上 " + strings.TrimPrefix(c.Ref, "HEAD~") + " 次提交"
		if c.Ref == "HEAD~1" {
			name = "上一次提交"
		}
		sub := c.Subject
		if r := []rune(sub); len(r) > 28 {
			sub = string(r[:27]) + "…"
		}
		out = append(out, commitLabel{ref: c.Ref, name: name, subject: sub})
	}
	return out
}

// 暂存区在下拉里的写法，基线和目标两处共用。
const stagedLabel = "暂存区 · 已 git add 的改动"

// 暂存区在「比较：谁 → 谁」这句话里的写法。
const stagedLong = "暂存区（已经 git add、还没提交的内容）"

// compareText 把「谁跟谁比」写成人话。读的人不一定知道 HEAD 和分叉点是什么，
// 所以正文只说「最近一次提交」「main 的分叉点」，术语放括号里，解释放悬停提示里。
//
// 三种「未提交」的对比靠暂存区（git.IndexRef）分开说：
//
//	最近一次提交 → 暂存区   已经 git add、将要提交的改动
//	暂存区 → 工作区         还没 git add 的改动，含新文件
//	最近一次提交 → 工作区   全部未提交的改动
func compareText(repo, base, target, fork string, isRepo bool) view.Compare {
	if !isRepo || fork == "" {
		return view.Compare{}
	}
	head, _ := git.Resolve(repo, "HEAD")
	branch := currentBranch(repo)
	baseStaged, targetStaged := git.IsStaging(repo, base), git.IsStaging(repo, target)

	// 基线怎么叫：没写就是最近一次提交；写了 HEAD~n 是上 n 次提交；其他原样
	// 先记住原始写法：是不是手选的 commit，要在缩短之前判断
	baseIsHash := isHash(base)
	base = prettyRef(base)
	target = prettyRef(target)
	targetName := target
	if target == "" {
		targetName = "工作区"
	} else if target == "HEAD" {
		targetName = "当前提交"
	} else if targetStaged {
		targetName = stagedLong
	}
	baseName := "最近一次提交（" + shortHash(head) + "）"
	tip := "HEAD 是你现在所在的那个提交，也就是最近一次 commit。"
	switch {
	case baseStaged:
		// 暂存区是从最近一次提交出发的，没有「分叉点」这一说
		baseName = stagedLong
		tip = "暂存区是已经 git add、还没 commit 的内容。"
	case (base == "" || base == "HEAD") && target != "" && !targetStaged:
		cur := currentBranch(repo)
		if cur == "" {
			cur = "HEAD"
		}
		baseName = cur + " 的分叉点（" + shortHash(fork) + "）"
		tip = "分叉点是 " + cur + " 和 " + target + " 最近一次共同的提交。从那里到 " + target + " 的改动，才是 " + target + " 自己做的。"
	case strings.HasPrefix(base, "HEAD~"):
		baseName = "上 " + strings.TrimPrefix(base, "HEAD~") + " 次提交（" + shortHash(fork) + "）"
	case baseIsHash:
		// 两边都是在首页手选的提交：说清楚分叉点在哪两个提交之间
		baseName = "分叉点 " + shortHash(fork) + "（" + base + " 和 " + targetName + " 之间）"
		tip = "分叉点是 " + base + " 和 " + targetName + " 最近一次共同的提交。从那里到 " + targetName + " 的改动，才是 " + targetName + " 这一侧自己做的。"
	case base != "" && base != "HEAD":
		baseName = base + " 的分叉点（" + shortHash(fork) + "）"
		// 另一头：目标是分支就是它，否则是当前分支
		other := branch
		if target != "" {
			other = target
		}
		tip = "分叉点是 " + base + " 和 " + other + " 最近一次共同的提交。从那里到现在的改动，才是 " + other + " 自己做的；拿 " + base + " 现在的最新提交当基线，会把 " + base + " 后来的改动算成你删掉的。"
	}

	if targetStaged && !baseStaged {
		// 到暂存区为止：比的是将要提交的改动。基线是别的分支时上面算的是分叉点，这里只换解释
		tip = "暂存区是已经 git add、还没 commit 的内容，也就是下一次提交会带上的改动。"
	}

	// 目标怎么叫：没写就是工作区；是分支就带上「当前在哪个分支」
	if target == "" {
		targetName = "工作区（当前在 " + branch + "）"
		if baseStaged {
			targetName = "工作区（还没 git add 的改动，含新文件）"
			tip = "这次比较的是还没 git add 的改动，包括新建了但没 add 的文件。"
		}
	}
	return view.Compare{
		Text: "比较：" + baseName + " → " + targetName,
		Tip:  tip,
	}
}

// currentBranch 返回当前检出的分支名；拿不到（比如游离 HEAD）返回空。
func currentBranch(repo string) string {
	bs, err := git.Branches(repo)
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

// isHash 判断是不是 40 位的 commit 哈希。
func isHash(ref string) bool {
	if len(ref) != 40 {
		return false
	}
	for _, c := range ref {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// prettyRef 把 40 位的 commit 哈希缩成 8 位，分支名、tag 原样。
func prettyRef(ref string) string {
	if len(ref) == 40 {
		for _, c := range ref {
			if !strings.ContainsRune("0123456789abcdef", c) {
				return ref
			}
		}
		return ref[:8]
	}
	return ref
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// home 是选仓库的首页：一个路径输入框、最近打开的列表、一句说明。
// 启动目录如果是仓库，也列出来当「当前目录」。
func (s *Server) home(w http.ResponseWriter, r *http.Request, errMsg string) {
	var repos []view.RepoEntry
	start := ""
	if s.StartDir != "" {
		if _, err := git.Resolve(s.StartDir, "HEAD"); err == nil {
			start = s.StartDir
			repos = append(repos, view.RepoEntry{Path: s.StartDir, Name: filepath.Base(s.StartDir), Hint: "当前目录", Current: true})
		}
	}
	seen := map[string]bool{}
	for _, e := range repos {
		seen[e.Path] = true
	}
	for _, e := range repoEntries("") {
		if seen[e.Path] || len(repos) >= 10 {
			continue
		}
		repos = append(repos, e)
	}
	cache := view.CacheInfo{}
	if dir, err := store.CacheDir(); err == nil {
		cache = view.CacheInfo{Path: dir, Size: store.HumanSize(store.DirSize(dir))}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	if err := view.RenderHome(w, view.HomeData{Repos: repos, StartDir: start, Err: errMsg, Cache: cache}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// repoEntries 列出最近打开的仓库，给页面上的仓库下拉用。
func repoEntries(current string) []view.RepoEntry {
	metas, err := store.Repos()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []view.RepoEntry
	add := func(p, hint string, cur bool) {
		if seen[p] {
			return
		}
		seen[p] = true
		out = append(out, view.RepoEntry{Path: p, Name: filepath.Base(p), Hint: hint, Current: cur})
	}
	if current != "" {
		add(current, "", true)
	}
	for _, m := range metas {
		if len(out) >= 10 {
			break
		}
		if _, err := os.Stat(m.Path); err == nil {
			add(m.Path, "", false)
		}
	}
	return out
}

// annotate 保存一处标注，写回仓库的 .fathom/architecture.yaml。
//
// 只做保存，不重算架构：前端会先乐观更新本地数据，
// 下次刷新页面时 view.Render 会重新读文件。
func (s *Server) annotate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var req struct {
		Kind  string `json:"kind"`
		Key   string `json:"key"`
		Field string `json:"field"`
		Value string `json:"value"`
		// 兼容只传 label 的旧写法
		Label string `json:"label"`
		// 自定义分组（kind 为 split）：action 是 add / remove / delete / rename；
		// name 是分组名，pkg 是要加或移的包，to 是改名后的新名字
		Action string `json:"action"`
		Name   string `json:"name"`
		Pkg    string `json:"pkg"`
		To     string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "请求格式错误", http.StatusBadRequest)
		return
	}

	value := req.Value
	if value == "" {
		value = req.Label
	}

	switch req.Kind {
	case "group":
		err = annotate.SetGroupField(abs, req.Key, req.Field, value)
	case "band":
		err = annotate.SetBandLabel(abs, req.Key, value)
	case "split":
		err = splitEdit(abs, req.Action, req.Name, req.Pkg, req.To)
	default:
		http.Error(w, "未知的标注类型", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"ok":true}`)
}

// splitEdit 改一处自定义分组。
func splitEdit(repo, action, name, pkg, to string) error {
	switch action {
	case "add":
		return annotate.AddSplitPackage(repo, name, pkg)
	case "remove":
		return annotate.RemoveSplitPackage(repo, name, pkg)
	case "delete":
		return annotate.DeleteSplit(repo, name)
	case "rename":
		return annotate.RenameSplit(repo, name, to)
	}
	return fmt.Errorf("未知的操作 %q，只能是 add、remove、delete、rename", action)
}

// archJSON 返回当前对比下的架构图，带着标注和自定义分组。
//
// 页面改完自定义分组后调它换一张新图，不用整页刷新：缩放、平移、右栏正在看的东西都还在。
// 只算图，不做对比、不列改动的文件：那两样是这个接口原先最慢的部分，而架构图用不上。
// 目标版本由页面带着来（它已经解析过启动参数）；指定了就是目标版本的图，没指定就是工作区的图。
// 入口固不固定在第 0 层看请求里的 pin 参数，规矩和页面一样，见 pinOf。
func (s *Server) archJSON(w http.ResponseWriter, r *http.Request) {
	pin, err := s.pinOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	unlock := s.lock(abs)
	defer unlock()
	loader, err := s.loaderFor(abs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	wt, err := loader.Worktree(abs, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	g := wt.Graph
	if target := q.Get("target"); target != "" && wt.Info.IsRepo {
		// 目标版本建不起来就还用工作区的图垫底，和页面一个规矩
		// 目标可以是分支、提交，也可以是暂存区（git.IndexRef），由 snapshot 统一分辨
		if tg, err := loader.At(abs, target); err == nil {
			g = tg
		}
	}
	writeJSON(w, map[string]any{"arch": view.ArchitectureWith(abs, g, arch.Options{PinEntries: pin})})
}

// pinOf 读请求里的 pin 参数：1 是旧排法（入口固定在第 0 层），0 是不固定；不带就用启动参数 -pin-entries。
// 页面和 /api/arch 共用这一条规矩，改一下地址就能在同一个服务上切换两种排法，不用重启，也不用重新索引。
// 写了别的值直接报错，不猜用户的意思。
//
// unpin 是昨天那版的地址参数，只留一天兼容：unpin=0 等于 pin=1，unpin=1 等于没带。
// 地址里同时有 pin 时听 pin 的；两个参数里写了不认识的值都报错。
func (s *Server) pinOf(r *http.Request) (bool, error) {
	q := r.URL.Query()
	if u := q.Get("unpin"); u != "" && u != "1" && u != "0" {
		return false, fmt.Errorf("unpin 参数只能是 1 或 0")
	}
	switch v := q.Get("pin"); v {
	case "1":
		return true, nil
	case "0":
		return false, nil
	case "":
	default:
		return false, fmt.Errorf("pin 参数只能是 1 或 0")
	}
	if q.Get("unpin") == "0" {
		return true, nil
	}
	return s.PinEntries, nil
}

// resolve 把相对路径解析成仓库内的绝对路径，顺手挡掉目录穿越。
func resolve(repo, rel string) (string, error) {
	abs := filepath.Join(repo, filepath.FromSlash(rel))
	root, err := filepath.Abs(repo)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("路径越界")
	}
	return abs, nil
}

// file 返回文件内容。只允许读仓库内的文件。
//
// path 是相对仓库根的路径。ref 非空时读那个版本（给删除的符号看旧文件用），
// 否则读目标版本：target 参数非空就是那个 ref，没有就是工作区。
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	rel := q.Get("path")
	if rel == "" {
		http.Error(w, "缺少 path 参数", http.StatusBadRequest)
		return
	}
	full, err := resolve(abs, rel)
	if err != nil {
		http.Error(w, "路径越界", http.StatusForbidden)
		return
	}

	ref := q.Get("ref")
	if ref == "" {
		ref = q.Get("target")
	}
	var data []byte
	if ref != "" {
		data, err = git.Show(abs, ref, rel)
	} else {
		data, err = os.ReadFile(full)
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("读取失败: %v", err), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(data)
}

// diff 返回一个文件在本次对比里的 unified diff。base、target 由页面带着来，
// 没带就是 HEAD 和工作区。
func (s *Server) diff(w http.ResponseWriter, r *http.Request) {
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	rel := q.Get("path")
	if rel == "" {
		http.Error(w, "缺少 path 参数", http.StatusBadRequest)
		return
	}
	if _, err := resolve(abs, rel); err != nil {
		http.Error(w, "路径越界", http.StatusForbidden)
		return
	}
	out, err := git.Diff(abs, q.Get("base"), q.Get("target"), rel)
	if err != nil {
		http.Error(w, fmt.Sprintf("对比失败: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, out)
}

// repoInfo 给首页的对比选择用：当前分支、HEAD、未提交的文件数，以及全部分支和 tag。
func (s *Server) repoInfo(w http.ResponseWriter, r *http.Request) {
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	type info struct {
		Path     string    `json:"path"`
		Name     string    `json:"name"`
		Branch   string    `json:"branch"`
		Head     string    `json:"head"`
		Changed  int       `json:"changed"`
		Lang     string    `json:"lang"`
		LangErr  string    `json:"langError,omitempty"`
		Langs    []string  `json:"langs"`          // 登记过的所有语言，下拉列它
		LangAuto string    `json:"langAuto"`       // 自动认出来的；认不出为空
		LangConf string    `json:"langConfigured"` // 仓库配置里写的；没写为空
		Local    []git.Ref `json:"local"`
		Remote   []git.Ref `json:"remote"`
		Tags     []git.Ref `json:"tags"`
	}
	in := info{Path: abs, Name: filepath.Base(abs), Branch: git.CurrentBranch(abs), Changed: git.ChangedFiles(abs)}
	if in.Head, err = git.Resolve(abs, "HEAD"); err != nil {
		http.Error(w, "不是 git 仓库，没有提交记录", http.StatusBadRequest)
		return
	}
	// 当前用的语言：配置里写了就听配置，否则自动认领
	if src, err := s.Pick(abs); err == nil {
		in.Lang = src.Lang()
	} else {
		in.LangErr = err.Error()
	}
	// 自动识别的结果单独算一遍，下拉里要显示「自动识别 → go」；
	// 配置里已经写了具体语言时 Pick 直接返回它，所以这里临时按 auto 问一次
	if s.PickAuto != nil {
		if src, err := s.PickAuto(abs); err == nil {
			in.LangAuto = src.Lang()
		}
	}
	in.LangConf = annotate.ConfigLang(abs)
	if in.LangConf == "" {
		in.LangConf = "auto"
	}
	in.Langs = s.Langs
	in.Local, _ = git.LocalRefs(abs)
	in.Remote, _ = git.RemoteRefs(abs)
	in.Tags, _ = git.Tags(abs)
	writeJSON(w, in)
}

// mergeBase 求两个版本的分叉点，也就是它们最近的公共祖先。首页上两边不一致时，右侧选最新的提交、左侧默认选它。
//
// GET /api/mergebase?repo=<路径>&a=<引用>&b=<引用>。a、b 可以是分支名、tag、提交哈希。
// 返回 {"hash":…,"short":…,"subject":…,"time":…}，time 是提交时间（unix 秒），和 /api/log 里一样。
// 两个版本没有共同的祖先时返回 {"hash":""}。引用不存在回 400，说法和「没有叫 xxx 的提交、分支或标签」一致。
func (s *Server) mergeBase(w http.ResponseWriter, r *http.Request) {
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	if q.Get("a") == "" || q.Get("b") == "" {
		http.Error(w, "缺少 a 或 b 参数", http.StatusBadRequest)
		return
	}
	// 先说清楚是不是 git 仓库，不然报出来的是 git 解析引用失败的原话
	if _, err := git.Resolve(abs, "HEAD"); err != nil {
		http.Error(w, "不是 git 仓库，没有提交记录", http.StatusBadRequest)
		return
	}
	info, found, err := git.MergeBaseInfo(abs, q.Get("a"), q.Get("b"))
	if err != nil {
		var unknown *git.UnknownRefError
		if errors.As(err, &unknown) {
			http.Error(w, err.Error(), http.StatusBadRequest)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	if !found {
		writeJSON(w, map[string]any{"hash": ""})
		return
	}
	writeJSON(w, map[string]any{
		"hash":    info.Hash,
		"short":   info.Short,
		"subject": info.Subject,
		"time":    info.Time,
	})
}

// log 按 ref 分页列提交，每条带上 HEAD、所在分支、tag 标记，首页两列共用。
func (s *Server) log(w http.ResponseWriter, r *http.Request) {
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	skip, _ := strconv.Atoi(q.Get("skip"))
	n := 50
	if v, err := strconv.Atoi(q.Get("n")); err == nil && v > 0 && v <= 200 {
		n = v
	}
	cs, err := git.LogPage(abs, q.Get("ref"), skip, n)
	if err != nil {
		http.Error(w, fmt.Sprintf("读提交失败: %v", err), http.StatusInternalServerError)
		return
	}
	head, _ := git.Resolve(abs, "HEAD")
	branches := map[string][]string{}
	localRefs, _ := git.LocalRefs(abs)
	for _, b := range localRefs {
		branches[b.Hash] = append(branches[b.Hash], b.Name)
	}
	tags := map[string][]string{}
	tagRefs, _ := git.Tags(abs)
	for _, t := range tagRefs {
		tags[t.Hash] = append(tags[t.Hash], t.Name)
	}
	type row struct {
		Hash     string   `json:"hash"`
		Short    string   `json:"short"`
		Subject  string   `json:"subject"`
		Author   string   `json:"author"`
		Time     int64    `json:"time"`
		Head     bool     `json:"head"`
		Branches []string `json:"branches"`
		Tags     []string `json:"tags"`
	}
	rows := make([]row, 0, len(cs))
	for _, c := range cs {
		rows = append(rows, row{Hash: c.Hash, Short: c.Short, Subject: c.Subject, Author: c.Author, Time: c.Time,
			Head: c.Hash == head, Branches: branches[c.Hash], Tags: tags[c.Hash]})
	}
	writeJSON(w, map[string]any{"commits": rows})
}

// version 报出服务的身份：应用名、版本、进程号、地址。
//
// 只监听本机，报进程号不会泄露什么；换来的是 stop 不必按端口猜进程，
// 那样会把连上来的客户端（比如内置浏览器的网络进程）也算进去。
func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, serviceIdentity{App: "fathom", Version: s.Version, PID: os.Getpid(), Addr: s.Addr})
}

// serviceIdentity 是 /api/version 的内容。
type serviceIdentity struct {
	App     string `json:"app"`
	Version string `json:"version"`
	PID     int    `json:"pid"`
	Addr    string `json:"addr"`
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// listdir 列一个目录下的子目录，给首页选仓库用。
//
// 浏览器的文件选择器出于安全不给绝对路径，选目录只能在服务端列。只列目录不列文件，
// 跳过隐藏目录；是 git 仓库的标出来，首页上的建议列表和目录浏览器都用它。
func (s *Server) listdir(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" || p == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			http.Error(w, "定位 home 目录失败", http.StatusInternalServerError)
			return
		}
		p = home
	} else if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, strings.TrimPrefix(p, "~/"))
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	des, err := os.ReadDir(abs)
	if err != nil {
		http.Error(w, "读不了这个目录: "+err.Error(), http.StatusBadRequest)
		return
	}
	type entry struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Repo bool   `json:"repo"`
	}
	entries := []entry{}
	for _, de := range des {
		if !de.IsDir() || strings.HasPrefix(de.Name(), ".") || len(entries) >= 300 {
			continue
		}
		full := filepath.Join(abs, de.Name())
		entries = append(entries, entry{Name: de.Name(), Path: full, Repo: isRepoDir(full)})
	}
	// 当前目录自己是不是仓库也带上，浏览器里的「就用这个目录」按钮靠它换文案
	writeJSON(w, map[string]any{"path": abs, "parent": filepath.Dir(abs), "repo": isRepoDir(abs), "entries": entries})
}

// isRepoDir 判断目录是不是 git 仓库。.git 可能是目录也可能是文件（worktree）。
func isRepoDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// fetchRemote 更新一个仓库的远端信息：跑一次 git fetch，然后页面重新拉分支列表。
//
// POST /api/fetch?repo=<路径>。成功返回 {"ok":true,"fetched":<收到更新的远端分支数或 null>}。
// 失败回一段能看懂的文字：不是 git 仓库、没配远端回 400；连不上、没有凭据、超时回 500。
// 它只挪动远端跟踪分支，不写快照库，所以不占仓库的索引锁。
func (s *Server) fetchRemote(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	abs, err := s.repoParam(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// 同一个仓库正在更新时不再起一次：按钮连点两下不该拉两遍
	s.mu.Lock()
	if s.fetching[abs] {
		s.mu.Unlock()
		http.Error(w, "这个仓库正在更新远端信息，等它完成再试", http.StatusConflict)
		return
	}
	s.fetching[abs] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.fetching, abs)
		s.mu.Unlock()
	}()

	n, counted, err := git.Fetch(abs)
	if err != nil {
		var notFetchable *git.NotFetchableError
		if errors.As(err, &notFetchable) {
			http.Error(w, err.Error(), http.StatusBadRequest)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	res := struct {
		Ok      bool `json:"ok"`
		Fetched *int `json:"fetched"`
	}{Ok: true}
	if counted {
		res.Fetched = &n
	}
	writeJSON(w, res)
}

// forgetRecent 把一个仓库从「最近打开」里去掉。
//
// POST /api/recent/forget?repo=<路径>。只删最近打开里的这一条，缓存里的快照留着，
// 下次打开这个仓库不用重新索引，它会重新出现在最近打开里。本来就没有这一条也算成功。
func (s *Server) forgetRecent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	abs, err := s.repoParam(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := store.Forget(abs); err != nil {
		http.Error(w, "从最近打开里去掉失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// config 保存首页「存为默认」选的语言，写进仓库的 .fathom/config.yaml。
// lang 为空表示删掉这一项，回到自动识别。
func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var req struct {
		Lang string `json:"lang"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "请求格式错误", http.StatusBadRequest)
		return
	}
	// 配置里写了一种语言，就得有这种插件，不然下次打开整个仓库都看不了
	if req.Lang != "" && req.Lang != "auto" && !slices.Contains(s.Langs, req.Lang) {
		http.Error(w, "没有 "+req.Lang+" 这种语言的插件（现有："+strings.Join(s.Langs, "、")+"）", http.StatusBadRequest)
		return
	}
	if err := annotate.SetLang(abs, req.Lang); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "lang": req.Lang})
}
