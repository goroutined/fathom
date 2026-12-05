// Package annotate 是架构标注的覆盖层。
//
// 它只存不用：引擎算出骨架，标注给骨架加上名字和约定。
// 分开存的理由是标注会错、会变、不同人看法不同，混进事实就没法 review。
//
// 两级合并，用户级覆盖仓库级：
//   - 仓库级 <repo>/.fathom/architecture.yaml，团队共享，可评审
//   - 用户级 <UserConfigDir>/fathom/annotations/<仓库散列>.yaml，个人备注
package annotate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// GroupAnno 是一个分组的标注。
type GroupAnno struct {
	Label string `yaml:"label" json:"label,omitempty"`
	Role  string `yaml:"role"  json:"role,omitempty"`
	Note  string `yaml:"note"  json:"note,omitempty"`
}

// File 是一份标注文件的完整结构。
type File struct {
	Bands  map[string]string    `yaml:"bands"  json:"bands,omitempty"`
	Groups map[string]GroupAnno `yaml:"groups" json:"groups,omitempty"`
}

// Load 读取并合并仓库级和用户级标注。
func Load(repo string) (*File, error) {
	out := &File{Bands: map[string]string{}, Groups: map[string]GroupAnno{}}

	if f, err := readYAML(filepath.Join(repo, ".fathom", "architecture.yaml")); err == nil && f != nil {
		merge(out, f)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	userPath, err := userPath(repo)
	if err != nil {
		return out, nil
	}
	if f, err := readYAML(userPath); err == nil && f != nil {
		merge(out, f)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return out, nil
}

// SaveRepo 写仓库级标注。
//
// 这是团队共享的那一份，进版本库，可评审。改完立刻生效，
// 下次加载页面就会读到。
func SaveRepo(repo string, f *File) error {
	dir := filepath.Join(repo, ".fathom")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建 .fathom 目录失败: %w", err)
	}
	data, err := yaml.Marshal(f)
	if err != nil {
		return fmt.Errorf("编码标注失败: %w", err)
	}
	p := filepath.Join(dir, "architecture.yaml")
	return os.WriteFile(p, data, 0o644)
}

// SetGroupField 改一个组的一个字段（label / role / note），其余保持不动。
//
// field 为空时当作 label，兼容只传 label 的旧调用。
func SetGroupField(repo, key, field, value string) error {
	f, err := Load(repo)
	if err != nil {
		return err
	}
	if f.Groups == nil {
		f.Groups = map[string]GroupAnno{}
	}
	g := f.Groups[key]
	switch field {
	case "role":
		g.Role = value
	case "note":
		g.Note = value
	default:
		g.Label = value
	}
	f.Groups[key] = g
	return SaveRepo(repo, f)
}

// SetBandLabel 改一条带的名字。
func SetBandLabel(repo, key, label string) error {
	f, err := Load(repo)
	if err != nil {
		return err
	}
	if f.Bands == nil {
		f.Bands = map[string]string{}
	}
	f.Bands[key] = label
	return SaveRepo(repo, f)
}

// SaveUser 把标注写到用户级文件。
func SaveUser(repo string, f *File) error {
	p, err := userPath(repo)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("创建标注目录失败: %w", err)
	}
	data, err := yaml.Marshal(f)
	if err != nil {
		return fmt.Errorf("编码标注失败: %w", err)
	}
	return os.WriteFile(p, data, 0o644)
}

// UserPath 返回用户级标注文件路径，主要用于提示用户去哪改。
func UserPath(repo string) (string, error) { return userPath(repo) }

func merge(dst, src *File) {
	for k, v := range src.Bands {
		dst.Bands[k] = v
	}
	for k, v := range src.Groups {
		dst.Groups[k] = v
	}
}

func readYAML(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	return &f, nil
}

func userPath(repo string) (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("定位用户配置目录失败: %w", err)
	}
	sum := sha256.Sum256([]byte(repo))
	return filepath.Join(base, "fathom", "annotations", hex.EncodeToString(sum[:8])+".yaml"), nil
}
