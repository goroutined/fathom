package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/goroutined/fathom/engine/internal/store"
)

// fathom 自己的模块和命令路径。查版本和重装都用它们，不看当前目录。
const (
	selfModule  = "github.com/goroutined/fathom"
	selfCommand = selfModule + "/engine/cmd/fathomctl"
)

// errReported 表示失败原因已经写给用户了，调用方只要以失败状态退出。
var errReported = errors.New("失败原因已经告诉用户")

// selfBuild 是当前这个二进制的来源。
type selfBuild struct {
	Version string    // go install 命令@版本 装出来的模块版本；源码构建时为空
	Time    time.Time // 这个版本对应的提交时间；拿不到时是零值
	Commit  string    // 提交号，最多 12 位；拿不到时为空
	Dirty   bool      // 源码构建时，工作区有没有未提交的改动
	Built   time.Time // 源码构建时程序文件的修改时间：同一个提交上重新构建过，靠它区分
}

// devel 表示这是源码构建的（go build、go run、go install 本地路径），没有版本号。
func (b selfBuild) devel() bool { return b.Version == "" }

// 伪版本号形如 v0.0.0-20261206030000-e4bbe2e12345：中间是提交时间，末尾是提交号。
var pseudoVersion = regexp.MustCompile(`-(\d{14})-([0-9a-f]+)$`)

// readSelfBuild 从构建信息里认出版本。
//
// 只有 go install 命令@版本 装出来的程序才带可信的模块版本；仓库还没有 tag 时，
// 它是一个伪版本号，形如 v0.0.0-20261206030000-e4bbe2e12345：中间是提交时间，末尾是提交号。
// 在 git 检出里 go build 出来的程序，版本字段也可能是一个像版本的字符串（还可能带 +dirty），
// 但它描述的是构建那一刻的本地源码，所以只要带着 vcs.* 信息，就按源码构建处理，不拿去和线上版本比。
func readSelfBuild(bi *debug.BuildInfo) selfBuild {
	var b selfBuild
	if bi == nil {
		return b
	}
	fromSource := bi.Main.Version == "" || bi.Main.Version == "(devel)"
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			b.Commit = s.Value
			if len(b.Commit) > 12 {
				b.Commit = b.Commit[:12]
			}
			fromSource = true
		case "vcs.modified":
			b.Dirty = s.Value == "true"
		case "vcs.time":
			if t, err := time.Parse(time.RFC3339, s.Value); err == nil {
				b.Time = t
			}
		}
	}
	if fromSource {
		return b
	}
	b.Version = bi.Main.Version
	if m := pseudoVersion.FindStringSubmatch(b.Version); m != nil {
		b.Commit = m[2]
		if t, err := time.Parse("20060102150405", m[1]); err == nil {
			b.Time = t
		}
	}
	return b
}

// 两类 go 命令各给的时限。查版本只是一次网络请求；安装要下载和编译，慢机器上首次会久。
var goTimeouts = struct {
	check   time.Duration
	install time.Duration
}{60 * time.Second, 10 * time.Minute}

// errGoTimeout 表示 go 命令超过时限还没完成。
var errGoTimeout = errors.New("超过时限没有完成")

// runGo 跑一条 go 命令，返回它的输出。测试会把它换成假的。
//
// 在临时目录里跑：当前目录的 go.mod、go.work、vendor 都不该影响查版本和安装。
// 环境变量原样带过去，用户自己配的 GOPROXY、GOPRIVATE 才会生效。
// 标准错误边跑边打给用户，同时留一份用来报错：攒到最后才给的话，
// 代理不通时用户面对的就是一片空白，分不清是在编译还是卡住了。
// 超过时限先发中断，让 go 收拾它自己起的子进程；几秒内不退再强杀。
var runGo = func(timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = os.TempDir()
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.MultiWriter(&out, os.Stderr)
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		// 时限到了，go 是被中断才退出的：这个「退出原因」对用户没有意义，不写；有输出就带上最后几行
		if detail := strings.TrimSpace(out.String()); detail != "" {
			return out.Bytes(), fmt.Errorf("%w（%s），它最后的输出: %s", errGoTimeout, timeout, briefText(detail))
		}
		return out.Bytes(), fmt.Errorf("%w（%s）", errGoTimeout, timeout)
	}
	return out.Bytes(), err
}

// latest 问 Go 模块代理：fathom 最新发布的版本是什么。
//
// 走 go list 而不是直接问 GitHub，是为了沿用用户自己的 Go 环境配置
// （代理、私有仓库的凭据）。仓库没有 tag 时，latest 解析成主干最新提交。
func latest() (string, time.Time, error) {
	if _, err := exec.LookPath("go"); err != nil {
		return "", time.Time{}, fmt.Errorf("找不到 go 命令，检查和安装更新都需要它: %v", err)
	}
	out, err := runGo(goTimeouts.check, "list", "-m", "-json", selfModule+"@latest")
	if err != nil {
		if errors.Is(err, errGoTimeout) {
			return "", time.Time{}, fmt.Errorf("%w；多半是连不上 Go 模块代理，go env GOPROXY 可以看当前用的是哪个", err)
		}
		return "", time.Time{}, fmt.Errorf("go list 查询失败: %s", briefGoOutput(out, err))
	}
	var m struct {
		Version string
		Time    time.Time
		Error   *struct {
			Err string
		}
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return "", time.Time{}, fmt.Errorf("看不懂 go list 的输出: %v", err)
	}
	if m.Error != nil {
		return "", time.Time{}, fmt.Errorf("go list 报错: %s", m.Error.Err)
	}
	if m.Version == "" {
		return "", time.Time{}, errors.New("go list 没有返回版本号")
	}
	return m.Version, m.Time, nil
}

// upgrade 比较当前版本和最新版本，不一样就重装，再清掉旧版本留下的索引缓存。
//
// 只做用户看得见的更新，不在别的命令里悄悄替换自己，要不要更新由调用方决定。
// cur 由调用方传进来而不是在这里读构建信息，是为了能测。
func upgrade(w io.Writer, cur selfBuild, checkOnly bool) error {
	if cur.devel() {
		fmt.Fprintln(w, "来源   源码构建，没有版本号")
		if cur.Commit != "" {
			fmt.Fprintf(w, "提交   %s%s\n", cur.Commit, dirtyMark(cur.Dirty))
		}
		fmt.Fprintln(w, "说明   upgrade 只更新用 go install 命令@版本 装出来的程序；源码构建的更新方式是拉取最新代码后重新构建")
		return nil
	}
	ver, at, err := latest()
	if err != nil {
		fmt.Fprintf(w, "检查更新失败   %v\n", err)
		fmt.Fprintf(w, "（离线或模块代理不通时可以忽略，继续用当前版本 %s）\n", cur.Version)
		return errReported
	}
	if ver == cur.Version {
		fmt.Fprintf(w, "已是最新   %s%s\n", ver, commitTime(at))
		return nil
	}
	fmt.Fprintf(w, "有新版本   %s → %s%s\n", cur.Version, ver, commitTime(at))
	if checkOnly {
		return nil
	}
	fmt.Fprintln(w, "正在安装；第一次要编译，可能要几十秒")
	if out, err := runGo(goTimeouts.install, "install", selfCommand+"@"+ver); err != nil {
		if errors.Is(err, errGoTimeout) {
			return fmt.Errorf("安装 %w；多半是网络不通，go env GOPROXY 可以看当前用的是哪个模块代理", err)
		}
		return fmt.Errorf("安装失败: %s", briefGoOutput(out, err))
	}
	fmt.Fprintf(w, "已更新   %s → %s\n", cur.Version, ver)
	if err := store.CleanAll(); err != nil {
		fmt.Fprintf(w, "索引缓存没有清掉: %v\n", err)
		fmt.Fprintln(w, "请运行 fathomctl cache clean --all，旧版本的索引可能和新版本对不上")
	} else {
		fmt.Fprintln(w, "索引缓存已清空：旧版本的索引可能和新版本对不上，下次打开各仓库时重建，各需一两秒")
	}
	fmt.Fprintf(w, "注意   已经在运行的服务还是旧版本；换成新版本：%s start -restart\n", prog)
	return nil
}

// label 是给人看的版本说法，起服务、报版本、比较版本都用它。
//
// 源码构建的没有版本号，只能用「提交号加有没有未提交的改动」来区分：
// 同一个提交上改了代码重新构建，要能和之前起的那个服务区分开，start -restart 才知道该换。
func (b selfBuild) label() string {
	if !b.devel() {
		return b.Version
	}
	head := ""
	switch {
	case b.Commit != "" && b.Dirty:
		head = "提交 " + b.Commit + "，有未提交改动"
	case b.Commit != "":
		head = "提交 " + b.Commit
	}
	tail := ""
	if !b.Built.IsZero() {
		tail = "构建于 " + b.Built.Local().Format("01-02 15:04:05")
	}
	switch {
	case head != "" && tail != "":
		return sourceBuildLabel + "（" + head + "；" + tail + "）"
	case head != "":
		return sourceBuildLabel + "（" + head + "）"
	case tail != "":
		return sourceBuildLabel + "（" + tail + "）"
	default:
		return sourceBuildLabel
	}
}

// sourceBuildLabel 是源码构建的程序报版本时用的开头。端口上跑的服务报的版本以它开头，
// 就是源码构建的：可能是在这个仓库里用 go run 或者 go build 起的开发版，换掉之前要先确认。
const sourceBuildLabel = "源码构建"

func sourceBuild(label string) bool { return strings.HasPrefix(label, sourceBuildLabel) }

// commitTime 把提交时间写成括号里的一段话；拿不到时间就什么都不写。
func commitTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return "（" + t.Local().Format("2006-01-02 15:04") + " 提交）"
}

func dirtyMark(dirty bool) string {
	if dirty {
		return "，工作区有未提交的改动"
	}
	return ""
}

// briefGoOutput 把 go 命令的输出压成一行，太长就截断，报错时给用户看；没有输出就用退出原因。
func briefGoOutput(out []byte, err error) string {
	s := strings.Join(strings.Fields(string(out)), " ")
	if s == "" && err != nil {
		s = err.Error()
	}
	return briefText(s)
}

// briefText 把一段文字压成一行并限制长度。
func briefText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

// currentBuild 读当前这个程序的构建信息。
func currentBuild() selfBuild {
	bi, _ := debug.ReadBuildInfo()
	b := readSelfBuild(bi)
	if !b.devel() {
		return b
	}
	// 源码构建的没有版本号，提交号和「有没有未提交的改动」也不够：改了代码重新构建，这两样都没变，
	// 正在跑的服务却已经是旧的了。再带上程序文件的修改时间，start 才知道该不该换。
	if exe, err := os.Executable(); err == nil {
		if st, err := os.Stat(exe); err == nil {
			b.Built = st.ModTime()
		}
	}
	return b
}

// runVersion 打印当前程序是哪个版本、怎么来的。
func runVersion() {
	b := currentBuild()
	if b.devel() {
		fmt.Println("版本   源码构建，没有版本号")
	} else {
		fmt.Printf("版本   %s\n", b.Version)
	}
	if b.Commit != "" {
		fmt.Printf("提交   %s%s%s\n", b.Commit, commitTime(b.Time), dirtyMark(b.Dirty))
	}
	if !b.Built.IsZero() {
		fmt.Printf("构建   %s\n", b.Built.Local().Format("2006-01-02 15:04:05"))
	}
	if !b.devel() {
		fmt.Println("更新   fathomctl upgrade（已是最新约一秒，有新版本才重装）")
	}
}

// runVersionArgs 是 version 命令的入口：它没有参数，带上 -help 时显示它的帮助。
func runVersionArgs(args []string) {
	mustParse(versionCommand, newFlagSet(versionCommand), args)
	runVersion()
}

// runUpgrade 更新到最新版本。已经是最新的话，只花一次查询的时间。
func runUpgrade(args []string) {
	fs := newFlagSet(upgradeCommand)
	mustParse(upgradeCommand, fs, args)
	if err := upgrade(os.Stdout, currentBuild(), flagBool(fs, "check")); err != nil {
		if !errors.Is(err, errReported) {
			fatalf("%v", err)
		}
		os.Exit(1)
	}
}
