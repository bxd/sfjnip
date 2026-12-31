//go:build !windows

package hotkey

import (
	"errors"
	"fmt"

	"fluidsnip/internal/actions"
)

type platformHook struct{}

func (h *platformHook) setMatcher(*Matcher) {}

func newHook(*Matcher, chan<- actions.ID) (*platformHook, error) {
	return nil, errors.New("全局键盘序列钩子目前仅支持 Windows")
}

func (h *platformHook) Stop() {}
