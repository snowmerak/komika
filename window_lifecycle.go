package main

import (
	"bytes"
	"image"
	"image/png"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/image/draw"
)

type managedWindow interface {
	IsVisible() bool
	IsMinimised() bool
	IsMaximised() bool
	Show() application.Window
	Hide() application.Window
	Maximise() application.Window
	UnMinimise()
	Focus()
}

type windowLifecycleController struct {
	mu                 sync.Mutex
	win                managedWindow
	raisePlatform      func()
	wasMaximisedOnHide bool
	quitting           atomic.Bool
}

// Attach binds the managed window and platform foreground-raising callback.
func (c *windowLifecycleController) Attach(win managedWindow, raisePlatform func()) {
	c.mu.Lock()
	c.win = win
	c.raisePlatform = raisePlatform
	c.mu.Unlock()
}

// BeginQuit allows subsequent WindowClosing events to close the window instead of hiding it.
func (c *windowLifecycleController) BeginQuit() {
	c.quitting.Store(true)
}

// HandleWindowClosing hides the window to keep the app alive unless an explicit quit is in progress.
func (c *windowLifecycleController) HandleWindowClosing(cancel func()) {
	if c.quitting.Load() {
		return
	}

	c.mu.Lock()
	win := c.win
	if win != nil {
		c.wasMaximisedOnHide = win.IsMaximised()
	}
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if win != nil {
		win.Hide()
	}
}

// Activate shows, un-minimises, raises, and focuses the window without shrinking maximized or normal bounds.
func (c *windowLifecycleController) Activate() {
	c.mu.Lock()
	win := c.win
	raise := c.raisePlatform
	restoreMax := c.wasMaximisedOnHide
	c.mu.Unlock()

	if win == nil {
		return
	}

	if !win.IsVisible() {
		win.Show()
		if restoreMax && !win.IsMaximised() {
			win.Maximise()
		}
		c.mu.Lock()
		c.wasMaximisedOnHide = false
		c.mu.Unlock()
	}

	if win.IsMinimised() {
		win.UnMinimise()
	}

	if raise != nil {
		raise()
	}
	win.Focus()
}

// buildTrayIconPNG downscales a PNG image to a square icon suitable for OS tray APIs.
func buildTrayIconPNG(rawPNG []byte, size int) []byte {
	if len(rawPNG) == 0 || size <= 0 {
		return rawPNG
	}

	src, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		return rawPNG
	}

	bounds := src.Bounds()
	if bounds.Dx() == size && bounds.Dy() == size {
		return rawPNG
	}

	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return rawPNG
	}
	return buf.Bytes()
}
