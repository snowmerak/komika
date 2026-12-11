package main

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type spyManagedWindow struct {
	visible               bool
	minimised             bool
	maximised             bool
	dropMaximisedOnShow   bool
	showCalls             int
	hideCalls             int
	maximiseCalls         int
	unminimiseCalls       int
	focusCalls            int
}

func (w *spyManagedWindow) IsVisible() bool   { return w.visible }
func (w *spyManagedWindow) IsMinimised() bool { return w.minimised }
func (w *spyManagedWindow) IsMaximised() bool { return w.maximised }

func (w *spyManagedWindow) Show() application.Window {
	w.showCalls++
	w.visible = true
	if w.dropMaximisedOnShow {
		w.maximised = false
	}
	return nil
}

func (w *spyManagedWindow) Hide() application.Window {
	w.hideCalls++
	w.visible = false
	return nil
}

func (w *spyManagedWindow) Maximise() application.Window {
	w.maximiseCalls++
	w.maximised = true
	return nil
}

func (w *spyManagedWindow) UnMinimise() {
	w.unminimiseCalls++
	w.minimised = false
}

func (w *spyManagedWindow) Focus() {
	w.focusCalls++
}

func TestWindowLifecycleActivateVisibleMaximisedPreservesSize(t *testing.T) {
	win := &spyManagedWindow{visible: true, maximised: true}
	raiseCalls := 0
	ctrl := &windowLifecycleController{}
	ctrl.Attach(win, func() { raiseCalls++ })

	ctrl.Activate()

	if win.showCalls != 0 || win.maximiseCalls != 0 || win.unminimiseCalls != 0 {
		t.Fatalf("unexpected state-changing calls: show=%d maximise=%d unminimise=%d", win.showCalls, win.maximiseCalls, win.unminimiseCalls)
	}
	if !win.maximised {
		t.Fatal("expected window to remain maximised")
	}
	if raiseCalls != 1 || win.focusCalls != 1 {
		t.Fatalf("expected raise=1 focus=1, got raise=%d focus=%d", raiseCalls, win.focusCalls)
	}
}

func TestWindowLifecycleActivateVisibleNormalPreservesSize(t *testing.T) {
	win := &spyManagedWindow{visible: true, maximised: false}
	raiseCalls := 0
	ctrl := &windowLifecycleController{}
	ctrl.Attach(win, func() { raiseCalls++ })

	ctrl.Activate()

	if win.showCalls != 0 || win.maximiseCalls != 0 || win.unminimiseCalls != 0 {
		t.Fatalf("unexpected state-changing calls: show=%d maximise=%d unminimise=%d", win.showCalls, win.maximiseCalls, win.unminimiseCalls)
	}
	if win.maximised {
		t.Fatal("expected normal-sized window not to be maximised")
	}
	if raiseCalls != 1 || win.focusCalls != 1 {
		t.Fatalf("expected raise=1 focus=1, got raise=%d focus=%d", raiseCalls, win.focusCalls)
	}
}

func TestWindowLifecycleActivateMinimisedWindow(t *testing.T) {
	win := &spyManagedWindow{visible: true, minimised: true, maximised: true}
	raiseCalls := 0
	ctrl := &windowLifecycleController{}
	ctrl.Attach(win, func() { raiseCalls++ })

	ctrl.Activate()

	if win.showCalls != 0 || win.maximiseCalls != 0 {
		t.Fatalf("unexpected show=%d maximise=%d", win.showCalls, win.maximiseCalls)
	}
	if win.unminimiseCalls != 1 || win.minimised {
		t.Fatalf("expected unminimise=1 and minimised=false, got calls=%d minimised=%v", win.unminimiseCalls, win.minimised)
	}
	if raiseCalls != 1 || win.focusCalls != 1 {
		t.Fatalf("expected raise=1 focus=1, got raise=%d focus=%d", raiseCalls, win.focusCalls)
	}
}

func TestWindowLifecycleHideAndReactivateMaximisedWindow(t *testing.T) {
	win := &spyManagedWindow{visible: true, maximised: true, dropMaximisedOnShow: true}
	raiseCalls := 0
	ctrl := &windowLifecycleController{}
	ctrl.Attach(win, func() { raiseCalls++ })

	cancelled := false
	ctrl.HandleWindowClosing(func() { cancelled = true })

	if !cancelled || win.hideCalls != 1 || win.visible {
		t.Fatalf("expected close cancel and hide, got cancelled=%v hideCalls=%d visible=%v", cancelled, win.hideCalls, win.visible)
	}

	ctrl.Activate()

	if win.showCalls != 1 || win.maximiseCalls != 1 || !win.maximised {
		t.Fatalf("expected show=1 maximise=1 maximised=true, got show=%d maximise=%d maximised=%v", win.showCalls, win.maximiseCalls, win.maximised)
	}
	if raiseCalls != 1 || win.focusCalls != 1 {
		t.Fatalf("expected raise=1 focus=1, got raise=%d focus=%d", raiseCalls, win.focusCalls)
	}
	if ctrl.wasMaximisedOnHide {
		t.Fatal("expected wasMaximisedOnHide to be cleared after restore")
	}
}

func TestWindowLifecycleHideAndReactivateNormalWindow(t *testing.T) {
	win := &spyManagedWindow{visible: true, maximised: false}
	raiseCalls := 0
	ctrl := &windowLifecycleController{}
	ctrl.Attach(win, func() { raiseCalls++ })

	cancelled := false
	ctrl.HandleWindowClosing(func() { cancelled = true })

	if !cancelled || win.hideCalls != 1 || win.visible {
		t.Fatalf("expected close cancel and hide, got cancelled=%v hideCalls=%d visible=%v", cancelled, win.hideCalls, win.visible)
	}

	ctrl.Activate()

	if win.showCalls != 1 || win.maximiseCalls != 0 || win.maximised {
		t.Fatalf("expected show=1 maximise=0 maximised=false, got show=%d maximise=%d maximised=%v", win.showCalls, win.maximiseCalls, win.maximised)
	}
	if raiseCalls != 1 || win.focusCalls != 1 {
		t.Fatalf("expected raise=1 focus=1, got raise=%d focus=%d", raiseCalls, win.focusCalls)
	}
}

func TestWindowLifecycleBeginQuitAllowsClose(t *testing.T) {
	win := &spyManagedWindow{visible: true, maximised: true}
	ctrl := &windowLifecycleController{}
	ctrl.Attach(win, nil)

	ctrl.BeginQuit()
	cancelled := false
	ctrl.HandleWindowClosing(func() { cancelled = true })

	if cancelled || win.hideCalls != 0 || !win.visible {
		t.Fatalf("expected real close after BeginQuit, got cancelled=%v hideCalls=%d visible=%v", cancelled, win.hideCalls, win.visible)
	}
}

func TestBuildTrayIconPNGResizesToTarget(t *testing.T) {
	icon := buildTrayIconPNG(appIconPNG, 64)
	if len(icon) == 0 {
		t.Fatal("expected non-empty tray icon PNG bytes")
	}
	img, err := png.Decode(bytes.NewReader(icon))
	if err != nil {
		t.Fatalf("failed to decode tray icon PNG: %v", err)
	}
	bounds := img.Bounds()
	if bounds.Dx() != 64 || bounds.Dy() != 64 {
		t.Fatalf("expected 64x64 tray icon, got %dx%d", bounds.Dx(), bounds.Dy())
	}
}
