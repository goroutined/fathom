package store

// 缓存的「账本」。仓库路径散列成的目录名本身看不懂是哪个仓库，
// 所以缓存根目录下放一份 repos.json，记每个散列对应的仓库路径和最后使用时间。
// cache list 靠它把目录翻译成人话，页面上的「最近打开」也靠它。

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// RepoMeta 是缓存里一个仓库的记录。
type RepoMeta struct {
	Path     string `json:"path"`
	Module   string `json:"module,omitempty"`
	LastUsed int64  `json:"lastUsed"`
}

const reposFile = "repos.json"

var reposMu sync.Mutex

// Touch 记下「这个仓库刚用过」。路径以绝对路径为准。
func Touch(root, module string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	reposMu.Lock()
	defer reposMu.Unlock()

	m, err := readRepos()
	if err != nil {
		return err
	}
	key := RepoKey(root)
	meta := m[key]
	meta.Path, meta.Module, meta.LastUsed = root, module, time.Now().Unix()
	m[key] = meta
	return writeRepos(m)
}

// Repos 返回登记过的所有仓库，按最后使用时间倒序。
func Repos() ([]RepoMeta, error) {
	reposMu.Lock()
	defer reposMu.Unlock()
	m, err := readRepos()
	if err != nil {
		return nil, err
	}
	out := make([]RepoMeta, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastUsed > out[j].LastUsed })
	return out, nil
}

// Forget 只删登记，不动缓存文件。
func Forget(root string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	reposMu.Lock()
	defer reposMu.Unlock()
	m, err := readRepos()
	if err != nil {
		return err
	}
	// 本来就没有这一条：不为了删一条不存在的记录去动登记文件
	if _, ok := m[RepoKey(root)]; !ok {
		return nil
	}
	delete(m, RepoKey(root))
	return writeRepos(m)
}

func readRepos() (map[string]RepoMeta, error) {
	dir, err := CacheDir()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, reposFile))
	if os.IsNotExist(err) {
		return map[string]RepoMeta{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读缓存登记失败: %w", err)
	}
	m := map[string]RepoMeta{}
	if err := json.Unmarshal(b, &m); err != nil {
		// 登记坏了就当空的，缓存本来就可丢弃
		return m, nil
	}
	return m, nil
}

func writeRepos(m map[string]RepoMeta) error {
	dir, err := CacheDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建缓存目录失败: %w", err)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, reposFile), b, 0o644)
}

// DirSize 算目录里所有文件的总字节数，目录不存在按 0 算。
func DirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			n += info.Size()
		}
		return nil
	})
	return n
}

// Clean 删掉一个仓库的缓存和登记。缓存丢了下次重建，所以不存在也不算错。
func Clean(root string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if dir, err := RepoDir(root); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("删除缓存失败: %w", err)
		}
	}
	return Forget(root)
}

// CleanAll 删掉整个缓存目录，再留一个空的。
func CleanAll() error {
	dir, err := CacheDir()
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("删除缓存失败: %w", err)
	}
	return os.MkdirAll(dir, 0o755)
}

// HumanSize 把字节数写成人能读的大小，比如 45 MB。
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB"} {
		v /= unit
		if v < unit {
			return fmt.Sprintf("%.0f %s", v, u)
		}
	}
	return fmt.Sprintf("%.1f TB", v/unit)
}

// CacheEntry 是缓存目录里的一个仓库目录。没登记过的目录 Path 为空，
// 多半是旧版本留下的，或者是手工拷进来的。
type CacheEntry struct {
	Key      string
	Path     string
	LastUsed int64
	Size     int64
	Langs    []string // 这个仓库有哪些语言的库
}

// Entries 列出缓存目录下的所有仓库目录，按最后使用时间倒序，没登记的排最后。
func Entries() ([]CacheEntry, error) {
	dir, err := CacheDir()
	if err != nil {
		return nil, err
	}
	metas, err := Repos()
	if err != nil {
		return nil, err
	}
	byKey := map[string]RepoMeta{}
	for _, m := range metas {
		byKey[RepoKey(m.Path)] = m
	}
	des, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读缓存目录失败: %w", err)
	}
	var out []CacheEntry
	for _, de := range des {
		if !de.IsDir() || len(de.Name()) != 16 {
			continue
		}
		e := CacheEntry{Key: de.Name(), Size: DirSize(filepath.Join(dir, de.Name()))}
		if m, ok := byKey[de.Name()]; ok {
			e.Path, e.LastUsed = m.Path, m.LastUsed
		}
		if files, err := os.ReadDir(filepath.Join(dir, de.Name())); err == nil {
			for _, f := range files {
				if lang, ok := strings.CutSuffix(f.Name(), ".db"); ok {
					e.Langs = append(e.Langs, lang)
				}
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Path == "") != (out[j].Path == "") {
			return out[j].Path == ""
		}
		return out[i].LastUsed > out[j].LastUsed
	})
	return out, nil
}

// SnapshotStat 是一个库文件的概况，cache list 用它说清「这个库有多少快照、是哪一版规则生成的」。
type SnapshotStat struct {
	Commit   int   // 提交快照数
	Worktree int   // 工作区快照数
	Staged   int   // 暂存区快照数
	Rules    []int // 库里出现过的插件规则版本，从小到大。库里没有快照时为空
}

// SnapshotsAt 数某个库文件里两类快照各有多少个，并列出生成它们的规则版本。
//
// 只读：不建表，也不因为表结构版本不同就重建。cache list 是来看缓存的，
// 顺手重建的话，另一个版本的服务正在用的缓存就被它删了。文件不存在或者读不出快照表，
// 当没有快照；表里还没有规则版本这一列（这个功能上线前建的库），只报数量、不报版本。
func SnapshotsAt(dbFile string) SnapshotStat {
	if _, err := os.Stat(dbFile); err != nil {
		return SnapshotStat{}
	}
	db, err := sql.Open("sqlite", dbFile)
	if err != nil {
		return SnapshotStat{}
	}
	defer db.Close()

	var stat SnapshotStat
	for kind, dst := range map[string]*int{KindCommit: &stat.Commit, KindWorktree: &stat.Worktree, KindStaged: &stat.Staged} {
		if err := db.QueryRow(`SELECT count(*) FROM snapshots WHERE kind=?`, kind).Scan(dst); err != nil {
			return SnapshotStat{}
		}
	}
	rows, err := db.Query(`SELECT DISTINCT rules FROM snapshots ORDER BY rules`)
	if err != nil {
		return stat
	}
	defer rows.Close()
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return stat
		}
		stat.Rules = append(stat.Rules, v)
	}
	// 版本读到一半出错也不影响已经读到的数量
	return stat
}
