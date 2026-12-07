// Command fathomctl 是 fathom 的命令行入口。
//
// 不带子命令时索引一个仓库，把图存进用户缓存目录的 SQLite，下次能直接读。
// 语言由插件认领（go.mod、package.json……），认不出就在 .fathom/config.yaml 里写 lang。
//
//	diff 子命令比较 HEAD 快照和当前工作区，输出结构层面的变化。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"time"

	"github.com/goroutined/fathom/engine/internal/arch"
	"github.com/goroutined/fathom/engine/internal/diff"
	"github.com/goroutined/fathom/engine/internal/git"
	"github.com/goroutined/fathom/engine/internal/index"
	"github.com/goroutined/fathom/engine/internal/server"
	"github.com/goroutined/fathom/engine/internal/snapshot"
	"github.com/goroutined/fathom/engine/internal/store"
	"github.com/goroutined/fathom/engine/internal/view"
	goplugin "github.com/goroutined/fathom/plugins/go"
	"github.com/goroutined/fathom/schema"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "diff":
			runDiff(os.Args[2:])
			return
		case "view":
			runView(os.Args[2:])
			return
		case "serve":
			runServe(os.Args[2:])
			return
		case "cache":
			runCache(os.Args[2:])
			return
		case "index":
			// index 是默认子命令，写出来也得认；不摘掉它，flag 解析会在第一个非选项参数处停下
			runIndex(os.Args[2:])
			return
		case "arch":
			runArch(os.Args[2:])
			return
		case "upgrade":
			runUpgrade(os.Args[2:])
			return
		case "start":
			runStart(os.Args[2:])
			return
		case "stop":
			runStop(os.Args[2:])
			return
		case "status":
			runStatus(os.Args[2:])
			return
		case "version", "-v", "-version", "--version":
			runVersion()
			return
		}
	}
	runIndex(os.Args[1:])
}

func runIndex(args []string) {
	var (
		repo    = flag.String("repo", ".", "仓库路径")
		jsonOut = flag.String("json", "", "把整张图写成 JSON 到指定文件")
		dotOut  = flag.String("dot", "", "把包级依赖图写成 DOT 到指定文件")
		profile = flag.Bool("profile", false, "输出分阶段耗时（冷启动/热启动/go list/建图）")
		rebuild = flag.Bool("rebuild", false, "忽略缓存，强制重新索引")
		cpuProf = flag.String("cpuprofile", "", "把 CPU 采样写到指定文件，排查索引慢在哪儿")
	)
	flag.CommandLine.Parse(args)
	if *cpuProf != "" {
		f, err := os.Create(*cpuProf)
		if err != nil {
			fatalf("创建 profile 文件失败: %v", err)
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			fatalf("开启 CPU 采样失败: %v", err)
		}
		defer pprof.StopCPUProfile()
	}

	abs, err := filepath.Abs(*repo)
	if err != nil {
		fatalf("解析仓库路径失败: %v", err)
	}
	src, err := pickPlugin(abs)
	if err != nil {
		fatalf("%v", err)
	}

	var (
		g       *schema.Graph
		elapsed time.Duration
		timing  goplugin.Timing
		source  string
		saveDur time.Duration
	)

	info := git.Inspect(abs)
	if *profile {
		start := time.Now()
		tp, ok := src.(timingPlugin)
		if !ok {
			fatalf("这个插件不支持 -profile")
		}
		var err error
		g, timing, err = tp.IndexWithTiming(context.Background(), abs)
		elapsed = time.Since(start)
		if err != nil {
			fatalf("%v", err)
		}
		source = "诊断模式"
	} else {
		var err error
		g, source, elapsed, saveDur, info, err = loadOrIndex(abs, *rebuild, src)
		if err != nil {
			fatalf("%v", err)
		}
	}

	printStats(g, source, elapsed, saveDur, &info)
	if *profile {
		printTiming(timing)
	}

	if *jsonOut != "" {
		if err := writeJSON(*jsonOut, g); err != nil {
			fatalf("写 JSON 失败: %v", err)
		}
		fmt.Fprintf(os.Stderr, "\nJSON → %s\n", *jsonOut)
	}
	if *dotOut != "" {
		if err := os.WriteFile(*dotOut, []byte(schema.PackageDOT(g)), 0o644); err != nil {
			fatalf("写 DOT 失败: %v", err)
		}
		fmt.Fprintf(os.Stderr, "DOT  → %s\n", *dotOut)
	}
}

// runArch 把架构骨架打到标准输出。
//
// 给 Agent 用的入口：大模型看不了图，但读得了文本，就能回答「分几层、哪些模块在哪层、
// 谁依赖谁、哪里有环」。只写标准输出、不落任何文件，调用方想存自己重定向。
// 和页面上画的是同一份骨架，也会读仓库里的 .fathom/architecture.yaml 标注。
func runArch(args []string) {
	fs := flag.NewFlagSet("arch", flag.ExitOnError)
	var (
		repo    = fs.String("repo", ".", "仓库路径")
		jsonOut = fs.Bool("json", false, "输出 JSON（给程序读），默认输出文本")
		pkgs    = fs.Bool("pkgs", false, "列出每个模块的全部包，以及每个包所在的层")
		layers  = fs.String("layers", "", "分层规则：留空是从基础往上数（默认），entry 是从入口往下数（试验）")
	)
	if err := fs.Parse(args); err != nil {
		fatalf("%v", err)
	}
	abs, err := filepath.Abs(*repo)
	if err != nil {
		fatalf("解析仓库路径失败: %v", err)
	}
	src, err := pickPlugin(abs)
	if err != nil {
		fatalf("%v", err)
	}
	// 只看工作区的图，不需要基线：架构是当前长什么样，和改了什么无关
	g, _, _, _, _, err := loadOrIndex(abs, false, src)
	if err != nil {
		fatalf("%v", err)
	}
	if *layers != "" && *layers != string(arch.LayerFromEntry) {
		fatalf("-layers 只能是 entry（从入口往下数，试验）")
	}
	a := view.ArchitectureWith(abs, g, arch.LayerMode(*layers))
	stale := view.StaleAnnotations(abs, a)
	if *jsonOut {
		out, err := json.MarshalIndent(view.ArchReport{
			Architecture: a, Packages: view.PackageBands(a), Repo: abs, Lang: g.Lang, Module: g.Module, Stale: stale,
		}, "", "  ")
		if err != nil {
			fatalf("编码 JSON 失败: %v", err)
		}
		fmt.Println(string(out))
		return
	}
	fmt.Print(view.ArchitectureText(a, view.ArchTextOptions{
		Repo: abs, Lang: g.Lang, Module: g.Module, WithPackages: *pkgs, Stale: stale,
	}))
}

// printTiming 拆出「驱动」「类型检查」「建图」三段，
// 用来判断增量索引到底有没有必要。
func printTiming(t goplugin.Timing) {
	fmt.Printf("\n分阶段\n")
	fmt.Printf("  冷启动          %v\n", t.Cold.Round(time.Millisecond))
	fmt.Printf("  热启动          %v   ← 最接近保存后重算\n", t.Warm.Round(time.Millisecond))
	fmt.Printf("    go list       %v   （固定开销，占热启动 %.0f%%）\n",
		t.Driver.Round(time.Millisecond), pct(t.Driver, t.Warm))
	fmt.Printf("    解析+类型检查 %v\n", (t.Warm - t.Driver).Round(time.Millisecond))
	fmt.Printf("    建图          %v\n", t.Build.Round(time.Millisecond))
	fmt.Printf("  全依赖图        %v   （NeedDeps，供对比）\n", t.WithDeps.Round(time.Millisecond))
}

func pct(part, total time.Duration) float64 {
	if total <= 0 {
		return 0
	}
	return float64(part) / float64(total) * 100
}

func printStats(g *schema.Graph, source string, elapsed, saveDur time.Duration, info *git.Info) {
	nodeByKind := map[schema.NodeKind]int{}
	edgeByKind := map[schema.EdgeKind]int{}
	pkgs, external := 0, 0

	for _, n := range g.Nodes {
		nodeByKind[n.Kind]++
		if n.Kind == schema.KindPackage {
			pkgs++
			if n.External {
				external++
			}
		}
	}
	for _, e := range g.Edges {
		edgeByKind[e.Kind]++
	}

	fmt.Printf("仓库   %s\n", g.Root)
	fmt.Printf("模块   %s\n", g.Module)
	fmt.Printf("来源   %s", source)
	if info.IsRepo {
		state := "工作区干净"
		if !info.Clean {
			state = "工作区有改动"
		}
		fmt.Printf("（%s，HEAD %.8s）", state, info.Head)
	}
	fmt.Println()
	fmt.Printf("包     %d（外部 %d）\n", pkgs, external)
	fmt.Printf("文件   %d\n", nodeByKind[schema.KindFile])
	fmt.Printf("节点   %d\n", len(g.Nodes))
	for _, k := range []schema.NodeKind{
		schema.KindFile, schema.KindPackage, schema.KindType,
		schema.KindFunc, schema.KindMethod,
	} {
		fmt.Printf("  %-8s %d\n", k, nodeByKind[k])
	}
	fmt.Printf("边     %d\n", len(g.Edges))
	for _, k := range []schema.EdgeKind{
		schema.EdgeContains, schema.EdgeImports,
		schema.EdgeCalls, schema.EdgeReferences,
	} {
		fmt.Printf("  %-11s %d\n", k, edgeByKind[k])
	}

	if source == "缓存命中" {
		fmt.Printf("\n加载   %v\n", elapsed.Round(time.Millisecond))
	} else {
		fmt.Printf("\n索引   %v\n", elapsed.Round(time.Millisecond))
		if saveDur > 0 {
			fmt.Printf("写入   %v\n", saveDur.Round(time.Millisecond))
		}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		fmt.Printf("内存   堆 %s\n", human(ms.HeapInuse))
	}
}

func human(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "fathomctl: "+format+"\n", args...)
	os.Exit(1)
}

// runDiff 比较 HEAD 快照和当前工作区，输出结构层面的变化。
//
// 基线来自索引时存下的 commit 快照。没有基线就明确提示怎么建，
// 不做「临时索引一个 HEAD」这种隐式兜底——那会让用户误以为结果可信。
func runDiff(args []string) {
	fs := flag.NewFlagSet("diff", flag.ExitOnError)
	var (
		repo    = fs.String("repo", ".", "仓库路径")
		jsonOut = fs.String("json", "", "把比较结果写成 JSON 到指定文件")
		baseRef = fs.String("base", "", "基线 ref，默认 HEAD")
		target  = fs.String("target", "", "目标 ref，默认工作区")
	)
	if err := fs.Parse(args); err != nil {
		fatalf("%v", err)
	}

	abs, err := filepath.Abs(*repo)
	if err != nil {
		fatalf("解析仓库路径失败: %v", err)
	}
	src, err := pickPlugin(abs)
	if err != nil {
		fatalf("%v", err)
	}

	var (
		baseGraph, targetGraph *schema.Graph
		baseLabel, targetLabel string
		indexDur               time.Duration
	)

	if *baseRef != "" || *target != "" {
		// 两个版本对比：两边都用临时 worktree 检出，完全不碰当前工作区。
		// 预判 PR 就是这条路径。
		start := time.Now()
		baseGraph, baseLabel, err = graphAtRef(abs, *baseRef, src)
		if err != nil {
			fatalf("%v", err)
		}
		targetGraph, targetLabel, err = graphAtRef(abs, *target, src)
		if err != nil {
			fatalf("%v", err)
		}
		indexDur = time.Since(start)
	} else {
		info := git.Inspect(abs)
		if !info.IsRepo {
			fatalf("%s 不是 git 仓库，没有基线可比", abs)
		}

		st, err := store.Open(abs, src.Lang())
		if err != nil {
			fatalf("%v", err)
		}
		defer st.Close()

		var ok bool
		baseGraph, ok, err = st.Load(store.KindCommit, info.Head)
		if err != nil {
			fatalf("%v", err)
		}
		if !ok {
			fatalf("没有 HEAD 的基线快照。\n" +
				"先在工作区干净时跑一次 fathomctl -repo <路径> 建立基线，再来比较。\n" +
				"或者用 -base/-target 指定两个版本。")
		}
		baseLabel = "HEAD " + shortHash(info.Head)

		start := time.Now()
		targetGraph, err = index.Build(context.Background(), src, abs)
		if err != nil {
			fatalf("%v", err)
		}
		indexDur = time.Since(start)
		targetLabel = "工作区"
	}

	r := diff.Compare(baseGraph, targetGraph, baseLabel, targetLabel)

	if *jsonOut != "" {
		r.SortForJSON()
		if err := writeJSON(*jsonOut, r); err != nil {
			fatalf("写 JSON 失败: %v", err)
		}
		fmt.Fprintf(os.Stderr, "JSON → %s\n", *jsonOut)
	}

	fmt.Print(diff.Render(r))
	fmt.Fprintf(os.Stderr, "索引工作区 %v\n", indexDur.Round(time.Millisecond))
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// loadOrIndex 取工作区的图：优先读缓存，没有就重新索引并落盘。
// 返回图、来路（「缓存命中」或「重新索引」）和各段耗时，给诊断输出用。
func loadOrIndex(abs string, force bool, src index.Source) (*schema.Graph, string, time.Duration, time.Duration, git.Info, error) {
	res, err := snapshot.New(src).Worktree(abs, force)
	if err != nil {
		return nil, "", 0, 0, git.Inspect(abs), err
	}
	return res.Graph, res.Source, res.Elapsed, res.SaveDur, res.Info, nil
}

// runView 生成自包含的 HTML 交互原型。
//
// 有 HEAD 基线时顺带把结构变化叠在地图上，所以能直接看出「改动落在哪」。
func runView(args []string) {
	fs := flag.NewFlagSet("view", flag.ExitOnError)
	var (
		repo    = fs.String("repo", ".", "仓库路径")
		out     = fs.String("out", "fathom.html", "输出的 HTML 文件")
		baseRef = fs.String("base", "", "基线 ref，默认 HEAD")
		target  = fs.String("target", "", "目标 ref，默认工作区")
	)
	if err := fs.Parse(args); err != nil {
		fatalf("%v", err)
	}

	abs, err := filepath.Abs(*repo)
	if err != nil {
		fatalf("解析仓库路径失败: %v", err)
	}
	src, err := pickPlugin(abs)
	if err != nil {
		fatalf("%v", err)
	}

	var (
		g                 *schema.Graph
		r                 *diff.Result
		changes           []git.FileChange
		base              string // 归一后的基线 ref，空的按 HEAD 算
		source            string
		elapsed, indexDur time.Duration
	)

	if *baseRef != "" || *target != "" {
		// 跨版本对比：两边都走临时 worktree，不碰工作区
		start := time.Now()
		var baseGraph *schema.Graph
		var targetLabel string
		fork, forkLabel, ferr := snapshot.Fork(abs, *baseRef, *target)
		if ferr != nil {
			fatalf("%v", ferr)
		}
		baseGraph, _, err = graphAtRef(abs, fork, src)
		if err != nil {
			fatalf("%v", err)
		}
		g, targetLabel, err = graphAtRef(abs, *target, src)
		if err != nil {
			fatalf("%v", err)
		}
		indexDur = time.Since(start)
		source = "两个版本对比"
		r = diff.Compare(baseGraph, g, forkLabel, targetLabel)
		base = fork
		changes, err = git.Changes(abs, base, *target)
		if err != nil {
			fatalf("列变更文件失败: %v", err)
		}
	} else {
		var info git.Info
		g, source, elapsed, _, info, err = loadOrIndex(abs, false, src)
		if err != nil {
			fatalf("%v", err)
		}
		if info.IsRepo {
			if st, err := store.Open(abs, src.Lang()); err == nil {
				if base, ok, _ := st.Load(store.KindCommit, info.Head); ok {
					r = diff.Compare(base, g, "HEAD "+shortHash(info.Head), "工作区")
				}
				st.Close()
			}
			base = "HEAD"
			if changes, err = git.Changes(abs, base, ""); err != nil {
				fatalf("列变更文件失败: %v", err)
			}
		}
	}

	html, err := view.Render(abs, g, r, view.Options{Changes: changes, BaseRef: base})
	if err != nil {
		fatalf("%v", err)
	}
	if err := os.WriteFile(*out, []byte(html), 0o644); err != nil {
		fatalf("写 HTML 失败: %v", err)
	}

	fmt.Printf("页面   %s\n", *out)
	if indexDur > 0 {
		fmt.Printf("耗时   %v\n", indexDur.Round(time.Millisecond))
	} else {
		fmt.Printf("来源   %s（%v）\n", source, elapsed.Round(time.Millisecond))
	}
	if r != nil && !r.Empty() {
		fmt.Printf("变更   %d 个符号 / %d 条边\n", len(r.Nodes), len(r.Edges))
	} else {
		fmt.Printf("变更   无\n")
	}
}

// graphAtRef 返回某个 ref 当时的图和展示用的标签。按 commit 缓存，第二次起直接读库。
func graphAtRef(repo, ref string, src index.Source) (*schema.Graph, string, error) {
	g, _, err := snapshot.New(src).AtRef(repo, ref)
	if err != nil {
		return nil, "", err
	}
	label := ref
	if label == "" {
		label = "HEAD"
	}
	return g, label, nil
}

// runServe 起一个本地服务，页面和文件都从它拿。
//
// 服务不绑仓库：仓库和对比的两端都写在 URL 里（/?repo=&base=&target=），
// 不带 repo 就是选仓库的首页。只监听回环地址，这个服务读的是本地代码。
func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	var (
		repo    = fs.String("repo", "", "直接打开这个仓库；不给就进选仓库的首页")
		addr    = fs.String("addr", "127.0.0.1:8899", "监听地址")
		baseRef = fs.String("base", "", "默认基线 ref，默认 HEAD；页面可以用 ?base= 换")
		target  = fs.String("target", "", "默认目标 ref，默认工作区")
	)
	if err := fs.Parse(args); err != nil {
		fatalf("%v", err)
	}
	// -repo 是可选的：给了就直接打开它，没给就进选仓库的首页
	var defRepo string
	if *repo != "" {
		var err error
		defRepo, err = filepath.Abs(*repo)
		if err != nil {
			fatalf("解析仓库路径失败: %v", err)
		}
	}

	srv := server.New(pickPlugin)
	srv.Version, srv.Addr = currentBuild().label(), *addr
	srv.Langs = registered()
	srv.PickAuto = pickPluginAuto
	srv.DefaultRepo, srv.DefaultBase, srv.DefaultTarget = defRepo, *baseRef, *target
	// 启动目录记下来，首页上当「当前目录」候选
	srv.StartDir, _ = os.Getwd()

	if dir, err := store.CacheDir(); err == nil {
		fmt.Printf("缓存   %s（%s）\n", dir, store.HumanSize(store.DirSize(dir)))
	}
	fmt.Printf("版本   %s\n", currentBuild().label())
	fmt.Printf("首页   http://%s/\n", *addr)
	if defRepo != "" {
		q := url.Values{}
		q.Set("repo", defRepo)
		if *baseRef != "" {
			q.Set("base", *baseRef)
		}
		if *target != "" {
			q.Set("target", *target)
		}
		fmt.Printf("打开   http://%s/?%s\n", *addr, q.Encode())
	}
	fmt.Printf("停止   Ctrl-C\n")
	if err := http.ListenAndServe(*addr, srv.Handler()); err != nil {
		fatalf("启动服务失败: %v", err)
	}
}

// runCache 管缓存：看有哪些、多大，以及删。
//
// 缓存里只有索引，删了下次重建，所以 clean 不做二次确认。
func runCache(args []string) {
	if len(args) == 0 {
		fatalf("用法: fathomctl cache list  |  fathomctl cache clean [--repo 路径 | --all]")
	}
	dir, err := store.CacheDir()
	if err != nil {
		fatalf("%v", err)
	}
	switch args[0] {
	case "list":
		entries, err := store.Entries()
		if err != nil {
			fatalf("%v", err)
		}
		fmt.Printf("缓存   %s   共 %s", dir, store.HumanSize(store.DirSize(dir)))
		fmt.Println()
		if len(entries) == 0 {
			fmt.Println("（还没有缓存）")
			return
		}
		cacheDir, _ := store.CacheDir()
		for _, e := range entries {
			name, path, state := "（未登记）", "", ""
			if e.Path != "" {
				name, path = filepath.Base(e.Path), e.Path
				if _, err := os.Stat(e.Path); err != nil {
					state = "   （目录已不存在）"
				}
			}
			snaps := "无库"
			for _, lang := range e.Langs {
				commit, work := store.SnapshotsAt(filepath.Join(cacheDir, e.Key, lang+".db"), lang)
				snaps = fmt.Sprintf("%s 提交%d 工作区%d  ", lang, commit, work)
			}
			when := ""
			if e.LastUsed > 0 {
				when = ago(e.LastUsed)
			}
			fmt.Printf("  %-28s %7s   %-26s %-8s %s%s", name, store.HumanSize(e.Size), snaps, when, path, state)
			fmt.Println()
		}
	case "clean":
		fs := flag.NewFlagSet("cache clean", flag.ExitOnError)
		repo := fs.String("repo", "", "只删这个仓库的缓存")
		all := fs.Bool("all", false, "删掉全部缓存")
		if err := fs.Parse(args[1:]); err != nil {
			fatalf("%v", err)
		}
		switch {
		case *all:
			if err := store.CleanAll(); err != nil {
				fatalf("%v", err)
			}
			fmt.Printf("已删除全部缓存: %s\n", dir)
		case *repo != "":
			abs, err := filepath.Abs(*repo)
			if err != nil {
				fatalf("%v", err)
			}
			if err := store.Clean(abs); err != nil {
				fatalf("%v", err)
			}
			fmt.Printf("已删除 %s 的缓存\n", abs)
		default:
			fatalf("指定 --repo <路径> 或 --all")
		}
	default:
		fatalf("未知的 cache 子命令: %s", args[0])
	}
}

func ago(unix int64) string {
	d := time.Since(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}
