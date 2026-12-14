// ---------- 标题区：首页、仓库、从哪到哪、缓存 ----------
// 仓库和对比的两端都是 URL 参数：换仓库是页头的下拉，换分支回首页重新选（见下面的「换分支」）。任何一个状态都能当书签。
const repoPath = DATA.repo || '';
const PARAMS = DATA.params || { repo: repoPath };
// 暂存区（git add 过、还没提交的改动）是 base、target 多出来的一个保留值，值写成 index。
// 没提交的改动因此有三种比法：全部（base 不写、target 不写：最近一次提交到工作区）、
// 已暂存（target=index：最近一次提交到暂存区，也就是将要提交的内容）、未暂存（base=index：暂存区到工作区，含没 add 的新文件）。
// 仓库里真有一个叫 index 的分支或标签时按那个引用算，这种极少。
const INDEX = 'index';
// 不是 git 仓库时没有对比（候选里的第一项写着「不是 git 仓库」），页头只写这一句，也不出「未提交」那几个字
const IS_GIT = (DATA.targets || []).length > 0;
// 三种比法各自对应的两端
const UMODES = [{ id: 'all', base: '', target: '' }, { id: 'staged', base: '', target: INDEX }, { id: 'unstaged', base: INDEX, target: '' }];
// 现在比的是三种里的哪一种；是别的组合（分支对分支）就是 null
const uMode = () => UMODES.find(m => (PARAMS.base || '') === m.base && (PARAMS.target || '') === m.target) || null;
// 这次比的范围：已暂存 / 未暂存；不是这两种就是空。右栏「本次变更」、页头概览、文件窗口里用
const changeScope = () => PARAMS.target === INDEX ? '已暂存' : PARAMS.base === INDEX ? '未暂存' : '';
const changeTitle = () => '本次变更' + (changeScope() ? '（' + changeScope() + '）' : '');
// 文件窗口里一端叫什么：暂存区那一端写「暂存区」，其余照服务端给的名字
const sideName = (which, raw) => (PARAMS[which] === INDEX ? '暂存区' : raw);
// 页头只写产品名，仓库名在旁边的下拉框里
document.getElementById('title').textContent = 'fathom';
// 当前分支写在仓库名后面。页面数据里没有单独的字段，从对比说明那句话里取（「工作区（当前在 main）」）
const branchMatch = /当前在 ([^）)]+)/.exec((DATA.compare && DATA.compare.text) || '');
const branchTag = document.getElementById('branchTag');
if (branchMatch) { branchTag.hidden = false; branchTag.textContent = branchMatch[1]; }

// 切仓库、切对比都是跳页面，服务端可能要索引几秒。跳之前先盖一层转圈，
// 新页面一出来自然就盖掉了。
function showLoading(msg) {
  document.getElementById('loadingText').textContent = msg;
  document.getElementById('loading').classList.add('on');
}

// 跳到一组新的 URL 参数。change 里值为 null 的删掉该参数，其他保留当前值。
function go(change) {
  const q = new URLSearchParams(location.search);
  Object.keys(change).forEach(k => { if (change[k]) q.set(k, change[k]); else q.delete(k); });
  // 换仓库：原来停在哪个模块、哪个包，换个仓库就没有了。只是换对比的两端时保留，页面回来还落在原来那一屏
  if (change.repo) ['m', 'p', 'b', 'g', 'f', 's'].forEach(k => q.delete(k));
  showLoading(change.repo ? '正在打开仓库，第一次要索引几秒…' : '正在对比，第一次用到某个版本要索引几秒…');
  // 等 50 毫秒再跳，保证转圈先画出来；这点延迟人感觉不到
  setTimeout(() => { location.href = '/?' + q.toString(); }, 50);
}

document.getElementById('homeLink').addEventListener('click', () => {
  showLoading('正在回首页…');
  setTimeout(() => { location.href = '/?repo='; }, 50);
});

// 输入法正在选字时按的回车和 Esc 不是给编辑框的：回车是把候选词定下来，Esc 是收起候选。
// 这时 keydown 的 isComposing 为 true、keyCode 是 229。不看这两个标记就会在选字途中保存：
// 存下的是拼音，候选词随后又被补进重画后的编辑框，名字就成了「拼音 + 中文」两份。
// Safari 不一样：它等选字结束了才发这个回车，前两个标记都已经没了，所以再记一下「刚结束选字」的时刻。
let composeEndedAt = -1e9;
document.addEventListener('compositionend', () => { composeEndedAt = performance.now(); }, true);
function isImeKey(ev) {
  return ev.isComposing || ev.keyCode === 229 || performance.now() - composeEndedAt < 80;
}

const repoSel = document.getElementById('repoSel');
(DATA.repos || []).forEach(rp => repoSel.add(new Option(rp.name, rp.path, false, rp.current)));
repoSel.addEventListener('change', () => {
  const v = repoSel.value;
  if (v === repoPath) return;
  // 换仓库不带基线：别的仓库未必有这个分支
  go({ repo: v, base: null, target: null });
});

// 对比的两端是静态文字（见 22-body.html 的 cmpText）：写清现在比的是哪两个版本，末尾是「换分支」按钮。
// 原来这里是两个下拉和一排三段切换，信息太少，用户基本用不到：换分支改成回首页重新选
const cmpText = document.getElementById('cmpText');
// 文字取现成的 compareText（「比较：A → B」，服务端按两端写的人话），前面的「比较：」去掉，旁边已经有「对比」两个字；
// 不是 git 仓库时它没有，退回候选里的第一项
const refLabel = (list, cur) => ((list || []).find(e => e.ref === (cur || '')) || {}).label || '';
const cmpLine = (DATA.compare && DATA.compare.text) || '';
const cmpFallback = IS_GIT ? refLabel(DATA.refs, PARAMS.base || '') + ' → ' + refLabel(DATA.targets, PARAMS.target || '') : (refLabel(DATA.refs, '') || '没有对比');
cmpText.textContent = (cmpLine || cmpFallback).replace(/^比较：/, '');
const threeWays = '没提交的改动有三种比法：全部（最近一次提交 → 工作区）、已暂存（目标选「暂存区」）、未暂存（基线选「暂存区」）。换一种比法点「换分支」，回首页重新选。';
cmpText.title = ((DATA.compare && DATA.compare.tip) ? DATA.compare.tip + '\n' : '') + (IS_GIT ? threeWays : '');
// 比的是没提交的改动时，后面写明是三种里的哪一种；别的组合（分支对分支）不出这几个字
const umodeEl = document.getElementById('uncommitted');
if (IS_GIT && uMode()) {
  umodeEl.hidden = false;
  document.getElementById('umodeName').textContent = { all: '全部', staged: '已暂存', unstaged: '未暂存' }[uMode().id];
}
// 换分支：回首页，打开这个仓库的对比选择（/?pick=仓库路径）
document.getElementById('pickBtn').addEventListener('click', () => {
  showLoading('正在回首页…');
  setTimeout(() => { location.href = '/?pick=' + encodeURIComponent(repoPath); }, 50);
});
const cacheInfo = document.getElementById('cacheInfo');
if (DATA.cache && DATA.cache.path) {
  cacheInfo.textContent = '缓存 ' + DATA.cache.size;
  cacheInfo.title = DATA.cache.path + '（fathomctl cache list 查看，cache clean 删除）';
}

// 层名就地改：在 SVG 文字的位置上盖一个输入框，回车保存、Esc 取消。不用弹窗。
function editBandLabel(b, textEl) {
  const r = textEl.getBoundingClientRect(), sr = stage.getBoundingClientRect();
  const inp = document.createElement('input');
  inp.className = 'inline-edit';
  inp.value = b.label || '';
  inp.placeholder = '这一层叫什么';
  inp.style.width = Math.max(160, r.width + 60) + 'px';
  inp._for = textEl;
  stage.appendChild(inp);
  placeInlineEdit(inp, textEl);
  inp.focus();
  inp.select();
  let closed = false;
  const finish = async save => {
    if (closed) return;
    closed = true;
    inp.remove();
    if (!save) return;
    const v = inp.value.trim();
    if (v === (b.label || '')) return;
    await saveAnno('band', String(b.index), v);
    b.label = v;
    render();
  };
  inp.addEventListener('blur', () => finish(true));
  inp.addEventListener('keydown', ev => {
    if (isImeKey(ev)) return;
    if (ev.key === 'Enter') { ev.preventDefault(); inp.blur(); }
    if (ev.key === 'Escape') { ev.preventDefault(); finish(false); }
  });
}

// 接口都带上当前仓库和对比参数：服务不绑仓库，每次请求自己说清楚是哪个仓库
function apiUrl(path, extra) {
  const q = new URLSearchParams({ repo: repoPath });
  Object.keys(extra || {}).forEach(k => { if (extra[k]) q.set(k, extra[k]); });
  return path + '?' + q.toString();
}
// 页头那句当前页的基础信息：模块数、层数、符号数、问题数、变更数。
// 里面有从架构图算出来的数，图换了要重算，所以收在 buildSum 里
let sum = [];
function buildSum() {
  sum = [];
  // 模块数不含孤岛包组（它不占层），有孤岛包时另外写一句。口径和命令行的概览一致；没有孤岛包的仓库和原来一样
  const isl = islandGroup();
  sum.push(`${A.groups.length - (isl ? 1 : 0)} 个模块 / ${A.bands.length} 层`);
  // 未连到入口的模块和循环模块各另写一句，没有的不写
  const lost = A.groups.filter(g => g.unreachable).length, cyc = A.groups.filter(g => g.cycle).length;
  if (lost) sum.push(`未连到入口 ${lost} 个`);
  if (cyc) sum.push(`循环模块 ${cyc} 个`);
  if (isl && len(isl.packages)) sum.push(`孤岛包 ${len(isl.packages)} 个`);
  sum.push(`${Object.values(symbolsByPkg).reduce((s, l) => s + l.length, 0)} 个符号`);
  if (len(A.cycles)) sum.push(`${A.cycles.length} 个循环依赖`);
  const bad = (A.edges || []).filter(e => e.violation).length;
  if (bad) sum.push(`${bad} 条反向依赖`);
  const mutualPairs = new Set();
  (A.edges || []).filter(e => e.mutual).forEach(e => {
    mutualPairs.add([e.from, e.to].sort().join('|'));
  });
  if (mutualPairs.size) sum.push(`${mutualPairs.size} 对模块互相引用`);
  if (DATA.diff) {
    const pk = A.groups.filter(g => g.changed).length;
    const scope = changeScope();
    sum.push(`${pk} 个模块有${scope ? scope + '的' : ''}变更`);
    // 归不到任何模块的文件（README、文档、配置）单独算一句，对应图上最上面那一行
    if (looseFiles.length) sum.push(`另有 ${looseFiles.length} 个文件不在模块里`);
  } else if (DATA.baselineError || DATA.compareError) {
    // 基线或目标建不起来（比如那个版本还没提交过代码）：地图照常看，只是没有对比
    sum.push('没有对比：' + (DATA.compareError || DATA.baselineError));
  }
}
buildSum();
// 谁跟谁比写在上面那行静态文字里（cmpText）；HEAD、分叉点是什么放在它的悬停提示里
const summaryEl = document.getElementById('summary');
// 页头第二行、面包屑右边的当前页信息：架构页是整张图的规模和变更，模块视图是当前模块的规模和上下依赖
function renderSummary() {
  // 模块视图里，当前模块含入口包时在包数后面标一个「入口」：入口默认不固定在第 0 层，光看它排在第几层认不出来
  const parts = mode === 'focus' && currentGroup
    ? [`${len(currentGroup.packages)} 个包`, ...entryMarks(currentGroup), layerText(currentGroup), `上游 ${currentGroup.inDegree}`, `下游 ${currentGroup.outDegree}`]
    : sum;
  summaryEl.textContent = parts.join(' · ');
  // 这一行放不下时会被截掉，悬停能给全；对比的说明接在后面
  summaryEl.title = parts.join(' · ') + ((DATA.compare && DATA.compare.tip) ? '\n' + DATA.compare.tip : '');
  // 列的包都不在了的自定义分组：图上没有它，这里提一句，点开能删
  const empties = emptySplits();
  if (empties.length) {
    const a = document.createElement('a');
    a.textContent = ' ⚠ ' + empties.length + ' 个自定义分组已经空了';
    a.title = '这些分组里列的包都不在了，图上没有它们。点这里查看、删除';
    a.addEventListener('click', showEmptySplits);
    summaryEl.appendChild(a);
  }
  if (PARAMS.target) {
    const a = document.createElement('a');
    a.textContent = ' ← 改回工作区';
    a.title = '去掉 target 参数';
    a.addEventListener('click', () => go({ target: null }));
    summaryEl.appendChild(a);
  }
}

