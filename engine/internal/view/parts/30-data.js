window.__errs = [];
window.addEventListener('error', e => window.__errs.push(String(e.message) + ' @' + e.lineno));
const DATA = JSON.parse(document.getElementById('fathom-data').textContent);

const len = a => (a || []).length;
const MOD = DATA.module || '';
const symbolsByPkg = DATA.symbols || {};
// A 是当前的架构图。改完自定义分组会整张换掉（见 refreshArch），所以是 let
let A = DATA.arch || { bands: [], groups: [], edges: [], hubs: [], cycles: [] };

const symbolById = new Map();
Object.entries(symbolsByPkg).forEach(([pkg, list]) => {
  list.forEach(s => {
    const id = s.id || (s.kind + ':' + pkg + '.' + (s.recv ? s.recv + '.' : '') + s.name);
    symbolById.set(id, { ...s, pkg });
  });
});

// 包级依赖，模块视图要用
const pkgDeps = new Map();   // pkg -> [pkg]
const pkgRev = new Map();
(DATA.imports || []).forEach(e => {
  if (!pkgDeps.has(e.from)) pkgDeps.set(e.from, []);
  pkgDeps.get(e.from).push(e.to);
  if (!pkgRev.has(e.to)) pkgRev.set(e.to, []);
  pkgRev.get(e.to).push(e.from);
});

const changedPkg = new Map();
(DATA.diff && DATA.diff.Packages ? DATA.diff.Packages : []).forEach(p => {
  const t = len(p.Added) + len(p.Removed) + len(p.Modified) +
            len(p.NewImports) + len(p.GoneImports);
  if (t > 0) changedPkg.set(p.Pkg, p);
});

// 文件级变更：git 说哪些文件动了。符号级只看结构（增删符号、换文件），
// 改函数体这种在图上没有痕迹，但对 review 来说恰恰是最常见的改动，两层要合起来看。
const fileChanges = DATA.changes || [];
// 文件路径 → 这一条改动。左侧文件树按路径找文件（见 79-tree.js）
const fileChangeMap = new Map(fileChanges.map(c => [c.path, c]));
const filesByPkg = new Map();
fileChanges.forEach(c => {
  if (!c.pkg) return;
  if (!filesByPkg.has(c.pkg)) filesByPkg.set(c.pkg, []);
  filesByPkg.get(c.pkg).push(c);
});
// 归不到任何包的改动：README、docs、根目录的配置这些。它们不在任何模块的目录下，没有层也没有依赖，
// 架构图最上面单独给一行，右栏里按目录列出来。这样一次对比里改过的文件在图上一条不漏
const looseFiles = fileChanges.filter(c => !c.pkg).slice().sort((a, b) => a.path.localeCompare(b.path));
const topDir = p => { const i = p.indexOf('/'); return i < 0 ? '根目录' : p.slice(0, i); };
// 本次改过的符号，按节点 ID 记，符号胶囊据此标橙
const changedSym = new Set();
changedPkg.forEach(p => {
  (p.Added || []).concat(p.Modified || []).forEach(x => changedSym.add(x.Node.id));
});
function pkgChanged(p) { return changedPkg.has(p) || filesByPkg.has(p); }
// 变更标记：有文件就按行数说（+a −d）；没有 git 信息时退回符号数
function changeBadge(p) {
  const fs = filesByPkg.get(p);
  if (fs && fs.length) {
    let a = 0, d = 0;
    fs.forEach(c => { if (c.add >= 0) a += c.add; if (c.del >= 0) d += c.del; });
    return '+' + a + ' −' + d;
  }
  const s = changedPkg.get(p);
  return s ? '+' + len(s.Added) + ' ~' + len(s.Modified) + ' −' + len(s.Removed) : '';
}
// 这个包是不是这次才出现：包节点本身是新增的。
// 外部包出现这种情况，意思是有代码这次开始引用它，也就是新增了一个依赖；项目里的包则是这次新建的。
function pkgNew(p) {
  const s = changedPkg.get(p);
  return !!s && (s.Added || []).some(x => x.Node && x.Node.kind === 'package');
}
// 一句话说明这个包改了什么：新建的包、新引入的依赖直接写「新增」，其余写增删的行数或符号数。
// 不然外部包会显示成「+1 ~0 −0」，那个 1 是包节点自己，看了不知道是什么。
function changeLabel(p) {
  if (pkgNew(p) && !filesByPkg.has(p)) return '新增';
  return changeBadge(p);
}
// 右栏里的小标签。有改动是橙色，「新增」是蓝色，文字也不同，不只靠颜色区分。
function badgeHTML(p) {
  const text = changeLabel(p);
  return text ? `<span class="badge${text === '新增' ? ' new' : ''}">${esc(text)}</span>` : '';
}

// 包 -> 所属模块，聚焦视图按这个分组
const moduleOfPkg = new Map();
// 包 -> 层号（越大越靠近入口）。模块视图的中间一列按它排上下
let PKG_LAYER = {};
// 架构图上从包推出来的两样：每个模块里有几个包改了、每个包属于哪个模块。
// 图换了（改完自定义分组）要跟着重算，所以收在一个函数里
function adoptArch(na) {
  A = na;
  PKG_LAYER = A.pkgLayers || {};
  (A.groups || []).forEach(g => {
    g.changed = (g.packages || []).filter(p => pkgChanged(p)).length;
  });
  moduleOfPkg.clear();
  (A.groups || []).forEach(g => (g.packages || []).forEach(p => moduleOfPkg.set(p, g)));
}
adoptArch(A);

// 相对模块的短路径
function rel(pkg) {
  return MOD && pkg.startsWith(MOD + '/') ? pkg.slice(MOD.length + 1) : pkg;
}

