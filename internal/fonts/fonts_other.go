//go:build !windows

package fonts

import "errors"

func list() []string { return nil }

func file(family string) (string, error) {
	return "", errors.New("系统字体枚举仅在 Windows 上可用")
}
