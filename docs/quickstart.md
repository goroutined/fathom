# 安装与使用

这份文档写给要用 fathom 的人。读完应该能装上、启动、拿到一个仓库的架构和改动报告，知道每条命令、每个地址参数和每个接口怎么用。替人操作的 Agent 先读技能文件 [skills/fathom/SKILL.md](../skills/fathom/SKILL.md)，要查命令和参数时再回到这里。设计为什么是这样，看 [spec.md](spec.md)。

## 一分钟跑起来

```bash
go install github.com/goroutined/fathom/engine/cmd/fathomctl@latest   # 需要 Go 1.24 或更新，以及 git
fathomctl arch -repo /path/to/repo        # 不开浏览器，先把架构读出来
fathomctl start -repo /path/to/repo      # 后台起服务并打开浏览器，地图在 http://127.0.0.1:8899
fathomctl upgrade                        # 以后更新用这一条
```

`go install` 把 `fathomctl` 放在 `$(go env GOPATH)/bin`，这个目录要在 PATH 里。不想安装也可以直接从源码跑，见下面「安装」。

## fathom 做什么

fathom 把一个代码仓库变成一张可以下钻的结构地图，回答两个问题：这个仓库的架构长什么样，这次改动落在了架构的哪一层。

- **看架构**：自动把包分到若干层（入口在上、基础在下）和若干模块，画出谁依赖谁，标出互相依赖、反向依赖和循环依赖。不靠人画图，也不靠大模型猜。
- **看改动**：比较两个版本（默认是最近一次提交到工作区），架构图上标出哪些模块变了，一路点下去是文件、符号、源码和 diff。
- **改名字**：机器分的层和模块只有路径，人读的名字写在仓库的 `.fathom/architecture.yaml` 里，在页面上直接改，团队共享。

支持的语言：Go、JS/TS（语言名是 `ts`，覆盖 `.js .jsx .ts .tsx`）、Java。按仓库根目录的清单文件自动认（`go.mod`、`package.json`、`pom.xml` 或 Gradle 构建文件）；认不出、或者一个仓库里有好几种，就在仓库里建 `.fathom/config.yaml` 写一行 `lang: go`。

## 安装

只需要 Go 1.24 或更新、git。项目是纯 Go，没有 cgo，不需要 C 编译器。要看 Go 仓库的话，本机还得有 `go` 命令，因为索引 Go 代码要用它列包。

方式一，直接安装：

```bash
go install github.com/goroutined/fathom/engine/cmd/fathomctl@latest
```

方式二，从源码。适合要改 fathom 自己，或者想固定用某个分支的情况：

```bash
git clone https://github.com/goroutined/fathom
cd fathom
go build -o ~/bin/fathomctl ./engine/cmd/fathomctl     # 或者免安装：go run ./engine/cmd/fathomctl <子命令>
```

验证：拿任意一个仓库跑 `fathomctl arch -repo <仓库路径>`，能打印出层和模块就是装好了。第一次索引一个十万行的仓库大约一秒。

## 更新

```bash
fathomctl upgrade      # 和 Go 模块代理上的最新版本比；已是最新约一秒，有新版本才重装
fathomctl version      # 当前是哪个版本；源码构建的会说明是源码构建
```

`upgrade` 用 `go list -m -json` 查最新版本，走的是你自己的 Go 环境配置（`GOPROXY`、`GOPRIVATE`）。仓库还没有 tag，所以最新版本就是主干最新提交，每推送一次，别人就能升到新的。更新成功后会清空索引缓存：旧版本生成的索引可能和新版本对不上，下次打开各仓库时重建，各需一两秒。它只在你运行时更新，不会在别的命令里悄悄替换自己。

两个要知道的现象。模块代理刷新有延迟，刚推送的提交可能要过几分钟才查得到；要立刻拿到就临时加 `GOPROXY=direct`。从源码构建的程序（`go build`、`go run`、`go install ./engine/cmd/fathomctl`）没有可信的版本号，`upgrade` 会说明这一点，更新方式还是拉取代码后重新构建。

## 起服务看地图

```bash
fathomctl start                      # 后台起服务并打开浏览器；首页选仓库、选两个版本再进地图
fathomctl start -repo /path/to/repo  # 直接打开这个仓库
fathomctl status                     # 在不在跑、哪个版本、进程号、地址
fathomctl stop                       # 停掉后台服务
fathomctl serve                      # 前台运行，Ctrl-C 停；调试时用
```

`start` 发现同一个端口上已经有当前版本的服务时不重复启动，只把页面打开；是别的版本时加 `-restart` 替换。端口被别的程序占着时它直接报错，不动任何进程。`stop` 只结束一个自己报了身份（`GET /api/version`）、进程号又对得上的服务，所以不会误杀别的程序；升级前起的旧版本报不出身份，它会让用户手动停。后台启动靠进程进入独立会话，不依赖外部命令或某一种 shell；Windows 暂不支持后台启动，用 `serve`。服务日志在缓存目录下的 `serve-<端口>.log`。

服务只监听本机，读的是本地代码，不要暴露到网络上。一个服务能打开任意仓库，换仓库不用重启；模型改完代码，刷新页面就能看到新的结果。

仓库和对比的两端都写在地址里，任何一个状态都能当书签，也能直接交给 Agent 打开：

| 地址 | 含义 |
|---|---|
| `http://127.0.0.1:8899/` | 首页：选仓库，左右两列各选一个分支或提交，再进地图 |
| `/?repo=<仓库绝对路径>` | 最近一次提交 → 工作区（含未提交的改动） |
| `/?repo=<仓库>&base=main` | main 的分叉点 → 工作区 |
| `/?repo=<仓库>&base=<ref>&target=<ref>` | 任意两个版本。`ref` 可以是分支名、tag 或提交哈希；`target` 不写就是工作区 |
| `/?pick=<仓库绝对路径>` | 首页，并把对比选择器打开在这个仓库上 |

页面从上到下是一条路：**架构图**（层和模块，点一个模块看它的上下游和包）→ **模块视图**（一个模块一屏，点右侧的包进来。中间是这个模块的全部包，两侧是上游、下游的模块框，框里列的是包，线是包级别的依赖。左边是上游，也就是被依赖的一方；右边是下游，也就是依赖的一方，和架构图从上到下的方向一致。三列始终全量，变的只有明暗和线：选中中间一个包，亮的是它自己的上下游；点一个模块框的标题或空白处，亮的是这个模块和当前模块之间全部的依赖。整个页面只有两条点击规则：点包是选中这个包，图上和右栏任何地方的包都一样，点了它亮起来、右栏换成它的详情，不跳页；点模块是看这个模块和当前模块之间的关系，点了框亮、线亮，右栏换成那个模块的详情。只有「↗」才跳走，进到那个包所在的模块。箭头平时是浅色的，鼠标放在这一行上或者这一行被选中时才亮起来。三列上下居中，中间的包落在屏幕中间。两侧的框默认只列和当前模块有依赖的包；框底的「展开无关包」能把那个模块里其余的包也列出来（颜色更淡、没有线），想看一个模块的全貌时用，再点一次收起。亮着的线连到哪个包，那个包靠线的边上就有一个小圆点：下游的框圆点在行首，上游的框在行尾。鼠标放在图上的包、线上，或者右栏的包行上，两边的对应元素会一起亮，方便对照；移开就恢复。线只有亮着的才响应悬停，悬停时会加粗。页面里始终有一个选中的东西，再点一次不会取消；选中的是模块时，右栏显示那个模块的详情。名字写全，太长的折到下一行；有改动的包是橙色，这次新引入的外部依赖标着「新增」。右栏最上面固定着同组的包，点一个就切到下一个；「被依赖（上游）」「依赖（下游）」两块按模块分组，标题和顺序跟中间的图一致）→ **文件窗口**（有改动的文件点开是源码和 diff 并排，点 diff 里的一行，源码跳到对应位置）。页头的下拉能换仓库、换基线、换目标；面包屑能点着往回走；Esc 关掉文件窗口。

层名、模块名、角色和备注都能在页面上直接点开改，改完立刻生效，写回仓库的 `.fathom/architecture.yaml`。用输入法时，选字的那下回车不会触发保存，候选词定下来后再按一次回车。

## 给 Agent

替用户操作 fathom 的完整流程是一份独立的技能文件 [skills/fathom/SKILL.md](../skills/fathom/SKILL.md)：什么时候该推荐、怎么向用户说明成本、装好之后每一步怎么做、用完怎么收尾。README 里有一段可以直接放进 `AGENTS.md` 的说明，Agent 需要时会自己去读技能文件。

下面从「命令参考」起是查阅用的：命令、接口、配置文件格式、缓存位置。技能文件里引用的命令和参数以这里为准，改任何一边都要同步另一边。

## 命令参考

不带子命令就是 `index`。所有子命令的完整选项用 `fathomctl <子命令> -h` 看。

| 命令 | 做什么 | 输出到哪 |
|---|---|---|
| `fathomctl [index] -repo <仓库> [-rebuild]` | 索引工作区并把图存进缓存；`-rebuild` 忽略缓存 | 统计信息到终端；`-json <文件>` 整张图、`-dot <文件>` 包依赖图 |
| `fathomctl arch -repo <仓库> [-json] [-pkgs]` | 打印架构骨架：层、模块、模块间依赖、枢纽、循环依赖 | 只到标准输出。`-json` 输出 JSON；`-pkgs` 列出每个模块的全部包和每个包所在的层 |
| `fathomctl diff -repo <仓库> [-base <ref>] [-target <ref>]` | 比较两个版本的结构变化，默认 HEAD → 工作区 | 报告到标准输出；`-json <文件>` 写文件 |
| `fathomctl serve [-repo <仓库>] [-addr <地址>] [-base <ref>] [-target <ref>]` | 前台起本地服务，默认 `127.0.0.1:8899` | 网页 |
| `fathomctl start`，参数同 `serve`，另有 `[-restart] [-open=false]` | 后台起服务并打开浏览器。已有当前版本的服务就不重复起；加 `-restart` 把别的版本换掉 | 服务在后台；版本、进程号、地址到终端 |
| `fathomctl status [-addr <地址>]` | 报告服务在不在跑、哪个版本、进程号、地址 | 终端 |
| `fathomctl stop [-addr <地址>]` | 停掉后台服务；端口上是别的程序时拒绝，不动任何进程 | 终端 |
| `fathomctl view -repo <仓库> [-out <文件>] [-base <ref>] [-target <ref>]` | 生成一个自包含的 HTML 文件，双击就能看 | 文件，默认 `fathom.html`。只有图，不能点开代码 |
| `fathomctl cache list` | 缓存在哪、多大、每个仓库有多少快照 | 终端 |
| `fathomctl cache clean --repo <仓库> \| --all` | 删缓存 | 终端 |
| `fathomctl version` | 当前程序是哪个版本；源码构建的会说明是源码构建 | 终端 |
| `fathomctl upgrade [-check]` | 和 Go 模块代理上的最新版本比较，不一样就重装并清空索引缓存；`-check` 只报告、不安装 | 终端 |

`arch -json` 的顶层字段：`repo`、`lang`、`module`；`bands` 是层（`index`，第 0 层是入口）；`groups` 是模块（`path` 是键、`display` 是显示名、`band` 是所在层、`min/max` 是层的范围、`packages` 是包路径、`inDegree/outDegree` 是被依赖和依赖的次数、`label/role/note` 是人写的标注）；`edges` 是模块间依赖（`from` 使用方、`to` 被使用方、`count` 是两边有导入关系的包的对数、`violation` 表示底层反过来依赖了更靠入口的模块、`mutual` 表示互相依赖）；`hubs` 是被依赖最多的包；`cycles` 是循环依赖的路径；`packages` 是每个包所在的层。

`index -json` 输出的图只有五种节点（文件、包、类型、函数、方法）和四种边（包含、导入、调用、引用），字段定义在 [schema/graph.go](../schema/graph.go)。

## HTTP 接口

服务带 `-repo` 启动时，接口里的 `repo` 参数可以省略。返回文件和 diff 的接口是纯文本，其余是 JSON。

| 接口 | 参数 | 返回 |
|---|---|---|
| `GET /api/version` | 无 | 服务的身份：`app`、`version`、`pid`、`addr`。`fathomctl start`、`stop`、`status` 靠它认出自己的服务 |
| `GET /api/repo` | `repo` | 仓库信息：`path`、`name`、`branch`、`head`、`changed`（未提交的文件数）、`lang`（当前用的语言）、`langs`（所有可选语言）、`langAuto`（自动认出来的语言）、`langConfigured`（配置里写的）、`langError`、`local` 和 `remote`（分支）、`tags` |
| `GET /api/log` | `repo`、`ref`（看哪个分支的历史）、`skip`、`n`（一页几条，最多 200） | 提交列表，每条有 `hash`、`short`、`head`、`branches`、`tags`、`author`、`time`、`subject` |
| `GET /api/listdir` | `path`（目录，支持 `~`） | 这个目录下的子目录：`name`、`path`、`repo`（是不是 git 仓库）。用来让用户挑仓库 |
| `GET /api/file` | `repo`、`path`（相对仓库根）、`ref`（读这个版本）或 `target` | 文件内容 |
| `GET /api/diff` | `repo`、`path`、`base`、`target` | 这个文件在这次对比里的 unified diff |
| `POST /api/annotate` | `repo`；请求体 `{"kind":"group","key":"<分组路径>","field":"label","value":"<内容>"}` | 把一处标注写进 `.fathom/architecture.yaml`。`kind` 是 `group` 或 `band`；`field` 是 `label`、`role` 或 `note`；`band` 的 `key` 是层号 |
| `POST /api/config` | `repo`；请求体 `{"lang":"go"}` | 写 `.fathom/config.yaml`。`lang` 是 `auto` 或空表示删掉这项，回到自动识别 |

右栏里只有四种内容，各有一种标签，看标签就知道是什么：蓝色的「包」、紫色的「模块」、灰色的「符号」、橙色的「文件」。每个块标题的最前面是这块内容的标签，后面是说明和数量；每一行的第二格是这一行的标签。右栏开头还有一个标签说明这一屏是什么：「模块」是模块详情（名字、角色、备注可以点开改，下面是它的上下游和包），「包」是包详情，「外部依赖」是仓库之外被当前模块引用的包。

## 仓库里的配置文件

两个文件都放在仓库的 `.fathom/` 目录下，都进版本库，团队共享。没有它们 fathom 一样能用，只是层和模块只有路径，没有名字。

`.fathom/config.yaml`，指定语言：

```yaml
lang: go
```

`.fathom/architecture.yaml`，给人读的名字。层的键是层号；模块的键是分组路径，以 `fathomctl arch -json` 里的 `groups[].path` 为准：

```yaml
bands:
  "0": 命令行入口
  "11": 领域模型
groups:
  internal/app:
    label: 应用编排
    role: 把领域对象组织成一次用例
    note: 这一层不应该直接依赖 cmd
  "internal/app#5":
    label: 轮次编排
```

带 `#` 的分组是自动拆出来的：一个目录里的包依赖方向不一致时，fathom 会把它按层拆成几片。代码变了拆法可能跟着变，这类键会比普通目录不稳定一些；对不上任何模块的旧名字，`fathomctl arch` 会在末尾提醒。

格式上只需要注意三点：不写空字符串（在页面上把名字清空，就是把这个键删掉），键按第一次写入的先后排列，缩进随意（页面上保存时沿用文件原来的缩进，新文件用两格）。在页面上改名字只动被改的那一处，注释和顺序都保留；手写文件里的空行和文件头的 `---` 会在第一次保存时去掉。个人备注文件里如果覆盖了同一个字段，在页面上改这个字段会把那条个人覆盖清掉，不然页面上看到的还是旧值。个人备注不想提交的话，可以放在用户配置目录下的 `fathom/annotations/<仓库散列>.yaml`（macOS 在 `~/Library/Application Support/`，Linux 在 `~/.config/`），格式相同，会覆盖仓库级的同名标注。

## 缓存

索引结果存在用户缓存目录，不在仓库里：macOS 是 `~/Library/Caches/fathom`，Linux 是 `~/.cache/fathom`，Windows 是 `%LocalAppData%\fathom`。环境变量 `FATHOM_CACHE_DIR` 能改位置，Agent 和 CI 的 home 目录经常是临时的，建议指到一个稳定的地方。

```bash
fathomctl cache list
fathomctl cache clean --repo /path/to/repo
fathomctl cache clean --all
```

快照键只看 git 状态。升级 fathom 之后，如果索引结果的表达方式变了，旧快照不会自动失效，用 `cache clean` 或 `index -rebuild` 重建一次。

## 限制和已知问题

- 对比的基线来自 git 历史。一个还没有任何提交的仓库只能看工作区的架构，没有「改了什么」。
- 调用关系是按名字和写出来的类型解析的。Go 用的是完整的类型检查；JS/TS 和 Java 靠语法树加类型标注，推断出来的类型（`var`、泛型返回值、链式调用）不建调用边。
- JS/TS 的路径别名只读仓库根目录那一份 `tsconfig.json`，每个子包各配一套别名的大仓库会漏。
- 上千个模块的 monorepo 在架构图上一屏画不下。Agent 用 `arch` 读文本不受影响；页面上需要缩放。
- 架构页只画包和包之间的导入关系。符号级的调用边在图数据里（`index -json`），不在页面上画。
