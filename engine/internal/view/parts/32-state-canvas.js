// ---------- 状态 ----------
let mode = 'arch';          // 'arch' | 'focus'
let currentGroup = null;    // 模块视图当前组
let selectedGroup = null;   // 架构视图选中的组
let selectedPkg = null;     // 模块视图选中的包
let expandedDeps = new Set(); // 已展开的依赖列表
let focusGroup = null;         // 模块视图里选中的上下游模块框，形如 'up:<模块路径>'；它和 selectedPkg 必有一个有值
let expandedBoxes = new Set(); // 模块视图里被点开「无关包」的模块框；换一个模块就收回去
let lastGrpClick = { path: '', at: 0 };   // 架构图上上一次点模块的时间和位置，用来给双击让路
let focusLayout = null;        // 模块视图最近一次画出来的中间那列的位置，进入时用来把选中的包居中
let focusMid = null;           // 中间那个模块框的位置，进入时没有选中的包，就把它的中心放到屏幕中间
// 查看态：右栏此刻显示的是哪个包、哪个模块框的详情。它和选中态（selectedPkg / focusGroup，图上亮着的那个）是两回事：
// 在图上点，两个一起换；在右栏点，只换选中态，右栏不动
const viewed = { pkg: null, box: null };
// 来路：这个模块视图是从哪些模块一路点进来的（每个模块是浏览器历史里的一条）。刷新页面不丢，历史里记着
let trail = (history.state && history.state.trail) || [];
let restoring = false;         // 正在按浏览器的前进/后退恢复页面：这时不能再往历史里压
let panelGroup = null;         // 右栏此刻展示的是哪个模块的详情
// 「仓库文件」不是模块：没有包、没有上下游，不进 A.groups（不然「N 个模块」会多算一个）。
// 但在架构页上它和模块一个待遇：能选中、选中后右栏显示它的详情、地址里记成 g=(仓库文件)
const LOOSE = { path: '(仓库文件)', label: '仓库文件', packages: [] };
// 孤岛包组：既不导入别的包、也没人导入它的包，引擎把它们并成一组，放在 A.groups 的最后一个，island 为真。
// 它不占层（层号是 -1），架构页上像「仓库文件」那样固定摆在最上面。标注保存以后数据会整份换掉，组对象跟着变，所以每次现找
const islandGroup = () => (A.groups || []).find(g => g.island) || null;
// 自定义分组的状态在 A.splits 里：每个分组现在有哪些包、哪些包列了但没生效（仓库里已经没有，或被写进了别的分组）
const splitOf = path => (A.splits || []).find(s => s.path === path) || null;
// 列的包都不在了的自定义分组：没有层，画不到图上，只在页头提醒
const emptySplits = () => (A.splits || []).filter(s => !(A.groups || []).some(g => g.path === s.path));
// 入口包：A.entries 是解析插件声明的入口包里对得上图的那部分，没有入口的仓库没有这个字段。
// 含入口包的模块在架构图的框上带「入口」标记，右栏头部和模块视图的页头摘要里也标出来（见 40-arch、60-panel、70-header）。
// 入口默认不固定在第 0 层：被别的模块用到的入口按普通规则排，所以要在图上认它。
// A.entries 里写的是包的节点 ID（「package:」加包路径），模块的 packages 里是包路径：去掉前缀再比。
// 标注保存、改自定义分组以后数据整份换掉（entries 换成另一个数组），所以认数组本身，换了才重算
let entryPaths = new Set(), entrySrc = undefined;
const entrySet = () => {
  if (entrySrc !== A.entries) { entrySrc = A.entries; entryPaths = new Set((A.entries || []).map(id => id.replace(/^package:/, ''))); }
  return entryPaths;
};
const isEntryPkg = p => entrySet().has(p);
const hasEntry = g => !!g && (g.packages || []).some(isEntryPkg);
// 库入口：库对外的入口包（A.libEntries，写法和 entries 一样），也是根。模块只含库入口包时标「库入口」，
// 含程序入口包时标「入口」，两种都有就两个标记都带（见 entryMarks）
let libPaths = new Set(), libSrc = undefined;
const libSet = () => {
  if (libSrc !== A.libEntries) { libSrc = A.libEntries; libPaths = new Set((A.libEntries || []).map(id => id.replace(/^package:/, ''))); }
  return libPaths;
};
const isLibEntryPkg = p => libSet().has(p);
const hasLibEntry = g => !!g && (g.packages || []).some(isLibEntryPkg);
// 一个模块带的入口标记，从左往右：「入口」是程序入口，「库入口」是库对外的入口；没有就是空数组
const entryMarks = g => [hasEntry(g) ? '入口' : '', hasLibEntry(g) ? '库入口' : ''].filter(Boolean);

// 一个模块在图上占第几层，给右栏头部和模块视图的页头摘要写「第几层」用，和图左边的层号是同一个数。
// 一个模块只占一行：引擎按模块排行（见说明书「规则」第 3 步），它所在的行就是它的层，所以直接写带号。
// 不占层的照旧：未连到入口、孤岛包组
function layerText(g) {
  if (!g) return '';
  if (g.island) return '不占层';
  if (g.unreachable) return '未连到入口，不占层';
  return g.band >= 0 ? `第 ${g.band} 层` : '';
}

// 一个模块显示出来的名字。图上的框、右栏的头部、面包屑、右栏的上下游列表都用这一个函数，一个模块只有一个写法。
// 引擎给的 display 是完整的相对路径（「未连到入口」的模块前面带「未连到入口：」）。
// 有别名的显示别名，不参与重名的比较；自定义分组、循环模块、孤岛包组没有目录可以补，显示原来的名字
// （循环模块的名字是引擎写好的一句，比如「循环：dispatcher、store、view」，整个用；原来按最后一段取，只剩一个「view」）。
// 其余的（分层的、未连到入口的）先各取 display 的最后一段（前缀先去掉），数一遍：重名的每一个往上加一级目录，再数，
// 直到都不重名，或者已经加到整个 display。不重名的一个字不动。
// 补到头还重名的只有一种：「未连到入口」的模块和同一条路径、走得到的模块，名字只差一个前缀。这时给未连到入口的那个
// 把前缀写出来（「未连到入口：apps/desktop」），两样才分得开
const UNREACHED_PREFIX = '未连到入口：';
// 没有别名时的名字按老规矩取：display（没有就路径）的最后一段。自定义分组、孤岛包组和原来画的一样
const plainName = g => { const t = g.label || g.display || g.path || ''; const i = t.lastIndexOf('/'); return i >= 0 ? t.slice(i + 1) : t; };
let nameCache = null;      // 上次算出来的（认的是一条签名：各模块的路径、display、有没有别名）；数据变了就重算
function displayName(g) {
  if (!g) return '';
  if (g.label) return g.label;
  if (g.cycle) return g.display || g.path;
  if (g.manual || g.island) return plainName(g);
  const m = shortNames();
  return m.get(g.path) || plainName(g);
}
function shortNames() {
  const mods = A.groups || [];
  const sig = mods.map(g => g.path + '\u0001' + (g.display || '') + (g.label ? 1 : 0)).join('\u0002');
  if (nameCache && nameCache.sig === sig) return nameCache.map;
  const full = new Map();      // 能补目录的模块：路径 → 去掉前缀的 display
  const level = new Map();     // 已经补到倒数第几级（1 是只写最后一段）
  const name = new Map();
  mods.forEach(g => {
    if (g.island) return;
    if (g.label || g.manual || g.cycle) { name.set(g.path, g.cycle ? (g.display || g.path) : plainName(g)); return; }
    const d = g.display || g.path || '';
    full.set(g.path, d.startsWith(UNREACHED_PREFIX) ? d.slice(UNREACHED_PREFIX.length) : d);
    level.set(g.path, 1);
    name.set(g.path, full.get(g.path).split('/').pop());
  });
  const count = () => { const c = new Map(); name.forEach(n => c.set(n, (c.get(n) || 0) + 1)); return c; };
  for (let round = 0; round < 16; round++) {
    const c = count();
    const dup = [...full.keys()].filter(p => c.get(name.get(p)) > 1 && level.get(p) < full.get(p).split('/').length);
    if (!dup.length) break;
    dup.forEach(p => { const k = level.get(p) + 1; level.set(p, k); name.set(p, full.get(p).split('/').slice(-k).join('/')); });
  }
  // 补到头还重名的：未连到入口的那个把前缀写出来
  const c = count();
  name.forEach((n, p) => { if (c.get(n) > 1) { const g = mods.find(x => x.path === p); if (g && g.unreachable) name.set(p, UNREACHED_PREFIX + n); } });
  nameCache = { sig, map: name };
  return name;
}

// ---------- 画布 ----------
const svg = document.getElementById('svg');
const NS = 'http://www.w3.org/2000/svg';
svg.innerHTML = `
  <defs>
    <marker id="ar" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="12" markerHeight="12" markerUnits="userSpaceOnUse" orient="auto-start-reverse">
      <path d="M 0 0 L 10 5 L 0 10 z" fill="#d2dde6"></path>
    </marker>
    <marker id="ar-on" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="12" markerHeight="12" markerUnits="userSpaceOnUse" orient="auto-start-reverse">
      <path d="M 0 0 L 10 5 L 0 10 z" fill="#4a7fb5"></path>
    </marker>
    <marker id="ar-bad" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="12" markerHeight="12" markerUnits="userSpaceOnUse" orient="auto-start-reverse">
      <path d="M 0 0 L 10 5 L 0 10 z" fill="#c0392b"></path>
    </marker>
  </defs>
  <g id="world">
    <g id="links"></g>
    <g id="boxes"></g>
  </g>
`;
const gLinks = svg.querySelector('#links');
const gBoxes = svg.querySelector('#boxes');

let width = 800, height = 500;

// bulge 是侧向的弯：两个控制点一起往左或往右挪，线的中段就朝那边鼓出去（约挪动量的四分之三）。
// 0 是不弯，两头竖直进出
function curve(x1, y1, x2, y2, bulge) {
  const my = (y1 + y2) / 2;
  const b = bulge || 0;
  return `M ${x1} ${y1} C ${x1 + b} ${my}, ${x2 + b} ${my}, ${x2} ${y2}`;
}
// 右侧的每一块都能折叠。状态按「块的种类」记而不是按包记：
// 在一个包上把「依赖」折起来，换到别的包多半也不想看。
// 折叠状态：用户点过的记在这里；没点过的看 DEFAULT_FOLDED。上游、下游两块用的少，默认收起，
// 右栏第一屏留给本次变更、类型、函数和这个模块的包
const foldState = new Map();
const DEFAULT_FOLDED = new Set(['pkg:rev', 'pkg:deps', 'group:up', 'group:down']);
const isFolded = id => foldState.has(id) ? foldState.get(id) : DEFAULT_FOLDED.has(id);
// 图上的节点种类写成英文，给人看的换成中文
const KIND_CN = { file: '文件', package: '包', type: '类型', func: '函数', method: '方法', import: '导入', contains: '包含', calls: '调用', references: '引用' };
// 行尾的下钻箭头：点了进到这个包所在的模块并选中它。模块视图里它就在当前模块的框里时不给，点了也哪儿都去不了；
// 架构图上没有包，每一行都给（右栏点包行在架构页没有反应，只能靠箭头进去）
const goTag = x => (moduleOfPkg.get(x) && (mode !== 'focus' || moduleOfPkg.get(x) !== currentGroup))
  ? `<span class="go" title="进到它所在的模块">↗</span>` : '';

// 右栏的头部：类型、名字、路径、计数。名字是第一个大元素；左边一条色条表示类型，
// 和图里的框呼应（包蓝、模块紫、外部依赖灰）。
// 「查看」标记：一个右边带竖条的方框（侧栏的样子）。图上带它的元素就是右栏正在显示的详情，右栏头部有同一个标记，
// 两边一对就知道图上哪个是右栏绑定的那个。选中是另一回事（蓝底加粗），两者可以不是同一个元素
const VIEW_MARK = '<rect width="15" height="12" rx="2"></rect><rect class="strip" x="10" y="2.5" width="3" height="7" rx="0.8"></rect>';
const VIEW_MARK_TIP = '右栏正在显示它的详情（图上带同样标记的元素）';
function viewMark(x, y) {
  const g = document.createElementNS(NS, 'g');
  g.setAttribute('class', 'view-mark');
  g.setAttribute('transform', `translate(${x},${y})`);
  g.setAttribute('pointer-events', 'none');
  g.innerHTML = VIEW_MARK;
  const tip = document.createElementNS(NS, 'title');
  tip.textContent = VIEW_MARK_TIP;
  g.appendChild(tip);
  return g;
}
const viewMarkHTML = `<svg class="view-mark" viewBox="0 0 15 12" width="15" height="12" aria-hidden="true" title="${VIEW_MARK_TIP}">${VIEW_MARK}</svg>`;

// 图钉：自定义分组的标记，一个圆头加一截针，斜着钉在框的左上角。
// 架构图上的框、模块视图里的框标题、右栏头部用的是同一个。绿色（--pin）和它的来源线同色
const PIN_SHAPES = '<circle cx="5" cy="5" r="3.5"></circle><path class="shaft" d="M6.4 6.4 L9.6 9.6"></path><path class="needle" d="M9 9 L14 14"></path>';
const PIN_TIP = '自定义分组：人定的，包是手工指定的';
function pinMark(x, y, scale) {
  const g = document.createElementNS(NS, 'g');
  g.setAttribute('class', 'pin-svg');
  g.setAttribute('transform', `translate(${x},${y}) scale(${scale})`);
  g.setAttribute('pointer-events', 'none');
  // 里外两层：外面这层定位，里面这层播「按下去」的动画，两者不打架
  const press = document.createElementNS(NS, 'g');
  press.setAttribute('class', 'pin-press');
  press.innerHTML = PIN_SHAPES;
  g.appendChild(press);
  return g;
}
const pinMarkHTML = `<svg class="pin-mark" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" title="${PIN_TIP}">${PIN_SHAPES}</svg>`;
// 图钉按下去的那一下：从大到小落下来，压过头再弹回原样。只给刚建好的那个分组播
function pressPin(pin) {
  pin.firstChild.animate([
    { transform: 'scale(2.4) rotate(-20deg)', opacity: 0, easing: 'cubic-bezier(.2,.7,.3,1)' },
    { transform: 'scale(.8) rotate(5deg)', opacity: 1, offset: .62, easing: 'cubic-bezier(.4,0,.6,1)' },
    { transform: 'scale(1) rotate(0deg)', opacity: 1 },
  ], { duration: 320 });
}
let justPinned = null;   // 刚建好的自定义分组的路径，它的图钉要播那一下；画完就清掉

// word 是「类型」那几个字，默认按 type 取。「仓库文件」用 out 的灰色样式，但字是它自己的
// pin 为真时，类型前面带一枚图钉（自定义分组）
// tag 是类型后面再跟的一个小标签（含入口包的模块带「入口」），不给就没有
function panelHead(type, nameHTML, path, counts, word, pin, tag) {
  word = word || (type === 'grp' ? '模块' : type === 'pkg' ? '包' : '外部依赖');
  return `<div class="phead ${type}"><div class="phead-type" title="${VIEW_MARK_TIP}">${viewMarkHTML}${pin ? pinMarkHTML : ''}<span>${word}</span>${tag || ''}</div>` +
    `<div class="phead-name">${nameHTML}</div><div class="phead-path">${esc(path)}</div>` +
    `<div class="counts">${counts}</div></div>`;
}

// sec 的 type 是这块内容的种类（pkg / grp / sym / file），决定块左边色条的颜色。
// 标题里的字要大，数量靠右用灰色小字。
function sec(id, title, count, inner, cls, type) {
  const off = isFolded(id) ? ' folded' : '';
  return '<div class="sec ' + (cls || '') + (type ? ' ' + type : '') + off + '" data-sec="' + esc(id) + '">' +
    '<h2 class="caret"><span class="sec-title">' + esc(title) + '</span>' +
    (count ? '<span class="sec-count">' + esc(count) + '</span>' : '') +
    '</h2><div class="sec-body">' + inner + '</div></div>';
}
// blk 把一组内容包成带边框的块，标题在块内。id 不给就用标题，折起来的状态按它记。
function blk(title, count, inner, important, type, id) {
  return sec(id || 'blk:' + title, title, count, inner, 'block' + (important ? ' important' : ''), type);
}

function esc(s) {
  return String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
}
// 包的全路径放进右栏：每个 / 后面放一个可断点，名字太长时优先在路径分隔处折行，
// 一段还是放不下才由样式（overflow-wrap: anywhere）硬断
const escPath = s => esc(s).replace(/\//g, '/<wbr>');
function clearCanvas() { gLinks.innerHTML = ''; gBoxes.innerHTML = ''; }

