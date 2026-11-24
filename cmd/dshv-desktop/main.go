// Command dshv-desktop is the Go sidecar for the dsh-vdesktop-go plugin.
//
// It owns every Win32 interaction: virtual desktops, process launch, GDI
// capture, input injection, orphan sweeping and the HTTP frame data plane.
// The JS host shell only forwards tool calls to this process over stdio.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"time"

	"dsh-vdesktop-go/internal/desktop"
	"dsh-vdesktop-go/internal/dxgi"
	"dsh-vdesktop-go/internal/frameserver"
	"dsh-vdesktop-go/internal/input"
	"dsh-vdesktop-go/internal/instance"
	"dsh-vdesktop-go/internal/rpc"
	"dsh-vdesktop-go/internal/selftest"
	"dsh-vdesktop-go/internal/win32"
	"dsh-vdesktop-go/internal/winproc"
)

func main() {
	log.SetOutput(os.Stderr)
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	win32.SetProcessDPIAwareness()

	var (
		rpcMode      = flag.String("rpc", "", "run a JSON-RPC server over stdio (value: stdio)")
		sweep        = flag.Bool("sweep", false, "sweep orphan dshv-* desktops and exit")
		prefix       = flag.String("prefix", "dshv-", "desktop name prefix for --sweep")
		createName   = flag.String("create-desktop", "", "create a desktop and launch an app")
		attachName   = flag.String("attach-desktop", "", "attach to an existing desktop")
		app          = flag.String("app", "", "executable for --create-desktop")
		appArgs      = flag.String("args", "", "arguments for --create-desktop")
		noShell      = flag.Bool("no-shell", false, "do not start explorer on the new desktop")
		frameHost    = flag.String("frame-host", "127.0.0.1", "frame server bind address (empty = all interfaces)")
		framePort    = flag.Int("frame-port", 8790, "frame server base port")
		framePortMax = flag.Int("frame-port-max", 8799, "frame server max port")
		frameDir     = flag.String("frame-dir", "", "frame output directory")
		noFrame      = flag.Bool("no-frame-server", false, "disable the HTTP frame data plane")
		taskbarCfg   = flag.String("taskbar-config", "", "path to a JSON taskbar slot table")
		selfTest     = flag.Bool("selftest", false, "run the end-to-end self test")
		selfOut      = flag.String("selftest-out", "", "self-test output directory")
		selfExe      = flag.String("selftest-exe", "", "path to dshv-testgui.exe")
		hbDesktop    = flag.String("heartbeat-desktop", "", "internal: run the heartbeat helper for a desktop")
		parentPID    = flag.Uint("parent-pid", 0, "internal: parent process id for the heartbeat helper")
		instanceKey  = flag.String("instance-key", "plugin", `single-instance key for --rpc stdio ("" disables the lock)`)
		allowMulti   = flag.Bool("allow-multi-instance", false, "keep running even when another sidecar holds --instance-key")
		requireOne   = flag.Bool("require-single-instance", false, "exit 75 instead of continuing when --instance-key is already held")
		dxgiProbe    = flag.String("dxgi-probe", "", "internal: grab one DXGI Desktop Duplication frame to a PNG and exit")
		dxgiSwitch   = flag.String("dxgi-switch", "", "internal: with --dxgi-probe, switch to this desktop first (switches back)")
	)
	flag.Parse()

	if *hbDesktop != "" {
		os.Exit(desktop.RunHeartbeatHelper(*hbDesktop, uint32(*parentPID)))
	}

	if *dxgiProbe != "" {
		var rep *dxgi.Report
		var err error
		if *dxgiSwitch != "" {
			rep, err = grabWithDesktopSwitch(*dxgiSwitch, *dxgiProbe)
		} else {
			rep, err = dxgi.Grab(*dxgiProbe)
		}
		if err != nil {
			log.Printf("[dshv] dxgi probe: %v", err)
			os.Exit(1)
		}
		b, _ := json.Marshal(rep)
		fmt.Println(string(b))
		return
	}

	if *taskbarCfg != "" {
		if cfg, err := loadTaskbarConfig(*taskbarCfg); err != nil {
			log.Printf("[dshv] taskbar config: %v", err)
		} else {
			input.SetTaskbarConfig(cfg)
		}
	}

	mgr := desktop.NewManager()

	if *selfTest {
		code, err := selftest.Run(mgr, selftest.Options{
			Exe: *selfExe, OutDir: *selfOut, FrameHost: *frameHost,
			FramePort: *framePort,
		})
		if err != nil {
			log.Printf("[dshv] selftest: %v", err)
		}
		os.Exit(code)
	}

	if *sweep {
		if *prefix == "dshv-" {
			res, err := mgr.Sweep()
			emit(res, err)
		} else {
			os.Exit(sweepPrefix(mgr, *prefix))
		}
		return
	}

	if *createName != "" {
		if *app == "" {
			emit(nil, fmt.Errorf("--create-desktop requires --app"))
			os.Exit(2)
		}
		res, err := mgr.Create(*createName, *app, *appArgs, !*noShell)
		emit(res, err)
		return
	}
	if *attachName != "" {
		if _, err := mgr.Ensure(*attachName); err != nil {
			emit(nil, err)
			os.Exit(3)
		}
		emit(map[string]any{"attached": true, "desktop": *attachName}, nil)
		return
	}
	if *rpcMode != "stdio" {
		flag.Usage()
		os.Exit(2)
	}

	// One sidecar per instance key. Two RPC sidecars would both advertise
	// dshv-* desktops on the same window station, and a boot sweep in either
	// one would kill the other's desktops; the mutex makes that visible and,
	// with --require-single-instance, impossible.
	//
	// Enforcement is opt-in on purpose: `plugin_manager remove_bundle` does not
	// dispose the active plugin fiber (measured), so the previous sidecar can
	// outlive the JS supervisor and hold the key forever. Exiting on conflict
	// would then break every tool call of the newly installed plugin. The
	// default is therefore advisory (log + continue); strict mode remains for
	// scripts and CI. Exit code 75 (EX_TEMPFAIL) marks a strict conflict.
	var instLock *instance.Lock
	if *instanceKey != "" {
		lock, already, err := instance.AcquireWait(*instanceKey, 3*time.Second)
		switch {
		case err != nil:
			log.Printf("[dshv] instance lock: %v", err)
		case already && *requireOne && !*allowMulti:
			lock.Release()
			log.Printf("[dshv] instance %q is already held by another sidecar; exiting (75). "+
				"Use --allow-multi-instance or a distinct --instance-key to run a second one.", *instanceKey)
			os.Exit(75)
		case already:
			lock.Release()
			log.Printf("[dshv] WARN instance %q is already held by another sidecar; continuing as a "+
				"secondary instance (the panel prefers the newest build; pass --require-single-instance "+
				"to make this fatal)", *instanceKey)
		default:
			instLock = lock
			log.Printf("[dshv] instance lock acquired key=%q", *instanceKey)
		}
	}

	var frame *frameserver.Server
	if !*noFrame {
		srv, err := frameserver.Start(frameserver.Options{
			Host: *frameHost, Port: *framePort, PortMax: *framePortMax,
			FrameDir: *frameDir, InstanceKey: *instanceKey,
		}, mgr)
		if err != nil {
			log.Printf("[dshv] frame data plane unavailable: %v", err)
		} else {
			frame = srv
			log.Printf("[dshv] frame data plane ready on port %d", srv.Port())
		}
	}

	server := rpc.New(mgr)
	if err := server.Serve(os.Stdin, os.Stdout); err != nil {
		log.Printf("[dshv] rpc: %v", err)
	}
	if frame != nil {
		frame.Close()
	}
	// stdin EOF: kill desktop processes and close every session (the upstream
	// self-clean contract), then exit 0.
	mgr.CloseAll()
	instLock.Release()
}

// grabWithDesktopSwitch temporarily makes a virtual desktop the input desktop,
// grabs one DXGI frame (Desktop Duplication only sees the active desktop) and
// switches back. A watchdog switches back even if the grab hangs.
func grabWithDesktopSwitch(name, out string) (*dxgi.Report, error) {
	// Desktop Duplication refuses a thread that is not on the active desktop
	// (E_ACCESSDENIED), so the probe thread moves onto the target desktop too.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	target := win32.OpenDesktop(name, win32.DesktopAll)
	if target == 0 {
		return nil, fmt.Errorf("OpenDesktop(%q) failed", name)
	}
	back := win32.OpenDesktop("Default", win32.DesktopAll)
	if back == 0 {
		win32.CloseDesktop(target)
		return nil, fmt.Errorf("OpenDesktop(Default) failed")
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			win32.SwitchDesktop(back)
		}
	}()
	if ok, err := win32.SwitchDesktop(target); !ok {
		close(done)
		win32.CloseDesktop(target)
		win32.CloseDesktop(back)
		return nil, fmt.Errorf("SwitchDesktop(%q): %w", name, err)
	}
	log.Printf("[dshv] switched to desktop %q for a DXGI probe (automatic switch back)", name)
	if err := win32.SetThreadDesktop(target); err != nil {
		log.Printf("[dshv] SetThreadDesktop(%q): %v", name, err)
	}
	time.Sleep(700 * time.Millisecond)
	rep, err := dxgi.Grab(out)
	if setErr := win32.SetThreadDesktop(back); setErr != nil {
		log.Printf("[dshv] SetThreadDesktop(Default): %v", setErr)
	}
	if ok, serr := win32.SwitchDesktop(back); !ok {
		log.Printf("[dshv] switch back failed: %v", serr)
	}
	close(done)
	// Closing a desktop the probe thread was attached to returns BUSY; the
	// process exits right after this call anyway.
	win32.CloseDesktop(target)
	win32.CloseDesktop(back)
	return rep, err
}

func emit(v any, err error) {
	out := map[string]any{"ok": err == nil}
	if err != nil {
		out["error"] = err.Error()
	} else if v != nil {
		for k, val := range v.(map[string]any) {
			out[k] = val
		}
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

func sweepPrefix(mgr *desktop.Manager, prefix string) int {
	names, err := win32.EnumDesktops(win32.GetProcessWindowStation())
	if err != nil {
		emit(nil, err)
		return 1
	}
	swept := []string{}
	for _, n := range names {
		if len(n) < len(prefix) || n[:len(prefix)] != prefix {
			continue
		}
		if _, err := mgr.Close(n); err == nil {
			swept = append(swept, n)
		}
	}
	emit(map[string]any{"swept": swept, "prefix": prefix}, nil)
	return 0
}

func loadTaskbarConfig(path string) (winproc.TaskbarConfig, error) {
	cfg := winproc.DefaultTaskbarConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return winproc.DefaultTaskbarConfig(), err
	}
	return cfg, nil
}