package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// 假的 go 命令：记下被调用的参数，按预设回应 list 和 install。
type fakeGo struct {
	latest     string
	at         time.Time
	listOut    string
	listErr    error
	installErr error
	calls      [][]string
	timeouts   []time.Duration
}

func (f *fakeGo) run(timeout time.Duration, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	f.timeouts = append(f.timeouts, timeout)
	switch args[0] {
	case "list":
		if f.listErr != nil {
			return []byte(f.listOut), f.listErr
		}
		b, err := json.Marshal(map[string]any{"Path": selfModule, "Version": f.latest, "Time": f.at})
		return b, err
	case "install":
		if f.installErr != nil {
			return []byte("go: github.com/goroutined/fathom@v0: something broke\n"), f.installErr
		}
		return nil, nil
	}
	return nil, errors.New("没有料到的调用: " + strings.Join(args, " "))
}

func useFakeGo(t *testing.T, f *fakeGo) {
	t.Helper()
	old := runGo
	runGo = f.run
	t.Cleanup(func() { runGo = old })
}

var (
	oldVersion = "v0.0.0-20260101000000-aaaaaaaaaaaa"
	newVersion = "v0.0.0-20260102000000-bbbbbbbbbbbb"
	oldBuild   = selfBuild{Version: oldVersion, Commit: "aaaaaaaaaaaa", Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
)

func TestReadSelfBuild(t *testing.T) {
	setting := func(k, v string) debug.BuildSetting {
		return debug.BuildSetting{Key: k, Value: v}
	}
	cases := []struct {
		name string
		bi   *debug.BuildInfo
		want selfBuild
	}{
		{"没有构建信息", nil, selfBuild{}},
		{"go install 装出来的伪版本", &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261206030000-e4bbe2e12345"}},
			selfBuild{Version: "v0.0.0-20261206030000-e4bbe2e12345", Commit: "e4bbe2e12345", Time: time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC)}},
		{"打了 tag 的版本没有提交时间", &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}},
			selfBuild{Version: "v0.1.0"}},
		{"源码构建带提交信息", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
			setting("vcs.revision", "0123456789abcdef0123456789abcdef01234567"),
			setting("vcs.modified", "true"),
			setting("vcs.time", "2026-12-06T03:00:00Z"),
		}}, selfBuild{Commit: "0123456789ab", Dirty: true, Time: time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC)}},
		{"go build 在 git 检出里：版本字段像是版本，但描述的是本地源码，不能当线上版本", &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261206031401-e4bbe2e63823+dirty"}, Settings: []debug.BuildSetting{
			setting("vcs.revision", "e4bbe2e6382300000000000000000000000000"),
			setting("vcs.modified", "true"),
			setting("vcs.time", "2026-12-06T03:14:01Z"),
		}}, selfBuild{Commit: "e4bbe2e63823", Dirty: true, Time: time.Date(2026, 12, 6, 3, 14, 1, 0, time.UTC)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := readSelfBuild(c.bi)
			if got != c.want {
				t.Errorf("得到 %+v，想要 %+v", got, c.want)
			}
			if got.devel() != (c.want.Version == "") {
				t.Errorf("devel 判断错了: %v", got.devel())
			}
		})
	}
}

func TestUpgradeAlreadyLatest(t *testing.T) {
	f := &fakeGo{latest: oldVersion}
	useFakeGo(t, f)
	var w bytes.Buffer
	if err := upgrade(&w, oldBuild, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.String(), "已是最新   "+oldVersion) {
		t.Errorf("输出不对: %q", w.String())
	}
	if len(f.calls) != 1 {
		t.Errorf("已经是最新的话只应该查一次，实际调用了 %v", f.calls)
	}
	// 查版本和安装的时限不同，谁都不能拿错
	if f.timeouts[0] != goTimeouts.check {
		t.Errorf("查版本应该用 %v 的时限，实际 %v", goTimeouts.check, f.timeouts[0])
	}
}

func TestUpgradeInstallsExactVersionAndCleansCache(t *testing.T) {
	f := &fakeGo{latest: newVersion}
	useFakeGo(t, f)
	cache := t.TempDir()
	t.Setenv("FATHOM_CACHE_DIR", cache)
	stale := filepath.Join(cache, "some-repo", "go.db")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("旧版本的索引"), 0o644); err != nil {
		t.Fatal(err)
	}

	var w bytes.Buffer
	if err := upgrade(&w, oldBuild, false); err != nil {
		t.Fatal(err)
	}
	// 装的必须是刚查到的那个版本，而不是再解析一次 latest：报给用户的就是装上的。
	want := []string{"install", selfCommand + "@" + newVersion}
	if len(f.calls) != 2 || strings.Join(f.calls[1], " ") != strings.Join(want, " ") {
		t.Errorf("调用不对: %v", f.calls)
	}
	if f.timeouts[1] != goTimeouts.install {
		t.Errorf("安装应该用 %v 的时限，实际 %v", goTimeouts.install, f.timeouts[1])
	}
	if out := w.String(); !strings.Contains(out, "已更新   "+oldVersion+" → "+newVersion) {
		t.Errorf("输出不对: %q", out)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("旧版本的索引缓存没有被清掉")
	}
}

func TestUpgradeCheckOnly(t *testing.T) {
	f := &fakeGo{latest: newVersion}
	useFakeGo(t, f)
	var w bytes.Buffer
	if err := upgrade(&w, oldBuild, true); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 {
		t.Errorf("--check 不该安装，实际调用了 %v", f.calls)
	}
	if !strings.Contains(w.String(), "有新版本") {
		t.Errorf("输出不对: %q", w.String())
	}
}

func TestUpgradeCheckFails(t *testing.T) {
	f := &fakeGo{listOut: "go: github.com/goroutined/fathom@latest: reading https://proxy.golang.org/: 404 Not Found\n", listErr: errors.New("exit status 1")}
	useFakeGo(t, f)
	var w bytes.Buffer
	err := upgrade(&w, oldBuild, false)
	if !errors.Is(err, errReported) {
		t.Errorf("检查失败应该返回 errReported，实际 %v", err)
	}
	out := w.String()
	if !strings.Contains(out, "可以忽略") || !strings.Contains(out, oldVersion) || !strings.Contains(out, "404 Not Found") {
		t.Errorf("应该说明可以忽略并带上当前版本和原因，实际: %q", out)
	}
	if len(f.calls) != 1 {
		t.Errorf("检查失败不该安装，实际调用了 %v", f.calls)
	}
}

func TestUpgradeInstallFails(t *testing.T) {
	f := &fakeGo{latest: newVersion, installErr: errors.New("exit status 1")}
	useFakeGo(t, f)
	cache := t.TempDir()
	t.Setenv("FATHOM_CACHE_DIR", cache)
	var w bytes.Buffer
	err := upgrade(&w, oldBuild, false)
	if err == nil || errors.Is(err, errReported) {
		t.Fatalf("安装失败应该返回带原因的错误，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "something broke") {
		t.Errorf("错误里应该带上 go 的输出，实际 %v", err)
	}
	if strings.Contains(w.String(), "已更新") {
		t.Errorf("安装失败不该说已更新: %q", w.String())
	}
}

func TestUpgradeSourceBuild(t *testing.T) {
	f := &fakeGo{latest: newVersion}
	useFakeGo(t, f)
	var w bytes.Buffer
	if err := upgrade(&w, selfBuild{Commit: "0123456789ab", Dirty: true}, false); err != nil {
		t.Fatal(err)
	}
	out := w.String()
	if !strings.Contains(out, "源码构建") || !strings.Contains(out, "0123456789ab") || !strings.Contains(out, "未提交") {
		t.Errorf("输出不对: %q", out)
	}
	if len(f.calls) != 0 {
		t.Errorf("源码构建不该联网也不该安装，实际调用了 %v", f.calls)
	}
}

func TestSelfBuildLabel(t *testing.T) {
	cases := []struct {
		b    selfBuild
		want string
	}{
		{selfBuild{Version: "v0.1.0"}, "v0.1.0"},
		{selfBuild{Commit: "0123456789ab", Dirty: true}, "源码构建（提交 0123456789ab，有未提交改动）"},
		{selfBuild{Commit: "0123456789ab"}, "源码构建（提交 0123456789ab）"},
		{selfBuild{}, "源码构建"},
		// 同一个提交上重新构建过：靠程序文件的修改时间区分
		{selfBuild{Commit: "0123456789ab", Dirty: true, Built: time.Date(2026, 12, 6, 19, 40, 1, 0, time.UTC)},
			"源码构建（提交 0123456789ab，有未提交改动；构建于 " + time.Date(2026, 12, 6, 19, 40, 1, 0, time.UTC).Local().Format("01-02 15:04:05") + "）"},
		{selfBuild{Built: time.Date(2026, 12, 6, 19, 40, 1, 0, time.UTC)}, "源码构建（构建于 " + time.Date(2026, 12, 6, 19, 40, 1, 0, time.UTC).Local().Format("01-02 15:04:05") + "）"},
	}
	for _, c := range cases {
		if got := c.b.label(); got != c.want {
			t.Errorf("%+v 得到 %q，想要 %q", c.b, got, c.want)
		}
	}
}

// 代理不通时 go 会一直等着：到时限要回来，并且把原因和下一步说清楚，不能看起来像卡死。
func TestUpgradeTimesOut(t *testing.T) {
	cases := []struct {
		name    string
		f       *fakeGo
		wantOut []string
	}{
		{"查版本超时", &fakeGo{latest: newVersion, listOut: "", listErr: fmt.Errorf("%w（1m0s）；多半是连不上", errGoTimeout)},
			[]string{"超过时限", "GOPROXY", "可以忽略"}},
		{"安装超时", &fakeGo{latest: newVersion, installErr: fmt.Errorf("安装 %w（10m0s）", errGoTimeout)},
			[]string{"超过时限", "GOPROXY"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			useFakeGo(t, c.f)
			t.Setenv("FATHOM_CACHE_DIR", t.TempDir())
			var w bytes.Buffer
			err := upgrade(&w, oldBuild, false)
			if err == nil {
				t.Fatalf("超时应该算失败")
			}
			msg := w.String() + err.Error()
			for _, want := range c.wantOut {
				if !strings.Contains(msg, want) {
					t.Errorf("输出里缺少 %q:\n%s%v", want, w.String(), err)
				}
			}
		})
	}
}
