// Command fathomctl 是 fathom 的命令行入口。
//
// 不带参数显示总览；每个命令的参数说明和例子用 fathomctl <命令> -help 看。
// 帮助文字和参数定义都在 usage.go 的一张表里，总览和各个命令的帮助都从那里读。
// index 给一个仓库建索引，把图存进用户缓存目录的 SQLite，下次能直接读。
// 语言由插件认领（go.mod、package.json……），认不出就在 .fathom/config.yaml 里写 lang。
//
//	diff 子命令比较 HEAD 快照和当前工作区，输出结构层面的变化。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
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
	os.Exit(dispatch(os.Args[1:], os.Stdout, os.Stderr))
}

func runIndex(args []string) {
	fs := newFlagSet(indexCommand)
	mustParse(indexCommand, fs, args)
	repo, jsonOut, dotOut := flagStr(fs, "repo"), flagStr(fs, "json"), flagStr(fs, "dot")
	profile, rebuild, cpuProf := flagBool(fs, "profile"), flagBool(fs, "rebuild"), flagStr(fs, "cpuprofile")
	if cpuProf != "" {
		f, err := os.Create(cpuProf)
		if err != nil {
			fatalf("创建 profile 文件失败: %v", err)
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			fatalf("开启 CPU 采样失败: %v", err)
		}
		defer pprof.StopCPUProfile()
	}

	abs, err := filepath.Abs(repo)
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
	if profile {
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
		g, source, elapsed, saveDur, info, err = loadOrIndex(abs, rebuild, src)
		if err != nil {
			fatalf("%v", err)
		}
	}

	printStats(g, source, elapsed, saveDur, &info)
	if profile {
		printTiming(timing)
	}

	if jsonOut != "" {
		if err := writeJSON(jsonOut, g); err != nil {
			fatalf("写 JSON 失败: %v", err)
		}
		fmt.Fprintf(os.Stderr, "\nJSON → %s\n", jsonOut)
	}
	if dotOut != "" {
		if err := os.WriteFile(dotOut, []byte(schema.PackageDOT(g)), 0o644); err != nil {
			fatalf("写 DOT 失败: %v", err)
		}
		fmt.Fprintf(os.Stderr, "DOT  → %s\n", dotOut)
	}
}

// runArch 把架构骨架打到标准输出。
//
// 给 Agent 用的入口：大模型看不了图，但读得了文本，就能回答「分几层、哪些模块在哪层、
// 谁依赖谁、哪里有环」。只写标准输出、不落任何文件，调用方想存自己重定向。
// 和页面上画的是同一份骨架，也会读仓库里的 .fathom/architecture.yaml 标注。
// -pin-entries 是旧排法（入口固定在第 0 层），默认关着；只影响架构图怎么算，不影响索引。
func runArch(args []string) {
	fs := newFlagSet(archCommand)
	mustParse(archCommand, fs, args)
	jsonOut, pkgs, pin := flagBool(fs, "json"), flagBool(fs, "pkgs"), flagBool(fs, "pin-entries")
	abs, err := filepath.Abs(flagStr(fs, "repo"))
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
	a := view.ArchitectureWith(abs, g, arch.Options{PinEntries: pin})
	stale := view.StaleAnnotations(abs, a)
	if jsonOut {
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
		Repo: abs, Lang: g.Lang, Module: g.Module, WithPackages: pkgs, Stale: stale, PinEntries: pin,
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

// runDiff 比较两个版本，输出结构层面的变化。
//
// 两端怎么解析和页面完全一致（见 snapshot.Loader.Compare）：只带 -base 时目标是工作区，
// 都不带时是 HEAD 对工作区，基线一律取分叉点而不是 base 的 tip。
// 开头那句「谁跟谁比」和后面的清单都由 diff.Render 按后端给的标签来写，这里不另写一套。
func runDiff(args []string) {
	fs := newFlagSet(diffCommand)
	mustParse(diffCommand, fs, args)
	baseRef, target, err := diffEnds(fs)
	if err != nil {
		usageFail(diffCommand, "%v", err)
	}

	abs, err := filepath.Abs(flagStr(fs, "repo"))
	if err != nil {
		fatalf("解析仓库路径失败: %v", err)
	}
	start := time.Now()
	cmp, err := compareAt(abs, baseRef, target)
	if err != nil {
		fatalf("%v", err)
	}
	r := cmp.Diff

	if jsonOut := flagStr(fs, "json"); jsonOut != "" {
		r.SortForJSON()
		if err := writeJSON(jsonOut, r); err != nil {
			fatalf("写 JSON 失败: %v", err)
		}
		fmt.Fprintf(os.Stderr, "JSON → %s\n", jsonOut)
	}

	fmt.Print(diff.Render(r))
	fmt.Fprintf(os.Stderr, "准备对比 %v\n", time.Since(start).Round(time.Millisecond))
}

// compareAt 按命令行的 base、target 准备好一次对比，给 runDiff 和测试共用。
//
// 只负责把参数翻译成和页面一样的调用；两端怎么解析由 snapshot 决定。
// 基线或目标建不起来时返回的就是给人看的原因，不夹带 git 的原始报错。
func compareAt(repo, base, target string) (*snapshot.Comparison, error) {
	ld, _, err := newLoader(repo)
	if err != nil {
		return nil, err
	}
	cmp, err := compareWith(ld, repo, base, target)
	if err != nil {
		return nil, err
	}
	if !cmp.IsRepo {
		return nil, fmt.Errorf("%s 不是 git 仓库，没有基线可比", repo)
	}
	return cmp, nil
}

// compareWith 走和页面同一条解析（见 snapshot.Loader.Compare），diff 和导出的 HTML 共用。
// 哪一端建不起来都返回后端给人看的原因，含「不是 git 仓库，没有暂存区」；不是 git 仓库、又没带暂存区的不算错。
func compareWith(ld *snapshot.Loader, repo, base, target string) (*snapshot.Comparison, error) {
	cmp, err := ld.Compare(repo, base, target)
	if err != nil {
		return nil, err
	}
	if cmp.CompareError != "" {
		return nil, errors.New(cmp.CompareError)
	}
	if cmp.BaselineError != "" {
		return nil, errors.New(cmp.BaselineError)
	}
	return cmp, nil
}

// diffEnds 把 diff 的参数翻译成对比的两端，并挡住说不通的组合。
//
// 两个开关都不带就是全部未提交的改动，和原来一样。-staged 是「将要提交的内容和最近一次提交比」，
// 等于 -target index；-unstaged 是「工作区和暂存区比」，等于 -base index。
// index 是后端定的保留值（git.IndexRef），表示暂存区；两端怎么按它建图、「谁跟谁比」怎么写都由后端决定。
// 开关和 -base、-target 是同一件事的两种写法，一起给就不知道该听谁的，所以直接报错，并说清该用哪个。
func diffEnds(fs *flag.FlagSet) (base, target string, err error) {
	base, target = flagStr(fs, "base"), flagStr(fs, "target")
	staged, unstaged := flagBool(fs, "staged"), flagBool(fs, "unstaged")
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	both := given["base"] || given["target"]
	switch {
	case staged && unstaged:
		return "", "", errors.New("-staged 和 -unstaged 不能一起用：-staged 是将要提交的内容和最近一次提交比，" +
			"-unstaged 是工作区和暂存区比。想看全部未提交的改动，两个都不带")
	case staged && both:
		return "", "", errors.New("-staged 不能和 -base、-target 一起用：它等于 -target index，基线固定是最近一次提交。" +
			"要和别的版本比就不带 -staged，把 index 写在要表示暂存区的那一端")
	case unstaged && both:
		return "", "", errors.New("-unstaged 不能和 -base、-target 一起用：它等于 -base index，目标固定是工作区。" +
			"要和别的版本比就不带 -unstaged，把 index 写在要表示暂存区的那一端")
	case staged:
		target = git.IndexRef
	case unstaged:
		base = git.IndexRef
	}
	return base, target, nil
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
// 对比的两端和 serve、diff 走同一条解析（见 compareWith）：-base、-target 可以写 index，表示暂存区；
// 都不带就是最近一次提交对工作区。有基线时把结构变化和文件级的变更叠在地图上，所以能直接看出「改动落在哪」。
func runView(args []string) {
	fs := newFlagSet(viewCommand)
	mustParse(viewCommand, fs, args)
	out, baseRef, target := flagStr(fs, "out"), flagStr(fs, "base"), flagStr(fs, "target")

	abs, err := filepath.Abs(flagStr(fs, "repo"))
	if err != nil {
		fatalf("解析仓库路径失败: %v", err)
	}
	ld, _, err := newLoader(abs)
	if err != nil {
		fatalf("%v", err)
	}
	start := time.Now()
	cmp, err := compareWith(ld, abs, baseRef, target)
	if err != nil {
		fatalf("%v", err)
	}
	// 文件级的变更和服务里取的是同一份（见 server 的 load）
	var changes []git.FileChange
	if cmp.BaseRef != "" {
		if changes, err = git.Changes(abs, cmp.BaseRef, cmp.TargetRef); err != nil {
			fatalf("列变更文件失败: %v", err)
		}
	}
	html, err := view.Render(abs, cmp.Graph, cmp.Diff, view.Options{
		Changes: changes, BaseRef: cmp.BaseRef, TargetRef: cmp.TargetRef,
	})
	if err != nil {
		fatalf("%v", err)
	}
	if err := os.WriteFile(out, []byte(html), 0o644); err != nil {
		fatalf("写 HTML 失败: %v", err)
	}

	fmt.Printf("页面   %s\n", out)
	fmt.Printf("耗时   %v\n", time.Since(start).Round(time.Millisecond))
	if cmp.Diff != nil && !cmp.Diff.Empty() {
		fmt.Printf("变更   %d 个符号 / %d 条边\n", len(cmp.Diff.Nodes), len(cmp.Diff.Edges))
	} else {
		fmt.Printf("变更   无\n")
	}
}

// runServe 起一个本地服务，页面和文件都从它拿。
//
// 服务不绑仓库：仓库和对比的两端都写在 URL 里（/?repo=&base=&target=），
// 不带 repo 就是选仓库的首页。只监听回环地址，这个服务读的是本地代码。
func runServe(args []string) {
	fs := newFlagSet(serveCommand)
	mustParse(serveCommand, fs, args)
	o := optionsFrom(fs)
	// -repo 是可选的：给了就直接打开它，没给就进选仓库的首页
	if o.repo != "" {
		abs, err := filepath.Abs(o.repo)
		if err != nil {
			fatalf("解析仓库路径失败: %v", err)
		}
		o.repo = abs
	}

	srv := server.New(pickPlugin)
	srv.Version, srv.Addr = currentBuild().label(), o.addr
	srv.Langs = registered()
	srv.PickAuto = pickPluginAuto
	srv.DefaultRepo, srv.DefaultBase, srv.DefaultTarget = o.repo, o.base, o.target
	srv.PinEntries = o.pin
	// 启动目录记下来，首页上当「当前目录」候选
	srv.StartDir, _ = os.Getwd()

	if dir, err := store.CacheDir(); err == nil {
		fmt.Printf("缓存   %s（%s）\n", dir, store.HumanSize(store.DirSize(dir)))
	}
	fmt.Printf("版本   %s\n", currentBuild().label())
	fmt.Printf("首页   http://%s/\n", o.addr)
	if o.repo != "" {
		fmt.Printf("打开   %s\n", pageURL(o))
	}
	fmt.Printf("停止   Ctrl-C\n")
	if err := http.ListenAndServe(o.addr, srv.Handler()); err != nil {
		fatalf("启动服务失败: %v", err)
	}
}

// runCache 管缓存：看有哪些、多大，以及删。
//
// 缓存里只有索引，删了下次重建，所以 clean 不做二次确认。
func runCache(args []string) {
	// 参数里带着要看帮助的词就不往下走了：cache -help、cache clean -help 都显示 cache 的详细帮助
	for _, a := range args {
		if isHelpWord(a) {
			cacheCommand.help(os.Stdout)
			return
		}
	}
	if len(args) == 0 {
		usageFail(cacheCommand, "cache 后面要写 list（看缓存）或 clean（删缓存）")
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
			// 一种语言一段：几份提交快照、几份工作区快照、是哪一版规则生成的
			snaps := ""
			for _, lang := range e.Langs {
				stat := store.SnapshotsAt(filepath.Join(cacheDir, e.Key, lang+".db"))
				part := fmt.Sprintf("%s 提交%d 工作区%d", lang, stat.Commit, stat.Worktree)
				if len(stat.Rules) > 0 {
					vers := make([]string, 0, len(stat.Rules))
					for _, v := range stat.Rules {
						vers = append(vers, fmt.Sprint(v))
					}
					part += " 规则" + strings.Join(vers, ",")
				}
				snaps += part + "  "
			}
			if snaps == "" {
				snaps = "无库"
			}
			when := ""
			if e.LastUsed > 0 {
				when = ago(e.LastUsed)
			}
			fmt.Printf("  %-28s %7s   %-24s %-8s %s%s", name, store.HumanSize(e.Size), snaps, when, path, state)
			fmt.Println()
		}
	case "clean":
		fs := newFlagSet(cacheCleanCommand)
		mustParse(cacheCleanCommand, fs, args[1:])
		repo, all := flagStr(fs, "repo"), flagBool(fs, "all")
		switch {
		case all:
			if err := store.CleanAll(); err != nil {
				fatalf("%v", err)
			}
			fmt.Printf("已删除全部缓存: %s\n", dir)
		case repo != "":
			abs, err := filepath.Abs(repo)
			if err != nil {
				fatalf("%v", err)
			}
			if err := store.Clean(abs); err != nil {
				fatalf("%v", err)
			}
			fmt.Printf("已删除 %s 的缓存\n", abs)
		default:
			usageFail(cacheCommand, "cache clean 要说明删哪个仓库的缓存，或者用 -all 删全部")
		}
	default:
		usageFail(cacheCommand, "cache 没有「%s」这个用法", args[0])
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
