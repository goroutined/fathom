// Package store 把图存进 SQLite。
//
// 取舍：
//   - 一个仓库一个库文件，放在用户缓存目录，不污染仓库。
//     索引里含绝对路径和工具链版本，是机器相关的，塞进仓库会变成冲突源。
//   - 只按「整快照」读写，不做增量更新。增量是插件的事，内核只认快照。
//   - 驱动用 modernc.org/sqlite，纯 Go 无 CGO，保住单二进制分发。
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	_ "modernc.org/sqlite"

	"github.com/goroutined/fathom/schema"
)

// 快照类型。commit 是某个提交的完整图，长期保留；worktree 是工作区的图，
// 用内容指纹当键，文件一变就失效；staged 是暂存区（git add 过、还没提交的内容）的图，
// 存法同工作区，单算一类，免得把工作区的快照从保留数里挤出去。
const (
	KindCommit   = "commit"
	KindWorktree = "worktree"
	KindStaged   = "staged"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS snapshots (
  id         INTEGER PRIMARY KEY,
  kind       TEXT    NOT NULL,
  key        TEXT    NOT NULL,
  rules      INTEGER NOT NULL DEFAULT 0,   -- 生成这份快照时插件的规则版本
  entries    TEXT    NOT NULL DEFAULT '',   -- 插件声明的入口包，JSON 数组，顺序照插件的；架构分层靠它
  lib_entries TEXT   NOT NULL DEFAULT '',   -- 插件声明的库入口包（Graph.LibEntries），存法同上
  created_at INTEGER NOT NULL,
  node_count INTEGER NOT NULL,
  edge_count INTEGER NOT NULL,
  root       TEXT    NOT NULL DEFAULT '',
  module     TEXT    NOT NULL DEFAULT '',
  UNIQUE(kind, key, rules)
);

CREATE TABLE IF NOT EXISTS nodes (
  snapshot_id INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
  id          TEXT    NOT NULL,
  kind        TEXT    NOT NULL,
  name        TEXT    NOT NULL,
  pkg         TEXT    NOT NULL DEFAULT '',
  file        TEXT    NOT NULL DEFAULT '',
  offset      INTEGER NOT NULL DEFAULT 0,
  line        INTEGER NOT NULL DEFAULT 0,
  col         INTEGER NOT NULL DEFAULT 0,
  external    INTEGER NOT NULL DEFAULT 0,
  exported    INTEGER NOT NULL DEFAULT 0,
  recv        TEXT    NOT NULL DEFAULT '',
  attrs      TEXT    NOT NULL DEFAULT '',
  grp         TEXT    NOT NULL DEFAULT '',   -- 分组路径，JSON 数组；架构分组靠它
  PRIMARY KEY (snapshot_id, id)
);

CREATE TABLE IF NOT EXISTS edges (
  snapshot_id INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
  from_id     TEXT    NOT NULL,
  to_id       TEXT    NOT NULL,
  kind        TEXT    NOT NULL,
  type_only   INTEGER NOT NULL DEFAULT 0,   -- 只为类型的导入，见 schema.Edge 的 TypeOnly
  count       INTEGER NOT NULL,
  PRIMARY KEY (snapshot_id, from_id, to_id, kind, type_only)
);

CREATE INDEX IF NOT EXISTS idx_nodes_pkg   ON nodes(snapshot_id, pkg);
CREATE INDEX IF NOT EXISTS idx_nodes_kind  ON nodes(snapshot_id, kind);
CREATE INDEX IF NOT EXISTS idx_edges_to    ON edges(snapshot_id, to_id);
`

// schemaVersion 是表结构版本。版本不符就整库重建——缓存本来就是可丢弃的，
// 为它写迁移脚本不值得。
// 4：快照记下生成它的插件规则版本。
// 5：同一对节点之间，值导入边和仅类型导入边各占一行，边的唯一键带上 type_only。
// 6：快照记下插件声明的入口包（Graph.Entries）。
// 7：快照记下插件声明的库入口包（Graph.LibEntries）。
const schemaVersion = 7

// Store 是一个仓库一种语言的快照库。
type Store struct {
	db   *sql.DB
	lang string
	// rules 是插件当前的规则版本。存进来的快照都记着它，读的时候也只认它：
	// 插件改了规则，旧快照自然读不到，不需要谁来清缓存。
	rules int
}

// CacheDir 返回所有缓存的根目录。FATHOM_CACHE_DIR 可以改位置，
// Agent 和 CI 的 home 目录经常是临时的，需要指到一个稳定的地方。
// 默认用系统标准目录：macOS 是 ~/Library/Caches，Linux 是 ~/.cache，Windows 是 %LocalAppData%。
func CacheDir() (string, error) {
	if d := os.Getenv("FATHOM_CACHE_DIR"); d != "" {
		return filepath.Clean(d), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("定位用户缓存目录失败: %w", err)
	}
	return filepath.Join(base, "fathom"), nil
}

// Open 打开（必要时创建）root 对应的 lang 库。rules 是插件当前的规则版本，
// 之后存在这个库里的快照都记着它，Load 也只读这个版本下生成的。
func Open(root, lang string, rules int) (*Store, error) {
	p, err := dbPath(root, lang)
	if err != nil {
		return nil, err
	}
	s, err := openPath(p, lang)
	if err != nil {
		return nil, err
	}
	s.rules = rules
	s.pruneOlder()
	return s, nil
}

// RepoDir 是一个仓库在缓存里的目录：把绝对路径散列成目录名，
// 避免路径里的特殊字符出问题，也避免同一个仓库在不同挂载点下互相覆盖。
func RepoDir(root string) (string, error) {
	base, err := CacheDir()
	if err != nil {
		return "", fmt.Errorf("定位用户缓存目录失败: %w", err)
	}
	return filepath.Join(base, RepoKey(root)), nil
}

// RepoKey 是仓库在缓存里的目录名。
func RepoKey(root string) string { return sha256Hex(root)[:16] }

func dbPath(root, lang string) (string, error) {
	dir, err := RepoDir(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, lang+".db"), nil
}

func openPath(p, lang string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, fmt.Errorf("创建缓存目录失败: %w", err)
	}
	db, err := sql.Open("sqlite", p)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	// 单进程写入，WAL 让「写快照」和「读旧快照」不互相阻塞
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("设置 %s 失败: %w", pragma, err)
		}
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, fmt.Errorf("读 schema 版本失败: %w", err)
	}
	if version != schemaVersion {
		for _, ddl := range []string{
			"DROP TABLE IF EXISTS edges",
			"DROP TABLE IF EXISTS nodes",
			"DROP TABLE IF EXISTS snapshots",
		} {
			if _, err := db.Exec(ddl); err != nil {
				db.Close()
				return nil, fmt.Errorf("重建表结构失败: %w", err)
			}
		}
		if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version=%d", schemaVersion)); err != nil {
			db.Close()
			return nil, fmt.Errorf("写 schema 版本失败: %w", err)
		}
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化表结构失败: %w", err)
	}
	return &Store{db: db, lang: lang}, nil
}

// pruneOlder 删掉比当前规则版本旧的快照。它们不会再被读到，留着只占地方。
// 比当前新的不动：那可能是更新版本的服务写进同一个库的。
//
// 先查再删：绝大多数时候没有可删的，不去抢写锁，命中缓存的路就还是只读的。
// 删失败也不影响正确性——旧快照本来就读不到，下次打开再删。
func (s *Store) pruneOlder() {
	var stale bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM snapshots WHERE rules < ?)`, s.rules).Scan(&stale); err != nil || !stale {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM snapshots WHERE rules < ?`, s.rules)
}

// Close 关闭库。
func (s *Store) Close() error { return s.db.Close() }

// Path 返回库文件路径，主要用于诊断输出。
func (s *Store) Path() string {
	var p string
	if err := s.db.QueryRow("SELECT file FROM pragma_database_list() WHERE name='main'").Scan(&p); err != nil {
		return ""
	}
	return p
}

// Load 按 (kind, key) 取当前规则版本下的快照。不存在时返回 (nil, false, nil)，不当作错误。
func (s *Store) Load(kind, key string) (*schema.Graph, bool, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM snapshots WHERE kind=? AND key=? AND rules=?`, kind, key, s.rules).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("查快照失败: %w", err)
	}

	var root, module, entries, libEntries string
	if err := s.db.QueryRow(`SELECT root,module,entries,lib_entries FROM snapshots WHERE id=?`, id).Scan(&root, &module, &entries, &libEntries); err != nil {
		return nil, false, fmt.Errorf("读快照元信息失败: %w", err)
	}
	g := &schema.Graph{Lang: s.lang, Root: root, Module: module}
	// 没有入口包时存的是空串，读出来就是不填：分层照旧退回「没人导入的算入口」
	if err := decodeList(entries, &g.Entries, "入口包"); err != nil {
		return nil, false, err
	}
	if err := decodeList(libEntries, &g.LibEntries, "库入口包"); err != nil {
		return nil, false, err
	}

	rows, err := s.db.Query(`SELECT id,kind,name,pkg,file,offset,line,col,external,exported,recv,attrs,grp
		FROM nodes WHERE snapshot_id=?`, id)
	if err != nil {
		return nil, false, fmt.Errorf("读节点失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			n        schema.Node
			pos      schema.Position
			ext, exp int
			attrs    string
			grp      string
		)
		if err := rows.Scan(&n.ID, &n.Kind, &n.Name, &n.Pkg, &pos.File, &pos.Offset,
			&pos.Line, &pos.Column, &ext, &exp, &n.Recv, &attrs, &grp); err != nil {
			return nil, false, fmt.Errorf("解码节点失败: %w", err)
		}
		n.Position = pos
		n.External = ext != 0
		n.Exported = exp != 0
		if attrs != "" {
			if err := json.Unmarshal([]byte(attrs), &n.Attrs); err != nil {
				return nil, false, fmt.Errorf("解码节点属性失败: %w", err)
			}
		}
		if grp != "" {
			if err := json.Unmarshal([]byte(grp), &n.Group); err != nil {
				return nil, false, fmt.Errorf("解码分组路径失败: %w", err)
			}
		}
		g.Nodes = append(g.Nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("遍历节点失败: %w", err)
	}

	rows, err = s.db.Query(`SELECT from_id,to_id,kind,count,type_only FROM edges WHERE snapshot_id=?`, id)
	if err != nil {
		return nil, false, fmt.Errorf("读边失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			e   schema.Edge
			typ int
		)
		if err := rows.Scan(&e.From, &e.To, &e.Kind, &e.Count, &typ); err != nil {
			return nil, false, fmt.Errorf("解码边失败: %w", err)
		}
		e.TypeOnly = typ != 0
		g.Edges = append(g.Edges, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("遍历边失败: %w", err)
	}

	// SQLite 不保证返回顺序。这里排一次，保证同一个快照每次加载出来字节一致，
	// 后面做图 diff 时不用再操心顺序。同一对节点的值边排在仅类型的边前面，和插件产出的顺序一致；
	// 没有仅类型的边时，这个键不起作用，顺序和以前一模一样。
	sortGraph(g)
	return g, true, nil
}

func sortGraph(g *schema.Graph) {
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID })
	sort.Slice(g.Edges, func(i, j int) bool {
		if g.Edges[i].From != g.Edges[j].From {
			return g.Edges[i].From < g.Edges[j].From
		}
		if g.Edges[i].To != g.Edges[j].To {
			return g.Edges[i].To < g.Edges[j].To
		}
		if g.Edges[i].Kind != g.Edges[j].Kind {
			return g.Edges[i].Kind < g.Edges[j].Kind
		}
		return !g.Edges[i].TypeOnly && g.Edges[j].TypeOnly
	})
}

// Save 写入快照。同一个 (kind, key) 在当前规则版本下已存在时整份替换。
func (s *Store) Save(kind, key string, g *schema.Graph) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()

	// 先删旧的，级联把节点和边一起带走
	if _, err := tx.Exec(`DELETE FROM snapshots WHERE kind=? AND key=? AND rules=?`, kind, key, s.rules); err != nil {
		return fmt.Errorf("清理旧快照失败: %w", err)
	}
	entries, err := listJSON(g.Entries)
	if err != nil {
		return err
	}
	libEntries, err := listJSON(g.LibEntries)
	if err != nil {
		return err
	}
	res, err := tx.Exec(`INSERT INTO snapshots(kind,key,rules,created_at,node_count,edge_count,root,module,entries,lib_entries)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, kind, key, s.rules, time.Now().Unix(), len(g.Nodes), len(g.Edges), g.Root, g.Module, entries, libEntries)
	if err != nil {
		return fmt.Errorf("写快照元信息失败: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("取快照 id 失败: %w", err)
	}

	if err := insertNodes(tx, id, g.Nodes); err != nil {
		return err
	}
	if err := insertEdges(tx, id, g.Edges); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// insertNodes 用预编译语句批量写。一条一条 Exec 会有几万次往返，必须复用语句。
func insertNodes(tx *sql.Tx, snapshotID int64, nodes []schema.Node) error {
	stmt, err := tx.Prepare(`INSERT INTO nodes(snapshot_id,id,kind,name,pkg,file,offset,line,col,
		external,exported,recv,attrs,grp) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return fmt.Errorf("准备节点语句失败: %w", err)
	}
	defer stmt.Close()

	for _, n := range nodes {
		// 列是 NOT NULL，没有属性时也要给空串而不是 nil
		attrs := ""
		if len(n.Attrs) > 0 {
			b, err := json.Marshal(n.Attrs)
			if err != nil {
				return fmt.Errorf("编码节点属性失败: %w", err)
			}
			attrs = string(b)
		}
		grp := ""
		if len(n.Group) > 0 {
			b, err := json.Marshal(n.Group)
			if err != nil {
				return fmt.Errorf("编码分组路径失败: %w", err)
			}
			grp = string(b)
		}
		if _, err := stmt.Exec(snapshotID, n.ID, n.Kind, n.Name, n.Pkg,
			n.Position.File, n.Position.Offset, n.Position.Line, n.Position.Column,
			boolInt(n.External), boolInt(n.Exported), n.Recv, attrs, grp); err != nil {
			return fmt.Errorf("写节点 %s 失败: %w", n.ID, err)
		}
	}
	return nil
}

func insertEdges(tx *sql.Tx, snapshotID int64, edges []schema.Edge) error {
	stmt, err := tx.Prepare(`INSERT INTO edges(snapshot_id,from_id,to_id,kind,type_only,count)
		VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return fmt.Errorf("准备边语句失败: %w", err)
	}
	defer stmt.Close()

	for _, e := range edges {
		if _, err := stmt.Exec(snapshotID, e.From, e.To, e.Kind, boolInt(e.TypeOnly), e.Count); err != nil {
			return fmt.Errorf("写边 %s -> %s（仅类型=%v）失败: %w", e.From, e.To, e.TypeOnly, err)
		}
	}
	return nil
}

// Keep 每种类型只保留最近 n 个快照，其余删除。
func (s *Store) Keep(n int) error { return s.KeepN(n, n) }

// KeepN 提交快照保留最近 commitN 个，工作区快照和暂存区快照各保留最近 workN 个。
// 提交快照是各个基线，切来切去都会用到，留多一点；
// 工作区快照只对当前指纹有意义，留一两份够回退；暂存区同理，每 git add 一次就是新的一份。
func (s *Store) KeepN(commitN, workN int) error {
	for kind, n := range map[string]int{KindCommit: commitN, KindWorktree: workN, KindStaged: workN} {
		_, err := s.db.Exec(`DELETE FROM snapshots WHERE kind=? AND id NOT IN (
			SELECT id FROM snapshots WHERE kind=? ORDER BY created_at DESC, id DESC LIMIT ?
		)`, kind, kind, n)
		if err != nil {
			return fmt.Errorf("清理 %s 快照失败: %w", kind, err)
		}
	}
	return nil
}

// Count 返回快照数，诊断用。
func (s *Store) Count() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM snapshots`).Scan(&n)
	return n, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// listJSON 把一组包 ID（入口包、库入口包）编成一列。顺序原样保留，读出来要和写进去之前逐项相等；
// 没有内容时存空串，读回来就是不填，和没有这一列时一样。
func listJSON(list []string) (string, error) {
	if len(list) == 0 {
		return "", nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return "", fmt.Errorf("编码入口包失败: %w", err)
	}
	return string(b), nil
}

// decodeList 是 listJSON 的反面：空串表示没有，不往 dst 里写。
func decodeList(col string, dst *[]string, what string) error {
	if col == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(col), dst); err != nil {
		return fmt.Errorf("解码%s失败: %w", what, err)
	}
	return nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
