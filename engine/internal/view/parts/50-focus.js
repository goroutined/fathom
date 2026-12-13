// ---------- 模块视图 ----------
// 一个模块一屏：中间是这个模块的全部包，两侧是上游、下游的模块框（框里列的是包），线是包级别的依赖。
// 架构图上的箭头是模块之间汇总出来的，看不到是哪几个包在依赖；这一屏就是回答这个的。
//
// 三列始终全量，不因为选中而隐藏，变的只有明暗和线，这样图上的任何东西都能随时点。
// 页面里始终有一个选中的东西：选中的是一个包，就看它自己的上下游；选中的是一个模块框，
// 就看那个模块和当前模块之间的全部依赖。
const NAME_MAX = 420;                                         // 名字单行的宽度上限，超过就折行
// 中间这一列分两块：和组里别的包没有任何依赖关系的包一块（既不依赖组内的，也不被组内的依赖），
// 有依赖关系的一块（出发的、被指向的），中间一条分割线，有依赖的那块里靠缩进看关系。
// ISOLATED_FIRST 为真时没有依赖的那块在上面、有依赖的在下面；两块要对调就把它改成 false
const ISOLATED_FIRST = true;
const SPLIT_GAP = 24;                                         // 分割线上下各留的空白加起来
// 刚进组页、选中的是当前模块本身时，直接画包级别的线：上下游每个分组框里和当前模块有依赖关系的包，
// 各画一条线连到中间那一列对应的包上，画法和点那个框时一样，只是画得细一点、淡一点（见 .dep-svg.quiet）。
// 默认开。关掉（false）就回到以前的画法：一个分组框一条汇总线，粗细按包级依赖的条数来
const MODULE_PKG_LINES = true;
const SIDE_UP = '上游 · 导入本模块的', SIDE_DOWN = '下游 · 本模块导入的';        // 和架构图从上到下的方向一致
const OUTSIDE = '(外部)';
const boxId = (side, key) => side + ':' + key;                 // 同一个模块既在上游又在下游时，靠方向区分
const parseBoxId = id => { const i = id.indexOf(':'); return { side: id.slice(0, i), key: id.slice(i + 1) }; };
const labelOf = (g, key) => g ? displayName(g) : (key || OUTSIDE);

// 把一个名字拆成几行：放得下就是一行；放不下就在放得下的范围里找最后一个 / 或 .，在它后面断开；
// 分隔符太靠左就不用它，免得第一行只剩几个字符；实在没有分隔符才按字符硬断。
function wrapLabel(text, pkg, maxW, mo) {
  const o = mo || { bold: pkgChanged(pkg) };
  if (measureText(text, o) <= maxW) return [text];
  const lines = [];
  let rest = text;
  while (measureText(rest, o) > maxW && rest.length > 1) {
    let cut = rest.length - 1;
    while (cut > 1 && measureText(rest.slice(0, cut), o) > maxW) cut--;
    const sep = Math.max(rest.lastIndexOf('/', cut - 1), rest.lastIndexOf('.', cut - 1));
    if (sep >= cut * 0.6) cut = sep + 1;
    lines.push(rest.slice(0, cut));
    rest = rest.slice(cut);
  }
  lines.push(rest);
  return lines;
}

// 名字占的宽度：右边要写「新增」的再多留 40
const nameWidth = (pkg, bold) => measureText(rel(pkg), { bold }) + (pkgNew(pkg) ? 40 : 0);

// 给一组「目标」分车道，返回每个目标的车道号，0 最靠外（离框边最近）。车道按目标包分，不按线分：
// 指向同一个包的线共用一条车道，竖直段和最后一段横线是合并的；指向不同包的线不能重合，所以不同目标的车道要错开。
// items 每项是一个目标：key 是目标包；lo、hi 是它的竖线要盖住的行序（它的来源行和它自己这一行的最小、最大值）；
// row 是它自己的行序；src 是它的来源包（可以不给）。
// 排一个先后（只是偏好，用来决定谁先挑车道）：竖线经过别的目标那一行的靠外（那一行落箭头的横线就不用横穿它）；
// 自己就是别人的来源、竖线又朝那个目标延伸的靠外（它出发的横线就不用横穿自己的竖线）；其余按跨度，长的靠外。
// 先后关系会成环（两个目标的竖线互相经过对方的目标行，总有一处交叉躲不开），这时按跨度硬拆一个顺序
function laneAssign(items) {
  const n = items.length;
  const lo = items.map(it => it.lo), hi = items.map(it => it.hi);
  const span = i => hi[i] - lo[i];
  const earlier = (i, j) => span(i) !== span(j) ? span(i) > span(j)
    : lo[i] !== lo[j] ? lo[i] < lo[j] : items[i].key < items[j].key;
  // 有交集，或者在一点相接也算（不分开的话两段竖线连成一条，看着像一条线穿过去了）
  const overlaps = (i, j) => Math.min(hi[i], hi[j]) >= Math.max(lo[i], lo[j]);
  const passes = (i, row) => row > lo[i] && row < hi[i];      // 目标 i 的竖线经过 row 这一行
  // 目标 i 是目标 j 的来源，并且 i 的竖线从自己那一行朝 j 的方向延伸
  const feeds = (i, j) => (items[j].src || []).includes(items[i].key) &&
    ((items[j].row > items[i].row && hi[i] > items[i].row) || (items[j].row < items[i].row && lo[i] < items[i].row));
  // 目标 i 应当比目标 j 靠外
  const before = (i, j) => {
    if (passes(i, items[j].row)) return true;
    if (passes(j, items[i].row)) return false;
    if (feeds(i, j)) return true;
    if (feeds(j, i)) return false;
    return overlaps(i, j) && earlier(i, j);
  };
  const outs = items.map(() => []), indeg = items.map(() => 0);
  for (let i = 0; i < n; i++) for (let j = i + 1; j < n; j++) {
    const ij = before(i, j), ji = before(j, i);
    if (ij === ji) continue;
    const [a, b] = ij ? [i, j] : [j, i];
    outs[a].push(b); indeg[b]++;
  }
  // 按先后关系排成一个序列：每次从入度为 0 的里面挑最该靠外的；一个都没有（成环）就在剩下的里面挑，硬拆
  const left = items.map((_, i) => i);
  const order = [];
  while (left.length) {
    const ready = left.filter(i => !indeg[i]);
    const i = (ready.length ? ready : left).reduce((b, x) => earlier(x, b) ? x : b);
    order.push(i);
    left.splice(left.indexOf(i), 1);
    outs[i].forEach(j => { if (indeg[j] > 0) indeg[j]--; });
  }
  // 一个目标的车道：按先后顺序，放进第一条没被「和它有交集或相接的目标」占用的车道，这样车道数最少。
  // 只有一条硬约束：i 是 j 的来源、i 的竖线又朝 j 延伸时，i 必须比 j 靠外，不然 i 出线的那段横线会横穿自己的竖线。
  // 偏好满足不了时（都要同一条车道）就让给硬约束，所以个别交叉会落在箭头前
  const lane = items.map(() => 0);
  order.forEach((i, k) => {
    // lo：i 必须比这些目标靠里；up：i 必须比这些目标靠外
    let lo = 0, up = Infinity;
    const used = new Set();
    for (let m = 0; m < k; m++) {
      const j = order[m];
      if (!overlaps(i, j)) continue;
      used.add(lane[j]);
      if (feeds(j, i)) lo = Math.max(lo, lane[j] + 1);
      if (feeds(i, j)) up = Math.min(up, lane[j]);
    }
    let l = lo;
    while (used.has(l)) l++;
    // 第一次空位落到了「必须靠外」的目标里面，就在 lo 和 up 之间再找一条空位；找不到就认了
    if (l >= up) for (let c = lo; c < up; c++) if (!used.has(c)) { l = c; break; }
    lane[i] = l;
  });
  return lane;
}

// 造一个 SVG 矩形
const svgRect = (x, y, w, h, cls) => {
  const r = document.createElementNS(NS, 'rect');
  r.setAttribute('x', x);
  r.setAttribute('y', y);
  r.setAttribute('width', w);
  r.setAttribute('height', h);
  r.setAttribute('rx', cls === 'focus-pill-svg' || /focus-pill-svg/.test(cls) ? 4 : 5);
  if (cls) r.setAttribute('class', cls);
  return r;
};
// 造一段 SVG 文字，挂到 parent 上
const svgText = (parent, x, y, cls, str, anchor) => {
  const t = document.createElementNS(NS, 'text');
  t.setAttribute('x', x);
  t.setAttribute('y', y);
  t.setAttribute('class', cls);
  if (anchor) t.setAttribute('text-anchor', anchor);
  t.textContent = str;
  parent.appendChild(t);
  return t;
};

// 默认状态把全部包级别的线画出来以后（见 MODULE_PKG_LINES）：鼠标放到哪个上下游的框上，那个框的线和接点就提亮到点选时的程度，
// 其余的线再压暗一些。只是悬停，不改选中；点框以后按点框的规矩画，不走这里。
// 鼠标在包行上时按包处理，不按整个框：只提亮这个包的线（悬停包等于悬停它的线）。包行比框小，所以包行优先。
// 事件挂在舞台上：mouseover 会从子元素冒上来，移到别的框或空白处时自然换成别的框或者清掉
// 鼠标底下是哪个包行（图上的包、两侧框里的包行）；不在包行上返回空串
const hoverPkgAt = ev => {
  const g = ev && ev.target && ev.target.closest ? ev.target.closest('g[data-pkg]') : null;
  return g ? dataOf(g, 'data-pkg') : '';
};
// 默认状态下：hit 认可的 quiet 线和它们的接点提亮，返回提亮的条数。其余的线靠 spot 压暗
const litQuiet = hit => {
  const boxes = new Set();
  gLinks.querySelectorAll('.dep-svg.quiet').forEach(l => {
    const on = hit(l);
    l.classList.toggle('lit', on);
    if (on) boxes.add(l.getAttribute('data-box'));
  });
  gBoxes.querySelectorAll('.focus-join-svg[data-box]').forEach(e => e.classList.toggle('lit', e.getAttribute('data-box').split(' ').some(id => boxes.has(id))));
  return boxes.size;
};
// 默认状态下悬停一个包：它的线提亮，其余的压暗。右栏的包行也从这里走（右栏不在舞台上）
const quietPkgHover = p => {
  if (!svg.classList.contains('quiet-links')) return;
  const on = l => dataOf(l, 'data-from') === p || dataOf(l, 'data-to') === p;
  const n = litQuiet(on);
  // 组内的线画在中间那个框里，不算 quiet，由悬停包的规矩加 hover（见 hoverPkg）；它们不用 lit，这里只看有没有
  const intra = [...gBoxes.querySelectorAll('.dep-svg.intra-tree')].some(on);
  svg.classList.toggle('spot', n > 0 || intra);
};
const quietHover = ev => {
  if (!svg.classList.contains('quiet-links')) return;
  const p = hoverPkgAt(ev);
  if (p) { quietPkgHover(p); return; }
  const box = ev && ev.target.closest ? ev.target.closest('.focus-group-svg') : null;
  const id = box && box.getAttribute('data-box') !== 'mid' ? box.getAttribute('data-box') : '';
  const n = litQuiet(l => !!id && l.getAttribute('data-box') === id);
  svg.classList.toggle('spot', n > 0);
};
document.getElementById('stage').addEventListener('mouseover', quietHover);
document.getElementById('stage').addEventListener('mouseleave', () => quietHover(null));

// 模块视图最近一次画的是哪个模块：换了一个、或者上一帧画的不是模块视图，就是刚进来，中间的行要播那一下滑动
let focusRenderedPath = null;

function renderFocus() {
  const mod = currentGroup;
  // 没有模块可展示就回架构图
  if (!mod) { mode = 'arch'; renderArch(); return; }
  // 这一帧是不是刚进模块视图：画布上还没有模块视图（从架构图双击进来，或者带着地址直接打开），或者换了一个模块。
  // 进来的入口 goModule / openFromURL 在别的片段里，这里看画布上还没清掉的上一帧，不动它们。
  // 只在这一下播滑动；之后的点选、展开无关包都是原样重画，行一点不动
  const entering = !gBoxes.querySelector('.focus-group-svg') || focusRenderedPath !== mod.path;
  focusRenderedPath = mod.path;
  clearCanvas();
  // 目录树的箭头：比外面那些线用的 ar-on 小一号（9 像素对 12），一行里既要落箭头又要出线时才离得开（见 drawIntra）。
  // 它只有模块视图用，就跟着画布走：画布每次重画都清空，这里每次补回来
  const defs = document.createElementNS(NS, 'defs');
  defs.innerHTML = '<marker id="ar-tree" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="9" markerHeight="9" markerUnits="userSpaceOnUse" orient="auto-start-reverse"><path d="M 0 0 L 10 5 L 0 10 z" fill="#4a7fb5"></path></marker>';
  gBoxes.appendChild(defs);

  // 中间这一列按层号排：层号大的靠近入口，排在上面。默认规则下一个模块的包多半在同一层；
  // 从入口往下数时它们散在好几层（模块只有一个框，放在它被用到的最深处），组里的上下关系就在这里看
  let mids = (mod.packages || []).slice().sort((a, b) =>
    ((PKG_LAYER[b] || 0) - (PKG_LAYER[a] || 0)) || (pkgChanged(b) - pkgChanged(a)) || a.localeCompare(b));
  const inMod = new Set(mids);
  // 组内的上下游：中间这一列里，一个包依赖同列的另一个包
  const intra = [];
  const seenIntra = new Set();
  mids.forEach(a => (pkgDeps.get(a) || []).forEach(b => {
    if (inMod.has(b) && !seenIntra.has(a + '|' + b)) {
      seenIntra.add(a + '|' + b);
      intra.push({ from: a, to: b });
    }
  }));
  // 组内的结构层级从上游往下游数：组里没有包依赖它的是 0，否则 1 + 依赖它的组内包里最大的层级。
  // 这样当前包依赖的（下游）层级更大、缩进更靠右，行序又把它们排在下面，所以下游在右下方、上游在左上方，
  // 和架构图「入口在上、基础在下」一个方向。组内有环时，环上回到正在算的那个包的边不数，不然算不完
  const intraOf = new Map(mids.map(p => [p, [...new Set((pkgDeps.get(p) || []).filter(d => inMod.has(d) && d !== p))]]));
  const upsOf = new Map(mids.map(p => [p, []]));       // 依赖它的组内包
  mids.forEach(q => intraOf.get(q).forEach(d => upsOf.get(d).push(q)));
  // 分两块（见 ISOLATED_FIRST）：没有组内依赖的包、有组内依赖的包各一块，块里面保持层号、改动、名字的顺序。
  // 之后的行序（orderOf）就是分块以后的顺序，目录树的「主依赖」也按这个顺序算
  const isolated = mids.filter(p => !intraOf.get(p).length && !upsOf.get(p).length);
  const linked = mids.filter(p => intraOf.get(p).length || upsOf.get(p).length);
  const splitAt = ISOLATED_FIRST ? isolated.length : linked.length;   // 第二块从第几行开始
  const hasSplit = isolated.length > 0 && linked.length > 0;         // 只有一块时不画分割线
  mids = ISOLATED_FIRST ? isolated.concat(linked) : linked.concat(isolated);
  const orderOf = new Map(mids.map((p, i) => [p, i]));
  const depthOf = {};
  const figuring = new Set();
  const depth = p => {
    if (p in depthOf) return depthOf[p];
    if (figuring.has(p)) return 0;
    figuring.add(p);
    const ups = upsOf.get(p);
    depthOf[p] = ups.length ? 1 + Math.max(...ups.map(depth)) : 0;
    figuring.delete(p);
    return depthOf[p];
  };
  mids.forEach(depth);
  // 目录树（选中的是整个模块时）每个有组内依赖的包只连它的主依赖：它依赖的组内包里排得最靠上的那个（mids 的顺序就是行序）
  const mainOf = new Map();
  mids.forEach(pkg => {
    const ds = intraOf.get(pkg);
    if (ds.length) mainOf.set(pkg, ds.reduce((a, b) => (orderOf.get(a) < orderOf.get(b) ? a : b)));
  });
  // 组内线走车道，从框边往文字方向一条挨一条排，不再全挤在 x = 14 上。车道按目标包分：指向同一个包的线共用一条车道，
  // 竖直段和最后一段横线合并；指向不同包的线不能重合，所以不同目标的车道要错开。
  // 车道数按这个模块的静态结构算：左边是目录树里按主依赖分要几条（选中一个包时左边只有它这一个目标，一条车道，不用算），
  // 右边是选中一个包时它依赖的包的个数（一个目标一条）。和当前选中无关，点选时文字和框都不挪。
  // 车道宽 6；车道很多时（几十上百条）按车道数收窄，不然留白宽得离谱
  const laneCount = l => l.length ? 1 + Math.max(...l) : 0;
  // 一个目标的车道项：竖线从最远的来源行盖到目标行（或者反过来，来源在目标下面时）
  const targetOf = (target, froms) => ({
    key: target, row: orderOf.get(target), src: froms,
    lo: Math.min(orderOf.get(target), ...froms.map(f => orderOf.get(f))),
    hi: Math.max(orderOf.get(target), ...froms.map(f => orderOf.get(f))),
  });
  // 目录树按主依赖分组：主依赖 → 把它当主依赖的包
  const treeOf = new Map();
  mainOf.forEach((main, pkg) => { if (!treeOf.has(main)) treeOf.set(main, []); treeOf.get(main).push(pkg); });
  const treeItems = [...treeOf].map(([main, froms]) => targetOf(main, froms));
  const treeLanes = laneAssign(treeItems);
  // 整棵树的结果：主依赖 → 车道号，画的时候直接用
  const treeLane = new Map(treeItems.map((it, i) => [it.key, treeLanes[i]]));
  const K_LEFT = laneCount(treeLanes);
  const K_RIGHT = mids.reduce((m, p) => Math.max(m, intraOf.get(p).length), 0);
  const kAll = Math.max(K_LEFT, K_RIGHT);
  const LANE = kAll <= 10 ? 6 : kAll <= 20 ? 4 : kAll <= 40 ? 3 : 2;      // 车道宽
  // 缩进 = 左边距 + 层级 × 18。有组内依赖时左边留白画线：最靠外的车道在 x = 14（离框边 14），
  // 最靠里的车道离层级 0 的出线点（文字前 10）至少 6，离文字自然在 8.8 以上；留白不到 26 的按 26 算。没有组内依赖时不留。
  // 箭头的尖落在文字前 8.8
  const INDENT = 18;
  const LINE_X = 14;                                   // 最靠外的车道（框里离左边框 14）
  const gut = intra.length ? Math.max(26, LINE_X + LANE * (K_LEFT - 1) + 6) : 0;
  const indentOf = p => gut + INDENT * depthOf[p];
  const maxIndent = mids.reduce((m, p) => Math.max(m, indentOf(p)), 0);
  const laneX = k => LINE_X + LANE * k;                // 左侧第 k 条车道的 x

  // 这个模块和外界之间的包级依赖：mid 是中间的包，pkg 是外面那个包。同一个包对只记一次。
  const upPairs = [], downPairs = [], seen = new Set();
  const addPair = (list, mid, pkg) => {
    if (inMod.has(pkg)) return;
    const k = list === upPairs ? 'u|' : 'd|';
    if (seen.has(k + mid + '|' + pkg)) return;
    seen.add(k + mid + '|' + pkg);
    list.push({ mid, pkg });
  };
  mids.forEach(m => {
    (pkgRev.get(m) || []).forEach(s => addPair(upPairs, m, s));
    (pkgDeps.get(m) || []).forEach(d => addPair(downPairs, m, d));
  });
  // 每条依赖记上它属于哪个框
  const tag = (pairs, side) => pairs.forEach(l => {
    const sg = moduleOfPkg.get(l.pkg);
    l.key = sg ? sg.path : OUTSIDE;
    l.id = boxId(side, l.key);
    l.side = side;
  });
  tag(upPairs, 'up');
  tag(downPairs, 'down');

  // 两侧按模块分框。框里列的是那个模块里和我有依赖关系的包。
  const sideBoxes = side => {
    const m = new Map();
    (side === 'up' ? upPairs : downPairs).forEach(l => {
      if (!m.has(l.key)) m.set(l.key, { id: l.id, side, key: l.key, g: A.groups.find(x => x.path === l.key), mids: new Map() });
      const b = m.get(l.key);
      if (!b.mids.has(l.pkg)) b.mids.set(l.pkg, new Set());
      b.mids.get(l.pkg).add(l.mid);
    });
    return [...m.values()].map(b => {
      // 有改动的包排前面：review 时先看它们
      b.list = [...b.mids.keys()].sort((x, y) => (pkgChanged(y) - pkgChanged(x)) || x.localeCompare(y));
      b.midSet = new Set([...b.mids.values()].flatMap(s => [...s]));
      b.midCount = b.midSet.size;
      return b;
    }).sort((a, b) => b.list.length - a.list.length || a.key.localeCompare(b.key));
  };
  const left = sideBoxes('up'), right = sideBoxes('down');
  const boxes = [...left, ...right];
  // 模块里其余的包和当前模块没有依赖，默认不列；想看那个模块的全貌时，用框底的开关把它们展开
  boxes.forEach(b => {
    b.far = b.g ? (b.g.packages || []).filter(x => !b.mids.has(x)).sort((x, y) => (pkgChanged(y) - pkgChanged(x)) || x.localeCompare(y)) : [];
    b.open = expandedBoxes.has(b.id);
  });

  // 宽度跟着名字走：名字写全，超过上限的折行。两侧每行的右边还有下钻的箭头，多留 16
  // 右侧多留的 18 是「查看」标记的位置（标题里数字的左边、每一行箭头的左边）
  // 中间一列把缩进也算进去，上限同样抬上去，免得名字因为缩进多折一行；
  // 右侧再多留 8 像素给组内线的通道（离右边框 14）和落进目标行右端的箭头，文字最多写到离右边框 36。
  // 右侧车道不止一条时整列按车道数加宽：车道往框边方向排出去（最靠外的仍在离右边框 14 处），
  // 行右端和文字的位置相对不变，最靠里的车道离行右端 12
  const headW = g => measureText(labelOf(g, g ? g.path : ''), { bold: true, size: 13.5 }) + 62;
  const widest = Math.max(0,
    ...boxes.flatMap(b => b.list.map(p => nameWidth(p, pkgChanged(p)) + 34)),
    ...boxes.map(b => headW(b.g)));
  const boxW = Math.max(210, Math.min(NAME_MAX + 46, Math.ceil(widest) + 28));
  // midTextW 是按名字算出来的宽度，文字按它折行；右侧车道不止一条时整列再按车道数加宽（midPad），
  // 加出来的部分全给车道，文字和行右端（ROW_END）的相对位置不变
  const midTextW = Math.max(180, Math.min(NAME_MAX + 54 + maxIndent, Math.ceil(Math.max(0, ...mids.map(m => nameWidth(m, true) + indentOf(m) + 26), headW(mod))) + 28));
  const midPad = LANE * Math.max(0, K_RIGHT - 1);
  const midW = midTextW + midPad;
  const ROW_END = midTextW - 26;                       // 中间这一列每一行的右端，右侧的线从这里出入
  const laneXR = k => midW - 14 - LANE * k;            // 右侧第 k 条车道的 x（0 最靠外，离右边框 14）；最靠里的离行右端 12
  // indent 给了就按包算缩进（只有中间一列给），折行的宽度扣掉它；right 是右边多留的
  const rowsOf = (list, width, bold, go, indent, right) => list.map(pkg => {
    const ind = indent ? indent(pkg) : 0;
    const lines = wrapLabel(rel(pkg), pkg, width - 20 - ind - right - (pkgNew(pkg) ? 40 : 0) - (go ? 16 : 0) - 18, bold ? { bold: true } : undefined);
    return { pkg, lines, h: 15 * lines.length + 3, ind };
  });
  boxes.forEach(b => { b.rows = rowsOf(b.list, boxW, false, true, null, 0); b.farRows = rowsOf(b.far, boxW, false, true, null, 0); });
  const midRows = rowsOf(mids, midTextW, true, false, indentOf, 8);

  // 竖向排。位置只和模块有关，和选中无关，点选时画面不跳。
  const TOP = PAD + 64;      // 上面留给状态行和三列的标题（面包屑在页头，不占图的地方）
  const placeBoxes = list => {
    let y = TOP;
    list.forEach(b => {
      b.y = y;
      let ry = y + 26;
      b.rows.forEach(r => { r.y = ry; ry += r.h; });
      b.gapY = 0;
      if (b.open && b.farRows.length) {
        b.gapY = ry;
        ry += 20;
        b.farRows.forEach(r => { r.y = ry; ry += r.h; });
      }
      b.toggleY = b.farRows.length ? ry : 0;
      b.h = (ry - y) + (b.farRows.length ? 20 : 0) + 8;
      y += b.h + 10;
    });
    return y;
  };
  const leftBottom = placeBoxes(left), rightBottom = placeBoxes(right);
  // 中间这一列也是一个模块框，和两侧一个样子：标题是当前模块，下面是它的全部包
  const mid = { id: 'mid', side: 'mid', key: mod.path, g: mod, list: mids, rows: midRows, farRows: [], open: false, splitY: 0 };
  focusMid = mid;
  mid.y = TOP;
  let ry = TOP + 26;
  midRows.forEach((r, i) => {
    // 两块之间空出 SPLIT_GAP，分割线画在正中（splitY 是框内的纵坐标，跟着框走，居中时不用再挪）
    if (hasSplit && i === splitAt) { ry += SPLIT_GAP / 2; mid.splitY = ry - TOP; ry += SPLIT_GAP / 2; }
    r.y = ry; ry += r.h;
  });
  mid.h = ry - TOP + 8;
  const midBottom = ry + 8;
  // 三列上下居中，不从顶上对齐：两侧的框一多就全挤在上面，线也跟着挤成一团
  const tallest = Math.max(leftBottom, rightBottom, midBottom);
  const centerCol = (list, bottom) => {
    const off = (tallest - bottom) / 2;
    list.forEach(b => {
      b.y += off;
      b.rows.concat(b.farRows).forEach(r => { r.y += off; });
      if (b.gapY) b.gapY += off;
      if (b.toggleY) b.toggleY += off;
    });
  };
  centerCol(left, leftBottom);
  centerCol(right, rightBottom);
  const midOff = (tallest - midBottom) / 2;
  mid.y += midOff;
  midRows.forEach(r => { r.y += midOff; });
  height = Math.max(320, tallest + PAD + 8);
  // 两侧留出画线的距离；总宽不到 760 时把间距撑开
  const GAP = Math.max(90, (760 - 2 * PAD - 2 * boxW - midW) / 2);
  const leftX = PAD, midX = PAD + boxW + GAP, rightX = midX + midW + GAP;
  width = rightX + boxW + PAD;
  focusLayout = midRows;

  // 选中决定了什么亮、什么暗、哪些线亮。选中的是中间这个模块时，它对外的依赖全画出来。
  const midSel = focusGroup === 'mid';
  const selBox = focusGroup && !midSel ? boxes.find(b => b.id === focusGroup) : null;
  // 选中的是整个模块、并且画包级别的线（MODULE_PKG_LINES）：线全画出来，画得细一点淡一点，接点先藏着
  const quiet = midSel && MODULE_PKG_LINES;
  const near = new Set();       // 选中的是一个包时，和它直接相连的包
  if (!selBox && !midSel && selectedPkg) {
    (pkgRev.get(selectedPkg) || []).forEach(x => near.add(x));
    (pkgDeps.get(selectedPkg) || []).forEach(x => near.add(x));
  }
  const midOn = r => midSel ? true : selBox ? selBox.midSet.has(r.pkg) : (r.pkg === selectedPkg || near.has(r.pkg));
  const rowOn = r => (midSel || selBox) ? true : (r.pkg === selectedPkg || near.has(r.pkg));
  const boxOn = b => midSel ? true : selBox ? b.id === selBox.id : b.rows.some(rowOn);
  const allPairs = [...upPairs, ...downPairs];
  const lineOn = l => midSel ? true : selBox ? l.id === selBox.id : (l.mid === selectedPkg || l.pkg === selectedPkg);
  // 选中的是整个模块时：MODULE_PKG_LINES 开着，就把包级别的线全画出来（画法同点框，只是细一点淡一点）；
  // 关着就改画模块之间的汇总线：一个模块框一条，粗细按包级依赖的条数来，和架构图的箭头一个思路。
  gLinks.classList.toggle('modlink-on', midSel && !MODULE_PKG_LINES);
  // quiet-links 挂在整个画布上：样式靠它把线压细压淡、把接点先藏起来
  // spot 是悬停时才加的（其余的线压暗），重画以后鼠标没动不会再触发悬停，所以这里先清掉
  svg.classList.toggle('quiet-links', quiet);
  svg.classList.remove('spot');

  // 顶部：一句状态，说清图上选中的是什么（右栏显示的是另一个状态，不在这里说）；三列各自的标题
  let status = '';
  if (midSel) {
    status = `选中：本模块 ${mids.length} 个包 · 上游 ${upPairs.length} 条，下游 ${downPairs.length} 条`;
  } else if (selBox) {
    const n = (selBox.side === 'up' ? upPairs : downPairs).filter(l => l.id === selBox.id).length;
    status = selBox.side === 'up'
      ? `选中：「${labelOf(selBox.g, selBox.key)}」有 ${selBox.list.length} 个包依赖本模块的 ${selBox.midCount} 个包，共 ${n} 条`
      : `选中：本模块有 ${selBox.midCount} 个包依赖「${labelOf(selBox.g, selBox.key)}」的 ${selBox.list.length} 个包，共 ${n} 条`;
  } else if (selectedPkg) {
    const up = upPairs.filter(l => l.mid === selectedPkg || l.pkg === selectedPkg).length;
    const down = downPairs.filter(l => l.mid === selectedPkg || l.pkg === selectedPkg).length;
    status = (up + down === 0 && !inMod.has(selectedPkg))
      ? `选中：${rel(selectedPkg)} · 和当前模块没有依赖`
      : `选中：${rel(selectedPkg)} · 被依赖 ${up} 条，依赖 ${down} 条`;
  }
  if (status) svgText(gBoxes, width / 2, PAD + 20, 'focus-status-svg', status, 'middle');
  svgText(gBoxes, leftX, PAD + 42, 'focus-side-svg', SIDE_UP + (left.length ? '' : '（无）'));
  svgText(gBoxes, midX, PAD + 42, 'focus-side-svg', `当前模块 · ${mids.length} 个包` + (intra.length ? ` · 组内依赖 ${intra.length} 条，被依赖的往右缩进` : ''));
  svgText(gBoxes, rightX, PAD + 42, 'focus-side-svg', SIDE_DOWN + (right.length ? '' : '（无）'));

  // 线：暗的先画，亮的盖在上面
  // 方向全页一个规则：线从「发起依赖的一方」画到「被依赖的一方」，被依赖的那端带箭头。
  // 上游的线从上游框画到当前模块，下游的线从当前模块画到下游框，和架构图从上到下的方向一致。
  // 两头都有接点（小圆点加一小截伸进框里的线），一眼看得出这条线连的是哪两个包；被依赖的那头在线和接点之间再落一个箭头。
  // 所以线不画到框边上，停在接点前面 JOIN_GAP 处，箭头落下来，再是圆点和那一小截
  const JOIN_GAP = 10;
  const midPos = new Map(midRows.map(r => [r.pkg, r]));
  const rowPos = new Map();
  boxes.forEach(b => b.rows.forEach(r => rowPos.set(b.id + '|' + r.pkg, { x: b.side === 'up' ? leftX + boxW : rightX, y: r.y + r.h / 2 })));
  // 模块视图是左右走向的，线两头都要水平进出框：离开出发的行时是水平的，落到目标的行上时也是水平的，
  // 箭头才是指着框进去的。架构图那条 curve 两头是竖直的，用在这里箭头会顺着框的边竖着指
  const hcurve = (x1, y1, x2, y2) => {
    const mx = (x1 + x2) / 2;
    return `M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}`;
  };
  const drawLine = l => {
    if (midSel && !MODULE_PKG_LINES) return;
    const m = midPos.get(l.mid), to = rowPos.get(l.id + '|' + l.pkg);
    if (!m || !to) return;
    const from = { x: l.side === 'up' ? midX : midX + midW, y: m.y + m.h / 2 };
    const p = document.createElementNS(NS, 'path');
    p.setAttribute('d', l.side === 'up' ? hcurve(to.x, to.y, from.x - JOIN_GAP, from.y) : hcurve(from.x, from.y, to.x - JOIN_GAP, to.y));
    p.setAttribute('class', 'dep-svg ' + (lineOn(l) ? 'on' : 'off') + (quiet ? ' quiet' : ''));
    // 默认状态下每条线记着自己属于哪个框：鼠标放到那个框上时提亮
    if (quiet) p.setAttribute('data-box', l.id);
    if (lineOn(l)) p.setAttribute('marker-end', 'url(#ar-on)');
    // data-from 是发起依赖的包，data-to 是被依赖的包
    p.dataset.from = l.side === 'up' ? l.pkg : l.mid;
    p.dataset.to = l.side === 'up' ? l.mid : l.pkg;
    gLinks.appendChild(p);
  };
  allPairs.filter(l => !lineOn(l)).forEach(drawLine);
  allPairs.filter(lineOn).forEach(drawLine);
  // 模块之间的汇总线：一个模块框一条。左边（上游）发起依赖，落到当前模块框上；右边由当前模块发起，落到下游框上。
  // 落在当前模块框上的那头按对方框的上下位置摊开，不然十几条线全挤在标题的一个点上，糊成一团。
  // 粗细跟着框标题右边那个数字走：对方模块里涉及的包越多越粗。悬停提示里再给条数。
  // 汇总线的接点画在框上面（框画完再画），不然伸进框里的那一小截被框的底色盖住
  const modJoins = [];
  const joinSeen = new Set();
  // 「查看」标记最后画在所有框的上面：它标的是右栏正在显示的那个，框或行因为没被选中变暗时它也不该跟着暗
  const viewMarks = [];
  const midRowEls = [];        // 中间这一列每一行的 <g>，刚进来时给它们播滑动
  if (midSel && !MODULE_PKG_LINES) {
    const modLink = (b, x1, y1, x2, y2, from, to) => {
      const pairs = allPairs.filter(l => l.id === b.id).length;
      if (!pairs) return;
      const path = document.createElementNS(NS, 'path');
      path.setAttribute('d', hcurve(x1, y1, x2 - JOIN_GAP, y2));
      path.setAttribute('class', 'dep-svg modlink');
      path.style.strokeWidth = Math.min(5.2, 2 + Math.log2(b.list.length + 1) * 0.6).toFixed(1);
      path.setAttribute('marker-end', 'url(#ar-on)');
      path.dataset.from = from;
      path.dataset.to = to;
      const tip = document.createElementNS(NS, 'title');
      tip.textContent = `${b.list.length} 个包，${pairs} 条依赖`;
      path.appendChild(tip);
      gLinks.appendChild(path);
      // 两头的接点：发起的那头在 x1，落点在 x2。dir 是那一小截伸进框里的方向。
      // 同一个点上只画一个（不摊开时所有线共用一个点）
      const addJoin = (x, y, dir) => {
        const k = x + '|' + y + '|' + dir;
        if (joinSeen.has(k)) return;
        joinSeen.add(k);
        modJoins.push([x, y, dir]);
      };
      addJoin(x1, y1, -1);
      addJoin(x2, y2, 1);
    };
    // 当前模块框这一头的落点：从标题下面到底部上面，按对方框的上下顺序均分。
    // 框太矮、摊不开（间距不到 14 像素）时不摊：全部从标题中线上的同一个点进出，只画一个接点。
    // 不然一排圆点和伸进框里的短线叠在一起，成了一道梳子
    const spreadY = list => {
      const n = list.length, usable = mid.h - 23;
      if (n > 1 && usable / (n - 1) >= 14) return list.map((_, i) => mid.y + 13 + usable * i / (n - 1));
      return list.map(() => mid.y + 13);
    };
    const ys = spreadY(left), yd = spreadY(right);
    left.forEach((b, i) => modLink(b, leftX + boxW, b.y + 13, midX, ys[i], b.id, 'mid'));
    right.forEach((b, i) => modLink(b, midX + midW, yd[i], rightX, b.y + 13, 'mid', b.id));
  }
  // 亮着的线连到了哪些包：在这些行的连线边上画一个接点（一个小圆点加一小截线），
  // 线多的时候一眼能看出线连的是哪几个包。两头都画：上游的框在行尾，下游的框在行首；当前模块的框两边都会有。
  // 被依赖的那一端，线停在接点前面，箭头落在接点外边。
  // 选中的是整个模块、又回到汇总线的画法时不画包级别的线，行上也就不画接点。
  // 默认状态（quiet）接点全画出来但先藏着，鼠标放到哪个框上再亮那个框的；中间这一列的一个接点可能连着好几个框，
  // 用 boxesInto 记下是哪些（写在接点的 data-box 上，空格隔开）
  const joined = new Set(midSel && !quiet ? [] : allPairs.filter(lineOn).map(l => l.id + '|' + l.pkg));
  const joinedUp = new Set(midSel && !quiet ? [] : upPairs.filter(lineOn).map(l => l.mid));
  const joinedDown = new Set(midSel && !quiet ? [] : downPairs.filter(lineOn).map(l => l.mid));
  const boxesInto = (side, pkg) => quiet ? boxes.filter(b => b.side === side && b.midSet.has(pkg)).map(b => b.id).join(' ') : '';

  // 组内依赖画在中间那个框里。缩进已经把上下游摆开了（下游在右下），线只走框两侧留出的车道，不再是叠在一起的括号线：
  // · 选中的是整个模块：画成目录树。每个有组内依赖的包只连它的主依赖（它依赖的组内包里排得最靠上的那个）：
  //   从这一行的左端接到主依赖的车道，箭头指着它的文字。只画这一层关系。
  //   竖线不画在各自层级的小格子里：行序是按层号排的，两个包中间可能夹着层级更浅的行，画在格子里会穿过它们的文字。
  // · 选中的是一个包：只画和它有关的组内线。它依赖的在右侧：从选中那行的右端出来，走右侧车道，
  //   箭头从右边落进目标行的右端；依赖它的在左侧：从那一行自己的缩进处接到左侧车道，箭头从左边指进选中那一行的文字开头
  // · 选中的是两侧的模块框：不画组内线，只看两侧对外的线
  // 车道按目标包分（见 laneAssign）：指向同一个包的线共用一条车道，竖直段和最后一段横线合并，只落一个箭头尖；
  // 指向不同包的线不重合。共用的那两段只带 data-to。
  // 一条车道是一个整体：它的每一段都带同一个 data-lane（只有一个来源的那种也带），鼠标放在任何一段上，
  // 整条车道的段和它连着的包一起亮（见 hoverGraph）。右侧几个目标共用的那一段是几条车道合用的，data-lane 里写几个编号
  // 选中一个包、它同时有组外的上游时：组外的线照旧落在框边上（接点加一小截伸进框里，到 x = 9），
  // 组内的线从车道（x ≥ 14）接到文字，两段在横向上不重叠，各自一个箭头。
  // 目录树里一行既落着箭头、自己又出线（既是别人的主依赖，自己也有主依赖）时，出线的那段横线不和落进来的横线挤在行中线上：
  // 挪到朝着目标的那一侧（目标在下面就放行下方），离中线 OFFSET。这样它的竖线从那一侧出发，
  // 不用再穿过落进自己这一行的横线；汇进来的竖线要么到中线就停了，要么被分在这条线的外侧，那段横线也碰不到。
  // 目录树的箭头小一号（ar-tree，9 像素），和那段横线离得开
  // 两侧最靠外的车道都离框边 14；线离文字至少 8.8（箭头的尖落在文字前 8.8）
  // 每条线带 data-from（发起依赖的包）和 data-to（被依赖的包），亮着的线悬停时两头点亮（见 hoverGraph）
  const TREE_TIP = 0.3;   // 目录树的箭头尖超出线端 0.9，线端比文字前 8.8 再靠左 0.3，尖正好落在文字前 8.8
  const OFFSET = 7.5;     // 既落箭头又出线的行，出线的横段离行中线的像素
  const drawIntra = g2 => {
    if (selBox) return;
    const rowOf = new Map(midRows.map(r => [r.pkg, r]));
    const cy = r => r.y - mid.y + r.h / 2;
    const path = (d, from, to, head) => {
      const p = document.createElementNS(NS, 'path');
      p.setAttribute('d', d);
      p.setAttribute('class', 'dep-svg on' + (midSel ? ' intra-tree' : ''));
      if (head) p.setAttribute('marker-end', midSel ? 'url(#ar-tree)' : 'url(#ar-on)');
      p.dataset.from = from;
      p.dataset.to = to;
      g2.appendChild(p);
      return p;
    };
    // 左侧：froms 是汇到 target 这个包的线，车道只有一条（x）。竖线是共用的，每条来源从自己那一行的缩进处
    // （shift(f) 给了就上下挪 OFFSET）接到车道上就停，最后一段横线带着箭头落进 target 的文字。
    // 只有一个来源时画成一条完整的线，悬停时两头都亮
    // lane 是这条车道的编号，写进每一段的 data-lane
    const into = (target, froms, x, shift, lane) => {
      if (!froms.length) return;
      const y = cy(rowOf.get(target)), tip = indentOf(target) + (midSel ? TREE_TIP : 0);
      const ys = froms.map(f => { const d = shift && shift(f); return cy(rowOf.get(f)) + (d ? d * OFFSET : 0); });
      const tag = p => { p.setAttribute('data-lane', lane); return p; };
      if (froms.length === 1) { tag(path(`M ${indentOf(froms[0])} ${ys[0]} H ${x} V ${y} H ${tip}`, froms[0], target, true)); return; }
      tag(path(`M ${x} ${Math.min(y, ...ys)} V ${Math.max(y, ...ys)}`, '', target, false));
      froms.forEach((f, i) => tag(path(`M ${indentOf(f)} ${ys[i]} H ${x}`, f, target, false)));
      tag(path(`M ${x} ${y} H ${tip}`, '', target, true));
    };
    if (midSel) {
      // 目录树：车道是按主依赖分的（treeLane）。既落箭头又出线的行，出线的横段挪向它的主依赖那一侧（行序大的在下面）
      treeOf.forEach((froms, main) => into(main, froms, laneX(treeLane.get(main)),
        f => treeOf.has(f) ? Math.sign(orderOf.get(mainOf.get(f)) - orderOf.get(f)) : 0, 'in:' + main));
      return;
    }
    if (!selectedPkg || !rowOf.has(selectedPkg)) return;
    // 选中一个包：依赖它的都汇到它这一个目标，一条车道
    into(selectedPkg, upsOf.get(selectedPkg), laneX(0), null, 'in:' + selectedPkg);
    // 右侧：它依赖的，一个目标一条车道。从干线（选中那行的右端到最靠外的车道）上出发，竖着走到目标行，
    // 箭头从右边落进目标行的右端
    const downs = intraOf.get(selectedPkg);
    if (!downs.length) return;
    const y = cy(rowOf.get(selectedPkg));
    const xs = laneAssign(downs.map(t => targetOf(t, [selectedPkg]))).map(laneXR);
    const lanes = downs.map(t => 'out:' + t);
    // 几个目标共用的干线属于这几条车道：data-lane 里写全
    if (downs.length > 1) path(`M ${ROW_END} ${y} H ${Math.max(...xs)}`, selectedPkg, '', false).setAttribute('data-lane', lanes.join(' '));
    downs.forEach((t, i) => path(downs.length > 1
      ? `M ${xs[i]} ${y} V ${cy(rowOf.get(t))} H ${ROW_END}`
      : `M ${ROW_END} ${y} H ${xs[i]} V ${cy(rowOf.get(t))} H ${ROW_END}`, selectedPkg, t, true).setAttribute('data-lane', lanes[i]));
  };

  // 画一个模块框。三列用的是同一种框：标题是模块，下面是包。isMid 表示这是中间那个当前模块
  const drawBox = (b, x, isMid) => {
    const w = isMid ? midW : boxW;
    const g2 = document.createElementNS(NS, 'g');
    const pickedBox = midSel ? isMid : (selBox && b.id === selBox.id);
    g2.setAttribute('class', 'focus-group-svg' + (isMid ? ' mid' : '') + (pickedBox ? ' sel' : '') +
      (!isMid && !boxOn(b) ? ' off' : ''));
    g2.setAttribute('transform', `translate(${x},${b.y})`);
    g2.dataset.box = b.id;
    g2.appendChild(svgRect(0, 0, w, b.h, ''));
    g2.appendChild(svgRect(0, 0, w, 26, 'focus-ghead-svg'));
    // 整个框是一块点击区，垫在文字下面：点标题或空白处就是选中这个模块
    const hit = svgRect(0, 0, w, b.h, 'focus-boxhit-svg');
    hit.addEventListener('click', ev => { ev.stopPropagation(); selectFocusGroup(b.id); });
    // 双击一个上下游的模块：进到那个模块自己的视图
    hit.addEventListener('dblclick', ev => { ev.stopPropagation(); if (!isMid && b.g) goModule(b.g); });
    g2.appendChild(hit);
    // 模块名字太长时截断加省略号，全名放悬停提示里
    const full = labelOf(b.g, b.key);
    let label = full;
    // 自定义分组的框标题带图钉，名字往右让一截
    const pinned = !!(b.g && b.g.manual);
    const lx = pinned ? 25 : 10;
  // 标题右边的数字（框里有几个包）靠右完整显示，右端离框边 10，不截断。标题最多写到数字左边：
  // 数字左边 19 像素起是「查看」标记的位置（15 宽），再留 6 像素空。放不下就截断加省略号，全名放悬停提示
  const count = String(b.list.length);
  const maxTitle = w - 35 - measureText(count, {}) - lx;
  if (measureText(label, { bold: true, size: 13.5 }) > maxTitle) {
    while (label.length > 1 && measureText(label + '…', { bold: true, size: 13.5 }) > maxTitle) label = label.slice(0, -1);
      label += '…';
      const tip = document.createElementNS(NS, 'title');
      tip.textContent = full;
      g2.appendChild(tip);
    }
    if (pinned) g2.appendChild(pinMark(6, 4, 1));
    svgText(g2, lx, 18, 'focus-gname-svg', label).setAttribute('pointer-events', 'none');
  svgText(g2, w - 10, 18, 'focus-gcount-svg', count, 'end').setAttribute('pointer-events', 'none');
    // 右栏正在显示这个模块框的详情：标题里数字的左边带「查看」标记
    if (viewed.box === b.id) viewMarks.push([x + w - 10 - measureText(String(b.list.length), {}) - 19, b.y + 7]);
    // 接点：小圆点在框的边上，一小截线伸进框里，和连过来的线接上。
    // tags 给了就写到接点上（data-box，空格隔开）：这个接点连着哪些框，默认状态下鼠标放到框上时按它提亮
    const drawJoin = (parent, edge, cy, dir, tags) => {
      const stub = document.createElementNS(NS, 'line');
      stub.setAttribute('x1', edge);
      stub.setAttribute('y1', cy);
      stub.setAttribute('x2', edge + dir * 9);
      stub.setAttribute('y2', cy);
      stub.setAttribute('class', 'focus-join-svg');
      if (tags) stub.setAttribute('data-box', tags);
      parent.appendChild(stub);
      const dot = document.createElementNS(NS, 'circle');
      dot.setAttribute('cx', edge - dir * 3);
      dot.setAttribute('cy', cy);
      dot.setAttribute('r', 3.5);
      dot.setAttribute('class', 'focus-join-svg');
      if (tags) dot.setAttribute('data-box', tags);
      parent.appendChild(dot);
    };
    // 画一行。far 表示这个包和当前模块没有依赖：整行更淡，也没有线
    const drawRow = (r, far) => {
      const top = r.y - b.y, changed = pkgChanged(r.pkg), isNew = pkgNew(r.pkg);
      // 中间这一列按组内的层级缩进：文字、改动的胶囊、选中的底一起往右挪，左边留给组内的线
      const ix = isMid ? r.ind : 0;
      const row = document.createElementNS(NS, 'g');
      row.dataset.pkg = r.pkg;
      if (isMid) midRowEls.push(row);
      // off 只用在中间这一列：选中的是别的模块时，和它没关系的包单独变暗
      row.setAttribute('class', [far && 'far', r.pkg === selectedPkg && 'sel', isMid && !midOn(r) && 'off'].filter(Boolean).join(' '));
      g2.appendChild(row);
      // 选中的就是这一行：蓝底加边框加粗。选中的样式盖过改动的胶囊
      const picked = r.pkg === selectedPkg;
      if (picked) {
        const sel = svgRect(3 + ix, top - 1, w - 6 - ix, r.h + 2, 'focus-rowsel-svg');
        sel.setAttribute('pointer-events', 'none');
        row.appendChild(sel);
      } else if (changed) {
        const tw = Math.max(...r.lines.map(l => measureText(l, { bold: true })));
        const pill = svgRect(4 + ix, top, Math.min(tw + 12, w - (isNew ? 70 : 30) - ix), r.h, 'focus-pill-svg' + (isNew ? ' new' : ''));
        pill.setAttribute('pointer-events', 'none');
        row.appendChild(pill);
      }
      r.lines.forEach((line, i) => {
        const t = svgText(row, 10 + ix, top + 13 + i * 15, 'focus-item-svg' + (picked ? ' sel' : changed ? (isNew ? ' new' : ' changed') : ''), line);
        t.setAttribute('data-pkg', r.pkg);
        t.addEventListener('click', ev => { ev.stopPropagation(); selectFocusPkg(r.pkg); });
      });
      if (isNew) svgText(row, isMid ? w - 48 : w - 62, top + 13, 'focus-new-svg', '新增', 'end');
      const cy = top + r.h / 2;
      if (!far && isMid) {
        // 中间这一列两边都会连线：左边接上游，右边接下游
        if (joinedUp.has(r.pkg)) drawJoin(row, 0, cy, 1, boxesInto('up', r.pkg));
        if (joinedDown.has(r.pkg)) drawJoin(row, w, cy, -1, boxesInto('down', r.pkg));
      } else if (!far && joined.has(b.id + '|' + r.pkg)) {
        drawJoin(row, b.side === 'up' ? w : 0, cy, b.side === 'up' ? -1 : 1, quiet ? b.id : '');
      }
      // 右栏正在显示这个包的详情：行尾带「查看」标记（两侧的框在箭头左边）
      if (viewed.pkg === r.pkg) viewMarks.push([x + (isMid ? w - 24 : w - 44), r.y + (r.h - 12) / 2]);
      if (isMid) return;
      // 右边的箭头是下钻：进到这个包所在的模块并选中它。点名字只是看关系。热区比箭头本身大
      const go = svgRect(w - 28, top, 28, r.h, 'focus-go-svg');
      go.addEventListener('click', ev => { ev.stopPropagation(); goPkg(r.pkg); });
      row.appendChild(go);
      svgText(row, w - 10, top + 13, 'focus-go-glyph-svg', '↗', 'end');
    };
    b.rows.forEach(r => drawRow(r, false));
    if (isMid) drawIntra(g2);
    // 中间这一列分成两块时的分割线，横贯框内
    if (isMid && mid.splitY) {
      const split = document.createElementNS(NS, 'line');
      split.setAttribute('x1', 10);
      split.setAttribute('x2', w - 10);
      split.setAttribute('y1', mid.splitY);
      split.setAttribute('y2', mid.splitY);
      split.setAttribute('class', 'focus-split-svg');
      g2.appendChild(split);
    }
    if (!isMid && b.open && b.farRows.length) {
      svgText(g2, 10, b.gapY - b.y + 13, 'focus-gap-svg', `和当前模块没有依赖 · ${b.farRows.length}`);
      b.farRows.forEach(r => drawRow(r, true));
    }
    if (!isMid && b.farRows.length) {
      // 框底的开关：展开或收起这个模块里和当前模块没有依赖的包
      const more = svgText(g2, 10, b.toggleY - b.y + 13, 'focus-more-svg', b.open ? '收起无关包 ▴' : `展开无关包（${b.farRows.length}）▾`);
      more.addEventListener('click', ev => { ev.stopPropagation(); toggleFarBox(b.id); });
    }
    gBoxes.appendChild(g2);
  };
  left.forEach(b => drawBox(b, leftX, false));
  drawBox(mid, midX, true);
  right.forEach(b => drawBox(b, rightX, false));
  // 汇总线的接点：框都画完以后再画，压在框的上面
  modJoins.forEach(([x, y, dir]) => {
    const g = document.createElementNS(NS, 'g');
    const stub = document.createElementNS(NS, 'line');
    stub.setAttribute('x1', x);
    stub.setAttribute('y1', y);
    stub.setAttribute('x2', x + dir * 9);
    stub.setAttribute('y2', y);
    stub.setAttribute('class', 'focus-join-svg');
    g.appendChild(stub);
    const dot = document.createElementNS(NS, 'circle');
    dot.setAttribute('cx', x - dir * 3);
    dot.setAttribute('cy', y);
    dot.setAttribute('r', 4);
    dot.setAttribute('class', 'focus-join-svg');
    g.appendChild(dot);
    gBoxes.appendChild(g);
  });
  viewMarks.forEach(([mx, my]) => gBoxes.appendChild(viewMark(mx, my)));
  // 刚进来那一下：中间的行从自己的位置往左 18 像素、透明处滑到位，层级越深越晚（每级 30 毫秒）。
  // 总时长压在 250 毫秒以内，层级很深时晚的上限封顶。行 <g> 没写 transform 属性，CSS 的位移不和它打架；
  // 终点的透明度取这一行样式里算出来的值，没被选中的行滑完还是暗的，不闪一下
  if (entering && !matchMedia('(prefers-reduced-motion: reduce)').matches) {
    const DUR = 160;
    midRowEls.forEach(row => {
      row.animate([
        { transform: 'translateX(-18px)', opacity: 0 },
        { transform: 'translateX(0)', opacity: getComputedStyle(row).opacity },
      ], { duration: DUR, delay: Math.min(30 * depthOf[row.dataset.pkg], 250 - DUR), easing: 'ease-out', fill: 'backwards' });
    });
  }
}

// 量一段文字的像素宽度，不依赖布局时机：舞台隐藏时 getComputedTextLength 拿到的是 0。
let measureCtx = null;
function measureText(text, o) {
  if (!measureCtx) measureCtx = document.createElement('canvas').getContext('2d');
  o = o || {};
  const family = o.mono === false
    ? '-apple-system, "PingFang SC", system-ui, sans-serif'
    : 'ui-monospace, "SF Mono", Menlo, monospace';
  measureCtx.font = (o.bold ? '600 ' : '') + (o.size || 12.5) + 'px ' + family;
  return measureCtx.measureText(text).width;
}

