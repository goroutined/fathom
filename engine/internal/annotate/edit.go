package annotate

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// 模块标注只有这三个字段。
const (
	FieldLabel = "label"
	FieldRole  = "role"
	FieldNote  = "note"
)

// SetGroupField 改一个模块的一个字段（label / role / note），文件里其余内容原样保留。
//
// field 为空时当作 label，兼容只传 label 的旧调用。value 为空表示把这个字段删掉。
// 只写仓库级的文件：用户级是个人备注，把它读进来再写回去，个人备注就进了团队共享的文件。
// 反过来，用户级里如果正好覆盖了这个字段，要一并清掉，不然改完页面上看到的还是旧值。
func SetGroupField(repo, key, field, value string) error {
	switch field {
	case "":
		field = FieldLabel
	case FieldLabel, FieldRole, FieldNote:
	default:
		return fmt.Errorf("未知的标注字段 %q，只能是 label、role、note", field)
	}
	if err := editRepo(repo, func(root *yaml.Node) bool {
		groups := mappingValue(root, "groups")
		g := mappingValue(groups, key)
		setText(g, field, value)
		// 这个模块的名字全被删掉时，连它这一项一起删，不留一个空壳
		if len(g.Content) == 0 {
			removeKey(groups, key)
		}
		return true
	}); err != nil {
		return err
	}
	return editUser(repo, func(root *yaml.Node) bool {
		groups, ok := mappingAt(root, "groups")
		if !ok {
			return false
		}
		g, ok := mappingAt(groups, key)
		if !ok {
			return false
		}
		setText(g, field, "")
		if len(g.Content) == 0 {
			removeKey(groups, key)
		}
		return true
	})
}

// SetBandLabel 改一条层的名字；label 为空表示删掉这个名字。
func SetBandLabel(repo, key, label string) error {
	return editRepo(repo, func(root *yaml.Node) bool {
		setText(mappingValue(root, "bands"), key, label)
		return true
	})
}

// editRepo 改仓库级的标注文件，文件不存在就新建。
// edit 返回 false 表示这次没有东西要改，文件不动（连格式规整都不做）。
func editRepo(repo string, edit func(root *yaml.Node) bool) error {
	return editFile(filepath.Join(repo, ".fathom", "architecture.yaml"), true, edit)
}

// editUser 改用户级的标注文件。文件不存在就什么都不做：个人备注不该被这里凭空创建出来。
func editUser(repo string, edit func(root *yaml.Node) bool) error {
	p, err := userPath(repo)
	if err != nil {
		return nil
	}
	return editFile(p, false, edit)
}

// editFile 读一份标注文件，改一处，再写回去。
//
// 这个文件要进版本库给团队评审，不能整体重写。做法是按 YAML 节点往返：注释、键的顺序、
// 引号写法都留着，缩进沿用文件原来的（取第一行有缩进的行），新文件用两格。
// 有三处一次性的规整：空行和文件头的 --- 会去掉，注释前面多出来的空格变成一个。
func editFile(path string, create bool, edit func(root *yaml.Node) bool) error {
	indent := 2
	var root yaml.Node
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := yaml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("解析 %s 失败: %w", path, err)
		}
		indent = detectIndent(data)
	case os.IsNotExist(err):
		if !create {
			return nil
		}
	default:
		return err
	}
	// 空文件、只有注释的文件、只写了一个空值的文件，都按空映射从头写。
	// 最外层不是映射的文件没法按映射改，也不该被这里整个盖掉，直接报错。
	isMapping := root.Kind == yaml.DocumentNode && len(root.Content) == 1 && root.Content[0].Kind == yaml.MappingNode
	isEmptyDoc := root.Kind == 0 || (root.Kind == yaml.DocumentNode && len(root.Content) == 1 && root.Content[0].Tag == "!!null")
	if !isMapping && !isEmptyDoc {
		if len(bytes.TrimSpace(data)) > 0 {
			return fmt.Errorf("%s 的最外层应该是一组键值对，现在不是", path)
		}
		root = yaml.Node{}
	}
	if !isMapping {
		root = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if !edit(root.Content[0]) {
		return nil
	}
	return writeYAML(path, &root, indent)
}

// writeYAML 把节点写回文件：先写同目录下的临时文件，再改名顶替，中途出错不会留下写了一半的文件。
func writeYAML(path string, root *yaml.Node, indent int) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建 %s 失败: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".architecture-*.yaml")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(name)
		}
	}()
	enc := yaml.NewEncoder(tmp)
	enc.SetIndent(indent)
	if err = enc.Encode(root); err != nil {
		enc.Close()
		return fmt.Errorf("编码 %s 失败: %w", path, err)
	}
	if err = enc.Close(); err != nil {
		return fmt.Errorf("写 %s 失败: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("写 %s 失败: %w", path, err)
	}
	if err = os.Chmod(name, 0o644); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", path, err)
	}
	return nil
}

// detectIndent 取文件第一行有缩进的行，用它原来的缩进；没有就按两格。
// 只认空格：制表符在 YAML 里不能用来缩进，遇到了也换成空格。
func detectIndent(data []byte) int {
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n := 0
		for n < len(line) && line[n] == ' ' {
			n++
		}
		if n == 0 {
			continue
		}
		if n <= 8 {
			return n
		}
		break
	}
	return 2
}

// mappingValue 取映射里 key 对应的子映射，没有就建一个。
// 手写时容易留下「键后面什么都没写」，那解出来是一个空值，这里换成空映射。
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if i := indexOf(m, key); i >= 0 {
		if m.Content[i+1].Kind != yaml.MappingNode {
			m.Content[i+1] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		}
		return m.Content[i+1]
	}
	m.Content = append(m.Content, keyNode(key), &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
	return m.Content[len(m.Content)-1]
}

// mappingAt 取映射里 key 对应的子映射；键不存在，或者对应的值不是映射时，第二个返回值是 false。
func mappingAt(m *yaml.Node, key string) (*yaml.Node, bool) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, false
	}
	if i := indexOf(m, key); i >= 0 && m.Content[i+1].Kind == yaml.MappingNode {
		return m.Content[i+1], true
	}
	return nil, false
}

func indexOf(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func removeKey(m *yaml.Node, key string) {
	if i := indexOf(m, key); i >= 0 {
		m.Content = append(m.Content[:i], m.Content[i+2:]...)
	}
}

// setText 改一个字段的值。值为空就把这个字段删掉：标注里的空字符串和「没写」是一回事，
// 写成 label: "" 只会在评审时制造噪音。
func setText(m *yaml.Node, key, value string) {
	i := indexOf(m, key)
	if value == "" {
		removeKey(m, key)
		return
	}
	if i >= 0 {
		v := m.Content[i+1]
		// 行内注释挂在值节点上，换了值也要留着
		comment := v.LineComment
		*v = *valueNode(value, v.Style)
		v.LineComment = comment
		return
	}
	m.Content = append(m.Content, keyNode(key), valueNode(value, 0))
}

func keyNode(key string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	// 能原样写的键不加引号（cmd/server）；读起来像别的类型、或者不能原样写的（# 开头的自定义分组）加双引号。
	// 加双引号而不是让编码器自己挑：它会挑单引号，和手写文件里的写法对不上，改一次名字整个键的引号都变了
	if looksTyped(key) || plainUnsafe(key) {
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

// plainUnsafe 判断一个字符串能不能不加引号直接写在 YAML 里。
func plainUnsafe(s string) bool {
	if s == "" {
		return true
	}
	switch s[0] {
	case '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`':
		return true
	}
	return strings.Contains(s, ": ") || strings.Contains(s, " #") || strings.HasSuffix(s, ":") || s != strings.TrimSpace(s)
}

// valueNode 造一个字符串节点。多行文字用块写法；原来带引号的保持带引号；
// 读起来像布尔、数字、日期的加双引号，免得被别的 YAML 解析器（尤其是按 1.1 规则的那些）读成别的类型。
func valueNode(value string, old yaml.Style) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	switch {
	case strings.Contains(value, "\n"):
		n.Style = yaml.LiteralStyle
	case old == yaml.DoubleQuotedStyle || old == yaml.SingleQuotedStyle || looksTyped(value):
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

var (
	boolWord   = regexp.MustCompile(`(?i)^(y|yes|n|no|on|off|true|false|null|~)$`)
	numberLike = regexp.MustCompile(`^[-+]?(\.inf|\.nan|[0-9][0-9_]*(\.[0-9_]*)?([eE][-+]?[0-9]+)?|0[xXoObB][0-9a-fA-F_]+)$`)
	dateLike   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}([T ]|$)`)
)

func looksTyped(v string) bool {
	return boolWord.MatchString(v) || numberLike.MatchString(v) || dateLike.MatchString(v)
}
