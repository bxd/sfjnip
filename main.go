package main

import (
	"fmt"
	"log"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"fluidsnip/internal/autostart"
	"fluidsnip/internal/capture"
	"fluidsnip/internal/clipboard"
	"fluidsnip/internal/config"
	"fluidsnip/internal/hotkey"
	"fluidsnip/internal/keymod"
	"fluidsnip/internal/ui"
	"fluidsnip/internal/winctl"
)

// memProbe logs Go-heap vs runtime-sys every two seconds when
// SFJNIP_MEM_DEBUG is set. Comparing HeapAlloc (live Go objects) with
// PrivateMemorySize tells whether resident memory lives in Go or in native
// allocations (GPU surfaces, swapchains, ffmpeg). FreeOSMemory forces the
// runtime to hand back unused heap so the log shows the true live footprint.
func memProbe() {
	path := os.Getenv("SFJNIP_MEM_DEBUG")
	if path == "" {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		return
	}
	go func() {
		defer f.Close()
		written := false
		for {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			fmt.Fprintf(f, "heap=%dMB sys=%dMB goroutines=%d inuse=%dMB idle=%dMB released=%dMB gcsys=%dMB stacks=%dMB\n",
				ms.HeapAlloc>>20, ms.Sys>>20, runtime.NumGoroutine(),
				ms.HeapInuse>>20, ms.HeapIdle>>20, ms.HeapReleased>>20, ms.GCSys>>20, ms.StackSys>>20)
			if pprofPath := os.Getenv("SFJNIP_MEM_PPROF"); pprofPath != "" {
				if pp, err := os.Create(pprofPath + ".tmp"); err == nil {
					runtime.GC()
					pprof.WriteHeapProfile(pp)
					pp.Close()
					os.Rename(pprofPath+".tmp", pprofPath)
				}
			}
			if !written && ms.HeapAlloc > 1<<28 { // profile once above 256MB
				written = true
				pp, _ := os.Create(path + ".pprof")
				if pp != nil {
					runtime.GC()
					pprof.WriteHeapProfile(pp)
					pp.Close()
				}
			}
			runtime.GC()
			debug.FreeOSMemory()
			time.Sleep(2 * time.Second)
		}
	}()
}

// memScavenger periodically hands Go heap that is no longer in use back to
// the OS. Without it the runtime only returns memory lazily, so after a few
// captures the process keeps hundreds of MB of freed-but-retained heap.
// The cost is one stop-the-world pause of a few tens of milliseconds every
// two minutes — imperceptible for a tray utility that does bursty work
// (captures) rather than steady rendering.
func memScavenger() {
	go func() {
		for {
			time.Sleep(2 * time.Minute)
			debug.FreeOSMemory()
		}
	}()
}

// Composition root: construct modules and inject their interfaces into the UI.
func main() {
	memProbe()
	memScavenger()
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	app := application.New(application.Options{
		Name: "sfjnip",
		Mac:  application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
	})

	uiApp, err := ui.New(app, ui.Services{
		Capture:    capture.New(),
		Clipboard:  clipboard.New(),
		Hotkeys:    hotkey.NewEngine(),
		ClipReader: clipboard.NewReader(),
		AutoStart:  autostart.New(),
		KeyState:   &keymod.State{},
		Window:     &winctl.Controller{},
		Config:     cfg,
	})
	if err != nil {
		log.Fatal(err)
	}
	app.OnShutdown(uiApp.Shutdown)

	if err := uiApp.Run(); err != nil {
		log.Printf("sfjnip: 启动热键失败（仍可使用托盘菜单）: %v", err)
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
