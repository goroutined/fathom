package main

// 命令的帮助文字和参数定义都在这一张表里。总览、每个命令的详细帮助、参数写错时的提示
// 都从表里读：同一段话只写一遍，改一处就够。表也管分发：main 按第一个词找到命令，交给它。
//
// 每个命令的详细帮助固定四段：它是做什么的、完整写法、参数、例子，后面可以再跟一段说明。

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// prog 是帮助和提示里写的程序名。不取 os.Args[0]：go run 起出来的名字是临时目录里的一长串路径。
const prog = "fathomctl"

// usageExit 是「命令或参数没写对」的退出码，和「命令跑了但失败」的 1 分开。
const usageExit = 2

// defaultAddr 是地图服务默认的地址：start、serve、stop、status 不带 -addr 时都用它。
const defaultAddr = "127.0.0.1:8899"

// command 是一个命令：帮助里怎么说它、它有哪些参数、怎么执行。
type command struct {
	name     string     // 用户敲的命令名；cache 的两个子命令是 cache list、cache clean
	summary  string     // 总览里的一句话
	what     string     // 详细帮助的第一段：它是做什么的
	flags    []flagSpec // 参数，列出的顺序就是帮助里的顺序
	subs     []*command // 子命令，目前只有 cache 有
	examples []example
	notes    []string            // 「说明」里的话，可以没有
	run      func(args []string) // 执行函数，在 init 里挂上
}

// flagSpec 是一个参数：帮助里怎么写它，登记进 FlagSet 时用什么默认值。
type flagSpec struct {
	name    string // 参数名，不带横线
	value   string // 值的占位写法，例如 <仓库路径>；开关没有值，留空
	meaning string // 一句话说明，默认值也写在这里
	def     any    // 默认值：string 或 bool。要给值的参数必须写成字符串，没有默认值就写 def: ""；不写表示默认关着的开关
}

// shown 是这个参数在帮助里的写法：-repo <仓库路径>、-restart。默认打开的开关写成 -open=false，
// 因为用户要敲的就是这个。
func (f flagSpec) shown() string {
	if !f.isSwitch() {
		return "-" + f.name + " " + f.value
	}
	if f.def == true {
		return "-" + f.name + "=false"
	}
	return "-" + f.name
}

// isSwitch 说明这个参数是不是开关。要给值的参数必须把默认值写成字符串，哪怕默认值是空的：
// 漏写了就会被当成开关，所以这里直接报出来。
func (f flagSpec) isSwitch() bool {
	if f.def == nil {
		if f.value != "" {
			panic("参数 " + f.name + " 要给值，默认值要写成字符串；没有默认值就写 def: \"\"")
		}
		return true
	}
	_, ok := f.def.(bool)
	return ok
}

// example 是帮助里的一条例子：一条可以直接复制的完整命令，和它是做什么的。
type example struct {
	args string // fathomctl 后面的全部内容
	note string
}

var (
	flagBase   = flagSpec{name: "base", value: "<提交或分支>", meaning: "对比时的起点，也就是和谁比（默认 HEAD，最近一次提交）", def: ""}
	flagTarget = flagSpec{name: "target", value: "<提交或分支>", meaning: "对比时的终点，也就是改成了什么（默认工作区，包含还没提交的改动）", def: ""}
	flagAddr   = flagSpec{name: "addr", value: "<地址>", meaning: "服务地址（默认 127.0.0.1:8899）", def: defaultAddr}
	// indexNote 说明对比的两端可以写 index（暂存区）。diff、serve、start 的「说明」里是同一句话，只写一遍。
	indexNote = "-base、-target 里可以写 index，表示暂存区，也就是已经 git add 的改动（最近一次提交加上 add 过的，不含没 add 的新文件）。" +
		"仓库里真有一个叫 index 的分支或标签时，按那个引用算。"
	// pinNote 告诉用户服务起着的时候怎么切换排法。serve 和 start 的「说明」里是同一句话，只写一遍。
	pinNote = "服务起着的时候不用重启：页面地址里加上 pin=1（旧排法，入口固定在第 0 层）或 pin=0（不固定）就按这一次请求切换，" +
		"例如 http://127.0.0.1:8899/?repo=/path/to/repo&pin=1；地址里带了它就优先于 -pin-entries。"
	// flagPin 是排法的开关，arch、serve、start 都有。默认关着：入口不固定在第 0 层。
	flagPin = flagSpec{name: "pin-entries", meaning: "旧排法，默认关着。默认时入口（程序的起点）照普通规则排：被别的模块用到的入口往下沉，" +
		"同层的模块之间没有依赖线，代价是这样的入口看起来像公共库；带上它入口固定在第 0 层，被用到的入口也在最上面，" +
		"同层的模块之间可能还有依赖线。只影响架构图怎么算，不影响索引"}
)

// 例子里的路径统一写 /path/to/repo 这种形式，不带任何真实机器上的路径。
var (
	indexCommand = &command{
		name:    "index",
		summary: "只建索引，给后面的命令用",
		what: "给一个仓库建索引：把代码解析成图，存进缓存，再打印一份统计。一般不用单独跑，arch、diff、view 和地图服务" +
			"第一次用到时会自己建；要把整张图导出，或者排查索引为什么慢时才用它。",
		flags: []flagSpec{
			{name: "repo", value: "<仓库路径>", meaning: "索引哪个仓库。不给就是当前目录", def: "."},
			{name: "rebuild", meaning: "忽略缓存，强制重新索引"},
			{name: "json", value: "<文件>", meaning: "把整张图写成 JSON 到这个文件", def: ""},
			{name: "dot", value: "<文件>", meaning: "把包和包之间的依赖写成 DOT 文件（Graphviz 的画图格式）", def: ""},
			{name: "profile", meaning: "打印分阶段的耗时（冷启动、热启动、go list、建图），排查索引慢在哪儿时用"},
			{name: "cpuprofile", value: "<文件>", meaning: "把 CPU 采样写到这个文件，用 go tool pprof 看", def: ""},
		},
		examples: []example{
			{"index -repo /path/to/repo", "给这个仓库建索引，打印统计"},
			{"index -repo /path/to/repo -rebuild", "忽略缓存，重新索引"},
			{"-repo /path/to/repo", "不带命令名、直接写参数，和 fathomctl index -repo /path/to/repo 等效"},
		},
	}
	archCommand = &command{
		name:    "arch",
		summary: "层、模块、依赖、循环依赖，直接输出文本，不开浏览器",
		what: "把一个仓库的架构打印成文本：分几层、每层有哪些模块、模块之间谁依赖谁、哪些包被依赖得最多、" +
			"哪里有循环依赖。层是按模块算的：一个模块只占一层，没人依赖它的模块在第 0 层，数字越大越靠基础，" +
			"开头那一行写着这次用的排法。既不导入别的包、也没有别的包导入它的孤岛包不在任何层里，单独列一小节；" +
			"从入口走不到的模块也单独列一小节，跨目录互相依赖、拆不开的模块行尾带 [循环]，模块之间互相导入的环另列一小节。" +
			"只写标准输出，不落任何文件，想存下来自己重定向。",
		flags: []flagSpec{
			{name: "repo", value: "<仓库路径>", meaning: "看哪个仓库。不给就是当前目录", def: "."},
			{name: "json", meaning: "输出 JSON（给程序读），默认输出文本"},
			{name: "pkgs", meaning: "列出每个模块的全部包。一个模块只占一层，它的包都算在模块那一层" +
				"（不在任何层里的包单独标出来：未连到入口、孤岛包）"},
			flagPin,
		},
		examples: []example{
			{"arch -repo /path/to/repo", "打印层、模块、依赖、被依赖最多的包和循环依赖"},
			{"arch -json -repo /path/to/repo", "同一份内容的 JSON，给程序读"},
			{"arch -repo /path/to/repo -pin-entries", "换成旧排法（入口固定在第 0 层），和默认的对比"},
		},
	}
	diffCommand = &command{
		name:    "diff",
		summary: "输出哪些包变了，相当于预判一次提交",
		what: "比较两个版本，输出结构上的变化：哪些包变了、每个包里增删改了哪些符号、包之间的导入关系有什么变化。" +
			"提交或者发起合并之前跑一次，就知道这次改动落在了哪些模块。" +
			"不带开关是全部未提交的改动；-staged 只看已经 git add 的，-unstaged 只看还没 add 的。",
		flags: []flagSpec{
			{name: "repo", value: "<仓库路径>", meaning: "比较哪个仓库。不给就是当前目录", def: "."},
			flagBase,
			flagTarget,
			{name: "staged", meaning: "只看已暂存的：将要提交的内容和最近一次提交比，等于 -target index。提交以前检查一遍时用；不能和 -unstaged、-base、-target 一起用"},
			{name: "unstaged", meaning: "只看未暂存的：工作区和暂存区比，含没 add 的新文件，等于 -base index。不能和 -staged、-base、-target 一起用"},
			{name: "json", value: "<文件>", meaning: "把比较结果写成 JSON 到这个文件", def: ""},
		},
		examples: []example{
			{"diff -repo /path/to/repo", "全部未提交的改动：最近一次提交和工作区比"},
			{"diff -repo /path/to/repo -staged", "只看已经 git add 的：提交以前检查将要提交的内容"},
			{"diff -repo /path/to/repo -unstaged", "只看还没 add 的改动，含没 add 的新文件"},
			{"diff -repo /path/to/repo -base main -target feat/login", "main 和 feat/login 分叉之后的变化，相当于预判一次合并"},
		},
		notes: []string{indexNote},
	}
	viewCommand = &command{
		name:    "view",
		summary: "把地图导出成一个 HTML 文件",
		what: "把地图导出成一个自包含的 HTML 文件，双击就能看。文件里只有图，不能点开代码；" +
			"要能一路点到代码的页面，用 start。",
		flags: []flagSpec{
			{name: "repo", value: "<仓库路径>", meaning: "导出哪个仓库。不给就是当前目录", def: "."},
			{name: "out", value: "<文件>", meaning: "输出的 HTML 文件（默认 fathom.html）", def: "fathom.html"},
			flagBase,
			flagTarget,
		},
		examples: []example{
			{"view -repo /path/to/repo", "在当前目录生成 fathom.html"},
			{"view -repo /path/to/repo -base main -target feat/login -out /path/to/map.html", "把两个版本之间的改动标在图上，导出到指定的文件"},
		},
		notes: []string{indexNote},
	}
	serveCommand = &command{
		name:    "serve",
		summary: "前台运行，调试时用",
		what: "在前台运行地图服务，按 Ctrl-C 停止。它只把页面地址打印出来，要自己打开。" +
			"平时用 start 在后台起；调试，或者 Windows 上不支持后台启动时用它。",
		flags: []flagSpec{
			{name: "repo", value: "<仓库路径>", meaning: "直接打开这个仓库。不给就进首页，在页面上选", def: ""},
			flagAddr,
			flagBase,
			flagTarget,
			flagPin,
		},
		examples: []example{
			{"serve -repo /path/to/repo", "前台运行，打开它打印的地址"},
			{"serve -addr 127.0.0.1:9000", "换一个端口"},
		},
		notes: []string{indexNote, pinNote},
	}
	startCommand = &command{
		name:    "start",
		summary: "后台运行，并打开浏览器",
		what:    "在后台启动地图服务，并在浏览器里打开页面。服务不占着这个终端，用 stop 停。",
		flags: []flagSpec{
			{name: "repo", value: "<仓库路径>", meaning: "打开哪个仓库。不给就进首页，在页面上选", def: ""},
			flagAddr,
			flagBase,
			flagTarget,
			{name: "restart", meaning: "端口上已经有 fathom 自己的服务时，先停掉它，再换成当前这个版本；同一个版本也重启。" +
				"不带它时，版本相同就不重复启动，版本不同只提示、不动它"},
			{name: "open", meaning: "不自动打开浏览器", def: true},
			flagPin,
		},
		examples: []example{
			{"start -repo /path/to/repo", "打开这个仓库的架构图"},
			{"start -repo /path/to/repo -base main -target feat/login", "直接看这次改动"},
			{"start -restart -open=false", "重启后台服务，不弹浏览器"},
		},
		notes: []string{indexNote, pinNote, "Windows 上不支持后台启动，请用 serve。"},
	}
	stopCommand = &command{
		name:    "stop",
		summary: "停掉后台服务",
		what: "停掉后台的地图服务。只结束 fathom 自己的服务；端口上是别的程序时拒绝，不动任何进程。" +
			"没有服务在运行也不算错。",
		flags: []flagSpec{flagAddr},
		examples: []example{
			{"stop", "停掉默认地址 127.0.0.1:8899 上的服务"},
			{"stop -addr 127.0.0.1:9000", "停掉别的端口上的服务"},
		},
	}
	statusCommand = &command{
		name:    "status",
		summary: "在不在跑、哪个版本、地址",
		what:    "报告地图服务在不在跑、是哪个版本、进程号和地址。它只是一份报告，不管服务在不在都以成功退出。",
		flags:   []flagSpec{flagAddr},
		examples: []example{
			{"status", "看默认地址上的服务"},
			{"status -addr 127.0.0.1:9000", "看别的端口上的服务"},
		},
	}
	cacheListCommand = &command{
		name: "cache list",
		examples: []example{
			{"cache list", "缓存在哪、多大、每个仓库有多少快照、是哪一版规则生成的"},
		},
	}
	cacheCleanCommand = &command{
		name: "cache clean",
		flags: []flagSpec{
			{name: "repo", value: "<仓库路径>", meaning: "只删这个仓库的缓存", def: ""},
			{name: "all", meaning: "删掉全部缓存"},
		},
		examples: []example{
			{"cache clean -repo /path/to/repo", "删掉这个仓库的缓存"},
			{"cache clean -all", "删掉全部缓存"},
		},
	}
	cacheCommand = &command{
		name:    "cache",
		summary: "看缓存占了多少、清缓存",
		what:    "管索引缓存：看它在哪、占了多少，或者删掉它。缓存里只有索引，删了下次重建，所以不做二次确认。",
		subs:    []*command{cacheListCommand, cacheCleanCommand},
		notes: []string{
			"每种语言的快照后面跟着生成它的插件规则版本，就是「规则」后面的那个数。" +
				"语言插件改了规则，旧快照自动作废，下次用到时重建，不用手动清缓存。",
		},
	}
	upgradeCommand = &command{
		name:    "upgrade",
		summary: "更新到最新版本",
		what: "更新到最新版本：和 Go 模块代理上的最新版本比较，不一样就重装，并清空旧版本留下的索引缓存。" +
			"已经是最新的话，只花一次查询的时间。",
		flags: []flagSpec{
			{name: "check", meaning: "只报告有没有新版本，不安装"},
		},
		examples: []example{
			{"upgrade", "有新版本就重装"},
			{"upgrade -check", "只看有没有新版本，不安装"},
		},
		notes: []string{"源码构建的程序（go build、go run）没有版本号，upgrade 只说明这一点；它的更新方式是拉取代码后重新构建。"},
	}
	versionCommand = &command{
		name:    "version",
		summary: "当前是哪个版本",
		what:    "显示当前程序是哪个版本、怎么来的：用 go install 装的显示版本号，源码构建的显示提交和构建时间。",
		examples: []example{
			{"version", "当前是哪个版本"},
			{"-v", "和 fathomctl version 一样，写起来短"},
		},
	}
)

// commands 是全部命令，分发的范围就是这个表。
var commands = []*command{
	indexCommand, archCommand, diffCommand, viewCommand, serveCommand, startCommand,
	stopCommand, statusCommand, cacheCommand, upgradeCommand, versionCommand,
}

// 把每个命令接到它的执行函数上。写在 init 里，不写在表的初始化表达式里：
// 执行函数要读自己的那一项（拿参数表），互相引用，写成初始化表达式就是一个初始化环。
func init() {
	indexCommand.run = runIndex
	archCommand.run = runArch
	diffCommand.run = runDiff
	viewCommand.run = runView
	serveCommand.run = runServe
	startCommand.run = runStart
	stopCommand.run = runStop
	statusCommand.run = runStatus
	cacheCommand.run = runCache
	upgradeCommand.run = runUpgrade
	versionCommand.run = runVersionArgs
}

// overview 是总览的分组：想做什么，后面是能用上的命令。顺序就是显示的顺序。
var overview = []struct {
	goal string
	cmds []string
}{
	{"看架构", []string{"arch", "index"}},
	{"起地图服务", []string{"start", "status", "stop", "serve"}},
	{"对比两个版本", []string{"diff"}},
	{"导出", []string{"view"}},
	{"维护", []string{"cache", "upgrade", "version"}},
}

// commonTypos 是常见的写错，直接给出该用的完整命令。
var commonTypos = map[string]example{
	"restart": {"start -restart", "重启后台的地图服务，同一个版本也重启"},
	"run":     {"serve", "在前台运行地图服务"},
	"server":  {"serve", "在前台运行地图服务"},
}

// versionAliases 是 version 的另外几种写法。
var versionAliases = []string{"-v", "-version", "--version"}

// dispatch 认出第一个词是哪个命令，交给它。帮助、不认识的词、直接带 index 参数的旧写法
// 也在这里处理，所以总览和报错都能直接测，不用起真进程。
func dispatch(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpWord(args[0]) {
		printOverview(stdout)
		return 0
	}
	for _, alias := range versionAliases {
		if args[0] == alias {
			runVersion()
			return 0
		}
	}
	if c := findCommand(args[0]); c != nil {
		c.run(args[1:])
		return 0
	}
	// 旧写法：fathomctl -repo <路径>，和 fathomctl index -repo <路径> 等效
	if strings.HasPrefix(args[0], "-") && hasFlag(indexCommand, flagName(args[0])) {
		runIndex(args)
		return 0
	}
	unknownWord(stderr, args[0])
	return usageExit
}

// findCommand 按名字找命令。子命令不单独算：用户先敲 cache，再跟 list 或 clean。
func findCommand(name string) *command {
	for _, c := range commands {
		if c.name == name {
			return c
		}
	}
	return nil
}

// isHelpWord 判断一个词是不是在要帮助：help、-h、-help、--help 都算。
func isHelpWord(s string) bool {
	return s == "help" || s == "-h" || s == "-help" || s == "--help"
}

// flagName 取出一个写成参数的词的名字：-repo、--repo、-repo=x 都是 repo。
func flagName(word string) string {
	name, _, _ := strings.Cut(strings.TrimLeft(word, "-"), "=")
	return name
}

// spec 在这个命令的参数表里找一个参数，没有返回 nil。
func (c *command) spec(name string) *flagSpec {
	for i := range c.flags {
		if c.flags[i].name == name {
			return &c.flags[i]
		}
	}
	return nil
}

func hasFlag(c *command, name string) bool { return name != "" && c.spec(name) != nil }

// printOverview 打印总览：按想做什么分组，每个命令一句话。
func printOverview(w io.Writer) {
	fmt.Fprintln(w, "fathom：把代码仓库变成可下钻的架构地图")
	fmt.Fprintf(w, "\n用法：\n  %s <命令> [参数]\n", prog)
	fmt.Fprintln(w, "\n想做什么：")
	goalW, nameW := 0, 0
	for _, g := range overview {
		goalW = max(goalW, displayWidth(g.goal))
		for _, name := range g.cmds {
			nameW = max(nameW, displayWidth(name))
		}
	}
	for _, g := range overview {
		for i, name := range g.cmds {
			goal := ""
			if i == 0 {
				goal = g.goal
			}
			fmt.Fprintf(w, "  %s  %s  %s\n", pad(goal, goalW), pad(name, nameW), findCommand(name).summary)
		}
	}
	fmt.Fprintln(w, "\n看某个命令的详细用法，包括参数说明和完整命令的例子：")
	fmt.Fprintf(w, "  %s <命令> -help      例如  %s start -help（-h、--help 也可以）\n", prog, prog)
}

// help 打印一个命令的详细帮助。
func (c *command) help(w io.Writer) {
	fmt.Fprintf(w, "%s：%s\n\n", c.name, c.what)
	fmt.Fprintln(w, "完整写法：")
	for _, u := range c.usage() {
		fmt.Fprintf(w, "  %s %s\n", prog, u)
	}
	fmt.Fprintln(w, "\n参数：")
	c.printFlags(w)
	fmt.Fprintln(w, "\n例子：")
	twoColumns(w, "  ", exampleRows(c.allExamples()))
	for _, n := range c.notes {
		fmt.Fprintf(w, "\n说明：%s\n", n)
	}
}

// usage 是「完整写法」里的每一行：命令名加上全部参数。有子命令的只列子命令。
func (c *command) usage() []string {
	if len(c.subs) > 0 {
		var lines []string
		for _, s := range c.subs {
			lines = append(lines, s.usage()...)
		}
		return lines
	}
	line := c.name
	for _, f := range c.flags {
		line += " [" + f.shown() + "]"
	}
	return []string{line}
}

// printFlags 打印「参数」一段；有子命令的按子命令分组。
func (c *command) printFlags(w io.Writer) {
	if len(c.subs) > 0 {
		for _, s := range c.subs {
			if len(s.flags) == 0 {
				continue
			}
			fmt.Fprintf(w, "  %s：\n", s.name)
			twoColumns(w, "    ", flagRows(s.flags))
		}
		return
	}
	if len(c.flags) == 0 {
		fmt.Fprintln(w, "  这个命令没有参数。")
		return
	}
	twoColumns(w, "  ", flagRows(c.flags))
}

// allExamples 是这个命令的例子；有子命令的，把子命令的例子合在一起。
func (c *command) allExamples() []example {
	if len(c.subs) == 0 {
		return c.examples
	}
	var all []example
	for _, s := range c.subs {
		all = append(all, s.examples...)
	}
	return all
}

// withFlag 拼出一条带着某个参数的完整命令，用来说明「这个参数属于哪个命令」。
func (c *command) withFlag(name string) string {
	return prog + " " + c.name + " " + c.spec(name).shown()
}

func flagRows(flags []flagSpec) [][2]string {
	rows := make([][2]string, 0, len(flags))
	for _, f := range flags {
		rows = append(rows, [2]string{f.shown(), f.meaning})
	}
	return rows
}

func exampleRows(es []example) [][2]string {
	rows := make([][2]string, 0, len(es))
	for _, e := range es {
		// 说明前面加 #：整行复制到终端里，后面的字是注释，不会当成参数
		rows = append(rows, [2]string{prog + " " + e.args, "# " + e.note})
	}
	return rows
}

// twoColumns 把「左边一列、右边一段说明」的行对齐着写出来，汉字算两列宽。
func twoColumns(w io.Writer, indent string, rows [][2]string) {
	n := 0
	for _, r := range rows {
		n = max(n, displayWidth(r[0]))
	}
	for _, r := range rows {
		fmt.Fprintf(w, "%s%s   %s\n", indent, pad(r[0], n), r[1])
	}
}

// pad 在右边补空格到指定的列宽。
func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-displayWidth(s)))
}

// displayWidth 是一个字符串在终端里占的列数：汉字和全角标点算两列。
func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

// runeWidth 只认中文里会出现的宽字符。日文、韩文和表情符号不在这张表里，这里的帮助用不到。
func runeWidth(r rune) int {
	switch {
	case r >= 0x2E80 && r <= 0x303E, // 中文标点：「」、。
		r >= 0x3041 && r <= 0x33FF, // 假名和带圈数字
		r >= 0x3400 && r <= 0x4DBF,
		r >= 0x4E00 && r <= 0x9FFF, // 汉字
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0xFE30 && r <= 0xFE6F,
		r >= 0xFF00 && r <= 0xFF64, // 全角标点：，（）：
		r >= 0xFFE0 && r <= 0xFFE6:
		return 2
	}
	return 1
}

// newFlagSet 按帮助表登记一个命令的全部参数，顺序就是表里的顺序。
// 解析出错时不让 flag 包自己打印：它打的是按参数名排序的英文格式，统一由 parseFlags 处理。
func newFlagSet(c *command) *flag.FlagSet {
	fs := flag.NewFlagSet(c.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	for _, f := range c.flags {
		if f.isSwitch() {
			fs.Bool(f.name, f.def == true, f.meaning)
			continue
		}
		d, ok := f.def.(string)
		if !ok {
			panic("参数 " + f.name + " 的默认值只能是字符串或开关")
		}
		fs.String(f.name, d, f.meaning)
	}
	return fs
}

// flagStr 取一个字符串参数的值。这个命令没有这个参数是个编程错误：表里改了名字、
// 读的地方没跟着改。悄悄返回空字符串会让功能无声地失效，所以直接报出来。
func flagStr(fs *flag.FlagSet, name string) string {
	f := fs.Lookup(name)
	if f == nil {
		panic("命令 " + fs.Name() + " 没有 -" + name + " 这个参数")
	}
	return f.Value.String()
}

// flagBool 取一个开关参数的值。
func flagBool(fs *flag.FlagSet, name string) bool { return flagStr(fs, name) == "true" }

// parseFlags 解析一个命令的参数，并把两种不往下执行的情况处理好：
// 用户要看帮助（-h、-help），或者参数写错了。该打印的都写完了，返回 ok=false 和退出码。
// 帮助写到 out；写错的原因和这个命令的详细帮助写到 errw。
func parseFlags(out, errw io.Writer, c *command, fs *flag.FlagSet, args []string) (ok bool, code int) {
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		c.help(out)
		return false, 0
	case err != nil:
		fmt.Fprintf(errw, "fathomctl: %s\n\n", explainFlagError(err, c, fs))
		c.help(errw)
		return false, usageExit
	case fs.NArg() > 0:
		// 参数都用横线开头。多出来一个不带横线的词，多半是命令名或者路径写错了位置。
		fmt.Fprintf(errw, "fathomctl: %s\n\n", explainExtra(fs.Arg(0), c))
		c.help(errw)
		return false, usageExit
	}
	return true, 0
}

// mustParse 是 parseFlags 在真命令行里的用法：不用往下走时直接退出。
func mustParse(c *command, fs *flag.FlagSet, args []string) {
	if ok, code := parseFlags(os.Stdout, os.Stderr, c, fs, args); !ok {
		os.Exit(code)
	}
}

// usageFail 把一句原因和这个命令的详细帮助写到标准错误，以「没写对」的退出码结束。
func usageFail(c *command, format string, args ...any) {
	fmt.Fprintf(os.Stderr, "fathomctl: "+format+"\n\n", args...)
	c.help(os.Stderr)
	os.Exit(usageExit)
}

// explainFlagError 把 flag 包的报错翻成一句话：哪个参数、可能想写什么。
func explainFlagError(err error, c *command, fs *flag.FlagSet) string {
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "flag provided but not defined: "):
		word := strings.TrimPrefix(msg, "flag provided but not defined: ")
		if near := closestFlag(flagName(word), fs); near != "" {
			return fmt.Sprintf("%s 不认识参数 %s。你是不是想写 -%s？", c.name, word, near)
		}
		return fmt.Sprintf("%s 没有 %s 这个参数。", c.name, word)
	case strings.HasPrefix(msg, "flag needs an argument: "):
		word := strings.TrimPrefix(msg, "flag needs an argument: ")
		if f := c.spec(flagName(word)); f != nil {
			return fmt.Sprintf("参数 %s 后面要跟一个值：%s", word, f.shown())
		}
		return "参数 " + word + " 后面要跟一个值"
	case strings.HasPrefix(msg, "bad flag syntax: "):
		return fmt.Sprintf("「%s」不是参数的写法。参数用一个横线开头%s", strings.TrimPrefix(msg, "bad flag syntax: "), c.exampleFlag())
	case strings.HasPrefix(msg, "invalid "):
		// 开关后面跟了值，写成了 -open=yes。字符串参数什么值都能收，走不到这里。
		m := invalidValue.FindStringSubmatch(msg)
		if m == nil || c.spec(m[1]) == nil || !c.spec(m[1]).isSwitch() {
			break
		}
		if c.spec(m[1]).def == true {
			return fmt.Sprintf("参数 -%s 是开关，后面不用跟值；要关掉它就写 -%s=false", m[1], m[1])
		}
		return fmt.Sprintf("参数 -%s 是开关，后面不用跟值；不写它就是关着的", m[1])
	}
	return msg
}

// invalidValue 在 flag 包「值解析不了」的报错里找出参数名。两种写法：
// invalid boolean value "yes" for -open（开关）、invalid value "x" for flag -out（要给值的参数）。
var invalidValue = regexp.MustCompile("for (?:flag )?-([A-Za-z0-9_]+)")

// explainExtra 说明多出来的那个词为什么不被接受。
func explainExtra(word string, c *command) string {
	return fmt.Sprintf("「%s」不是 %s 的参数。参数用一个横线开头%s", word, c.name, c.exampleFlag())
}

// exampleFlag 拿这个命令的第一个参数当例子，用来说明参数长什么样。
func (c *command) exampleFlag() string {
	if len(c.flags) == 0 {
		return "；这个命令没有参数"
	}
	return "，例如 " + c.flags[0].shown()
}

// closestFlag 在这个命令的参数里找和写错的名字最接近的一个，找不到返回空字符串。
// 先看是不是某个参数的开头（只写了前几个字母），再看是不是差一两个字母。
func closestFlag(name string, fs *flag.FlagSet) string {
	if name == "" {
		return ""
	}
	best := ""
	fs.VisitAll(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, name) && (best == "" || len(f.Name) < len(best)) {
			best = f.Name
		}
	})
	if best != "" {
		return best
	}
	bestDist := -1
	fs.VisitAll(func(f *flag.Flag) {
		d := editDistance(name, f.Name)
		if closeEnough(d, f.Name) && (best == "" || d < bestDist) {
			best, bestDist = f.Name, d
		}
	})
	return best
}

// closeEnough 判断差 d 个字母算不算「写错了」：至多两个，而且和长度比起来差得不多。
// 太短的词差两个字母就是另一个词了，所以不算。
func closeEnough(d int, name string) bool { return d > 0 && d <= 2 && d*2 <= len(name) }

// editDistance 是两个词之间要改几个字母才一样，用来在写错时找最相近的命令或参数。
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// unknownWord 回答一个不认识的命令：说清没有它，给出最相近的完整命令，再指去总览。
func unknownWord(w io.Writer, word string) {
	if strings.HasPrefix(word, "-") {
		unknownFlag(w, word)
		return
	}
	fmt.Fprintf(w, "fathomctl: 没有「%s」这个命令。\n\n", word)
	if sgs := suggest(word); len(sgs) > 0 {
		fmt.Fprintln(w, "你可能想写：")
		twoColumns(w, "  ", exampleRows(sgs))
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "全部命令见总览：%s -help\n", prog)
}

// suggest 找出和写错的词最相近的命令。常见的写错直接给答案；其余先看是不是某个命令的开头
// （stat 和 status），再看是不是差一两个字母（strat 和 start）。
func suggest(word string) []example {
	if e, ok := commonTypos[word]; ok {
		return []example{e}
	}
	var byPrefix, byTypo []example
	for _, c := range commands {
		switch {
		case strings.HasPrefix(c.name, word):
			byPrefix = append(byPrefix, example{c.name, c.summary})
		case closeEnough(editDistance(word, c.name), c.name):
			byTypo = append(byTypo, example{c.name, c.summary})
		}
	}
	if len(byPrefix) > 0 {
		return byPrefix
	}
	return byTypo
}

// unknownFlag 回答一个直接跟在 fathomctl 后面、又不认识的参数：说清它属于哪个命令，给出完整的写法。
func unknownFlag(w io.Writer, word string) {
	name := flagName(word)
	fmt.Fprintf(w, "fathomctl: 没有「%s」这个参数。参数要跟在命令后面。\n\n", word)
	var owners []*command
	for _, c := range allCommands() {
		if hasFlag(c, name) {
			owners = append(owners, c)
		}
	}
	switch {
	case len(owners) == 1:
		fmt.Fprintf(w, "%s 有这个参数，完整写法：%s\n", owners[0].name, owners[0].withFlag(name))
	case len(owners) > 1:
		names := make([]string, 0, len(owners))
		for _, o := range owners {
			names = append(names, o.name)
		}
		fmt.Fprintf(w, "%s 都有这个参数，例如：%s\n", strings.Join(names, "、"), owners[0].withFlag(name))
	default:
		fmt.Fprintf(w, "直接跟在 fathomctl 后面的参数只有 index 的，例如 %s -repo /path/to/repo。\n", prog)
	}
	fmt.Fprintf(w, "全部命令见总览：%s -help\n", prog)
}

// allCommands 列出全部命令，连子命令一起。
func allCommands() []*command {
	var all []*command
	for _, c := range commands {
		all = append(all, c)
		all = append(all, c.subs...)
	}
	return all
}
