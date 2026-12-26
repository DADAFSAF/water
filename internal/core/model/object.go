package model

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// KeyPart preserves one declared identity field without numeric coercion.
type KeyPart struct {
	Name  string
	Value string
}

// ObjectRef identifies an object within a namespace by ordered key parts.
type ObjectRef struct {
	Namespace string    // 已声明的身份范围
	TypeCode  string    // 稳定类型编码
	Key       []KeyPart // 按声明顺序排列的单键或复合键
}

// Value distinguishes an explicit null from a missing property.
type Value struct {
	TypeCode string // 引用已发布的类型定义
	Text     string // 由类型解析器校验的规范值
	Null     bool
	Unit     string `json:",omitempty"` // 来源显式单位，缺省时由绑定决定
}

// Thing pairs a stable identity with observed properties.
type Thing struct {
	Ref        ObjectRef
	Properties map[string]Value
}

// ValidIdentityText rejects ambiguous keys without trimming or parsing their spelling.
func ValidIdentityText(text string) bool {
	return text != "" && strings.TrimSpace(text) == text && utf8.ValidString(text)
}

// Index preserves the declared compound key order and field boundaries.
func (r ObjectRef) Index() (string, error) {
	if !ValidIdentityText(r.Namespace) || !ValidIdentityText(r.TypeCode) || len(r.Key) == 0 {
		return "", errors.New("missing identity")
	}
	seen := map[string]bool{}
	for _, k := range r.Key {
		if !ValidIdentityText(k.Name) || !ValidIdentityText(k.Value) || seen[k.Name] {
			return "", errors.New("invalid key")
		}
		seen[k.Name] = true
	}
	b, err := json.Marshal(r)
	return string(b), err
}
