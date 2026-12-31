package proto

import (
	"bufio"
	"encoding/binary"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

const (

	// DefaultSHMSlotBytes is the size of each half of the double-buffered SHM ring.
	DefaultSHMSlotBytes = 8 * 1024 * 1024

	// DefaultMaxVaultValueBytes and DefaultMaxVaultTotalBytes cap Session State Vault entries.
	DefaultMaxVaultValueBytes = 16 * 1024 * 1024
	DefaultMaxVaultTotalBytes = 64 * 1024 * 1024

	frameMagic      uint32 = 0x45544448 // "ETDH"
	maxPayloadBytes        = 64 * 1024 * 1024
)

var (
	ErrBadFrame     = errors.New("devhost/proto: bad frame header")
	ErrTooLarge     = errors.New("devhost/proto: frame payload too large")
	ErrBadPayload   = errors.New("devhost/proto: truncated or invalid payload")
	ErrUnsupported  = errors.New("devhost/proto: operation unsupported")
	ErrIncompatible = errors.New("devhost/proto: protocol version mismatch")
)

type MsgKind uint32

const (
	MsgHello MsgKind = iota + 1
	MsgHelloAck
	MsgCreateWindow
	MsgWindowCreated
	MsgWindowOp
	MsgSurfaceOp
	MsgWindowEvent
	MsgSurfaceEvent
	MsgSyncReply
	MsgDragDone
	MsgQuit
	MsgStatePut
	MsgStateGet
	MsgStateReply
	MsgStateClear
	MsgPopupMenu
	MsgSetAppMenu
	MsgSetWindowMenu
	MsgUpdateMenuItem
	MsgMenuClick
	MsgFrame
	MsgFrameAck
	MsgDevCmd
	MsgDevReply
	MsgAppEvent
	MsgHostRPCReq
	MsgHostRPCReply
)

// Listen opens a local IPC listener for addr (Unix socket path on Unix, TCP on Windows or tcp://).
func Listen(addr string) (net.Listener, string, error) {
	network, target := parseAddr(addr)
	if network == "unix" {
		if fi, err := os.Lstat(target); err == nil {
			if fi.Mode()&os.ModeSocket == 0 {
				return nil, "", fmt.Errorf("devhost/proto: refusing to remove non-socket path %q", target)
			}
			_ = os.Remove(target)
		} else if !os.IsNotExist(err) {
			return nil, "", err
		}
	} else {
		host, port, err := net.SplitHostPort(target)
		if err != nil {
			return nil, "", fmt.Errorf("devhost/proto: invalid tcp listen address %q: %w", target, err)
		}
		if host == "" {
			host = "127.0.0.1"
		}
		if !isLoopbackHost(host) {
			return nil, "", fmt.Errorf("devhost/proto: non-loopback listen host %q refused for safety", host)
		}
		target = net.JoinHostPort(host, port)
	}
	ln, err := net.Listen(network, target)
	if err != nil {
		return nil, "", err
	}
	resolved := ln.Addr().String()
	if network == "unix" {
		if err := os.Chmod(target, 0o600); err != nil {
			_ = ln.Close()
			return nil, "", err
		}
		return ln, resolved, nil
	}
	return noDelayListener{ln}, "tcp://" + resolved, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type noDelayListener struct {
	net.Listener
}

func (l noDelayListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
	}
	return c, err
}

// Dial connects to an IPC listener opened by Listen.
func Dial(addr string) (net.Conn, error) {
	network, target := parseAddr(addr)
	conn, err := net.DialTimeout(network, target, 3*time.Second)
	if err == nil {
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
	}
	return conn, err
}

func parseAddr(addr string) (network, target string) {
	a := strings.TrimSpace(addr)
	if strings.HasPrefix(a, "unix://") {
		return "unix", strings.TrimPrefix(a, "unix://")
	}
	if strings.HasPrefix(a, "tcp://") {
		return "tcp", strings.TrimPrefix(a, "tcp://")
	}
	if runtime.GOOS != "windows" && (strings.HasPrefix(a, "/") || strings.Contains(a, ".sock")) {
		return "unix", a
	}
	if a == "" {
		return "tcp", "127.0.0.1:0"
	}
	return "tcp", a
}

// WriteMsg writes a single framed packet to w.
// Small payloads (up to 500 bytes, covering all hot-path FrameReady SHM headers,
// FrameAck, SyncReply, and typical input events) are coalesced onto the stack
// so header + body go out in a single Write syscall with 0 heap allocations.
func WriteMsg(w io.Writer, kind MsgKind, payload []byte) error {
	if len(payload) > maxPayloadBytes {
		return ErrTooLarge
	}
	if len(payload) <= 500 {
		var buf [512]byte
		binary.LittleEndian.PutUint32(buf[0:4], frameMagic)
		binary.LittleEndian.PutUint32(buf[4:8], uint32(kind))
		binary.LittleEndian.PutUint32(buf[8:12], uint32(len(payload)))
		copy(buf[12:], payload)
		return writeFull(w, buf[:12+len(payload)])
	}
	var hdr [12]byte
	binary.LittleEndian.PutUint32(hdr[0:4], frameMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(kind))
	binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(payload)))
	if err := writeFull(w, hdr[:]); err != nil {
		return err
	}
	return writeFull(w, payload)
}

// WriteJSON encodes v as JSON and writes it as a MsgKind frame.
func WriteJSON(w io.Writer, kind MsgKind, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteMsg(w, kind, b)
}

func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if n > 0 {
			b = b[n:]
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ReadMsg reads a single framed packet from r.
func ReadMsg(r io.Reader) (MsgKind, []byte, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	if binary.LittleEndian.Uint32(hdr[0:4]) != frameMagic {
		return 0, nil, ErrBadFrame
	}
	kind := MsgKind(binary.LittleEndian.Uint32(hdr[4:8]))
	n := binary.LittleEndian.Uint32(hdr[8:12])
	if n > maxPayloadBytes {
		return 0, nil, ErrTooLarge
	}
	if n == 0 {
		return kind, nil, nil
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return kind, payload, nil
}

const (
	frameReaderBufBytes       = 16 * 1024
	frameReaderMaxRetainBytes = 256 * 1024
)

// FrameReader reads length-prefixed IPC packets using a reusable scratch buffer
// and buffered I/O to eliminate per-message Read syscalls and heap allocations on
// steady-state hot paths. The returned payload slice is valid until the next
// ReadFrame call.
type FrameReader struct {
	br      *bufio.Reader
	hdr     [12]byte
	scratch []byte
}

// NewFrameReader constructs a buffered FrameReader over r.
func NewFrameReader(r io.Reader) *FrameReader {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReaderSize(r, frameReaderBufBytes)
	}
	return &FrameReader{br: br}
}

// ReadFrame reads the next packet from the underlying stream.
// For payloads up to 256 KiB the returned slice aliases internal scratch storage
// and is invalidated by the subsequent ReadFrame call.
func (fr *FrameReader) ReadFrame() (MsgKind, []byte, error) {
	if _, err := io.ReadFull(fr.br, fr.hdr[:]); err != nil {
		return 0, nil, err
	}
	if binary.LittleEndian.Uint32(fr.hdr[0:4]) != frameMagic {
		return 0, nil, ErrBadFrame
	}
	kind := MsgKind(binary.LittleEndian.Uint32(fr.hdr[4:8]))
	n := int(binary.LittleEndian.Uint32(fr.hdr[8:12]))
	if n > maxPayloadBytes {
		return 0, nil, ErrTooLarge
	}
	if n == 0 {
		return kind, nil, nil
	}
	var payload []byte
	if n <= frameReaderMaxRetainBytes {
		if cap(fr.scratch) < n {
			fr.scratch = make([]byte, n)
		}
		payload = fr.scratch[:n]
	} else {
		payload = make([]byte, n)
	}
	if _, err := io.ReadFull(fr.br, payload); err != nil {
		return 0, nil, err
	}
	return kind, payload, nil
}

// FrameWriter writes length-prefixed IPC packets using a fixed header+small-body
// scratch buffer inside the struct so hot-path writes coalesce into 1 syscall
// with 0 heap allocations. Callers must serialize concurrent writes externally.
type FrameWriter struct {
	w   io.Writer
	buf [512]byte
}

// NewFrameWriter constructs a FrameWriter writing to w.
func NewFrameWriter(w io.Writer) *FrameWriter {
	return &FrameWriter{w: w}
}

// WriteFrame writes kind and payload to the underlying writer.
func (fw *FrameWriter) WriteFrame(kind MsgKind, payload []byte) error {
	if len(payload) > maxPayloadBytes {
		return ErrTooLarge
	}
	if len(payload) <= len(fw.buf)-12 {
		binary.LittleEndian.PutUint32(fw.buf[0:4], frameMagic)
		binary.LittleEndian.PutUint32(fw.buf[4:8], uint32(kind))
		binary.LittleEndian.PutUint32(fw.buf[8:12], uint32(len(payload)))
		copy(fw.buf[12:], payload)
		return writeFull(fw.w, fw.buf[:12+len(payload)])
	}
	binary.LittleEndian.PutUint32(fw.buf[0:4], frameMagic)
	binary.LittleEndian.PutUint32(fw.buf[4:8], uint32(kind))
	binary.LittleEndian.PutUint32(fw.buf[8:12], uint32(len(payload)))
	if err := writeFull(fw.w, fw.buf[:12]); err != nil {
		return err
	}
	return writeFull(fw.w, payload)
}

type Hello struct {
	Version      uint32 `json:"version"`
	PID          int    `json:"pid"`
	AppName      string `json:"app_name"`
	ClientMonoNS int64  `json:"client_mono_ns,omitzero"`
}

type HelloAck struct {
	Version       uint32               `json:"version"`
	Dark          bool                 `json:"dark"`
	RefreshRate   float64              `json:"refresh_rate"`
	WideGamut     bool                 `json:"wide_gamut"`
	Scale         float64              `json:"scale"`
	Displays      []driver.Display     `json:"displays,omitempty"`
	Prefs         driver.Preferences   `json:"prefs"`
	GPUCaps       gpu.Caps             `json:"gpu_caps"`
	SHMPath       string               `json:"shm_path,omitempty"`
	SHMSlotSize   int                  `json:"shm_slot_size,omitzero"`
	HostMonoNS    int64                `json:"host_mono_ns,omitzero"`
	Spelling      bool                 `json:"spelling,omitzero"`
	UIFont        string               `json:"ui_font,omitempty"`
	FontRendering driver.FontRendering `json:"font_rendering,omitzero"`
	Capabilities  driver.Capability    `json:"capabilities,omitzero"`
}

// AppEventMsg forwards host driver.AppHandler lifecycle and desktop events to Process B.
type AppEventMsg struct {
	Kind          string                `json:"kind"`
	Bool          bool                  `json:"bool,omitzero"`
	Int           int                   `json:"int,omitzero"`
	Text          string                `json:"text,omitempty"`
	Strings       []string              `json:"strings,omitempty"`
	Network       driver.NetworkStatus  `json:"network,omitzero"`
	Dark          *bool                 `json:"dark,omitzero"`
	Prefs         *driver.Preferences   `json:"prefs,omitzero"`
	UIFont        *string               `json:"ui_font,omitzero"`
	FontRendering *driver.FontRendering `json:"font_rendering,omitzero"`
	Displays      []driver.Display      `json:"displays,omitempty"`
	Scale         float64               `json:"scale,omitzero"`
}

// HostRPCReq forwards Process B Clipboard/Dialogs/Shell/App/Theme/Definition/Spelling calls to Process A.
type HostRPCReq struct {
	ReqID   uint64         `json:"req_id"`
	WinID   uint32         `json:"win_id,omitzero"`
	Op      string         `json:"op"`
	Text    string         `json:"text,omitempty"`
	Text2   string         `json:"text2,omitempty"`
	Text3   string         `json:"text3,omitempty"`
	Bool    bool           `json:"bool,omitzero"`
	Int     int            `json:"int,omitzero"`
	Int2    int            `json:"int2,omitzero"`
	X       float64        `json:"x,omitzero"`
	Y       float64        `json:"y,omitzero"`
	Strings []string       `json:"strings,omitempty"`
	Bytes   []byte         `json:"bytes,omitempty"`
	Arg     jsontext.Value `json:"arg,omitzero"`
}

// HostRPCReply returns the Process A result for HostRPCReq.ReqID.
type HostRPCReply struct {
	ReqID       uint64         `json:"req_id"`
	Text        string         `json:"text,omitempty"`
	Bool        bool           `json:"bool,omitzero"`
	Int         int            `json:"int,omitzero"`
	Strings     []string       `json:"strings,omitempty"`
	Bytes       []byte         `json:"bytes,omitempty"`
	Data        jsontext.Value `json:"data,omitzero"`
	Err         string         `json:"err,omitempty"`
	Unsupported bool           `json:"unsupported,omitzero"`
}

type FlyoutWire struct {
	Anchor    driver.Rect  `json:"anchor"`
	Side      driver.Side  `json:"side,omitzero"`
	Align     driver.Align `json:"align,omitzero"`
	Gap       int          `json:"gap,omitzero"`
	Focusable bool         `json:"focusable,omitzero"`
	Popover   bool         `json:"popover,omitzero"`
	Radius    int          `json:"radius,omitzero"`
	FadeIn    bool         `json:"fade_in,omitzero"`
}

func FlyoutToWire(f *driver.Flyout) *FlyoutWire {
	if f == nil {
		return nil
	}
	return &FlyoutWire{
		Anchor: f.Anchor, Side: f.Side, Align: f.Align, Gap: f.Gap,
		Focusable: f.Focusable, Popover: f.Popover, Radius: f.Radius, FadeIn: f.FadeIn,
	}
}

func (f *FlyoutWire) ToDriver() *driver.Flyout {
	if f == nil {
		return nil
	}
	return &driver.Flyout{
		Anchor: f.Anchor, Side: f.Side, Align: f.Align, Gap: f.Gap,
		Focusable: f.Focusable, Popover: f.Popover, Radius: f.Radius, FadeIn: f.FadeIn,
	}
}

type CreateWindow struct {
	ReqID                  uint64             `json:"req_id,omitzero"`
	Title                  string             `json:"title"`
	X                      int                `json:"x"`
	Y                      int                `json:"y"`
	Width                  int                `json:"width"`
	Height                 int                `json:"height"`
	Center                 bool               `json:"center"`
	UseContentSize         bool               `json:"use_content_size"`
	MinSize                driver.Size        `json:"min_size"`
	MaxSize                driver.Size        `json:"max_size"`
	StateBounds            *driver.Rect       `json:"state_bounds,omitzero"`
	Resizable              bool               `json:"resizable"`
	Movable                bool               `json:"movable"`
	Minimizable            bool               `json:"minimizable"`
	Maximizable            bool               `json:"maximizable"`
	Closable               bool               `json:"closable"`
	Focusable              bool               `json:"focusable"`
	Fullscreenable         bool               `json:"fullscreenable"`
	Level                  driver.WindowLevel `json:"level"`
	FullScreen             bool               `json:"fullscreen"`
	Maximized              bool               `json:"maximized"`
	SkipTaskbar            bool               `json:"skip_taskbar"`
	AutoHideMenu           bool               `json:"auto_hide_menu"`
	HasShadow              bool               `json:"has_shadow"`
	Frameless              bool               `json:"frameless"`
	Transparent            bool               `json:"transparent"`
	ConsumeActivationClick bool               `json:"consume_activation_click"`
	BackgroundColor        *driver.Color      `json:"bg,omitzero"`
	TitleBarStyle          string             `json:"titlebar_style"`
	TitleBarHeight         int                `json:"titlebar_height"`
	HideWindowButtons      bool               `json:"hide_window_buttons"`
	TrafficLightPosition   *driver.Point      `json:"traffic_light_pos,omitzero"`
	Vibrancy               string             `json:"vibrancy"`
	VibrancyTint           *driver.Color      `json:"vibrancy_tint,omitzero"`
	CornerRadius           int                `json:"corner_radius"`
	Opacity                float64            `json:"opacity"`
	ParentWinID            uint32             `json:"parent_win_id,omitzero"`
	Hidden                 bool               `json:"hidden,omitzero"`
	Flyout                 *FlyoutWire        `json:"flyout,omitzero"`
	Panel                  bool               `json:"panel"`
	Surface                bool               `json:"surface"`
}

func CreateWindowFromOptions(opts *driver.WindowOptions) CreateWindow {
	if opts == nil {
		return CreateWindow{Width: 960, Height: 640, Surface: true, Opacity: 1}
	}
	return CreateWindow{
		Title: opts.Title, X: opts.X, Y: opts.Y, Width: opts.Width, Height: opts.Height,
		Center: opts.Center, UseContentSize: opts.UseContentSize, MinSize: opts.MinSize, MaxSize: opts.MaxSize,
		StateBounds: opts.StateBounds, Resizable: opts.Resizable, Movable: opts.Movable, Minimizable: opts.Minimizable,
		Maximizable: opts.Maximizable, Closable: opts.Closable, Focusable: opts.Focusable, Fullscreenable: opts.Fullscreenable,
		Level: opts.Level, FullScreen: opts.FullScreen, Maximized: opts.Maximized, SkipTaskbar: opts.SkipTaskbar,
		AutoHideMenu: opts.AutoHideMenu, HasShadow: opts.HasShadow, Frameless: opts.Frameless, Transparent: opts.Transparent,
		ConsumeActivationClick: opts.ConsumeActivationClick, BackgroundColor: opts.BackgroundColor,
		TitleBarStyle: opts.TitleBarStyle, TitleBarHeight: opts.TitleBarHeight, HideWindowButtons: opts.HideWindowButtons,
		TrafficLightPosition: opts.TrafficLightPosition, Vibrancy: opts.Vibrancy, VibrancyTint: opts.VibrancyTint,
		CornerRadius: opts.CornerRadius, Opacity: opts.Opacity, Hidden: opts.Flyout != nil,
		Flyout: FlyoutToWire(opts.Flyout), Panel: opts.Panel, Surface: opts.Surface,
	}
}

func (c CreateWindow) ToDriverOptions() *driver.WindowOptions {
	return &driver.WindowOptions{
		Title: c.Title, X: c.X, Y: c.Y, Width: c.Width, Height: c.Height,
		Center: c.Center, UseContentSize: c.UseContentSize, MinSize: c.MinSize, MaxSize: c.MaxSize,
		StateBounds: c.StateBounds, Resizable: c.Resizable, Movable: c.Movable, Minimizable: c.Minimizable,
		Maximizable: c.Maximizable, Closable: c.Closable, Focusable: c.Focusable, Fullscreenable: c.Fullscreenable,
		Level: c.Level, FullScreen: c.FullScreen, Maximized: c.Maximized, SkipTaskbar: c.SkipTaskbar,
		AutoHideMenu: c.AutoHideMenu, HasShadow: c.HasShadow, Frameless: c.Frameless, Transparent: c.Transparent,
		ConsumeActivationClick: c.ConsumeActivationClick, BackgroundColor: c.BackgroundColor,
		TitleBarStyle: c.TitleBarStyle, TitleBarHeight: c.TitleBarHeight, HideWindowButtons: c.HideWindowButtons,
		TrafficLightPosition: c.TrafficLightPosition, Vibrancy: c.Vibrancy, VibrancyTint: c.VibrancyTint,
		CornerRadius: c.CornerRadius, Opacity: c.Opacity, Flyout: c.Flyout.ToDriver(), Panel: c.Panel, Surface: c.Surface,
	}
}

type WindowMetrics struct {
	Bounds        driver.Rect     `json:"bounds"`
	ContentBounds driver.Rect     `json:"content_bounds"`
	TitleBar      driver.TitleBar `json:"title_bar"`
	CornerRadius  float64         `json:"corner_radius"`
	SurfWidth     float64         `json:"surf_w"`
	SurfHeight    float64         `json:"surf_h"`
	Scale         float64         `json:"scale"`
	RefreshRate   float64         `json:"refresh_rate"`
	Caps          driver.HostCaps `json:"caps"`
	Visible       bool            `json:"visible"`
	Focused       bool            `json:"focused"`
	Minimized     bool            `json:"minimized"`
	Maximized     bool            `json:"maximized"`
	FullScreen    bool            `json:"fullscreen"`
	Occluded      bool            `json:"occluded"`
	WideGamut     bool            `json:"wide_gamut"`
	ShowsMaterial bool            `json:"shows_material"`
}

type WindowCreated struct {
	ReqID   uint64        `json:"req_id,omitzero"`
	WinID   uint32        `json:"win_id"`
	Reused  bool          `json:"reused"`
	Metrics WindowMetrics `json:"metrics"`
	Error   string        `json:"error,omitempty"`
}

type WindowOpKind string

const (
	WinOpShow            WindowOpKind = "show"
	WinOpShowInactive    WindowOpKind = "show_inactive"
	WinOpHide            WindowOpKind = "hide"
	WinOpFocus           WindowOpKind = "focus"
	WinOpBlur            WindowOpKind = "blur"
	WinOpClose           WindowOpKind = "close"
	WinOpCenter          WindowOpKind = "center"
	WinOpMinimize        WindowOpKind = "minimize"
	WinOpMaximize        WindowOpKind = "maximize"
	WinOpUnmaximize      WindowOpKind = "unmaximize"
	WinOpRestore         WindowOpKind = "restore"
	WinOpSetFullScreen   WindowOpKind = "set_fullscreen"
	WinOpSetTitle        WindowOpKind = "set_title"
	WinOpSetBounds       WindowOpKind = "set_bounds"
	WinOpSetContentBound WindowOpKind = "set_content_bounds"
	WinOpSetMinSize      WindowOpKind = "set_min_size"
	WinOpSetMaxSize      WindowOpKind = "set_max_size"
	WinOpSetResizable    WindowOpKind = "set_resizable"
	WinOpSetMovable      WindowOpKind = "set_movable"
	WinOpSetLevel        WindowOpKind = "set_level"
	WinOpSetOpacity      WindowOpKind = "set_opacity"
	WinOpSetHasShadow    WindowOpKind = "set_has_shadow"
	WinOpSetIgnoreMouse  WindowOpKind = "set_ignore_mouse"
	WinOpSetBG           WindowOpKind = "set_bg"
	WinOpSetVibrancy     WindowOpKind = "set_vibrancy"
	WinOpSetVibrancyTint WindowOpKind = "set_vibrancy_tint"
	WinOpStartDrag       WindowOpKind = "start_drag"
	WinOpTitleDouble     WindowOpKind = "title_double"
	WinOpPlaceFlyout     WindowOpKind = "place_flyout"
)

type WindowOp struct {
	WinID  uint32        `json:"win_id"`
	Kind   WindowOpKind  `json:"kind"`
	Bool   bool          `json:"bool,omitzero"`
	Int    int           `json:"int,omitzero"`
	Text   string        `json:"text,omitempty"`
	Rect   driver.Rect   `json:"rect,omitzero"`
	Size   driver.Size   `json:"size,omitzero"`
	Float  float64       `json:"float,omitzero"`
	Color  *driver.Color `json:"color,omitzero"`
	Flyout *FlyoutWire   `json:"flyout,omitzero"`
}

type SurfaceOpKind string

const (
	SurfOpRequestFrame   SurfaceOpKind = "req_frame"
	SurfOpFrameNow       SurfaceOpKind = "frame_now"
	SurfOpSetFrameRate   SurfaceOpKind = "set_fps"
	SurfOpSetResidency   SurfaceOpKind = "set_residency"
	SurfOpSetBackground  SurfaceOpKind = "set_bg"
	SurfOpSetOpaque      SurfaceOpKind = "set_opaque"
	SurfOpFirstFrame     SurfaceOpKind = "first_frame"
	SurfOpSetCursor      SurfaceOpKind = "set_cursor"
	SurfOpSetTextInput   SurfaceOpKind = "set_text_input"
	SurfOpSetDropFormats SurfaceOpKind = "set_drop_formats"
	SurfOpStartDataDrag  SurfaceOpKind = "start_data_drag"
	SurfOpCancelDataDrag SurfaceOpKind = "cancel_data_drag"
)

type DragStartWire struct {
	Session    string             `json:"session"`
	Operations transfer.Operation `json:"ops"`
	X          float64            `json:"x"`
	Y          float64            `json:"y"`
	Width      int                `json:"w"`
	Height     int                `json:"h"`
	HotX       int                `json:"hot_x"`
	HotY       int                `json:"hot_y"`
	Preview    []byte             `json:"preview,omitempty"`
	Items      []DragItemWire     `json:"items,omitempty"`
}

type DragItemWire struct {
	Formats map[transfer.Format][]byte `json:"formats"`
}

type TextInputWire struct {
	Active        bool                    `json:"active"`
	Purpose       driver.TextInputPurpose `json:"purpose"`
	Caret         geom.RectF              `json:"caret"`
	Text          string                  `json:"text"`
	Start         int                     `json:"start"`
	End           int                     `json:"end"`
	NoInputMethod bool                    `json:"no_ime"`
}

type SurfaceOp struct {
	WinID       uint32               `json:"win_id"`
	Kind        SurfaceOpKind        `json:"kind"`
	Urgency     driver.FrameUrgency  `json:"urgency,omitzero"`
	FPS         float64              `json:"fps,omitzero"`
	Residency   driver.ResidencyTier `json:"residency,omitzero"`
	Color       driver.Color         `json:"color,omitzero"`
	Bool        bool                 `json:"bool,omitzero"`
	Cursor      driver.Cursor        `json:"cursor,omitzero"`
	TextInput   *TextInputWire       `json:"text_input,omitzero"`
	DropFormats []transfer.Format    `json:"drop_formats,omitempty"`
	Drag        *DragStartWire       `json:"drag,omitzero"`
}

type WindowEventKind string

const (
	WinEvShouldClose WindowEventKind = "should_close"
	WinEvClosed      WindowEventKind = "closed"
	WinEvFocused     WindowEventKind = "focused"
	WinEvBlurred     WindowEventKind = "blurred"
	WinEvResized     WindowEventKind = "resized"
	WinEvMoved       WindowEventKind = "moved"
	WinEvMinimized   WindowEventKind = "minimized"
	WinEvRestored    WindowEventKind = "restored"
	WinEvMaximized   WindowEventKind = "maximized"
	WinEvUnmaximized WindowEventKind = "unmaximized"
	WinEvEnteredFS   WindowEventKind = "entered_fs"
	WinEvLeftFS      WindowEventKind = "left_fs"
	WinEvTitleBar    WindowEventKind = "titlebar"
)

type WindowEvent struct {
	WinID   uint32          `json:"win_id"`
	ReqID   uint64          `json:"req_id,omitzero"`
	Kind    WindowEventKind `json:"kind"`
	Metrics WindowMetrics   `json:"metrics"`
}

type DragDone struct {
	WinID     uint32             `json:"win_id"`
	Operation transfer.Operation `json:"op"`
	Canceled  bool               `json:"canceled"`
	Escaped   bool               `json:"escaped"`
	PointX    int                `json:"px"`
	PointY    int                `json:"py"`
	Err       string             `json:"err,omitempty"`
}

func DecodeJSON[T any](src []byte) (T, error) {
	var v T
	if err := json.Unmarshal(src, &v); err != nil {
		return v, fmt.Errorf("devhost/proto: json decode: %w", err)
	}
	return v, nil
}
