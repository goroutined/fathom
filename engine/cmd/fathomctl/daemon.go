package main

// fathomctl start / stop / status：地图服务由工具自己管。
//
// 不让调用方用「nohup … &」起服务，原因有两个。一是有的宿主会在一条命令结束时清理这条命令
// 名下的整组进程，nohup 挡不住，服务跟着消失。二是「按端口找进程号再结束」会把连上来的
// 客户端也算进去，照着做会结束掉宿主自己的进程。
// 所以 start 用独立会话启动子进程；服务的身份由服务自己报（GET /api/version），
// stop 只结束一个自己报了身份、进程号又对得上的进程。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/goroutined/fathom/engine/internal/store"
)

// 等服务起来的时限。服务启动只是监听端口，不索引，正常几十毫秒。
const startWait = 15 * time.Second

var (
	// errNoService 表示这个地址上没有人监听，可以直接启动。
	errNoService = errors.New("这个地址上没有服务")
	// errNotService 表示这个地址上有东西在应答，但不是 fathom，不能动它。
	errNotService = errors.New("这个地址被别的程序占着")
	// errOlderService 表示这个地址上像是在跑升级前的 fathom：那时还没有报身份的接口，
	// 拿不到它的进程号，所以不能去结束它，只能请用户手动停。
	errOlderService = errors.New("这个地址上像是在跑升级前的 fathom，它还不能报身份")
)

// serviceInfo 是运行中的服务通过 /api/version 报出来的身份。
type serviceInfo struct {
	App     string `json:"app"`
	Version string `json:"version"`
	PID     int    `json:"pid"`
	Addr    string `json:"addr"`
}

// serviceOptions 是 serve、start、stop、status 用的参数：地址、仓库、对比的两端，和入口固不固定在第 0 层。
type serviceOptions struct {
	addr   string
	repo   string
	base   string
	target string
	pin    bool // -pin-entries：旧排法，入口固定在第 0 层
}

// optionsFrom 从解析好的参数里读出这几项。stop 和 status 只带 -addr，另外几项没有就是零值。
func optionsFrom(fs *flag.FlagSet) serviceOptions {
	o := serviceOptions{addr: flagStr(fs, "addr")}
	if fs.Lookup("repo") != nil {
		o.repo, o.base, o.target = flagStr(fs, "repo"), flagStr(fs, "base"), flagStr(fs, "target")
	}
	if fs.Lookup("pin-entries") != nil {
		o.pin = flagBool(fs, "pin-entries")
	}
	return o
}

// pageURL 是给人打开的地址：仓库和对比的两端都写在地址里，任何一个状态都能当书签。
func pageURL(o serviceOptions) string {
	if o.repo == "" {
		return "http://" + o.addr + "/"
	}
	q := url.Values{}
	q.Set("repo", o.repo)
	if o.base != "" {
		q.Set("base", o.base)
	}
	if o.target != "" {
		q.Set("target", o.target)
	}
	return "http://" + o.addr + "/?" + q.Encode()
}

// 下面四个会碰网络和进程，测试时换成假的。
var (
	// probe 问一个地址上有没有自己的服务。先只探端口：连都连不上就是没人监听，
	// 和「有人应答但不是自己人」分开，因为后一种情况既不能去启动，也不能去结束。
	probe = func(addr string) (*serviceInfo, error) {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return nil, errNoService
		}
		c.Close()
		client := http.Client{Timeout: 2 * time.Second}
		resp, err := client.Get("http://" + addr + "/api/version")
		if err != nil {
			return nil, errNotService
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var info serviceInfo
			if json.Unmarshal(body, &info) == nil && info.App == "fathom" && info.PID > 0 {
				return &info, nil
			}
			return nil, errNotService
		}
		// 没有报身份的接口：可能是在这个接口出现之前起的旧版本。
		// 两个页面的标题都写死了是 fathom，拿它认一下，只为了把话说准；认不出来就按别的程序处理。
		if resp.StatusCode == http.StatusNotFound && hasFathomTitle(client, addr) {
			return nil, errOlderService
		}
		return nil, errNotService
	}
	// spawn 以独立会话起一个 serve，等到它能应答才返回，顺带返回日志路径。
	spawn = startProcess
	// terminate 请求一个进程退出。pid 来自服务自己的报告，不是按端口猜的。
	terminate = killProcess
	// openPage 在用户的浏览器里打开一个地址，尽力而为。
	openPage = openBrowser
)

func runStart(args []string) {
	fs := newFlagSet(startCommand)
	mustParse(startCommand, fs, args)
	o := optionsFrom(fs)
	restart, open := flagBool(fs, "restart"), flagBool(fs, "open")
	if o.repo != "" {
		abs, err := filepath.Abs(o.repo)
		if err != nil {
			fatalf("解析仓库路径失败: %v", err)
		}
		o.repo = abs
	}
	// 提示先攒着，事情办完再一次写出。
	// -restart 是「先停旧的、再起新的」，中间每打一行都可能撞上已经关掉的输出管道（比如这条命令被接到了 head 上）：
	// 进程被 SIGPIPE 结束，旧服务停了、新的没起来。攒到最后写，最坏也只是这些提示没送到
	var out bytes.Buffer
	err := startService(&out, o, restart, open, currentBuild())
	// 写标准输出时管道已经关了，不让进程被 SIGPIPE 结束：服务这时候已经起好，不该以失败收场
	signal.Ignore(syscall.SIGPIPE)
	os.Stdout.Write(out.Bytes())
	if err != nil {
		if !errors.Is(err, errReported) {
			fatalf("%v", err)
		}
		os.Exit(1)
	}
}

// startService 是 start 的全部决策，不直接碰进程。
//
// 带 -restart：端口上是自己的服务就先停掉，再换成当前这个版本，同一个版本也重启。
// 不带：是当前版本就不重复起，只把页面打开；是别的版本就说清两个版本、给出完整命令，不动它。
// 端口上没有服务就直接起；被别的程序占着、或是升级前报不出身份的旧版本，都报错走人，不动任何进程。
func startService(w io.Writer, o serviceOptions, restart, open bool, cur selfBuild) error {
	info, err := probe(o.addr)
	before := 0 // 重启时记下被换掉的那个进程号，起好以后一起报给用户
	switch {
	case err == nil && restart:
		// 一定重启：只要端口上是自己的服务，不管版本一不一样，都先停再起
		fmt.Fprintf(w, "重启     %s 上已经在跑：进程 %d，版本 %s。先停掉它，再换成当前这个版本\n", o.addr, info.PID, info.Version)
		before = info.PID
		if err := stopService(w, o.addr); err != nil {
			return err
		}
	case err == nil && info.Version == cur.label():
		fmt.Fprintf(w, "已在运行   %s（进程 %d）\n地址     %s\n", info.Version, info.PID, pageURL(o))
		fmt.Fprintf(w, "重启     同一个版本也要重新启动才用：%s\n", startCommandLine(o, true, open))
		return openOrTell(w, o, open)
	case err == nil:
		fmt.Fprintf(w, "运行中的版本   %s（进程 %d）\n当前的版本     %s\n", info.Version, info.PID, cur.label())
		fmt.Fprintln(w, "版本不一致，没有动它。")
		if sourceBuild(info.Version) {
			fmt.Fprintln(w, "运行中的是源码构建的版本，可能是用户自己在跑的开发版，换掉之前先向用户确认。")
		}
		fmt.Fprintf(w, "要换成当前的版本：%s\n", startCommandLine(o, true, open))
		return errReported
	case errors.Is(err, errNotService):
		alt := o
		alt.addr = "127.0.0.1:9000"
		if o.addr == alt.addr {
			alt.addr = "127.0.0.1:9001"
		}
		fmt.Fprintf(w, "%v：%s。这里不会结束任何进程，是哪个程序占的要用户自己确认。\n换一个端口：%s\n", err, o.addr, startCommandLine(alt, restart, open))
		return errReported
	case errors.Is(err, errOlderService):
		fmt.Fprintf(w, "%v（%s）。\n它报不出自己的进程号，这里不会去结束它。请先手动停掉它：在启动它的终端里按 Ctrl-C，或者结束那个 fathomctl 进程；停掉以后再运行：%s\n", err, o.addr, startCommandLine(o, restart, open))
		return errReported
	}
	started, logPath, err := spawn(o)
	if err != nil {
		fmt.Fprintf(w, "启动失败   %v\n日志     %s\n", err, logPath)
		for _, line := range logTail(logPath) {
			fmt.Fprintln(w, "  "+line)
		}
		return errReported
	}
	replaced := ""
	if before > 0 {
		replaced = fmt.Sprintf("（重启前是进程 %d）", before)
	}
	fmt.Fprintf(w, "已启动   %s\n进程     %d%s\n地址     %s\n日志     %s\n", started.Version, started.PID, replaced, pageURL(o), logPath)
	if started.Version != cur.label() {
		fmt.Fprintln(w, "注意     起来的不是当前的版本，多半是另一个 fathomctl 抢先占了这个地址")
	}
	if !open {
		return nil
	}
	return openOrTell(w, o, open)
}

// startCommandLine 把这次 start 的参数原样带上，拼出一条可以直接复制的命令。
// 提示里的命令必须带着原来的参数：地址不是默认的 8899 时，只说 fathomctl start -restart 会换错服务。
func startCommandLine(o serviceOptions, restart, open bool) string {
	parts := []string{prog, "start"}
	if restart {
		parts = append(parts, "-restart")
	}
	if o.repo != "" {
		parts = append(parts, "-repo", shellWord(o.repo))
	}
	if o.addr != "" && o.addr != defaultAddr {
		parts = append(parts, "-addr", shellWord(o.addr))
	}
	if o.base != "" {
		parts = append(parts, "-base", shellWord(o.base))
	}
	if o.target != "" {
		parts = append(parts, "-target", shellWord(o.target))
	}
	if o.pin {
		parts = append(parts, "-pin-entries")
	}
	if !open {
		parts = append(parts, "-open=false")
	}
	return strings.Join(parts, " ")
}

// shellWord 给带空格的路径加上引号，保证命令复制过去还能用。
func shellWord(s string) string {
	if strings.ContainsAny(s, " \t") {
		return strconv.Quote(s)
	}
	return s
}

func openOrTell(w io.Writer, o serviceOptions, open bool) error {
	if !open {
		return nil
	}
	if err := openPage(pageURL(o)); err != nil {
		fmt.Fprintf(w, "没能自动打开浏览器，请手动打开上面的地址（%v）\n", err)
	}
	return nil
}

// stopService 结束这个地址上的服务。没有服务不算错；是别的程序就拒绝，不结束任何进程。
func stopService(w io.Writer, addr string) error {
	info, err := probe(addr)
	if errors.Is(err, errNoService) {
		fmt.Fprintln(w, "没有服务在运行")
		return nil
	}
	if err != nil {
		return fmt.Errorf("%v（%s），没有结束任何进程", err, addr)
	}
	if err := terminate(info.PID); err != nil {
		return fmt.Errorf("结束进程 %d 失败: %w", info.PID, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := probe(addr); errors.Is(err, errNoService) {
			fmt.Fprintf(w, "已停止   进程 %d\n", info.PID)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("进程 %d 没有在 5 秒内退出", info.PID)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// hasFathomTitle 看这个地址的首页是不是 fathom 的页面。只用来区分「别的程序」和「升级前的旧版本」。
func hasFathomTitle(client http.Client, addr string) bool {
	resp, err := client.Get("http://" + addr + "/")
	if err != nil {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK && bytes.Contains(body, []byte("<title>fathom</title>"))
}

func runStop(args []string) {
	fs := newFlagSet(stopCommand)
	mustParse(stopCommand, fs, args)
	if err := stopService(os.Stdout, flagStr(fs, "addr")); err != nil {
		fatalf("%v", err)
	}
}

// runStatus 报告服务在不在跑、是哪个版本。它只是一份报告，不管结果如何都以成功退出。
func runStatus(args []string) {
	fs := newFlagSet(statusCommand)
	mustParse(statusCommand, fs, args)
	o := optionsFrom(fs)
	info, err := probe(o.addr)
	switch {
	case err == nil:
		fmt.Printf("运行中   %s\n进程     %d\n地址     http://%s/\n", info.Version, info.PID, o.addr)
		if cur := currentBuild().label(); info.Version != cur {
			fmt.Printf("不一致   当前安装的是 %s\n", cur)
			if sourceBuild(info.Version) {
				fmt.Println("注意     运行中的是源码构建的版本，可能是用户自己在跑的开发版，换掉之前先向用户确认")
			}
			fmt.Printf("下一步   %s\n", startCommandLine(o, true, true))
		}
	case errors.Is(err, errNoService):
		fmt.Println("没有在运行")
		fmt.Printf("启动     %s\n", startCommandLine(o, false, true))
	default:
		fmt.Printf("%v：%s\n", err, o.addr)
	}
}

// startProcess 以独立会话起一个 serve，等到它能应答才返回。
//
// 独立会话是为了躲开宿主对「这条命令名下的进程」的清理；用 Go 自己的能力做，
// 不依赖 nohup、setsid 命令或某一种 shell。日志写到缓存目录下、文件名带端口的文件里：
// 这个目录用户知道在哪，也能用 FATHOM_CACHE_DIR 改位置。
func startProcess(o serviceOptions) (*serviceInfo, string, error) {
	cache, err := store.CacheDir()
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return nil, "", fmt.Errorf("创建缓存目录失败: %w", err)
	}
	_, port, err := net.SplitHostPort(o.addr)
	if err != nil {
		port = strings.NewReplacer(":", "-", "/", "-", " ", "-").Replace(o.addr)
	}
	logPath := filepath.Join(cache, "serve-"+port+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, logPath, fmt.Errorf("打开日志文件失败: %w", err)
	}
	defer logFile.Close()

	self, err := os.Executable()
	if err != nil {
		return nil, logPath, fmt.Errorf("找不到自己所在的程序文件: %w", err)
	}
	cmd := exec.Command(self, serveArgs(o)...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := detach(cmd); err != nil {
		return nil, logPath, err
	}
	if err := cmd.Start(); err != nil {
		return nil, logPath, fmt.Errorf("启动服务失败: %w", err)
	}
	deadline := time.Now().Add(startWait)
	for {
		if info, err := probe(o.addr); err == nil {
			return info, logPath, nil
		}
		if time.Now().After(deadline) {
			return nil, logPath, fmt.Errorf("服务在 %s 内没有起来", startWait)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// serveArgs 拼出后台服务的启动参数：start 的每一项都要原样交给 serve，
// 漏了哪一项，后台服务就悄悄用默认值，和用户敲的命令对不上。
func serveArgs(o serviceOptions) []string {
	argv := []string{"serve", "-addr", o.addr}
	if o.repo != "" {
		argv = append(argv, "-repo", o.repo)
	}
	if o.base != "" {
		argv = append(argv, "-base", o.base)
	}
	if o.target != "" {
		argv = append(argv, "-target", o.target)
	}
	if o.pin {
		argv = append(argv, "-pin-entries")
	}
	return argv
}

// logTail 取日志的最后几行，启动失败时给用户看原因。
func logTail(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	return lines
}

// openBrowser 用系统命令打开默认浏览器。尽力而为：打不开不算失败，地址已经打印给用户了。
func openBrowser(target string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var name string
	var argv []string
	switch runtime.GOOS {
	case "darwin":
		name, argv = "open", []string{target}
	case "windows":
		name, argv = "rundll32", []string{"url.dll,FileProtocolHandler", target}
	default:
		name, argv = "xdg-open", []string{target}
	}
	out, err := exec.CommandContext(ctx, name, argv...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
