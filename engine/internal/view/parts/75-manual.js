// ---------- 说明书 ----------
// 页面上凡是需要解释的地方，只放一个问号（带 data-manual="标签名" 的元素），点开说明书并定位到那个标签，
// 页面上不再放大段的使用说明。一个话题一个标签，内容写在 MANUAL 里，加一个话题就是往里加一项。
// 别处也能直接调 openManual('标签名') 打开并定位。
const MANUAL = [
  {
    // 排在最前面：页头常驻的「说明」入口点开停在这里，openManual() 不带参数（或者给了一个没有的标签）时也落在这一页
    name: '名词',
    html: `
<p class="manual-lead">地图上只有四类东西：包、把包连起来的依赖、按层排的模块框、几个标记。下面按这个顺序说每个词是什么、程序怎么认。下文的 A -&gt; B 读作「A 导入 B」。</p>
<h3>代码的单位</h3>
<ul>
  <li><b>包</b>：地图的最小单位，对应仓库里的一个目录；TypeScript 里带 package.json 的子包各算一个。测试文件算在它测的那个包里，不单独成包，也不产生依赖。</li>
  <li><b>模块</b>：架构图上的一个框。大多数模块是「同一个目录下的包」，拆分、合并、人划的分组也会产生模块，见「规则」。名字默认是目录的最后一段，重名时带上上一级目录。</li>
  <li><b>自定义分组</b>：人在标注文件里划出来的模块，和目录无关；左上角有绿色图钉。</li>
  <li><b>循环模块</b>：互相离不开、拆不开的一团包并成的一个框，红色虚线，名字以「循环：」开头。里面的包分不出上下，要先解开循环才能各归各层。</li>
</ul>
<h3>包之间的关系</h3>
<ul>
  <li><b>依赖</b>：A 的代码里导入了 B，就是一条 A -&gt; B 的依赖。线从 A 画到 B，箭头落在 B 上。架构图上跨行的线越粗，两个模块之间涉及的包越多；同一行的线是固定的细线。</li>
  <li><b>上游、下游</b>：以正在看的那个模块为准。导入它的模块叫上游，在图上更靠上；它导入的模块叫下游，在图上更靠下。A -&gt; B 时，站在 A 看，B 是它的下游；站在 B 看，A 是它的上游。</li>
  <li><b>仅类型的依赖</b>：TypeScript 里的 <code>import type { 会话 } from "./session"</code> 只在类型标注里用到，编译成 JavaScript 以后这一行就不存在了。这种导入记成一条「仅类型的依赖」，图上是细虚线，排行时不算。</li>
  <li><b>长线</b>：隔了 3 行以上的依赖，默认画得很淡，详见「长线」。</li>
</ul>
<h3>从哪里开始数</h3>
<ul>
  <li><b>入口</b>：程序开始跑的地方，由语言插件认。Go 是 package main 的包，Java 是含 main 方法的类所在的包，TypeScript 是根包、带 bin 的包、带启动脚本的包、页面脚本所在的包。框上有「入口」标记。</li>
  <li><b>库入口</b>：库对外开放的入口，目前只有 TypeScript 会报，是那些不是程序、但 main 或 exports 这类字段指到源码的包。</li>
  <li><b>根</b>：入口和库入口合起来叫根。判断连没连着、算包的深浅，都从根出发。</li>
  <li><b>层</b>：图上的一行，一个模块占一行。第几行是按模块排出来的，见「规则」第 3 步。</li>
</ul>
<h3>不在层里的</h3>
<ul>
  <li><b>未连到入口</b>：从任何根都走不到的模块，放在图的最上面、单独一块。可能是没人再调用的旧代码，也可能是入口漏认了，得人来看。</li>
  <li><b>孤岛包</b>：谁都不依赖、也没人依赖的包。</li>
  <li><b>仓库文件</b>：改了、但不属于任何模块的文件。</li>
</ul>
<h3>变更标记</h3>
<p>有变更的包是橙色，这次新建的包标「新增」。</p>
`,
  },
  {
    name: '依赖怎么来',
    html: `
<p class="manual-lead">地图不猜，只读代码里写明的关系。从打开仓库到得到「谁依赖谁」一共五步。</p>
<ol>
  <li><b>认语言</b>：根目录有 go.mod 用 Go 插件，有 package.json 用 TypeScript 插件，有 pom.xml 或 build.gradle 用 Java 插件；也可以在首页手动选。</li>
  <li><b>找包</b>：按目录找。示例、基准、固定数据这类目录，第三方的依赖（node_modules、vendor 这些）和构建出来的产物，都不进地图。</li>
  <li><b>读导入</b>：每个源文件里的导入语句换成「包 -&gt; 包」的依赖；仓库之外的依赖只记一个外部节点，不参与排行。</li>
  <li><b>认入口</b>：按「名词」里三种语言各自的判据，入口和库入口合起来是根。</li>
  <li><b>从根走一遍</b>：走得到的包才会被排行，走不到的归「未连到入口」。</li>
</ol>
<p>到这里得到的是一张「谁依赖谁」的表。怎么把它变成模块和层，见「规则」。</p>
`,
  },
  {
    // 规则的正文是主会话按引擎的算法写的（记号：单个字母是一个包，花括号是一个模块）；哪一条和页面对不上，回报里指出来，不在这里自己改
    name: '规则',
    html: `
<p class="manual-lead">目标只有一条：有依赖的两个模块，导入的一方必须排在被导入的一方上面。下面是程序依次做的三步。</p>
<p class="manual-note"><b>记号</b>：单个字母 A、B、C 是一个包；{A, C} 是一个模块，也就是一组包。箭头读作「导入」，{A, C} -&gt; B 表示这个模块里有包导入 B。</p>
<h3>第 1 步：找出谁离不开谁</h3>
<ul>
  <li>A -&gt; B -&gt; A（绕更多步回到 A 也一样）：A 和 B 谁也离不开谁，分不出上下，当成一个整体 {A, B}，后面不拆开。</li>
  <li>分属不同目录的一大团，能按目录切成两块够大的（各不少于 5 个包）就切开，只保留条数多的那个方向，另一个方向画成红虚线；切不出来就整团算一个循环模块。</li>
</ul>
<h3>第 2 步：把包归成模块</h3>
<ul>
  <li>自定义分组先定。人在标注文件里点名的包归到那个分组，不参与后面的自动拆分和合并。</li>
  <li>同一个目录的包并成一个模块。A、B 在同一个目录，不管 A -&gt; B、B -&gt; A 还是没有关系，都是 {A, B}。只有一个包的子目录并进上一级目录的模块。</li>
  <li>该拆的拆。一个模块要整个在它导入的模块上面，位置看它里面最靠下的那个包。{A, C} -&gt; B 的时候，C 不能在 B 的下面，也不能和 B 一样靠下；不然这个模块就不在 B 的上面，要把 A 拆出去。一共三种情况：
    <ul>
      <li><b>C 在 B 下面</b>：A -&gt; B -&gt; C，A 和 C 在同一个目录。{A, C} 里 A 在 B 上面、C 在 B 下面，拆成 {A} 和 {C}。</li>
      <li><b>C 和 B 一样靠下</b>：A -&gt; B，D -&gt; B，D -&gt; C，A 和 C 在同一个目录。B 被 A、D 导入，C 被 D 导入，所以 C 和 B 一样靠下，{A, C} 也就和 B 一样靠下。把 A 拆出去：{A} -&gt; B 朝下，剩下的 {C} 和 B 并排。</li>
      <li><b>互相导入</b>：甲目录里有 A、C，乙目录里有 B、D；A -&gt; B，D -&gt; C。这样 {A, C} -&gt; {B, D}，同时 {B, D} -&gt; {A, C}。A 从 {A, C} 里拆出去，D 从 {B, D} 里拆出去。拆完是 {A} -&gt; {B}、{D} -&gt; {C}，每条线都朝下。</li>
    </ul>
  </li>
  <li>拆出来的模块怎么叫：只剩一个包的，直接用这个包的路径；还有好几个包的，叫「原名#序号」。</li>
  <li>一对一的合并。{A, C} -&gt; {B, D}，{A, C} 没有别的下游，{B, D} 没有别的上游，这两个模块之间就没有分叉，合成 {A, B, C, D}。合完可能又出现一对一，继续合到没有为止。自定义分组不并别人，也不被并。合并后的名字用包多的那一方，一样多用被导入的那一方，页面上可以改名。</li>
</ul>
<h3>第 3 步：给模块排行（这一步排的是模块，例子里的甲、乙、丙、丁都是模块）</h3>
<ul>
  <li>先把所有模块都放在第 0 层。没有上游的留在第 0 层，其余全部下沉到第 1 层。</li>
  <li>再看第 1 层：上游都已经停在它上面的，留在第 1 层；其余的再下沉到第 2 层。这样一层一层往下看，直到所有模块都停下来。</li>
  <li>甲 -&gt; 乙 -&gt; 丙：甲在第 0 层，乙在第 1 层，丙在第 2 层。</li>
  <li>甲 -&gt; 乙，甲 -&gt; 丙：乙和丙并排在第 1 层。</li>
  <li>甲 -&gt; 乙 -&gt; 丙，丁 -&gt; 丙：丙停在第 2 层，不跟着丁走。</li>
  <li>一个模块只占一层。它里面的包有深有浅，不影响它停在哪一层。</li>
  <li>想看含入口的模块都固定在第 0 层的旧排法，在页面地址的最后加上 pin=1。</li>
</ul>
<h3>收尾</h3>
<ul>
  <li>从根走不到的模块放到最上面单独一块，谁都不依赖也没人依赖的包放进「孤岛包」。</li>
  <li>深红、两头都有箭头的虚线是互相依赖：A -&gt; B 同时 B -&gt; A。第 1 步切开一大团时，两个方向都会画出来，其中条数少的那个方向是反向依赖，画成红虚线。</li>
</ul>
`,
  },
  {
    // 每一条都对着页面核过（见 65-events、82-nav、50-focus、72-anno、90-split、55-crumb）；
    // 和页面对不上的地方按页面改了，改了哪几句在回报里列着
    name: '怎么操作',
    html: `
<p class="manual-lead">按页面从上到下的顺序，一共六处，每一处两三句话。</p>
<h3>1. 架构图</h3>
<p>点模块是选中并看它，右栏显示它的详情；点空白处取消。双击模块进入它的模块视图；选中后框的右边冒出两个圆按钮，一个改名、一个进入模块视图。</p>
<h3>2. 模块视图</h3>
<p>上游、当前模块、下游三列，都是模块框加包。点中间的包是选中并看它；点上游或下游的框，图上只留当前模块和它的关系线，右栏换成那个模块的详情。</p>
<p>两侧的框默认只列有关系的包，框底可以展开无关包。</p>
<h3>3. 右栏</h3>
<p>头部的名字、角色、备注都能点开直接改，回车或者点到别处就保存，写回仓库的 .fathom/architecture.yaml；每一块能折叠。</p>
<p>在模块视图里，点包列表里的一行，图上对应的包亮起来，右栏不变；行尾的 ↗ 进到那个模块并选中它。</p>
<h3>4. 自定义分组</h3>
<p>在包列表里点「＋」把包加进分组或新建分组；分组详情里可以移除包、删除分组（删除要点两下）。</p>
<h3>5. 看改动</h3>
<p>左侧的文件树列出这次对比里改动的全部文件，按目录排，点目录可以收起；文件多时在顶上的查找框里输入文字或正则来过滤，也可以切成「去掉匹配的」，比如不看测试文件。点一个文件就打开文件窗口，左边是 diff、右边是「对照最终代码」，也就是改动以后的样子（删除的文件显示的是删除之前的代码），点 diff 里的一行，右边跳到对应的位置。连着点文件就是切换文件。鼠标放在文件或目录上，图上包含它的模块会亮起来。从文件树点开一个文件时，右栏换成这个文件所在的包；文件窗口开着的时候，右栏里的类型和函数按文件分组，点另一个文件的名字就切换到那个文件。</p>
<p>鼠标放在文件树的文件或目录上，图上包含它的模块会亮；反过来，鼠标放在图上的模块框或包上，文件树里属于它的改动文件会亮。模块视图里，选中的包（或者整个模块）的改动文件一直亮着。</p>
<p>文件窗口顶上可以切换两种看法：「diff 对照」是左边 diff、右边对照最终代码；「左右并排」是左边改动之前的代码、右边改动以后的代码，逐行对齐、一起滚动，删除的行只在左边（红底），新增的行只在右边（蓝底）。选哪一种会记住。</p>
<p>页头写的是现在比的是哪两个版本；想换分支，或者换一种比未提交改动的方法，点旁边的「换分支」回到首页重新选。首页两列选不同的分支时，基线默认落在两个分支的分叉点上，比的就是目标分支自己做的改动。</p>
<h3>6. 面包屑和地址</h3>
<p>蓝字的段能点，点了是真的后退一步；浏览器的前进、后退同样可用；复制地址能带走当前这一屏。</p>
`,
  },
  {
    name: '长线',
    html: `
<p class="manual-lead">架构图上那些很淡的线叫<b>长线</b>：它连着的两个模块，隔了 3 层以上。</p>
<div class="manual-demo">
  <span><svg viewBox="0 0 96 20" aria-hidden="true"><path d="M4 16 C 36 16 60 4 92 4" fill="none" stroke="#d2dde6" stroke-width="1.6" opacity=".25"></path></svg>默认：很淡</span>
  <span><svg viewBox="0 0 96 20" aria-hidden="true"><path d="M4 16 C 36 16 60 4 92 4" fill="none" stroke="#4a7fb5" stroke-width="2"></path></svg>选中它连着的模块：亮起来</span>
</div>
<h3>淡线是什么</h3>
<p>先说「层」。架构图把模块从上到下排成几行，上层可以用下层，下层不该反过来用上层（怎么排的见「规则」）。一条依赖从上面的行出发，落到的行和出发的行隔了 3 行以上，它就是长线：跨的行数多，线在图上画得特别长。</p>
<p>长线默认画得很淡，只告诉你「这两个模块之间有依赖」。选中一个模块，连着它的长线才亮起来，变得和别的线一样清楚。</p>
<h3>为什么把它画淡</h3>
<p>分层有两种常见的规矩。严格的分层只允许调用紧挨着的下一层，跳过中间层就算违规；宽松的分层允许跳，只要用的是下面的层就行。哪一种对，取决于这个仓库自己定的规矩。</p>
<p>fathom 不替人判定对错，所以不把长线画成警告，也不把它藏起来，只是压暗，等你选中模块时再提示出来。还有一个很实际的原因：很多模块都直接依赖最底下那几层的基础模块，这种线动辄几十条，全画成一样清楚，图的中间就成了一团。</p>
<h3>看到它该想什么</h3>
<p>大部分长线不用管。业务模块直接用最底层的公共模块（路径、日志、配置这类），跳过的只是公共层，这是常态。</p>
<p>值得停下来看一眼的，是<b>跳过了中间业务层</b>的线，比如界面那一层绕过服务那一层，直接去改数据。它不一定错，但可能意味着有一层被绕过了：那一层里本来该做的事，现在没人做。</p>
<h3>想再深入</h3>
<ul>
  <li><a href="https://www.archunit.org/userguide/html/000_Index.html" target="_blank" rel="noopener noreferrer">ArchUnit 用户指南</a>：看「Layer Checks」那一节。示例规则里，每一层只允许紧挨着的上一层访问，这就是严格的分层。</li>
  <li><a href="https://arxiv.org/abs/1503.04916" target="_blank" rel="noopener noreferrer">A Model of Layered Architectures</a>（Marmsoler、Malkis、Eckhardt，2015）：用数学的方式把「分层」说清楚，讨论层和层之间的依赖关系。</li>
</ul>
`,
  },
  {
    name: '未提交的改动',
    html: `
<p class="manual-lead">还没提交的改动有<b>三种比法</b>，比的东西不一样。页头「对比」那一行写着现在用的是哪一种；换一种就点「换分支」，回首页重新选。</p>
<p><b>什么时候有「未提交」可比</b>：首页两列选的是同一个分支时，目标那一列才有「未提交」这一行和三种比法。两列选了不同的分支，比的就是两个分支：目标默认是目标分支最新的一个提交，基线默认是两个分支的分叉点（两边最后共同的提交），这样看到的正好是目标分支自己做的改动。</p>
<h3>先说暂存区</h3>
<p><b>暂存区</b>是 git add 之后、commit 之前放着改动的地方：add 过的改动先进这里，提交的时候一起进仓库。没 add 的还在工作区，也就是磁盘上的文件里。</p>
<h3>三种分别比什么</h3>
<p><b>全部</b>：最近一次提交到工作区。所有没提交的改动都在里面，add 过的和没 add 的不分。</p>
<p><b>已暂存</b>：最近一次提交到暂存区。只看已经 add 的，也就是<b>将要提交的内容</b>；还没 add 的新文件不在里面。</p>
<p><b>未暂存</b>：暂存区到工作区。只看 add 之后又改了的，和还没 add 的新文件。</p>
<h3>什么时候用哪种</h3>
<p>想看这一轮一共改了多少，用「全部」。<b>提交以前</b>检查一遍将要提交的内容，用「已暂存」，这时看到的和 git commit 要提交的是同一批。add 之后又改了一些，想确认还剩哪些没 add，用「未暂存」。</p>
`,
  },
];

const manualEl = document.getElementById('manual');
const manualCard = manualEl.querySelector('.manual-card');
const manualTabs = manualEl.querySelector('.manual-tabs');
const manualBody = manualEl.querySelector('.manual-body');
let manualTab = '';          // 正在看的标签
let manualOpener = null;     // 从哪个元素打开的，关掉以后焦点回到它
let manualTimer = 0;         // 关闭动效结束时把弹框真正藏起来的定时器

// 画面包屑一样重画标签栏和正文。没有这个标签就停在第一个
function showManualTab(name) {
  const i = Math.max(0, MANUAL.findIndex(t => t.name === name));
  manualTab = MANUAL[i].name;
  manualTabs.innerHTML = MANUAL.map((t, n) =>
    `<button type="button" class="manual-tab${n === i ? ' on' : ''}" role="tab" id="manual-tab-${n}" aria-selected="${n === i}" aria-controls="manual-page" tabindex="${n === i ? 0 : -1}" data-tab="${esc(t.name)}">${esc(t.name)}</button>`).join('');
  manualBody.innerHTML = `<div class="manual-page" role="tabpanel" id="manual-page" aria-labelledby="manual-tab-${i}">${MANUAL[i].html}</div>`;
  manualBody.scrollTop = 0;
}

// 打开说明书并定位到某个标签
// from 是打开它的那个元素（比如问号），没有给就记下此刻焦点在哪
function openManual(name, from) {
  // 已经开着时只是换标签，原来记下的「从哪打开的」要留着
  if (manualEl.hidden || !manualEl.contains(document.activeElement)) manualOpener = from || document.activeElement;
  showManualTab(name);
  clearTimeout(manualTimer);
  manualEl.hidden = false;
  manualEl.classList.remove('on', 'out');
  // 页面其余部分设成 inert：Tab 和读屏软件都进不到弹框后面
  document.querySelector('header').inert = true;
  document.querySelector('main').inert = true;
  // 先按「没开」的样子画一帧再加分，才有从关到开的过渡
  void manualEl.offsetWidth;
  manualEl.classList.add('on');
  manualTabs.querySelector('.manual-tab.on').focus({ preventScroll: true });
}

function closeManual() {
  if (manualEl.hidden) return;
  manualEl.classList.remove('on');
  manualEl.classList.add('out');
  document.querySelector('header').inert = false;
  document.querySelector('main').inert = false;
  clearTimeout(manualTimer);
  manualTimer = setTimeout(() => { manualEl.hidden = true; manualEl.classList.remove('out'); }, 160);
  // 焦点回到打开它的那个问号上。是程序调用的、焦点本来在页面上别处，就回到那里；落在弹框自己身上就不用管
  if (manualOpener && manualOpener.isConnected && !manualEl.contains(manualOpener)) manualOpener.focus({ preventScroll: true });
}

// Tab 只在弹框里转：走到头就绕回另一头
manualEl.addEventListener('keydown', ev => {
  if (ev.key !== 'Tab') return;
  const items = [...manualCard.querySelectorAll('button, a[href]')].filter(el => el.tabIndex >= 0);
  const first = items[0], last = items[items.length - 1], at = document.activeElement;
  if (ev.shiftKey && (at === first || !items.includes(at))) { ev.preventDefault(); last.focus(); }
  else if (!ev.shiftKey && (at === last || !items.includes(at))) { ev.preventDefault(); first.focus(); }
});
// 左右方向键在标签之间切换，换到头绕回另一头
manualTabs.addEventListener('keydown', ev => {
  if (ev.key !== 'ArrowLeft' && ev.key !== 'ArrowRight') return;
  const i = MANUAL.findIndex(t => t.name === manualTab);
  showManualTab(MANUAL[(i + (ev.key === 'ArrowRight' ? 1 : MANUAL.length - 1)) % MANUAL.length].name);
  ev.preventDefault();
  manualTabs.querySelector('.manual-tab.on').focus();
});
manualTabs.addEventListener('click', ev => {
  const b = ev.target.closest('.manual-tab');
  if (!b || b.dataset.tab === manualTab) return;
  showManualTab(b.dataset.tab);
  manualTabs.querySelector('.manual-tab.on').focus();
});
// 关：右上角的关闭、底部的按钮、点遮罩
manualEl.addEventListener('click', ev => { if (ev.target.closest('.manual-x, .manual-ok, .manual-mask')) closeManual(); });
// ESC 也关。在捕获阶段就拦下：文件窗口也用 ESC 关，说明书开着的时候只关说明书，下一次按 ESC 才轮到它
document.addEventListener('keydown', ev => {
  if (ev.key === 'Escape' && !manualEl.hidden) { ev.preventDefault(); ev.stopImmediatePropagation(); closeManual(); }
}, true);
// 页面上任何带 data-manual 的元素（问号）都能打开说明书并定位到那个标签
document.addEventListener('click', ev => {
  const b = ev.target.closest('[data-manual]');
  if (b) openManual(b.dataset.manual, b);
});
