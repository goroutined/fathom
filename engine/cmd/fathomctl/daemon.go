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

// serviceOptions 是 serve 和 start 共用的四个参数。
type serviceOptions struct {
	addr   string
	repo   string
	base   string
	target string
}

func (o *serviceOptions) addFlags(fs *flag.FlagSet, withRepo bool) {
	if withRepo {
		fs.StringVar(&o.repo, "repo", "", "直接打开这个仓库；不给就进选仓库的首页")
	} else {
		fs.StringVar(&o.addr, "addr", "127.0.0.1:8899", "服务地址")
		return
	}
	fs.StringVar(&o.addr, "addr", "127.0.0.1:8899", "监听地址")
	fs.StringVar(&o.base, "base", "", "默认基线 ref，默认 HEAD")
	fs.StringVar(&o.target, "target", "", "默认目标 ref，默认工作区")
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
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	var o serviceOptions
	o.addFlags(fs, true)
	restart := fs.Bool("restart", false, "端口上已经有别的版本的服务时，换成当前版本")
	open := fs.Bool("open", true, "起来以后在浏览器里打开页面")
	if err := fs.Parse(args); err != nil {
		fatalf("%v", err)
	}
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
	err := startService(&out, o, *restart, *open, currentBuild())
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
// 四种情况：端口上是当前版本，不重复起，只把页面打开；是旧版本，说清两个版本，
// 要 -restart 才替换；没有服务，起一个；被别的程序占着，报错走人，不动任何进程。
func startService(w io.Writer, o serviceOptions, restart, open bool, cur selfBuild) error {
	info, err := probe(o.addr)
	switch {
	case err == nil:
		if info.Version == cur.label() {
			fmt.Fprintf(w, "已在运行   %s（进程 %d）\n地址     %s\n", info.Version, info.PID, pageURL(o))
			return openOrTell(w, o, open)
		}
		fmt.Fprintf(w, "运行中的版本   %s\n当前的版本     %s\n", info.Version, cur.label())
		if !restart {
			fmt.Fprintln(w, "版本不一致，没有动它。要换成当前的版本：fathomctl start -restart")
			return errReported
		}
		if err := stopService(w, o.addr); err != nil {
			return err
		}
	case errors.Is(err, errNotService):
		fmt.Fprintf(w, "%v：%s。\n换一个端口（-addr 127.0.0.1:9000），或者告诉用户是哪个程序占着；这里不会结束任何进程。\n", err, o.addr)
		return errReported
	case errors.Is(err, errOlderService):
		fmt.Fprintf(w, "%v（%s）。\n它报不出自己的进程号，这里不会去结束它。请先手动停掉它：在启动它的终端里按 Ctrl-C，或者结束那个 fathomctl 进程；然后再运行 fathomctl start。\n", err, o.addr)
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
	fmt.Fprintf(w, "已启动   %s\n进程     %d\n地址     %s\n日志     %s\n", started.Version, started.PID, pageURL(o), logPath)
	if started.Version != cur.label() {
		fmt.Fprintln(w, "注意     起来的不是当前的版本，多半是另一个 fathomctl 抢先占了这个地址")
	}
	if !open {
		return nil
	}
	return openOrTell(w, o, open)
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
	fs := flag.NewFlagSet("stop", flag.ExitOnError)
	var o serviceOptions
	o.addFlags(fs, false)
	if err := fs.Parse(args); err != nil {
		fatalf("%v", err)
	}
	if err := stopService(os.Stdout, o.addr); err != nil {
		fatalf("%v", err)
	}
}

// runStatus 报告服务在不在跑、是哪个版本。它只是一份报告，不管结果如何都以成功退出。
func runStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	var o serviceOptions
	o.addFlags(fs, false)
	if err := fs.Parse(args); err != nil {
		fatalf("%v", err)
	}
	info, err := probe(o.addr)
	switch {
	case err == nil:
		fmt.Printf("运行中   %s\n进程     %d\n地址     http://%s/\n", info.Version, info.PID, o.addr)
		if cur := currentBuild().label(); info.Version != cur {
			fmt.Printf("不一致   当前安装的是 %s；运行 fathomctl start -restart 可以换成它\n", cur)
		}
	case errors.Is(err, errNoService):
		fmt.Println("没有在运行")
		fmt.Printf("启动     fathomctl start（地址 %s）\n", o.addr)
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
	cmd := exec.Command(self, argv...)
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
