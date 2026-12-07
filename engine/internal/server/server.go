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
	mux.HandleFunc("/api/listdir", s.listdir)
	mux.HandleFunc("/api/config", s.config)
	mux.HandleFunc("/api/version", s.version)
	mux.HandleFunc("/", s.page)
	return mux
}

// repoOf 解析请求里的 repo 参数，没带就用默认仓库。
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
	// 分层规则是拿来对照的试验开关：留空是默认的从基础往上数，entry 是从入口往下数
	layers := q.Get("layers")
	if layers != "" && layers != string(arch.LayerFromEntry) {
		http.Error(w, "layers 只能是 entry（从入口往下数，试验）", http.StatusBadRequest)
		return
	}

	unlock := s.lock(abs)
	defer unlock()
	ld, err := s.load(abs, base, target, layers)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	opt := ld.opt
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

// load 按对比的两端把图准备好。layers 是分层规则（地址里的 layers 参数），调用方已经校验过取值。
// 哪个版本建不起来都不算失败，原因写在 Options 里，页面照常显示，只是少一层对比。
//
// 页面和 /api/arch 共用。调用方负责给仓库加锁（同一个仓库同时只索引一次）。
func (s *Server) load(abs, base, target, layers string) (*loaded, error) {
	loader, err := s.loaderFor(abs)
	if err != nil {
		return nil, err
	}
	ld := &loaded{opt: view.Options{Params: view.Params{Repo: abs, Base: base, Target: target, LayerMode: layers}}}
	ld.opt.LayerMode = arch.LayerMode(layers)
	opt := &ld.opt

	// 地图永远先拿工作区的图垫底：哪个版本建不起来，页面照样能看，只是没有对比
	wt, err := loader.Worktree(abs, false)
	if err != nil {
		return nil, err
	}
	ld.graph = wt.Graph
	ld.isRepo = wt.Info.IsRepo

	if target != "" && ld.isRepo {
		// 预判 PR：目标版本在临时 worktree 里索引，不碰工作区
		tg, _, err := loader.AtRef(abs, target)
		if err != nil {
			opt.CompareError = "目标建不起来：" + versionWhy(err)
			fmt.Fprintf(os.Stderr, "目标版本建不起来: %v\n", err)
		} else {
			ld.graph = tg
			opt.TargetRef = target
		}
	}
	if ld.isRepo && (target == "" || opt.TargetRef != "") {
		fork, label, err := snapshot.Fork(abs, base, target)
		if err != nil {
			opt.BaselineError = "基线建不起来：" + versionWhy(err)
		} else if baseGraph, _, err := loader.AtRef(abs, fork); err != nil {
			// 基线建不起来不该挡住页面：仓库还没提交过、或者那个版本缺 go.mod 都会走到这里。
			// 地图和符号都还在，只是没有对比，原因写在摘要里。
			opt.BaselineError = "基线建不起来：" + versionWhy(err)
			fmt.Fprintf(os.Stderr, "基线建不起来: %v\n", err)
		} else {
			targetLabel := "工作区"
			if target != "" {
				targetLabel = target
			}
			ld.diff = diff.Compare(baseGraph, ld.graph, label, targetLabel)
			opt.BaseRef = fork
		}
	}

	// 文件级变化拿不到不该挡住页面：只是少一层信息，符号级和地图都还在
	if opt.BaseRef != "" {
		if changes, err := git.Changes(abs, opt.BaseRef, opt.TargetRef); err == nil {
			opt.Changes = changes
		} else {
			fmt.Fprintf(os.Stderr, "列变更文件失败: %v\n", err)
		}
	}
	return ld, nil
}

// versionWhy 把某个版本索引失败的原因写成人话。最常见的一种：仓库还没提交过代码，
// 那个版本里连 go.mod 都没有。其他情况给错误的第一行。
func versionWhy(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "go.mod") {
		return "那个版本里没有 go.mod，是不是还没提交过代码？"
	}
	// 手输的分支、tag、提交名不存在时，git 的原话是 Not a valid object name
	if strings.Contains(msg, "Not a valid object name") || strings.Contains(msg, "merge-base") {
		return "找不到这个版本，分支、tag 或提交名是不是写错了？"
	}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	return msg
}

// 基线下拉的候选，用大白话写，git 术语放括号里。
//
//	""            最近一次提交（HEAD）。目标不是工作区时它只是「当前提交」，按分叉点比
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
	if target == "" {
		out = append(out, view.RefEntry{Label: "最近一次提交 · " + shortHash(head)})
	} else {
		name := "当前分支"
		if cur := currentBranch(repo); cur != "" {
			name = cur + "（当前分支）"
		}
		out = append(out, view.RefEntry{Ref: "HEAD", Label: name + " · 从分叉点算"})
	}
	branches, _ := git.Branches(repo)
	for _, b := range branches {
		if b.Current || len(out) >= 9 {
			continue
		}
		out = append(out, view.RefEntry{Ref: b.Name, Label: b.Name + " 分支 · 从分叉点算"})
	}
	for _, c := range commits(repo, 5) {
		out = append(out, view.RefEntry{Ref: c.ref, Label: c.name + " · " + c.subject})
	}
	return out
}

// 目标下拉的候选：工作区、当前提交、其他分支。
func targetEntries(repo string) []view.RefEntry {
	head, err := git.Resolve(repo, "HEAD")
	if err != nil {
		return nil
	}
	out := []view.RefEntry{{Label: "工作区 · 含未提交的改动"}, {Ref: "HEAD", Label: "当前提交 · " + shortHash(head)}}
	branches, _ := git.Branches(repo)
	for _, b := range branches {
		if b.Current || len(out) >= 9 {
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

// compareText 把「谁跟谁比」写成人话。读的人不一定知道 HEAD 和分叉点是什么，
// 所以正文只说「最近一次提交」「main 的分叉点」，术语放括号里，解释放悬停提示里。
func compareText(repo, base, target, fork string, isRepo bool) view.Compare {
	if !isRepo || fork == "" {
		return view.Compare{}
	}
	head, _ := git.Resolve(repo, "HEAD")
	branch := currentBranch(repo)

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
	}
	baseName := "最近一次提交（" + shortHash(head) + "）"
	tip := "HEAD 是你现在所在的那个提交，也就是最近一次 commit。"
	if (base == "" || base == "HEAD") && target != "" {
		cur := currentBranch(repo)
		if cur == "" {
			cur = "HEAD"
		}
		baseName = cur + " 的分叉点（" + shortHash(fork) + "）"
		tip = "分叉点是 " + cur + " 和 " + target + " 最近一次共同的提交。从那里到 " + target + " 的改动，才是 " + target + " 自己做的。"
	} else if strings.HasPrefix(base, "HEAD~") {
		baseName = "上 " + strings.TrimPrefix(base, "HEAD~") + " 次提交（" + shortHash(fork) + "）"
	} else if baseIsHash {
		// 两边都是在首页手选的提交：说清楚分叉点在哪两个提交之间
		baseName = "分叉点 " + shortHash(fork) + "（" + base + " 和 " + targetName + " 之间）"
		tip = "分叉点是 " + base + " 和 " + targetName + " 最近一次共同的提交。从那里到 " + targetName + " 的改动，才是 " + targetName + " 这一侧自己做的。"
	} else if base != "" && base != "HEAD" {
		baseName = base + " 的分叉点（" + shortHash(fork) + "）"
		// 另一头：目标是分支就是它，否则是当前分支
		other := branch
		if target != "" {
			other = target
		}
		tip = "分叉点是 " + base + " 和 " + other + " 最近一次共同的提交。从那里到现在的改动，才是 " + other + " 自己做的；拿 " + base + " 现在的最新提交当基线，会把 " + base + " 后来的改动算成你删掉的。"
	}

	// 目标怎么叫：没写就是工作区；是分支就带上「当前在哪个分支」
	if target == "" {
		targetName = "工作区（当前在 " + branch + "）"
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
func (s *Server) archJSON(w http.ResponseWriter, r *http.Request) {
	abs, err := s.repoOf(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	layers := q.Get("layers")
	if layers != "" && layers != string(arch.LayerFromEntry) {
		http.Error(w, "layers 只能是 entry（从入口往下数，试验）", http.StatusBadRequest)
		return
	}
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
		if tg, _, err := loader.AtRef(abs, target); err == nil {
			g = tg
		}
	}
	writeJSON(w, map[string]any{"arch": view.ArchitectureWith(abs, g, arch.LayerMode(layers))})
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
