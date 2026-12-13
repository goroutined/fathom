package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fathomctlBinary 是 TestMain 编译出来的程序。退出码只有真跑一次才算数：
// 进程内的测试调用的是函数，走不到 main 里的 os.Exit。
var fathomctlBinary string

func TestMain(m *testing.M) {
	before := seeUserCache()
	cleanup := useTempCacheIfUnset()
	dir, err := os.MkdirTemp("", "fathomctl-cli-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fathomctlBinary = filepath.Join(dir, "fathomctl")
	// 不带 -buildvcs=false，go 会去问 git 当前工作区的状态，测试用不上这一步
	out, err := exec.Command("go", "build", "-buildvcs=false", "-o", fathomctlBinary, ".").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "编译 fathomctl 失败: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	cleanup()
	os.Exit(guardExit(code, before))
}

// 总览的几个入口：不带参数、help、-help、--help、-h。都退出 0，只写标准输出，每个命令带着一句话说明。
func TestOverviewFromEveryEntryPoint(t *testing.T) {
	nameW := 0
	for _, c := range commands {
		nameW = max(nameW, displayWidth(c.name))
	}
	for _, args := range [][]string{nil, {"help"}, {"-help"}, {"--help"}, {"-h"}} {
		var out, errw bytes.Buffer
		if code := dispatch(args, &out, &errw); code != 0 || errw.Len() != 0 {
			t.Errorf("%v：退出码 %d，标准错误 %q，应该是 0 和空", args, code, errw.String())
		}
		got := out.String()
		for _, want := range []string{
			"fathom：把代码仓库变成可下钻的架构地图",
			"\n用法：\n  " + prog + " <命令> [参数]\n",
			"\n想做什么：\n",
			"\n看某个命令的详细用法，包括参数说明和完整命令的例子：\n",
			"  " + prog + " <命令> -help",
			"例如  " + prog + " start -help",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%v 的总览缺少 %q:\n%s", args, want, got)
			}
		}
		for _, c := range commands {
			if row := pad(c.name, nameW) + "  " + c.summary; !strings.Contains(got, row) {
				t.Errorf("%v 的总览里没有「%s」:\n%s", args, row, got)
			}
		}
	}
}

// 总览里每个命令正好出现一次，总览里也没有表外的命令：新加命令忘了写进总览，在这里报出来。
func TestOverviewListsEveryCommandOnce(t *testing.T) {
	seen := map[string]int{}
	for _, g := range overview {
		for _, name := range g.cmds {
			seen[name]++
		}
	}
	for _, c := range commands {
		if seen[c.name] != 1 {
			t.Errorf("%s 在总览里出现了 %d 次，应该正好一次", c.name, seen[c.name])
		}
		if c.run == nil {
			t.Errorf("%s 没有接上执行函数", c.name)
		}
	}
	for name := range seen {
		if findCommand(name) == nil {
			t.Errorf("总览里的 %s 不是命令表里的命令", name)
		}
	}
}

// 每个命令的详细帮助固定四段：做什么、完整写法、参数、例子。
// 例子至少两条；每个参数在「完整写法」和「参数」两段里都要出现。
func TestCommandHelpHasFourParts(t *testing.T) {
	for _, c := range commands {
		var w bytes.Buffer
		c.help(&w)
		got := w.String()
		for _, want := range []string{
			c.name + "：",
			"\n\n完整写法：\n  " + prog + " ",
			"\n\n参数：\n",
			"\n\n例子：\n  " + prog + " ",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s 的详细帮助缺少 %q:\n%s", c.name, want, got)
			}
		}
		if n := len(c.allExamples()); n < 2 {
			t.Errorf("%s 只有 %d 条例子，至少要有两条", c.name, n)
		}
		for _, f := range c.flags {
			if !strings.Contains(got, "["+f.shown()+"]") || !strings.Contains(got, "\n  "+f.shown()+" ") {
				t.Errorf("%s 的详细帮助里，参数 %s 没有同时出现在「完整写法」和「参数」两段:\n%s", c.name, f.shown(), got)
			}
		}
	}
	// cache 的两个子命令各自占一行完整写法
	var w bytes.Buffer
	cacheCommand.help(&w)
	for _, sub := range cacheCommand.subs {
		for _, u := range sub.usage() {
			if !strings.Contains(w.String(), "\n  "+prog+" "+u+"\n") {
				t.Errorf("cache 的详细帮助里缺少完整写法 %q:\n%s", u, w.String())
			}
		}
	}
}

// 例子要能直接复制运行：每条例子都得用这个命令自己的参数表解析通过。
// 例子里写了表里没有的参数、或者参数后面少了值，在这里报出来。
func TestExamplesParseWithTheirCommand(t *testing.T) {
	for _, c := range commands {
		for _, e := range c.allExamples() {
			words := strings.Fields(e.args)
			var fs *flag.FlagSet
			switch target := findCommand(words[0]); {
			case target == nil && isVersionAlias(words[0]):
				continue
			case target == nil:
				// 不带命令名、直接写 index 的参数：留给旧写法的例子
				fs = newFlagSet(indexCommand)
			case len(target.subs) == 0:
				fs, words = newFlagSet(target), words[1:]
			default:
				// 有子命令的（cache）：例子里写的是子命令的名字，要用子命令的参数表
				var sub *command
				for _, s := range target.subs {
					if s.name == words[0]+" "+words[1] {
						sub = s
					}
				}
				if sub == nil {
					t.Errorf("%s 的例子「%s」写的不是它的子命令", c.name, e.args)
					continue
				}
				fs, words = newFlagSet(sub), words[2:]
			}
			if err := fs.Parse(words); err != nil || fs.NArg() > 0 {
				t.Errorf("%s 的例子「%s」用自己的参数表解析不过: %v，多出来的词 %q", c.name, e.args, err, fs.Arg(0))
			}
		}
	}
}

func isVersionAlias(word string) bool {
	for _, alias := range versionAliases {
		if word == alias {
			return true
		}
	}
	return false
}

// fathomctl <命令> -help、-h、--help 都显示这个命令的详细帮助：退出 0，只写标准输出。
func TestHelpFlagShowsTheCommandHelp(t *testing.T) {
	for _, c := range commands {
		for _, h := range []string{"-help", "-h", "--help"} {
			var out, errw bytes.Buffer
			ok, code := parseFlags(&out, &errw, c, newFlagSet(c), []string{h})
			if ok || code != 0 || errw.Len() != 0 {
				t.Errorf("%s %s：ok=%v，退出码 %d，标准错误 %q；应该是显示帮助、退出 0", c.name, h, ok, code, errw.String())
			}
			if !strings.HasPrefix(out.String(), c.name+"：") || !strings.Contains(out.String(), "\n例子：\n") {
				t.Errorf("%s %s 没有显示详细帮助:\n%s", c.name, h, out.String())
			}
		}
	}
}

// 参数写错或缺值：一句话说清是哪个参数、可能想写什么，再给这个命令的详细帮助，退出码非 0，不写标准输出。
func TestFlagErrorsShowTheCommandHelp(t *testing.T) {
	cases := []struct {
		name string
		c    *command
		args []string
		want []string
	}{
		{"写错一个字母", startCommand, []string{"-openn"}, []string{"start 不认识参数 -openn。你是不是想写 -open？"}},
		{"只写了前几个字母", startCommand, []string{"-targ"}, []string{"start 不认识参数 -targ。你是不是想写 -target？"}},
		{"参数后面少了值", startCommand, []string{"-repo"}, []string{"参数 -repo 后面要跟一个值：-repo <仓库路径>"}},
		{"开关后面跟了值", startCommand, []string{"-open=yes"}, []string{"参数 -open 是开关，后面不用跟值；要关掉它就写 -open=false"}},
		{"三个横线", startCommand, []string{"---open"}, []string{"「---open」不是参数的写法。参数用一个横线开头，例如 -repo <仓库路径>"}},
		{"多出来一个词", startCommand, []string{"-repo", "/r", "extra"}, []string{"「extra」不是 start 的参数。参数用一个横线开头，例如 -repo <仓库路径>"}},
		{"完全不像的参数", startCommand, []string{"-zzzzzz"}, []string{"start 没有 -zzzzzz 这个参数。"}},
		{"子命令的参数写错", cacheCleanCommand, []string{"-al"}, []string{"cache clean 不认识参数 -al。你是不是想写 -all？"}},
		{"没有参数的命令", versionCommand, []string{"-x"}, []string{"version 没有 -x 这个参数。", "这个命令没有参数。"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out, errw bytes.Buffer
			ok, code := parseFlags(&out, &errw, c.c, newFlagSet(c.c), c.args)
			if ok || code != usageExit {
				t.Fatalf("ok=%v，退出码 %d；应该是不往下执行、退出 %d", ok, code, usageExit)
			}
			if out.Len() != 0 {
				t.Errorf("写错了不该往标准输出写东西: %q", out.String())
			}
			got := errw.String()
			for _, want := range c.want {
				if !strings.Contains(got, want) {
					t.Errorf("缺少 %q:\n%s", want, got)
				}
			}
			for _, section := range []string{"\n\n" + c.c.name + "：", "\n完整写法：\n", "\n参数：\n", "\n例子：\n"} {
				if !strings.Contains(got, section) {
					t.Errorf("写错时应该给出这个命令的详细帮助，缺少 %q:\n%s", section, got)
				}
			}
		})
	}
}

// 不认识的命令：退出码非 0，给出最相近的完整命令，再指去总览。
func TestUnknownCommandSuggestsTheRightOne(t *testing.T) {
	cases := map[string][]string{
		"restart": {prog + " start -restart", "重启后台的地图服务"},
		"run":     {prog + " serve"},
		"server":  {prog + " serve"},
		"stat":    {prog + " status"},
		"sto":     {prog + " stop"},
		"strat":   {prog + " start"},
		"upgrde":  {prog + " upgrade"},
	}
	for word, wants := range cases {
		var out, errw bytes.Buffer
		if code := dispatch([]string{word}, &out, &errw); code != usageExit {
			t.Errorf("%s：退出码 %d，应该是 %d", word, code, usageExit)
		}
		if out.Len() != 0 {
			t.Errorf("%s：不该往标准输出写东西: %q", word, out.String())
		}
		got := errw.String()
		for _, want := range append([]string{"没有「" + word + "」这个命令", "你可能想写：", "全部命令见总览：" + prog + " -help"}, wants...) {
			if !strings.Contains(got, want) {
				t.Errorf("%s 的输出缺少 %q:\n%s", word, want, got)
			}
		}
	}
	// 和哪个命令都不像的词，不硬给建议
	var out, errw bytes.Buffer
	if code := dispatch([]string{"zzzzzz"}, &out, &errw); code != usageExit {
		t.Errorf("退出码 %d，应该是 %d", code, usageExit)
	}
	if got := errw.String(); strings.Contains(got, "你可能想写") || !strings.Contains(got, prog+" -help") {
		t.Errorf("不像任何命令时只指去总览:\n%s", got)
	}
}

// 直接跟在 fathomctl 后面的参数只认 index 的：其余的要说清它属于哪个命令。
func TestUnknownTopLevelFlag(t *testing.T) {
	cases := map[string][]string{
		"-restart": {"没有「-restart」这个参数", "start 有这个参数，完整写法：" + prog + " start -restart"},
		"-addr":    {"serve、start、stop、status 都有这个参数，例如：" + prog + " serve -addr <地址>"},
		"-nosuch":  {"直接跟在 fathomctl 后面的参数只有 index 的，例如 " + prog + " -repo /path/to/repo"},
	}
	for word, wants := range cases {
		var out, errw bytes.Buffer
		if code := dispatch([]string{word}, &out, &errw); code != usageExit {
			t.Errorf("%s：退出码 %d，应该是 %d", word, code, usageExit)
		}
		for _, want := range append([]string{"全部命令见总览：" + prog + " -help"}, wants...) {
			if !strings.Contains(errw.String(), want) {
				t.Errorf("%s 的输出缺少 %q:\n%s", word, want, errw.String())
			}
		}
	}
}

// stop 和 status 只带 -addr：另外三项没有就是空，不能因为表里没有就报错。
func TestOptionsFrom(t *testing.T) {
	if o := optionsFrom(newFlagSet(stopCommand)); o != (serviceOptions{addr: defaultAddr}) {
		t.Errorf("stop 的参数: %+v", o)
	}
	fs := newFlagSet(startCommand)
	args := []string{"-repo", "/r", "-base", "main", "-target", "feat/x", "-addr", "127.0.0.1:9000", "-open=false"}
	if ok, code := parseFlags(io.Discard, io.Discard, startCommand, fs, args); !ok || code != 0 {
		t.Fatalf("这些参数应该解析得过: ok=%v code=%d", ok, code)
	}
	want := serviceOptions{addr: "127.0.0.1:9000", repo: "/r", base: "main", target: "feat/x"}
	if o := optionsFrom(fs); o != want {
		t.Errorf("得到 %+v，想要 %+v", o, want)
	}
	if flagBool(fs, "open") {
		t.Errorf("-open=false 之后应该是不打开")
	}
	// -pin-entries 只有 arch、serve、start 有：stop、status 的参数表里没有它，不能因此去读
	if o := optionsFrom(fs); o.pin {
		t.Errorf("start 没带 -pin-entries 时应该是关着的，实际 %+v", o)
	}
	fs = newFlagSet(serveCommand)
	if ok, code := parseFlags(io.Discard, io.Discard, serveCommand, fs, []string{"-pin-entries"}); !ok || code != 0 {
		t.Fatalf("这些参数应该解析得过: ok=%v code=%d", ok, code)
	}
	if o := optionsFrom(fs); !o.pin || o.addr != defaultAddr {
		t.Errorf("serve -pin-entries 得到 %+v，想要带上这个开关、地址是默认的", o)
	}
}

// -pin-entries 是旧排法的开关：arch、serve、start 都有，默认关着（入口不固定在第 0 层），
// 说明里要讲清两种排法的区别。直接跟在 fathomctl 后面写它，要说清它属于这三个命令。
func TestPinEntriesIsOnArchServeAndStart(t *testing.T) {
	for _, c := range []*command{archCommand, serveCommand, startCommand} {
		f := c.spec("pin-entries")
		if f == nil {
			t.Fatalf("%s 没有 -pin-entries", c.name)
		}
		if !f.isSwitch() || f.def == true {
			t.Errorf("%s 的 -pin-entries 应该是默认关着的开关，实际 %+v", c.name, f)
		}
		for _, want := range []string{"旧排法", "默认关着", "入口", "不影响索引"} {
			if !strings.Contains(f.meaning, want) {
				t.Errorf("%s 的 -pin-entries 说明里缺少 %q：%s", c.name, want, f.meaning)
			}
		}
		var w bytes.Buffer
		c.help(&w)
		if !strings.Contains(w.String(), " [-pin-entries]") || !strings.Contains(w.String(), "\n  -pin-entries ") {
			t.Errorf("%s 的详细帮助里，-pin-entries 没有同时出现在「完整写法」和「参数」两段:\n%s", c.name, w.String())
		}
		if c != archCommand {
			// 起服务的两个命令要告诉用户：服务起着的时候改一下地址就能切换，不用重启
			for _, want := range []string{"不用重启", "pin=1", "pin=0", "优先于 -pin-entries"} {
				if !strings.Contains(strings.Join(c.notes, ""), want) {
					t.Errorf("%s 的「说明」里缺少 %q：%q", c.name, want, strings.Join(c.notes, ""))
				}
			}
		}
	}
	if hasFlag(stopCommand, "pin-entries") || hasFlag(statusCommand, "pin-entries") {
		t.Errorf("stop 和 status 不该有 -pin-entries")
	}
	var out, errw bytes.Buffer
	if code := dispatch([]string{"-pin-entries"}, &out, &errw); code != usageExit {
		t.Errorf("退出码 %d，应该是 %d", code, usageExit)
	}
	for _, want := range []string{"没有「-pin-entries」这个参数", "arch、serve、start 都有这个参数，例如：" + prog + " arch -pin-entries"} {
		if !strings.Contains(errw.String(), want) {
			t.Errorf("输出缺少 %q:\n%s", want, errw.String())
		}
	}
	// 昨天的 -unpin-entries 不再是参数，帮助里也不该出现它
	for _, c := range allCommands() {
		var w bytes.Buffer
		c.help(&w)
		if hasFlag(c, "unpin-entries") || strings.Contains(w.String(), "unpin") {
			t.Errorf("%s 还带着昨天的 unpin:\n%s", c.name, w.String())
		}
	}
}

// 用编译出来的程序看真实的退出码和输出流：前面的测试走的是进程内的函数，
// main 怎么把结果变成退出码、帮助进标准输出还是标准错误，只有真跑一次才算数。
func TestRealProcessExitCodes(t *testing.T) {
	cache := t.TempDir()
	sections := []string{"\n完整写法：\n", "\n参数：\n", "\n例子：\n"}
	cases := []struct {
		name string
		args []string
		code int
		out  []string // 标准输出里要有的
		errs []string // 标准错误里要有的
	}{
		{"不带参数", nil, 0, []string{"想做什么：", prog + " <命令> -help"}, nil},
		{"help", []string{"help"}, 0, []string{"想做什么："}, nil},
		{"-help", []string{"-help"}, 0, []string{"想做什么："}, nil},
		{"--help", []string{"--help"}, 0, []string{"想做什么："}, nil},
		{"-h", []string{"-h"}, 0, []string{"想做什么："}, nil},
		{"start -help", []string{"start", "-help"}, 0, append([]string{"start：", prog + " start [-repo <仓库路径>]"}, sections...), nil},
		{"start -h", []string{"start", "-h"}, 0, []string{"start：", "例子："}, nil},
		{"cache -help", []string{"cache", "-help"}, 0, []string{"cache：", prog + " cache list", prog + " cache clean [-repo <仓库路径>] [-all]"}, nil},
		{"restart", []string{"restart"}, usageExit, nil, []string{"没有「restart」这个命令", prog + " start -restart", prog + " -help"}},
		{"参数写错", []string{"start", "-openn"}, usageExit, nil, append([]string{"start 不认识参数 -openn", "你是不是想写 -open？"}, sections...)},
		{"昨天的 -unpin-entries", []string{"arch", "-unpin-entries", "-repo", "/path/does/not/exist/xyz"}, usageExit, nil, []string{"arch 不认识参数 -unpin-entries", "你是不是想写 -pin-entries？", "完整写法："}},
		{"diff 的开关和参数一起给", []string{"diff", "-staged", "-base", "main", "-repo", "/path/does/not/exist/xyz"}, usageExit, nil, []string{"-staged 不能和 -base、-target 一起用", "完整写法："}},
		{"diff 的两个开关一起给", []string{"diff", "-staged", "-unstaged", "-repo", "/path/does/not/exist/xyz"}, usageExit, nil, []string{"-staged 和 -unstaged 不能一起用", "完整写法："}},
		{"参数少了值", []string{"start", "-repo"}, usageExit, nil, []string{"参数 -repo 后面要跟一个值", "完整写法："}},
		{"cache 没写子命令", []string{"cache"}, usageExit, nil, []string{"cache 后面要写", "完整写法："}},
		{"cache 子命令写错", []string{"cache", "foo"}, usageExit, nil, []string{"cache 没有「foo」这个用法"}},
		// 旧写法继续按 index 处理：报的是索引的错，不是「没有这个参数」
		{"直接带 index 的参数", []string{"-repo", "/path/does/not/exist/xyz"}, 1, nil, []string{"fathomctl: 认不出这个仓库是什么语言"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out, errs := runCLI(t, cache, c.args...)
			if code != c.code {
				t.Errorf("退出码 %d，应该是 %d\n标准输出:\n%s\n标准错误:\n%s", code, c.code, out, errs)
			}
			for _, want := range c.out {
				if !strings.Contains(out, want) {
					t.Errorf("标准输出缺少 %q:\n%s", want, out)
				}
			}
			for _, want := range c.errs {
				if !strings.Contains(errs, want) {
					t.Errorf("标准错误缺少 %q:\n%s", want, errs)
				}
			}
			// 帮助只进一个流：要看帮助时标准错误是空的，写错了时标准输出是空的
			if c.code == 0 && errs != "" {
				t.Errorf("显示帮助时标准错误应该是空的: %q", errs)
			}
			if c.code != 0 && out != "" {
				t.Errorf("写错了时不该往标准输出写东西: %q", out)
			}
			if strings.Contains(errs, "panic:") || strings.Contains(out, "panic:") {
				t.Errorf("程序崩了:\n%s%s", out, errs)
			}
		})
	}
}

// runCLI 跑一次编译出来的 fathomctl，返回退出码、标准输出和标准错误。
// 缓存指到临时目录，不碰用户自己的缓存。
func runCLI(t *testing.T, cache string, args ...string) (code int, out, errs string) {
	t.Helper()
	cmd := exec.Command(fathomctlBinary, args...)
	cmd.Env = append(os.Environ(), "FATHOM_CACHE_DIR="+cache)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, o.String(), e.String()
}
