# fathom

把代码仓库变成可下钻的结构地图，并告诉你每次改动落在架构的哪一层、波及多大。

## 安装和启动

需要 Go 1.24 或更新、git。项目是纯 Go，不需要 C 编译器。

```bash
go install github.com/goroutined/fathom/engine/cmd/fathomctl@latest
fathomctl arch -repo /path/to/repo        # 不开浏览器，先把架构读出来
fathomctl start -repo /path/to/repo      # 后台起服务并打开浏览器，地图在 http://127.0.0.1:8899
fathomctl upgrade                         # 以后更新用这一条；已是最新约一秒，有新版本才重装
```

全部命令、地址参数、HTTP 接口和配置文件见 [docs/quickstart.md](docs/quickstart.md)。从源码构建、更新、换端口、指定对比的两个版本，都在那里。

## 快速接入到当前项目

在你自己的项目里，对 Agent 说这一句就够了：

> 请把 fathom（https://github.com/goroutined/fathom）接入到当前项目：读它 README 里「写进 AGENTS.md 的一段」，原样放进本项目的 AGENTS.md（没有就新建，已有的在末尾加一节）。

Agent 会从网上读这份 README，把那段说明放进项目的 `AGENTS.md`。说明只有一段，记着它是什么、什么时候用、详情在哪；安装和操作细节都在说明指向的技能文件里，随用随取，所以不用把整份文档塞进项目。第一次真的要用时，Agent 会先向你说明成本，同意后再装；之后每次用之前自动更新，不用再管。

## 让 Agent 用它

下面这段就是上面一句话要放进 `AGENTS.md` 的说明。不想用 Agent 的话，自己复制进你项目的 `AGENTS.md`，或者直接发给 Agent 也行。它会在合适的场景向你推荐，先说清成本、征得同意，再自己去读使用详情、安装、操作；你只看结果。

### 写进 AGENTS.md 的一段

```text
fathom 是一个开源的本地工具，把一个代码仓库变成可下钻的架构地图（自动分层分模块、依赖方向、循环依赖），并能对比两个版本、把改动标在地图上，支持 Go、JS/TS、Java。当用户想了解一个陌生仓库的架构、review 一批改动（尤其是 AI 写的代码）落在架构的哪一层、排查模块间互相依赖或循环依赖、或给模块起人话名字时，可以推荐使用；安装、升级、启动服务、改配置文件都是对用户机器的修改，第一次使用前先向用户说明安装和运行成本并征得同意，只读的 arch、diff 命令不算。只是改几行代码、不需要理解整体结构时不要用。确定要用时，先读 https://github.com/goroutined/fathom/blob/main/skills/fathom/SKILL.md ，按里面的步骤安装和操作。
```

【可选】使用详情是一份真实的技能文件 [skills/fathom/SKILL.md](skills/fathom/SKILL.md)。想让 Agent 不联网也读得到。建议不在本地存放 skill，每次从网络读取最新的 skill 详情。如需本地请求 skill，也可以把它装成本地技能：`npx skills add goroutined/fathom`，或者把 `skills/fathom` 目录复制到 Agent 的技能目录（例如 `~/.agents/skills` 或 `~/.codex/skills`）。

## 它能做什么

- **看架构。** 自动把包归成模块、再把模块排成若干层，一个模块占一层（入口大体在上、基础在下；被别的模块用到的入口会往下沉，图上有标记），画出谁依赖谁，标出互相依赖、反向依赖和循环依赖。不靠人画图，也不靠大模型猜。
- **看改动。** 比较两个版本（默认最近一次提交到工作区），地图上标出哪些模块变了，左侧文件树列出这次改动的全部文件，点开就是 diff 和改动以后的代码。
- **改名字。** 机器分的层和模块只有路径；人读的名字、角色、备注在页面上直接改，写回仓库的 `.fathom/architecture.yaml`，团队共享。

支持 Go、JS/TS（语言名 `ts`，覆盖 .js .jsx .ts .tsx .mjs .cjs .mts .cts）、Java。按仓库根目录的清单文件自动认：`go.mod`、`package.json`、`pom.xml` 或 Gradle 构建文件；认不出或者一个仓库里有好几种，就在仓库里建 `.fathom/config.yaml` 写一行 `lang: go`。

速度：一个 11 万行的 Go 仓库索引半秒多；57 万行的 TS monorepo 约 2.8 秒、峰值内存 132MB；13 万行的 Java 仓库约 0.4 秒。文件没变时直接读缓存，几十毫秒。

## 给人和 Agent 的两个入口

页面对人友好，命令行对 Agent 友好，两边是同一份数据。

```bash
fathomctl start                        # 首页：选仓库、按分支挑两个提交、再进地图
fathomctl start -repo /path/to/repo     # 直接打开一个仓库；后台运行，stop 停，status 看
#   http://127.0.0.1:8899/?repo=/path/to/repo                            最近一次提交 → 工作区
#   http://127.0.0.1:8899/?repo=/path/to/repo&base=main                  main 的分叉点 → 工作区
#   http://127.0.0.1:8899/?repo=/path/to/repo&base=main&target=feat/x    预判 PR

fathomctl arch -repo /path/to/repo      # 架构骨架打到标准输出，-json 出 JSON
fathomctl diff -repo /path/to/repo      # 两个版本之间结构的变化，-base/-target 指定两端
fathomctl diff -repo /path/to/repo -staged   # 只看已经 git add、将要提交的；-unstaged 看还没 add 的
fathomctl cache list                   # 缓存在哪、多大；cache clean 删
fathomctl upgrade                    # 检查并更新到最新版本
```

## arch 长什么样

以 spring-petclinic 为例（节选，「分层」小节、每个模块下面列包的那几行和最后两小节都省略了）。大模型读不了图，读得了这个：

```
仓库 /path/to/spring-petclinic   语言 java
模块 3，未连到入口 1   层 3（每个模块只占一层：没人依赖它的模块在第 0 层，其余排在依赖它的模块的下一层；数字越大越靠基础）
孤岛包 1 个（不在任何层，不算在上面的模块数里）

模块
  第 0 层  org.springframework.samples.petclinic   包 1   被依赖 0   依赖 2
  第 1 层  vet   包 1   被依赖 1   依赖 1
  第 2 层  model   包 1   被依赖 3   依赖 0

未连到入口（从任何入口都走不到）  模块 1
  owner   包 1   导入 model

孤岛包（不在任何层：既不导入别的包，也没有别的包导入它）  包 1

依赖（箭头从使用方指向被使用方，数字是两边有导入关系的「包对」数：一个包导入另一个包算一对）
  org.springframework.samples.petclinic -> model   1
  org.springframework.samples.petclinic -> vet   1
  未连到入口：owner -> model   1
  vet -> model   1
```

开头括号里说的是这次用的排法：层按模块算，一个模块只占一层，没人依赖它的模块在第 0 层。带「未连到入口」的是从入口一路 import 不到的模块，「孤岛包」是谁都不依赖、也没人依赖的包，两类都不占层，所以开头那句把它们单独计数。

## diff 长什么样

```
对比   HEAD c11928b0 → 工作区
范围   1 个包 / 4 个符号 / 8 条边

google.golang.org/grpc   [导出面变更]
  +  func     Probe                            导出
  +  method   probeHolder.ZeroCall
  +  import   google.golang.org/grpc/balancer/grpclb/state
  !  func     lowercaseHelper   零引用

图例   + 新增    - 删除    ~ 修改    ! 新增但零引用
```

## 目录

```
docs/              quickstart 安装与使用；spec 设计决策与实测；schema 插件契约；snapshot 对比的两端和快照怎么存
skills/fathom/     给 Agent 的技能：什么时候用、怎么问用户、怎么操作；也能直接装成本地技能
schema/            数据契约：五种节点、四种边。插件和内核唯一的耦合点
plugins/go/        Go 语言插件，只能 import schema
plugins/ts/        JS/TS 插件（tree-sitter 纯 Go 运行时）：包是目录，认工作区和 tsconfig 别名
plugins/java/      Java 插件（tree-sitter 纯 Go 运行时）：包是 package，解析重载和继承链
plugins/internal/  插件共用的基础设施（treelang：解析、文件收集、去重、作用域），也只能 import schema
engine/
  cmd/fathomctl/   命令行入口，也是插件的登记处
  internal/arch    从图里推导架构骨架：分层、分组、拆模块、枢纽、环
  internal/view    把图和比较结果渲染成页面，以及 arch 的文本输出；页面按关注点拆在 parts/ 下，构建时拼成一个自包含的 HTML
  internal/server  本地 HTTP 服务和页面用的接口
  internal/index   索引编排：认语言、建图、问插件的规则版本
  internal/snapshot  准备对比两端要用的图：提交、工作区、暂存区各怎么拿，基线取分叉点
  internal/store   SQLite 快照存储和缓存的登记簿
  internal/diff    两个快照的结构比较
  internal/git     读 HEAD、工作区指纹、分支和提交列表、暂存区，出单个文件的 diff
  internal/annotate 标注文件和语言配置的读写；标注按节点改，保留注释和顺序
```

想接一种新语言，从 [docs/schema.md](docs/schema.md) 开始，Java 插件是最完整的模板。

## 设计约束

- 插件只能 import `schema`（和 `plugins/internal` 下同样只 import `schema` 的辅助包），引擎不能 import 插件。契约靠类型隔离。
- 节点 ID 由插件决定，内核只要求跨快照稳定。
- 语言特有的概念全部进节点的 `Attrs`，不进核心。
- 引擎同时只持有两个快照，不做历史。
- 整个服务只监听 127.0.0.1，读的是本地代码，不往外网暴露。
