// ---------- 标注保存 ----------
// 乐观更新：先改本地数据并重画，再写文件。
// 写失败只提示，不改回去——刷新页面会从文件重新加载。
async function saveAnno(kind, key, value, field) {
  try {
    const res = await fetch(apiUrl('/api/annotate'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ kind, key, field, value })
    });
    if (!res.ok) throw new Error(await res.text());
  } catch (e) {
    alert('保存失败：' + e.message + '\n（需要用 fathomctl serve 打开）');
  }
}

panel.addEventListener('focusout', ev => {
  const el = ev.target.closest('.editable');
  if (!el) return;
  const next = el.innerText.trim();
  const g = A.groups.find(x => x.path === el.dataset.key);
  const field = el.dataset.field || 'label';
  if (g && (g[field] || '') !== next) {
    // 头部改的是框的第一行显示的那个。自定义分组起了看得出来的别名（别名和名字不一样）时第一行是别名，改的就是别名，
    // 和别的模块一样走下面的存法。没起这样的别名时第一行就是名字：名字是身份（标注文件里的键），改了走改名
    // （模块路径、标注里的键一起换），清空就是不改。想改名字而不动别名，用头部下面那一格（见 splitKeyBox）
    if (g.manual && field === 'label' && !(g.label && g.label !== g.display)) {
      if (next) renameSplit(g, next).then(ok => { if (!ok) el.innerText = g.display; });
      else el.innerText = g.display;
      return;
    }
    g[field] = next;
    saveAnno('group', el.dataset.key, next, field);
    // 只有改名字才影响图上的盒子
    if (field === 'label') render();
    // 自定义分组的别名被清空：框的第一行回到了名字，头部也换成名字，下一次改的就是名字
    if (g.manual && field === 'label' && !next) el.innerText = g.display;
  }
});
// 回车结束编辑。note 是多行，回车应该换行，用失焦保存
panel.addEventListener('keydown', ev => {
  const el = ev.target.closest('.editable');
  if (!el || ev.key !== 'Enter') return;
  if (isImeKey(ev)) return;
  if (el.dataset.field === 'note') return;
  ev.preventDefault();
  el.blur();
});

