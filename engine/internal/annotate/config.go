package annotate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config 是仓库级的 .fathom/config.yaml，和标注文件放在一起，团队共享。
// 目前只有一个字段：lang。自动判断认不出语言（没有清单文件，或者几个语言都能认领）时，在这里写死。
type Config struct {
	Lang string `yaml:"lang"`
}

// ConfigLang 读配置里的 lang。文件不存在、写错了、没写，都返回空，交给自动判断。
func ConfigLang(repo string) string {
	b, err := os.ReadFile(filepath.Join(repo, ".fathom", "config.yaml"))
	if err != nil {
		return ""
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return ""
	}
	return strings.TrimSpace(c.Lang)
}

// SetLang 把 lang 写进仓库的 .fathom/config.yaml。空值表示删掉这一项，回到自动识别。
// 文件里其他字段原样保留：配置以后还会长。
func SetLang(repo, lang string) error {
	path := filepath.Join(repo, ".fathom", "config.yaml")
	m := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		_ = yaml.Unmarshal(b, &m)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("读配置失败: %w", err)
	}
	if lang == "" {
		delete(m, "lang")
	} else {
		m["lang"] = lang
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("创建 .fathom 目录失败: %w", err)
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
