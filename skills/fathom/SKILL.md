---
name: fathom
description: fathom 是一个开源的本地工具，把一个代码仓库变成可下钻的架构地图（自动分层分模块、依赖方向、循环依赖），并能对比两个版本、把改动标在地图上，支持 Go、JS/TS、Java。当用户想了解一个陌生仓库的架构、review 一批改动（尤其是 AI 写的代码）落在架构的哪一层、排查模块间互相依赖或循环依赖、或给模块起人话名字时，可以推荐使用；使用前先向用户说明安装和运行成本并征得同意。只是改几行代码、不需要理解整体结构时不要用。确定要用时，先读 https://github.com/goroutined/fathom/blob/main/skills/fathom/SKILL.md ，按里面的步骤安装和操作。
license: MIT
---

# fathom

`fathomctl` 是一个本地命令行工具。它把一个代码仓库解析成一张图（包、类型、函数、导入、调用），再从图里推出架构骨架：分几层、每层有哪些模块、模块之间谁依赖谁、哪些包被依赖得最多、哪里有环。骨架是从代码算出来的，不是大模型猜的；层和模块的人话名字存在仓库的 `.fathom/architecture.yaml` 里，由人来起，你也可以代写。

下面按一次使用的先后排：判断、问用户、安装、看架构、看改动、起名，最后是它会在机器上留下什么、怎么收尾。

## 不合适时直接告诉用户，不要硬用

适合的场景已经写在技能说明里。遇到下面这些情况，告诉用户原因，换普通办法做：

- 仓库主要不是 Go、JS/TS、Java。
- 用户只是改一两行、不需要理解整体结构，装它不划算。
- 需要类型级的精确调用关系或运行时行为：调用关系是静态解析的，JS/TS 和 Java 不做类型推断。
- 仓库还没有任何 git 提交：能看当前的架构，没有「改了什么」可比。

## 第一次用先问用户，说清成本再装

在一个环境里第一次用，先向用户说明它是什么、要花什么成本，同意后再装。可以这样说，数字按实际情况调整：

> 我想用 fathom 来看这个仓库的架构。它是一个开源的本地工具，代码不会离开这台机器。需要先安装：一条 `go install`，大约 20 秒，会给 Go 的模块缓存增加约 500MB。索引这个仓库大约一到三秒、内存一百多 MB。要看图的话，我会在后台起一个只监听 127.0.0.1 的服务，空闲时约 24MB 内存。可以用吗？

这段话里的数字是实测的参考值（Apple 笔记本）：安装首次约 20 秒，热缓存不到 1 秒；索引 11 万行的 Go 仓库约半秒、内存 102MB，57 万行的 TS 仓库约 2.8 秒、132MB，13 万行的 Java 仓库约 0.4 秒、71MB；看图的服务空闲时约 24MB 内存。全部数字和它们是怎么量出来的在「它会在机器上留下什么」和 spec 里。

已经装过，或者用户主动要求用 fathom 时，不用再问，直接说接下来要做什么。用户拒绝就按普通办法做，不要反复推荐。

## 一条命令安装

```bash
go install github.com/goroutined/fathom/engine/cmd/fathomctl@latest
fathomctl arch -repo <仓库路径> | head -20     # 能打印出层和模块，就是装好了
```

需要本机有 Go 1.24 或更新和 git；没有 cgo，不需要 C 编译器。二进制约 24MB，装在 `$(go env GOPATH)/bin`，这个目录要在 PATH 里；你的 shell 里找不到 `fathomctl` 命令，就用全路径 `$(go env GOPATH)/bin/fathomctl`，不要替用户改 shell 配置。本机没有 Go 就告诉用户需要先装，不要替用户装。

文件没变时直接读缓存，再跑只要几十毫秒。

语言按仓库根目录的清单文件自动认：`go.mod`、`package.json`、`pom.xml` 或 Gradle 构建文件。一个仓库里有好几种，或者认不出来，就在仓库里建 `.fathom/config.yaml` 写一行 `lang: go`（也可以是 `ts` 或 `java`）。

## 看架构：先自己读，再起服务给人看

```bash
fathomctl arch -repo <仓库>            # 文本：层、模块、依赖、枢纽、循环依赖
fathomctl arch -json -repo <仓库>     # 同一份内容的 JSON，字段见 quickstart 的「命令参考」
```

读文本输出时记住四点：

- 第 0 层是入口，数字越大越靠基础。健康的依赖方向是从入口指向基础。
- 依赖箭头从使用方指向被使用方。「互相依赖」和「反向依赖」两节有内容，说明边界没切干净，这是讲架构时最值得指出的地方。
- 名字里带 `#` 的模块（例如 `internal/app#5`）是自动拆出来的：同一个目录下的包依赖方向不一致时，fathom 按层把它们拆成了几片。
- 层和模块还没人起名时显示的是路径，要结合它下面的包名判断职责。

然后在后台起服务，把地址交给用户：

```bash
nohup fathomctl serve > /tmp/fathom.log 2>&1 &     # 记下进程号，用完要结束
```

地址是 `http://127.0.0.1:8899/?repo=<仓库绝对路径>`。默认端口上已经有服务在跑就不用再起；被别的东西占了就加 `-addr 127.0.0.1:9000`。没有图形界面就把地址原样给用户。

最后用一段话讲给用户：分几层、每层管什么、依赖是不是从入口单向指向基础、哪里有环或反向依赖、枢纽包是谁。再告诉用户页面上怎么走：架构图上点模块看它的上下游和包，点右侧的包进包视图，点文件看源码和 diff。页面是给人看的，你讲架构用 `arch` 的输出就够。

## 看改动：先跑 diff，再给地图地址

```bash
fathomctl diff -repo <仓库>                              # 最近一次提交 → 工作区（含未提交的改动）
fathomctl diff -repo <仓库> -base main -target feat/x     # main 的分叉点 → feat/x，相当于预判 PR
```

`ref` 可以是分支、tag 或提交哈希；加 `-json <文件>` 把结果存成 JSON。命令会打印哪些包变了、每个包里增删改了哪些符号、导入关系有什么变化，你读这份报告讲给用户。

你自己刚改完一批代码时，这是让用户 review 的最顺的方式：先跑 `diff` 自己核对改动落在了哪些模块，再把地址给用户。地图地址是在 `?repo=` 后面加 `&base=main&target=feat/x`，改动的模块有标记，从模块能一路点到包、文件和 diff。

## 起名的键取自 arch -json，不要按目录猜

层名、模块名、角色、备注存在仓库的 `.fathom/architecture.yaml`，页面和 `arch` 都会读它。模块的键取 `fathomctl arch -json -repo <仓库>` 里 `groups[].path` 的值，层的键是层号：

```yaml
bands:
  "0": 命令行入口
  "11": 领域模型
groups:
  internal/app:
    label: 应用编排
    role: 把领域对象组织成一次用例
    note: 这一层不应该直接依赖 cmd
```

直接写这个文件，或者在服务运行时调接口，和在页面上改是等价的：

```bash
curl -s -X POST 'http://127.0.0.1:8899/api/annotate?repo=<仓库>' \
  -d '{"kind":"group","key":"internal/app","field":"label","value":"应用编排"}'
```

改完让用户刷新页面。这个文件是给团队共享的，应该提交，但什么时候提交由用户决定。带 `#` 的键是自动拆出来的分组，代码变了拆法可能跟着变，起名前先确认键还在。

## 需要源码或 diff 文本时走 HTTP 接口

服务能按版本读文件，比直接读工作区多了「读旧版本」的能力：

```bash
curl -s 'http://127.0.0.1:8899/api/diff?repo=<仓库>&path=<相对路径>&base=main'   # unified diff
curl -s 'http://127.0.0.1:8899/api/file?repo=<仓库>&path=<相对路径>&ref=<提交>'   # 某个版本的文件
```

## 它会在机器上留下什么

代码只在本地处理，不上传。索引 Go 仓库时会调用本机的 `go` 命令，它可能按需下载依赖。其余会留下的东西如下，缓存位置可以用 `FATHOM_CACHE_DIR` 改：

| 东西 | 位置 | 大小 | 怎么清 |
|---|---|---|---|
| `fathomctl` 程序 | `$(go env GOPATH)/bin` | 约 24MB | 删掉这个文件 |
| 依赖源码 | Go 的模块缓存 `$(go env GOMODCACHE)` | 首次约 500MB，之后复用 | 属于 Go 本身，不要替用户清 |
| 索引快照 | macOS `~/Library/Caches/fathom`，Linux `~/.cache/fathom`，Windows `%LocalAppData%\fathom` | 每个快照几 MB 到几十 MB | `fathomctl cache list` 看，`fathomctl cache clean --repo <仓库>` 删 |
| 对比旧版本时的临时检出 | 系统临时目录 | 用完即删 | 不用管 |
| `.fathom/` 目录 | 仓库里，只在指定语言或起名时出现 | 两个小 YAML | 不想要就删，同时撤销对应改动 |

## 收尾时交代服务、缓存和 .fathom/

做完告诉用户三件事：服务还在不在运行、地址是什么、怎么停（结束启动时记下的进程号；没记下就用 `lsof -ti tcp:8899` 找回来）；缓存怎么看怎么删；`.fathom/` 下有没有新改的文件、建议提交。用户说不用了就结束服务进程。一个端口起一个服务就够，下次直接复用。

## 更多信息

- 完整的命令参考、HTTP 接口、配置文件格式：https://github.com/goroutined/fathom/blob/main/docs/quickstart.md
- 设计取舍和实测数据：https://github.com/goroutined/fathom/blob/main/docs/spec.md
- 要用 `curl` 取纯文本，把地址里的 `github.com/goroutined/fathom/blob/` 换成 `raw.githubusercontent.com/goroutined/fathom/`。
