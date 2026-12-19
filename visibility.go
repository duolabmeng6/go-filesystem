package filesystem

import "context"

type Visibility string

const (
	VisibilityPrivate Visibility = "private"
	VisibilityPublic  Visibility = "public"
	VisibilityDefault Visibility = "default"
)

func (v Visibility) Valid() bool {
	return v == "" || v == VisibilityPrivate || v == VisibilityPublic || v == VisibilityDefault
}

func normalizeVisibility(v Visibility) (Visibility, error) {
	if v == "" {
		return VisibilityPrivate, nil
	}
	if !v.Valid() {
		return "", ErrInvalidVisibility
	}
	return v, nil
}

// WriteACLMatcher 仅在能确认已有对象的权限符合默认写入策略时返回 true。
// 只区分公开和非公开的 GetVisibility 不能代替这一检查。
type WriteACLMatcher interface {
	MatchesWriteACL(context.Context, string) (bool, error)
}

// MatchesWriteACL 按磁盘前缀检查目标对象权限，不修改对象。无法判断时不得跳过写入。
func (d *Disk) MatchesWriteACL(ctx context.Context, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	name, err := normalizeNonEmptyPath(path)
	if err != nil {
		return false, newOpError("check write ACL", d.name, path, err)
	}
	adapter, key := d.readTarget(name)
	check, ok := adapter.(WriteACLMatcher)
	if !ok || isReadOnlyAdapter(d.adapter) {
		return false, ErrUnsupported
	}
	match, err := check.MatchesWriteACL(ctx, key)
	return match && err == nil, newOpError("check write ACL", d.name, name, err)
}
