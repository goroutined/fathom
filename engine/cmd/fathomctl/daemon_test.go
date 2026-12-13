package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 假的服务现场：probe 按预设回答，起进程、结束进程、开浏览器只记录、不真做。
type fakeService struct {
	running  *serviceInfo // 不为空表示这个地址上有一个自己的服务
	occupied bool         // 这个地址被别的程序占着
	older    bool         // 这个地址上是一个升级前起的、报不出身份的 fathom
	spawnErr error
	openErr  error

	spawned []serviceOptions
	killed  []int
	opened  []string
	events  []string // 按先后记下做过什么，用来断言「先停后起」
}

func (f *fakeService) install(t *testing.T) {
	t.Helper()
	oldProbe, oldSpawn, oldTerm, oldOpen := probe, spawn, terminate, openPage
	probe = func(string) (*serviceInfo, error) {
		switch {
		case f.running != nil:
			c := *f.running
			return &c, nil
		case f.occupied:
			return nil, errNotService
		case f.older:
			return nil, errOlderService
		}
		return nil, errNoService
	}
	spawn = func(o serviceOptions) (*serviceInfo, string, error) {
		f.spawned = append(f.spawned, o)
		f.events = append(f.events, "起")
		if f.spawnErr != nil {
			return nil, "/cache/serve-8899.log", f.spawnErr
		}
		f.running = &serviceInfo{App: "fathom", Version: "v-new", PID: 4242}
		return f.running, "/cache/serve-8899.log", nil
	}
	terminate = func(pid int) error {
		f.killed = append(f.killed, pid)
		f.events = append(f.events, "停")
		if f.running != nil && f.running.PID == pid {
			f.running = nil
		}
		return nil
	}
	openPage = func(u string) error {
		f.opened = append(f.opened, u)
		return f.openErr
	}
	t.Cleanup(func() { probe, spawn, terminate, openPage = oldProbe, oldSpawn, oldTerm, oldOpen })
}

var (
	installed = selfBuild{Version: "v-new"}
	older     = serviceInfo{App: "fathom", Version: "v-old", PID: 1111}
	addr      = serviceOptions{addr: "127.0.0.1:8899", repo: "/r"}
)

func TestStartWhenTheSameVersionRuns(t *testing.T) {
	f := &fakeService{running: &serviceInfo{App: "fathom", Version: "v-new", PID: 1111}}
	f.install(t)
	var w bytes.Buffer
	if err := startService(&w, addr, false, true, installed); err != nil {
		t.Fatal(err)
	}
	if len(f.spawned) != 0 || len(f.killed) != 0 {
		t.Errorf("版本相同就不该再起，也不该结束: %v %v", f.spawned, f.killed)
	}
	if len(f.opened) != 1 || f.opened[0] != pageURL(addr) {
		t.Errorf("应该把页面打开: %v", f.opened)
	}
	if out := w.String(); !strings.Contains(out, "已在运行") || !strings.Contains(out, pageURL(addr)) {
		t.Errorf("输出不对:\n%s", out)
	}
}

func TestStartReportsAnOlderVersionWithoutTouchingIt(t *testing.T) {
	f := &fakeService{running: &older}
	f.install(t)
	var w bytes.Buffer
	err := startService(&w, addr, false, true, installed)
	if !errors.Is(err, errReported) {
		t.Fatalf("版本不一致又没让替换，应该以失败退出，实际 %v", err)
	}
	if len(f.spawned) != 0 || len(f.killed) != 0 || len(f.opened) != 0 {
		t.Errorf("没让替换时什么都不该做: %v %v %v", f.spawned, f.killed, f.opened)
	}
	for _, want := range []string{"v-old", "v-new", "fathomctl start -restart"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("应该说清两个版本和下一步，缺少 %q:\n%s", want, w.String())
		}
	}
}

func TestStartRestartReplacesAnOlderVersion(t *testing.T) {
	f := &fakeService{running: &older}
	f.install(t)
	var w bytes.Buffer
	if err := startService(&w, addr, true, false, installed); err != nil {
		t.Fatal(err)
	}
	// 结束的必须是服务自己报出来的进程号
	if len(f.killed) != 1 || f.killed[0] != older.PID {
		t.Errorf("应该只结束旧服务的进程 %d，实际 %v", older.PID, f.killed)
	}
	if len(f.spawned) != 1 {
		t.Fatalf("应该起一个新服务，实际 %v", f.spawned)
	}
	if got := f.spawned[0]; got.addr != addr.addr || got.repo != addr.repo {
		t.Errorf("新服务应该带上原来的参数: %+v", got)
	}
	for _, want := range []string{"已停止", "已启动", "v-new", "日志"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("输出缺少 %q:\n%s", want, w.String())
		}
	}
	if len(f.opened) != 0 {
		t.Errorf("-open=false 时不该打开浏览器: %v", f.opened)
	}
}

func TestStartRefusesAnOccupiedPort(t *testing.T) {
	f := &fakeService{occupied: true}
	f.install(t)
	var w bytes.Buffer
	err := startService(&w, addr, false, true, installed)
	if !errors.Is(err, errReported) {
		t.Fatalf("端口被占应该以失败退出，实际 %v", err)
	}
	if len(f.spawned) != 0 || len(f.killed) != 0 {
		t.Errorf("端口上是别的程序时不能起、也不能结束任何进程: %v %v", f.spawned, f.killed)
	}
	for _, want := range []string{"别的程序占着", "不会结束任何进程", "-addr"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("应该说清原因和办法，缺少 %q:\n%s", want, w.String())
		}
	}
}

// 升级前起的旧版本报不出身份，拿不到进程号：不能结束它，也不能在同一个端口上再起一个，只能请用户手动停。
func TestStartAndStopRefuseAnUnidentifiableOlderService(t *testing.T) {
	f := &fakeService{older: true}
	f.install(t)
	var w bytes.Buffer
	if err := startService(&w, addr, true, false, installed); !errors.Is(err, errReported) {
		t.Fatalf("应该以失败退出，实际 %v", err)
	}
	if len(f.spawned) != 0 || len(f.killed) != 0 {
		t.Errorf("什么都不该做: %v %v", f.spawned, f.killed)
	}
	for _, want := range []string{"升级前的 fathom", "不会去结束它", "手动停掉"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("应该说明情况和解法，缺少 %q:\n%s", want, w.String())
		}
	}
	w.Reset()
	if err := stopService(&w, "127.0.0.1:8899"); err == nil || !strings.Contains(err.Error(), "没有结束任何进程") {
		t.Fatalf("stop 也应该拒绝，实际 %v", err)
	}
	if len(f.killed) != 0 {
		t.Errorf("一个进程都不能结束: %v", f.killed)
	}
}

func TestStartSpawnsWhenNothingRuns(t *testing.T) {
	f := &fakeService{}
	f.install(t)
	var w bytes.Buffer
	if err := startService(&w, addr, false, true, installed); err != nil {
		t.Fatal(err)
	}
	if len(f.spawned) != 1 || f.spawned[0].addr != addr.addr {
		t.Fatalf("应该起一个服务: %v", f.spawned)
	}
	if len(f.opened) != 1 || f.opened[0] != pageURL(addr) {
		t.Errorf("应该打开页面: %v", f.opened)
	}
	for _, want := range []string{"已启动", "v-new", "4242", pageURL(addr), "/cache/serve-8899.log"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("输出缺少 %q:\n%s", want, w.String())
		}
	}
	// 加了 -restart 但本来就没有服务：不用结束任何东西
	if len(f.killed) != 0 {
		t.Errorf("没有旧服务时不该结束进程: %v", f.killed)
	}
}

func TestStartOpenFalseAndOpenFailure(t *testing.T) {
	f := &fakeService{}
	f.install(t)
	var w bytes.Buffer
	if err := startService(&w, addr, false, false, installed); err != nil {
		t.Fatal(err)
	}
	if len(f.opened) != 0 {
		t.Errorf("-open=false 时不该打开浏览器: %v", f.opened)
	}

	g := &fakeService{openErr: errors.New("xdg-open: 没有可用的浏览器")}
	g.install(t)
	w.Reset()
	if err := startService(&w, addr, false, true, installed); err != nil {
		t.Fatalf("打不开浏览器不算失败，地址已经打印了: %v", err)
	}
	if out := w.String(); !strings.Contains(out, "没能自动打开浏览器") || !strings.Contains(out, pageURL(addr)) {
		t.Errorf("应该如实说没打开，并把地址给出来:\n%s", out)
	}
}

func TestStartFailureShowsTheLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "serve-8899.log")
	if err := os.WriteFile(logPath, []byte("缓存 /x\n首页 http://127.0.0.1:8899/\nfathomctl: 启动服务失败: listen tcp 127.0.0.1:8899: bind: address already in use\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeService{spawnErr: errors.New("服务在 15s 内没有起来")}
	f.install(t)
	old := spawn
	spawn = func(o serviceOptions) (*serviceInfo, string, error) { return nil, logPath, f.spawnErr }
	t.Cleanup(func() { spawn = old })

	var w bytes.Buffer
	if err := startService(&w, addr, false, true, installed); !errors.Is(err, errReported) {
		t.Fatalf("起不来应该以失败退出，实际 %v", err)
	}
	for _, want := range []string{"启动失败", "address already in use", logPath} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("输出缺少 %q:\n%s", want, w.String())
		}
	}
}

func TestStopDecisions(t *testing.T) {
	t.Run("没有服务", func(t *testing.T) {
		f := &fakeService{}
		f.install(t)
		var w bytes.Buffer
		if err := stopService(&w, "127.0.0.1:8899"); err != nil {
			t.Fatalf("没有服务不算错: %v", err)
		}
		if len(f.killed) != 0 || !strings.Contains(w.String(), "没有服务在运行") {
			t.Errorf("什么都不该结束: %v %q", f.killed, w.String())
		}
	})
	t.Run("有自己的服务", func(t *testing.T) {
		f := &fakeService{running: &older}
		f.install(t)
		var w bytes.Buffer
		if err := stopService(&w, "127.0.0.1:8899"); err != nil {
			t.Fatal(err)
		}
		if len(f.killed) != 1 || f.killed[0] != older.PID || !strings.Contains(w.String(), "已停止") {
			t.Errorf("应该只结束服务报出来的那个进程: %v %q", f.killed, w.String())
		}
	})
	t.Run("端口上是别的程序", func(t *testing.T) {
		f := &fakeService{occupied: true}
		f.install(t)
		var w bytes.Buffer
		err := stopService(&w, "127.0.0.1:8899")
		if err == nil || !strings.Contains(err.Error(), "没有结束任何进程") {
			t.Fatalf("应该拒绝并说明原因，实际 %v", err)
		}
		if len(f.killed) != 0 {
			t.Errorf("一个进程都不能结束: %v", f.killed)
		}
	})
}

func TestPageURL(t *testing.T) {
	cases := map[string]string{
		pageURL(serviceOptions{addr: "127.0.0.1:8899"}):                               "http://127.0.0.1:8899/",
		pageURL(serviceOptions{addr: "127.0.0.1:8899", repo: "/r"}):                   "http://127.0.0.1:8899/?repo=%2Fr",
		pageURL(serviceOptions{addr: "127.0.0.1:8899", repo: "/r", base: "main"}):     "http://127.0.0.1:8899/?base=main&repo=%2Fr",
		pageURL(serviceOptions{addr: "127.0.0.1:8899", repo: "/r", target: "feat/x"}): "http://127.0.0.1:8899/?repo=%2Fr&target=feat%2Fx",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("得到 %s，想要 %s", got, want)
		}
	}
}

// -restart 是「一定重启」：端口上跑的就算是同一个构建，也要先停再起，
// 并且把换之前的进程号和换之后的进程号都报出来。
func TestStartRestartRestartsTheSameBuild(t *testing.T) {
	f := &fakeService{running: &serviceInfo{App: "fathom", Version: "v-new", PID: 1111}}
	f.install(t)
	var w bytes.Buffer
	if err := startService(&w, addr, true, false, installed); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.events, " "); got != "停 起" {
		t.Errorf("应该先停掉旧的再起新的，实际 %q", got)
	}
	if len(f.killed) != 1 || f.killed[0] != 1111 {
		t.Errorf("应该只结束正在跑的进程 1111，实际 %v", f.killed)
	}
	for _, want := range []string{"进程 1111", "已停止", "已启动", "4242（重启前是进程 1111）"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("输出缺少 %q:\n%s", want, w.String())
		}
	}
	if f.running == nil || f.running.PID != 4242 {
		t.Errorf("重启完端口上应该是新起的那个进程，实际 %+v", f.running)
	}
}

// 版本不一致又没带 -restart：不动它，给出的命令要带着这次的参数。
// 地址不是默认的 8899 时，只写 fathomctl start -restart 会换错服务。
func TestStartMismatchKeepsTheParameters(t *testing.T) {
	f := &fakeService{running: &older}
	f.install(t)
	var w bytes.Buffer
	o := serviceOptions{repo: "/r", base: "main", target: "feat/x"}
	err := startService(&w, o, false, false, installed)
	if !errors.Is(err, errReported) {
		t.Fatalf("版本不一致又没让替换，应该以失败退出，实际 %v", err)
	}
	if len(f.events) != 0 {
		t.Errorf("没让替换时什么都不该做，实际 %v", f.events)
	}
	if want := "fathomctl start -restart -repo /r -base main -target feat/x -open=false"; !strings.Contains(w.String(), want) {
		t.Errorf("应该给出带着原来参数的完整命令 %q:\n%s", want, w.String())
	}

	o.addr = "127.0.0.1:9000"
	w.Reset()
	if err := startService(&w, o, false, true, installed); !errors.Is(err, errReported) {
		t.Fatalf("实际 %v", err)
	}
	if want := "fathomctl start -restart -repo /r -addr 127.0.0.1:9000 -base main -target feat/x"; !strings.Contains(w.String(), want) {
		t.Errorf("地址不是默认的时候，命令里要带着 -addr，缺少 %q:\n%s", want, w.String())
	}
}

// 端口上跑的是源码构建的版本时，它可能是用户自己在跑的开发版：
// 提示里要说清楚，换之前先向用户确认。
func TestStartAsksBeforeReplacingASourceBuild(t *testing.T) {
	dev := serviceInfo{App: "fathom", Version: "源码构建（提交 0123456789ab；构建于 12-07 22:00:00）", PID: 1111}
	f := &fakeService{running: &dev}
	f.install(t)
	var w bytes.Buffer
	if err := startService(&w, addr, false, true, installed); !errors.Is(err, errReported) {
		t.Fatalf("实际 %v", err)
	}
	if len(f.events) != 0 {
		t.Errorf("什么都不该做，实际 %v", f.events)
	}
	for _, want := range []string{dev.Version, "v-new", "用户自己在跑的开发版", "先向用户确认", "fathomctl start -restart"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("输出缺少 %q:\n%s", want, w.String())
		}
	}
}

// 提示里的命令要能直接复制：默认的地址不用写，带了哪些参数就原样带上，带空格的路径加引号。
func TestStartCommandLine(t *testing.T) {
	cases := []struct {
		o       serviceOptions
		restart bool
		open    bool
		want    string
	}{
		{serviceOptions{repo: "/r"}, false, true, "fathomctl start -repo /r"},
		{serviceOptions{repo: "/r"}, true, true, "fathomctl start -restart -repo /r"},
		{serviceOptions{repo: "/r"}, true, false, "fathomctl start -restart -repo /r -open=false"},
		{serviceOptions{addr: "127.0.0.1:9000"}, false, true, "fathomctl start -addr 127.0.0.1:9000"},
		{serviceOptions{addr: defaultAddr}, false, true, "fathomctl start"},
		{serviceOptions{repo: "/r", pin: true}, false, true, "fathomctl start -repo /r -pin-entries"},
		{serviceOptions{repo: "/a b/repo", base: "main", target: "feat/x"}, false, true, "fathomctl start -repo \"/a b/repo\" -base main -target feat/x"},
	}
	for _, c := range cases {
		if got := startCommandLine(c.o, c.restart, c.open); got != c.want {
			t.Errorf("%+v 得到 %q，想要 %q", c.o, got, c.want)
		}
	}
}

// start 的每一项都要原样交给后台的 serve。-pin-entries 尤其要带上：
// 漏了的话后台服务悄悄按默认排，和 fathomctl arch -pin-entries 的结果对不上。
func TestServeArgsCarryEveryOption(t *testing.T) {
	cases := []struct {
		o    serviceOptions
		want []string
	}{
		{serviceOptions{addr: defaultAddr}, []string{"serve", "-addr", defaultAddr}},
		{serviceOptions{addr: "127.0.0.1:9000", repo: "/r", base: "main", target: "feat/x"}, []string{"serve", "-addr", "127.0.0.1:9000", "-repo", "/r", "-base", "main", "-target", "feat/x"}},
		{serviceOptions{addr: defaultAddr, repo: "/r", pin: true}, []string{"serve", "-addr", defaultAddr, "-repo", "/r", "-pin-entries"}},
	}
	for _, c := range cases {
		if got := strings.Join(serveArgs(c.o), " "); got != strings.Join(c.want, " ") {
			t.Errorf("%+v 得到 %q，想要 %q", c.o, got, strings.Join(c.want, " "))
		}
	}
	// 交出去的参数要能被 serve 自己的参数表解析通过
	fs := newFlagSet(serveCommand)
	if ok, code := parseFlags(io.Discard, io.Discard, serveCommand, fs, serveArgs(serviceOptions{addr: defaultAddr, repo: "/r", pin: true})[1:]); !ok || code != 0 {
		t.Errorf("serve 解析不了 start 交给它的参数: ok=%v code=%d", ok, code)
	}
}
