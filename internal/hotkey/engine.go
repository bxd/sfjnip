package hotkey

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"fluidsnip/internal/actions"
)

func nowTime() time.Time { return time.Now() }

// Engine owns the platform keyboard hook and dispatches matched actions.
type Engine struct {
	mu      sync.Mutex
	matcher *Matcher
	hook    *platformHook
	events  chan actions.ID
	stopped chan struct{}
	done    chan struct{}
}

// NewEngine creates an engine with no bindings installed.
func NewEngine() *Engine {
	return &Engine{}
}

// Start installs the global hook with the given bindings and invokes onAction
// for each completed sequence, on a dedicated dispatcher goroutine.
func (e *Engine) Start(bindings map[actions.ID]string, onAction func(actions.ID)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.hook != nil {
		return nil
	}
	matcher, err := NewMatcher(bindings)
	if err != nil {
		return err
	}
	events := make(chan actions.ID, 16)
	hook, err := newHook(matcher, events)
	if err != nil {
		return err
	}
	e.matcher = matcher
	e.hook = hook
	e.events = events
	e.stopped = make(chan struct{})
	e.done = make(chan struct{})
	go e.dispatch(onAction)
	return nil
}

func (e *Engine) dispatch(onAction func(actions.ID)) {
	defer close(e.done)
	for {
		select {
		case <-e.stopped:
			return
		case id := <-e.events:
			hotkeyDebug("dispatch: %s enter handler", id)
			// Run the handler off the dispatcher loop: a wedged main thread
			// would otherwise block here forever, fill the events channel
			// and make the hook silently drop every further hotkey.
			// Handlers marshal onto the main thread anyway (InvokeSync),
			// so concurrent handlers stay serialized where it matters.
			go func(id actions.ID) {
				done := make(chan struct{})
				go func() {
					if onAction != nil {
						onAction(id)
					}
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					hotkeyDebug("dispatch: %s handler still running after 3s", id)
					<-done // rejoin so the handler never races process exit
				}
				hotkeyDebug("dispatch: %s handler returned", id)
			}(id)
		}
	}
}

// Reload validates and replaces the active bindings without restarting the hook.
func (e *Engine) Reload(bindings map[actions.ID]string) error {
	matcher, err := NewMatcher(bindings)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.hook == nil {
		return nil
	}
	e.matcher = matcher
	e.hook.setMatcher(matcher)
	return nil
}

// Stop removes the hook and stops dispatching.
func (e *Engine) Stop() {
	e.mu.Lock()
	hook := e.hook
	e.hook = nil
	if hook != nil {
		close(e.stopped)
	}
	e.mu.Unlock()
	if hook != nil {
		hook.Stop()
		<-e.done
	}
}

// SetSessionBindings installs temporary single-combo bindings that live only
// while set (for example start/stop and cancel for the recording overlay).
// Each must be one key combination; an empty or nil map clears them. The
// callbacks run on their own goroutines and must not touch the UI directly.
func (e *Engine) SetSessionBindings(bindings map[string]func()) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.hook == nil {
		return fmt.Errorf("热键引擎未启动")
	}
	var list []sessionBinding
	for binding, fn := range bindings {
		binding = strings.TrimSpace(binding)
		if binding == "" || fn == nil {
			continue
		}
		seq, err := Parse(binding)
		if err != nil {
			return fmt.Errorf("%w", err)
		}
		if len(seq) != 1 {
			return fmt.Errorf("会话热键只能是单个组合键")
		}
		list = append(list, sessionBinding{key: seq[0].Key, mods: seq[0].Mods, fn: fn})
	}
	e.hook.setSession(list)
	return nil
}
