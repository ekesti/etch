//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/wlx"
	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/wlr"
	"ekesti.dev/wlx/proto/wp"
	wlxdg "ekesti.dev/wlx/proto/xdg"
	"ekesti.dev/wlx/proto/zwp"
	"golang.org/x/sys/unix"

	"ekesti.dev/etch/internal/os/driver"
)

var fakeAllIfaces = []*wlx.InterfaceDesc{
	&core.DisplayInterface,
	&core.RegistryInterface,
	&core.CallbackInterface,
	&core.CompositorInterface,
	&core.ShmPoolInterface,
	&core.ShmInterface,
	&core.BufferInterface,
	&core.DataOfferInterface,
	&core.DataSourceInterface,
	&core.DataDeviceInterface,
	&core.DataDeviceManagerInterface,
	&core.SurfaceInterface,
	&core.SeatInterface,
	&core.PointerInterface,
	&core.KeyboardInterface,
	&core.TouchInterface,
	&core.OutputInterface,
	&core.RegionInterface,
	&core.SubcompositorInterface,
	&core.SubsurfaceInterface,
	&wlxdg.WmBaseInterface,
	&wlxdg.PositionerInterface,
	&wlxdg.SurfaceInterface,
	&wlxdg.ToplevelInterface,
	&wlxdg.PopupInterface,
	&wlxdg.ActivationV1Interface,
	&wlxdg.ActivationTokenV1Interface,
	&wlxdg.DecorationManagerV1Interface,
	&wlxdg.ToplevelDecorationV1Interface,
	&wlxdg.ExporterV2Interface,
	&wlxdg.ExportedV2Interface,
	&wlxdg.OutputManagerV1Interface,
	&wlxdg.OutputV1Interface,
	&wp.ViewporterInterface,
	&wp.ViewportInterface,
	&wp.FractionalScaleManagerV1Interface,
	&wp.FractionalScaleV1Interface,
	&wp.CursorShapeManagerV1Interface,
	&wp.CursorShapeDeviceV1Interface,
	&wlr.LayerShellV1Interface,
	&wlr.LayerSurfaceV1Interface,
	&zwp.TextInputManagerV3Interface,
	&zwp.TextInputV3Interface,
}

var fakeIfaceByName = func() map[string]*wlx.InterfaceDesc {
	m := make(map[string]*wlx.InterfaceDesc, len(fakeAllIfaces))
	for _, d := range fakeAllIfaces {
		m[d.Name] = d
	}
	return m
}()

type fakeGlobal struct {
	name    uint32
	iface   string
	version uint32
}

type fakeReq struct {
	ObjID uint32
	Iface string
	Name  string
	Args  []any
}

type fakeXdgState struct {
	xdgSurfID     uint32
	wlSurfID      uint32
	toplevelID    uint32
	popupID       uint32
	parentXdgID   uint32
	acked         bool
	initialSent   bool
	lastAckSerial uint32
	popupW        int32
	popupH        int32
}

type fakeRegionRect struct {
	X, Y, W, H int32
}

type fakeOfferData struct {
	mimes map[string][]byte
}

// fakeCompositor is an in-process Wayland wire server speaking real
// libwayland-client wire format + SCM_RIGHTS FD passing over a temp Unix
// socket. It validates core Wayland protocol invariants (initial configure
// before buffer attach, topmost popup stack order, no requests on destroyed
// objects) and lets tests deterministically drive compositor events.
type fakeCompositor struct {
	t          *testing.T
	listenFD   int
	sendMu     sync.Mutex
	connFD     int
	closed     bool
	doneCh     chan struct{}
	acceptedCh chan struct{}

	mu         sync.Mutex
	serial     atomic.Uint32
	nextSrvID  uint32
	objects    map[uint32]*wlx.InterfaceDesc
	destroyed  map[uint32]bool
	reqs       []fakeReq
	violations []string

	// Tracked client-bound object IDs.
	seatID          uint32
	pointerID       uint32
	keyboardID      uint32
	touchID         uint32
	outputID        uint32
	dataDevID       uint32
	textInputID     uint32
	xdgWmBaseID     uint32
	lastSelectionID uint32
	selectionMIMEs  map[uint32][]string

	// Per-surface / xdg / layer / region / fractional-scale state.
	surfPendingBuf     map[uint32]uint32
	surfCommittedBuf   map[uint32]uint32
	surfPendingScale   map[uint32]int32
	surfCommittedScale map[uint32]int32
	surfHasVP          map[uint32]bool
	vpToSurf           map[uint32]uint32
	bufSizes           map[uint32][2]int32
	surfXdg            map[uint32]*fakeXdgState
	xdgByID          map[uint32]*fakeXdgState
	toplevelToXdg    map[uint32]*fakeXdgState
	popupToXdg       map[uint32]*fakeXdgState
	popupStack       []uint32 // xdg_popup IDs in creation order (topmost is last)
	layerToSurf      map[uint32]uint32
	surfLayer        map[uint32]uint32
	layerInitSent    map[uint32]bool
	fracScaleBySurf  map[uint32]uint32
	regionRects      map[uint32][]fakeRegionRect
	surfInputRegions map[uint32][]fakeRegionRect
	surfInputNull    map[uint32]bool
	pendingFrames    map[uint32][]uint32 // wl_surface ID -> queued wl_callback IDs
	posSizes         map[uint32][2]int32 // xdg_positioner ID -> (w, h)
	serverOffers     map[uint32]*fakeOfferData
	offerAccepted    map[uint32]string
	offerFinished    map[uint32]bool
	offerDestroyed   map[uint32]bool

	// Configurable behavior for specific protocol tests.
	autoConfigure    bool
	xdgWmBaseVersion uint32
	seatCaps         uint32
	outputScale     int32
	outputTransform int32
	advertiseExtras []fakeGlobal
	onReqNotify     chan struct{}
}

func startFakeCompositor(t *testing.T, opts ...func(*fakeCompositor)) *fakeCompositor {
	t.Helper()
	// Use a short /tmp path so sockaddr_un.sun_path stays well under UNIX_PATH_MAX (108).
	dir, err := os.MkdirTemp("/tmp", "ewl-*")
	if err != nil {
		t.Fatalf("fakeCompositor MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockName := "w0"
	sockPath := filepath.Join(dir, sockName)

	lfd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("fakeCompositor socket: %v", err)
	}
	if err := unix.Bind(lfd, &unix.SockaddrUnix{Name: sockPath}); err != nil {
		_ = unix.Close(lfd)
		t.Fatalf("fakeCompositor bind: %v", err)
	}
	if err := unix.Listen(lfd, 4); err != nil {
		_ = unix.Close(lfd)
		t.Fatalf("fakeCompositor listen: %v", err)
	}

	fc := &fakeCompositor{
		t:                t,
		listenFD:         lfd,
		connFD:           -1,
		doneCh:           make(chan struct{}),
		acceptedCh:       make(chan struct{}),
		nextSrvID:        0xff000000,
		objects:          map[uint32]*wlx.InterfaceDesc{1: &core.DisplayInterface},
		destroyed:        map[uint32]bool{},
		selectionMIMEs:   map[uint32][]string{},
		surfPendingBuf:   map[uint32]uint32{},
		surfXdg:          map[uint32]*fakeXdgState{},
		xdgByID:          map[uint32]*fakeXdgState{},
		toplevelToXdg:    map[uint32]*fakeXdgState{},
		popupToXdg:       map[uint32]*fakeXdgState{},
		layerToSurf:      map[uint32]uint32{},
		surfLayer:        map[uint32]uint32{},
		layerInitSent:    map[uint32]bool{},
		fracScaleBySurf:  map[uint32]uint32{},
		regionRects:      map[uint32][]fakeRegionRect{},
		surfInputRegions: map[uint32][]fakeRegionRect{},
		surfInputNull:    map[uint32]bool{},
		pendingFrames:    map[uint32][]uint32{},
		posSizes:         map[uint32][2]int32{},
		serverOffers:     map[uint32]*fakeOfferData{},
		offerAccepted:    map[uint32]string{},
		offerFinished:    map[uint32]bool{},
		offerDestroyed:   map[uint32]bool{},
		autoConfigure:    true,
		seatCaps:         core.SeatCapabilityPointer | core.SeatCapabilityKeyboard | core.SeatCapabilityTouch,
		outputScale:      2,
		outputTransform:  core.OutputTransformNormal,
		onReqNotify:      make(chan struct{}, 1),
	}
	for _, fn := range opts {
		fn(fc)
	}

	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("WAYLAND_DISPLAY", sockName)
	if prev, had := os.LookupEnv("WAYLAND_SOCKET"); had {
		t.Cleanup(func() { _ = os.Setenv("WAYLAND_SOCKET", prev) })
	}
	_ = os.Unsetenv("WAYLAND_SOCKET")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")

	go fc.serve(lfd)
	t.Cleanup(fc.Close)
	return fc
}

func (fc *fakeCompositor) Close() {
	fc.sendMu.Lock()
	if !fc.closed {
		fc.closed = true
		if fc.listenFD >= 0 {
			_ = unix.Shutdown(fc.listenFD, unix.SHUT_RDWR)
			_ = unix.Close(fc.listenFD)
			fc.listenFD = -1
		}
		if fc.connFD >= 0 {
			_ = unix.Shutdown(fc.connFD, unix.SHUT_RDWR)
			_ = unix.Close(fc.connFD)
			fc.connFD = -1
		}
	}
	fc.sendMu.Unlock()
	<-fc.doneCh
}

func (fc *fakeCompositor) disconnectClient() {
	fc.sendMu.Lock()
	if fc.connFD >= 0 {
		_ = unix.Shutdown(fc.connFD, unix.SHUT_RDWR)
		_ = unix.Close(fc.connFD)
		fc.connFD = -1
	}
	fc.sendMu.Unlock()
}

func (fc *fakeCompositor) nextSerial() uint32 {
	return fc.serial.Add(1)
}

func (fc *fakeCompositor) notifyReq() {
	select {
	case fc.onReqNotify <- struct{}{}:
	default:
	}
}

func (fc *fakeCompositor) waitFor(timeout time.Duration, pred func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		fc.mu.Lock()
		ok := pred()
		fc.mu.Unlock()
		if ok {
			return true
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return false
		}
		timer := time.NewTimer(min(rem, 15*time.Millisecond))
		select {
		case <-fc.onReqNotify:
			timer.Stop()
		case <-timer.C:
		case <-fc.doneCh:
			timer.Stop()
			fc.mu.Lock()
			ok = pred()
			fc.mu.Unlock()
			return ok
		}
	}
}

func (fc *fakeCompositor) assertNoViolations(t *testing.T) {
	t.Helper()
	fc.mu.Lock()
	v := append([]string(nil), fc.violations...)
	fc.mu.Unlock()
	if len(v) > 0 {
		t.Fatalf("Wayland protocol violations recorded by fakeCompositor:\n%v", v)
	}
}

func (fc *fakeCompositor) globalsList() []fakeGlobal {
	xdgVer := fc.xdgWmBaseVersion
	if xdgVer == 0 {
		xdgVer = 6
	}
	base := []fakeGlobal{
		{1, core.CompositorInterface.Name, 6},
		{2, core.SubcompositorInterface.Name, 1},
		{3, core.ShmInterface.Name, 1},
		{4, wlxdg.WmBaseInterface.Name, xdgVer},
		{5, core.SeatInterface.Name, 8},
		{6, core.OutputInterface.Name, 4},
		{7, wp.FractionalScaleManagerV1Interface.Name, 1},
		{8, wp.ViewporterInterface.Name, 1},
		{9, core.DataDeviceManagerInterface.Name, 3},
		{10, zwp.TextInputManagerV3Interface.Name, 1},
		{11, wlr.LayerShellV1Interface.Name, 4},
		{12, wlxdg.DecorationManagerV1Interface.Name, 1},
		{13, wlxdg.ActivationV1Interface.Name, 1},
		{14, wlxdg.ExporterV2Interface.Name, 1},
		{15, wp.CursorShapeManagerV1Interface.Name, 1},
	}
	return append(base, fc.advertiseExtras...)
}

func (fc *fakeCompositor) serve(lfd int) {
	defer close(fc.doneCh)
	nfd, _, err := unix.Accept(lfd)
	if err != nil {
		return
	}
	fc.sendMu.Lock()
	if fc.closed {
		fc.sendMu.Unlock()
		_ = unix.Close(nfd)
		return
	}
	fc.connFD = nfd
	fc.sendMu.Unlock()
	close(fc.acceptedCh)

	var buf []byte
	var fds []int
	tmp := make([]byte, 8192)
	oob := make([]byte, unix.CmsgSpace(64*4))

	defer func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}()

	for {
		n, oobn, _, _, err := unix.Recvmsg(nfd, tmp, oob, 0)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return
		}
		if n == 0 && oobn == 0 {
			return
		}
		if oobn > 0 {
			scms, err := unix.ParseSocketControlMessage(oob[:oobn])
			if err == nil {
				for _, scm := range scms {
					gotFDs, err := unix.ParseUnixRights(&scm)
					if err == nil {
						fds = append(fds, gotFDs...)
					}
				}
			}
		}
		buf = append(buf, tmp[:n]...)

		for len(buf) >= 8 {
			objID := binary.LittleEndian.Uint32(buf[0:4])
			sizeOp := binary.LittleEndian.Uint32(buf[4:8])
			msgSize := int(sizeOp >> 16)
			opcode := uint16(sizeOp & 0xffff)
			if msgSize < 8 || msgSize > 65536 {
				return
			}
			if len(buf) < msgSize {
				break
			}
			payload := append([]byte(nil), buf[8:msgSize]...)
			buf = buf[msgSize:]

			fc.handleClientMsg(objID, opcode, payload, &fds)
		}
	}
}

func pad4(n int) int { return (n + 3) &^ 3 }

func decodeWireArgs(sig string, payload []byte, fds *[]int) ([]any, error) {
	s := wlx.SkipSigSince(sig)
	off := 0
	var args []any
	for i := 0; i < len(s); i++ {
		if s[i] == '?' {
			continue
		}
		switch s[i] {
		case 'u', 'o', 'n':
			if off+4 > len(payload) {
				return nil, fmt.Errorf("short u/o/n")
			}
			args = append(args, binary.LittleEndian.Uint32(payload[off:off+4]))
			off += 4
		case 'i', 'f':
			if off+4 > len(payload) {
				return nil, fmt.Errorf("short i/f")
			}
			args = append(args, int32(binary.LittleEndian.Uint32(payload[off:off+4])))
			off += 4
		case 's':
			if off+4 > len(payload) {
				return nil, fmt.Errorf("short s len")
			}
			slen := int(binary.LittleEndian.Uint32(payload[off : off+4]))
			off += 4
			if slen == 0 {
				args = append(args, "")
			} else {
				padded := pad4(slen)
				if off+padded > len(payload) {
					return nil, fmt.Errorf("short s body")
				}
				raw := payload[off : off+slen]
				if len(raw) > 0 && raw[len(raw)-1] == 0 {
					raw = raw[:len(raw)-1]
				}
				args = append(args, string(raw))
				off += padded
			}
		case 'a':
			if off+4 > len(payload) {
				return nil, fmt.Errorf("short a len")
			}
			alen := int(binary.LittleEndian.Uint32(payload[off : off+4]))
			off += 4
			padded := pad4(alen)
			if off+padded > len(payload) {
				return nil, fmt.Errorf("short a body")
			}
			args = append(args, append([]byte(nil), payload[off:off+alen]...))
			off += padded
		case 'h':
			if len(*fds) == 0 {
				return nil, fmt.Errorf("missing fd")
			}
			fd := (*fds)[0]
			*fds = (*fds)[1:]
			args = append(args, fd)
		}
	}
	return args, nil
}

func encodeWireEvent(objID uint32, iface *wlx.InterfaceDesc, evName string, vals ...any) ([]byte, []int, error) {
	op := -1
	var desc *wlx.MsgDesc
	for i := range iface.Events {
		if iface.Events[i].Name == evName {
			op = i
			desc = &iface.Events[i]
			break
		}
	}
	if desc == nil {
		return nil, nil, fmt.Errorf("unknown event %s.%s", iface.Name, evName)
	}
	var payload []byte
	var fds []int
	s := wlx.SkipSigSince(desc.Signature)
	vi := 0
	for i := 0; i < len(s); i++ {
		nullable := false
		if s[i] == '?' {
			nullable = true
			i++
			if i >= len(s) {
				break
			}
		}
		if vi >= len(vals) {
			return nil, nil, fmt.Errorf("%s.%s: not enough args", iface.Name, evName)
		}
		v := vals[vi]
		vi++
		switch s[i] {
		case 'u', 'o', 'n':
			var u uint32
			switch x := v.(type) {
			case uint32:
				u = x
			case int:
				u = uint32(x)
			case int32:
				u = uint32(x)
			}
			payload = binary.LittleEndian.AppendUint32(payload, u)
		case 'i':
			var iv int32
			switch x := v.(type) {
			case int32:
				iv = x
			case int:
				iv = int32(x)
			case uint32:
				iv = int32(x)
			}
			payload = binary.LittleEndian.AppendUint32(payload, uint32(iv))
		case 'f':
			var fv int32
			switch x := v.(type) {
			case float64:
				fv = int32(math.Round(x * 256.0))
			case float32:
				fv = int32(math.Round(float64(x) * 256.0))
			case int32:
				fv = x
			case int:
				fv = int32(x) << 8
			}
			payload = binary.LittleEndian.AppendUint32(payload, uint32(fv))
		case 's':
			if v == nil && nullable {
				payload = binary.LittleEndian.AppendUint32(payload, 0)
			} else {
				str, _ := v.(string)
				raw := append([]byte(str), 0)
				payload = binary.LittleEndian.AppendUint32(payload, uint32(len(raw)))
				payload = append(payload, raw...)
				for len(payload)%4 != 0 {
					payload = append(payload, 0)
				}
			}
		case 'a':
			var arr []byte
			switch x := v.(type) {
			case []byte:
				arr = x
			case []uint32:
				for _, u := range x {
					arr = binary.LittleEndian.AppendUint32(arr, u)
				}
			}
			payload = binary.LittleEndian.AppendUint32(payload, uint32(len(arr)))
			payload = append(payload, arr...)
			for len(payload)%4 != 0 {
				payload = append(payload, 0)
			}
		case 'h':
			fd, _ := v.(int)
			fds = append(fds, fd)
		}
	}
	total := 8 + len(payload)
	msg := make([]byte, 8, total)
	binary.LittleEndian.PutUint32(msg[0:4], objID)
	binary.LittleEndian.PutUint32(msg[4:8], uint32(total)<<16|uint32(op))
	msg = append(msg, payload...)
	return msg, fds, nil
}

func (fc *fakeCompositor) sendRaw(msg []byte, fds ...int) error {
	fc.sendMu.Lock()
	defer fc.sendMu.Unlock()
	if fc.connFD < 0 {
		return unix.EPIPE
	}
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	for len(msg) > 0 {
		n, err := unix.SendmsgN(fc.connFD, msg, oob, nil, unix.MSG_NOSIGNAL)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return err
		}
		oob = nil
		msg = msg[n:]
	}
	return nil
}

func (fc *fakeCompositor) sendEvent(objID uint32, iface *wlx.InterfaceDesc, evName string, vals ...any) error {
	msg, fds, err := encodeWireEvent(objID, iface, evName, vals...)
	if err != nil {
		return err
	}
	return fc.sendRaw(msg, fds...)
}

// minimalFakeXKBKeymap is a self-contained XKB v1 keymap accepted by
// libxkbcommon so fakeCompositor exercises real wl_keyboard.keymap FD transfer,
// mmap parsing, keysym translation, and UTF-8 lookup.
const minimalFakeXKBKeymap = `xkb_keymap {
	xkb_keycodes "evdev" {
		minimum = 8;
		maximum = 255;
		<ESC>  = 9;
		<AE01> = 10;
		<BKSP> = 22;
		<TAB>  = 23;
		<RTRN> = 36;
		<LCTL> = 37;
		<AC01> = 38;
		<LFSH> = 50;
		<RTSH> = 62;
		<LALT> = 64;
		<SPCE> = 65;
		<UP>   = 111;
		<LEFT> = 113;
		<RGHT> = 114;
		<DOWN> = 116;
		<RCTL> = 105;
		<RALT> = 108;
		<LWIN> = 133;
		<RWIN> = 134;
	};
	xkb_types "minimal" {
		virtual_modifiers NumLock;
		type "ONE_LEVEL" {
			modifiers = none;
			level_name[Level1] = "Any";
		};
		type "TWO_LEVEL" {
			modifiers = Shift;
			map[Shift] = Level2;
			level_name[Level1] = "Base";
			level_name[Level2] = "Shift";
		};
	};
	xkb_compatibility "minimal" {
		interpret Any+AnyOf(all) { action = SetMods(modifiers=modMapMods); };
	};
	xkb_symbols "minimal" {
		key <ESC>  { [ Escape ] };
		key <AE01> { [ 1, exclam ] };
		key <BKSP> { [ BackSpace ] };
		key <TAB>  { [ Tab, ISO_Left_Tab ] };
		key <RTRN> { [ Return ] };
		key <LCTL> { [ Control_L ] };
		key <AC01> { [ a, A ] };
		key <LFSH> { [ Shift_L ] };
		key <RTSH> { [ Shift_R ] };
		key <LALT> { [ Alt_L ] };
		key <SPCE> { [ space ] };
		key <UP>   { [ Up ] };
		key <LEFT> { [ Left ] };
		key <RGHT> { [ Right ] };
		key <DOWN> { [ Down ] };
		key <RCTL> { [ Control_R ] };
		key <RALT> { [ Alt_R ] };
		key <LWIN> { [ Super_L ] };
		key <RWIN> { [ Super_R ] };
		modifier_map Shift   { <LFSH>, <RTSH> };
		modifier_map Control { <LCTL>, <RCTL> };
		modifier_map Mod1    { <LALT>, <RALT> };
		modifier_map Mod4    { <LWIN>, <RWIN> };
	};
};
` + "\x00"

func (fc *fakeCompositor) sendKeymap(kbdID uint32) {
	fd, err := unix.MemfdCreate("fake-xkb", unix.MFD_CLOEXEC)
	if err != nil {
		return
	}
	defer func() { _ = unix.Close(fd) }()
	data := []byte(minimalFakeXKBKeymap)
	if _, err := unix.Write(fd, data); err != nil {
		return
	}
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "keymap", uint32(core.KeyboardKeymapFormatXkbV1), fd, uint32(len(data)))
}

func (fc *fakeCompositor) sendDisplayError(targetID, code uint32, message string) {
	_ = fc.sendEvent(1, &core.DisplayInterface, "error", targetID, code, message)
}

func (fc *fakeCompositor) recordViolationLocked(targetID, code uint32, msg string) {
	fc.violations = append(fc.violations, msg)
	fc.sendDisplayError(targetID, code, msg)
}

func (fc *fakeCompositor) handleClientMsg(objID uint32, opcode uint16, payload []byte, fds *[]int) {
	fc.mu.Lock()
	defer func() {
		fc.mu.Unlock()
		fc.notifyReq()
	}()

	if fc.destroyed[objID] {
		fc.recordViolationLocked(objID, 0, fmt.Sprintf("request op=%d on destroyed object %d", opcode, objID))
		return
	}
	iface := fc.objects[objID]
	if iface == nil {
		fc.recordViolationLocked(objID, 0, fmt.Sprintf("request op=%d on unknown object %d", opcode, objID))
		return
	}
	if int(opcode) >= len(iface.Requests) {
		fc.recordViolationLocked(objID, 1, fmt.Sprintf("invalid opcode %d on %s#%d", opcode, iface.Name, objID))
		return
	}
	req := &iface.Requests[opcode]
	args, err := decodeWireArgs(req.Signature, payload, fds)
	if err != nil {
		fc.recordViolationLocked(objID, 1, fmt.Sprintf("decode %s.%s: %v", iface.Name, req.Name, err))
		return
	}
	// Close any received FDs by default after handling (unless owned below).
	var closeFDs []int
	sigClean := wlx.SkipSigSince(req.Signature)
	argIdx := 0
	for i := 0; i < len(sigClean); i++ {
		if sigClean[i] == '?' {
			continue
		}
		if sigClean[i] == 'h' && argIdx < len(args) {
			if fd, ok := args[argIdx].(int); ok {
				closeFDs = append(closeFDs, fd)
			}
		}
		if sigClean[i] == 'n' && argIdx < len(args) {
			if newID, ok := args[argIdx].(uint32); ok && newID != 0 {
				var childDesc *wlx.InterfaceDesc
				if argIdx < len(req.Types) && req.Types[argIdx] != nil {
					childDesc = req.Types[argIdx]
				}
				if childDesc != nil {
					fc.objects[newID] = childDesc
					delete(fc.destroyed, newID)
				}
			}
		}
		argIdx++
	}
	defer func() {
		for _, fd := range closeFDs {
			_ = unix.Close(fd)
		}
	}()

	fc.reqs = append(fc.reqs, fakeReq{ObjID: objID, Iface: iface.Name, Name: req.Name, Args: args})

	switch iface.Name {
	case core.DisplayInterface.Name:
		switch req.Name {
		case "sync":
			cbID := args[0].(uint32)
			_ = fc.sendEvent(cbID, &core.CallbackInterface, "done", fc.nextSerial())
			delete(fc.objects, cbID)
			_ = fc.sendEvent(1, &core.DisplayInterface, "delete_id", cbID)
		case "get_registry":
			regID := args[0].(uint32)
			fc.objects[regID] = &core.RegistryInterface
			for _, g := range fc.globalsList() {
				_ = fc.sendEvent(regID, &core.RegistryInterface, "global", g.name, g.iface, g.version)
			}
		}

	case core.RegistryInterface.Name:
		if req.Name == "bind" {
			ifaceName := args[1].(string)
			newID := args[3].(uint32)
			if desc := fakeIfaceByName[ifaceName]; desc != nil {
				fc.objects[newID] = desc
				delete(fc.destroyed, newID)
			}
			switch ifaceName {
			case core.ShmInterface.Name:
				_ = fc.sendEvent(newID, &core.ShmInterface, "format", uint32(core.ShmFormatArgb8888))
				_ = fc.sendEvent(newID, &core.ShmInterface, "format", uint32(core.ShmFormatXrgb8888))
			case core.SeatInterface.Name:
				fc.seatID = newID
				_ = fc.sendEvent(newID, &core.SeatInterface, "capabilities", fc.seatCaps)
				_ = fc.sendEvent(newID, &core.SeatInterface, "name", "seat0")
			case core.OutputInterface.Name:
				fc.outputID = newID
				_ = fc.sendEvent(newID, &core.OutputInterface, "geometry",
					int32(0), int32(0), int32(600), int32(340),
					int32(core.OutputSubpixelUnknown), "Fake", "Display", fc.outputTransform)
				_ = fc.sendEvent(newID, &core.OutputInterface, "mode",
					uint32(core.OutputModeCurrent|core.OutputModePreferred), int32(2560), int32(1440), int32(60000))
				_ = fc.sendEvent(newID, &core.OutputInterface, "scale", fc.outputScale)
				_ = fc.sendEvent(newID, &core.OutputInterface, "name", "DP-1")
				_ = fc.sendEvent(newID, &core.OutputInterface, "done")
			case wlxdg.WmBaseInterface.Name:
				fc.xdgWmBaseID = newID
			}
		}

	case core.SeatInterface.Name:
		switch req.Name {
		case "get_pointer":
			fc.pointerID = args[0].(uint32)
		case "get_keyboard":
			fc.keyboardID = args[0].(uint32)
			fc.sendKeymap(fc.keyboardID)
			_ = fc.sendEvent(fc.keyboardID, &core.KeyboardInterface, "repeat_info", int32(25), int32(400))
		case "get_touch":
			fc.touchID = args[0].(uint32)
		}

	case core.DataDeviceManagerInterface.Name:
		if req.Name == "get_data_device" {
			fc.dataDevID = args[0].(uint32)
		}

	case core.DataSourceInterface.Name:
		if req.Name == "offer" {
			fc.selectionMIMEs[objID] = append(fc.selectionMIMEs[objID], args[0].(string))
		}

	case core.DataDeviceInterface.Name:
		if req.Name == "set_selection" {
			fc.lastSelectionID = args[0].(uint32)
		}

	case core.DataOfferInterface.Name:
		switch req.Name {
		case "accept":
			fc.offerAccepted[objID] = args[1].(string)
		case "receive":
			mime := args[0].(string)
			writeFD := args[1].(int)
			// Remove writeFD from auto-close; goroutine owns and closes it.
			for i, fd := range closeFDs {
				if fd == writeFD {
					closeFDs = append(closeFDs[:i], closeFDs[i+1:]...)
					break
				}
			}
			var data []byte
			if off := fc.serverOffers[objID]; off != nil {
				data = append([]byte(nil), off.mimes[mime]...)
			}
			go func(fd int, payload []byte) {
				defer func() { _ = unix.Close(fd) }()
				for len(payload) > 0 {
					n, err := unix.Write(fd, payload)
					if err != nil {
						return
					}
					payload = payload[n:]
				}
			}(writeFD, data)
		case "finish":
			fc.offerFinished[objID] = true
		case "destroy":
			fc.offerDestroyed[objID] = true
		}

	case zwp.TextInputManagerV3Interface.Name:
		if req.Name == "get_text_input" {
			fc.textInputID = args[0].(uint32)
		}

	case wp.FractionalScaleManagerV1Interface.Name:
		if req.Name == "get_fractional_scale" {
			fsID := args[0].(uint32)
			surfID := args[1].(uint32)
			fc.fracScaleBySurf[surfID] = fsID
		}

	case core.CompositorInterface.Name:
		if req.Name == "create_region" {
			delete(fc.regionRects, args[0].(uint32))
		}

	case core.RegionInterface.Name:
		switch req.Name {
		case "add":
			fc.regionRects[objID] = append(fc.regionRects[objID], fakeRegionRect{
				X: args[0].(int32), Y: args[1].(int32), W: args[2].(int32), H: args[3].(int32),
			})
		case "destroy":
			delete(fc.regionRects, objID)
		}

	case core.ShmPoolInterface.Name:
		if req.Name == "create_buffer" {
			if fc.bufSizes == nil {
				fc.bufSizes = map[uint32][2]int32{}
			}
			fc.bufSizes[args[0].(uint32)] = [2]int32{args[2].(int32), args[3].(int32)}
		}

	case core.BufferInterface.Name:
		if req.Name == "destroy" {
			delete(fc.bufSizes, objID)
		}

	case wp.ViewporterInterface.Name:
		if req.Name == "get_viewport" {
			if fc.vpToSurf == nil {
				fc.vpToSurf = map[uint32]uint32{}
			}
			if fc.surfHasVP == nil {
				fc.surfHasVP = map[uint32]bool{}
			}
			vpID := args[0].(uint32)
			surfID := args[1].(uint32)
			fc.vpToSurf[vpID] = surfID
			fc.surfHasVP[surfID] = true
		}

	case wp.ViewportInterface.Name:
		if req.Name == "destroy" {
			if surfID := fc.vpToSurf[objID]; surfID != 0 {
				delete(fc.surfHasVP, surfID)
				delete(fc.vpToSurf, objID)
			}
		}

	case core.SurfaceInterface.Name:
		switch req.Name {
		case "attach":
			fc.surfPendingBuf[objID] = args[0].(uint32)
		case "set_buffer_scale":
			if fc.surfPendingScale == nil {
				fc.surfPendingScale = map[uint32]int32{}
			}
			fc.surfPendingScale[objID] = args[0].(int32)
		case "frame":
			cbID := args[0].(uint32)
			fc.pendingFrames[objID] = append(fc.pendingFrames[objID], cbID)
		case "set_input_region":
			regID := args[0].(uint32)
			if regID == 0 {
				fc.surfInputNull[objID] = true
				delete(fc.surfInputRegions, objID)
			} else {
				fc.surfInputNull[objID] = false
				fc.surfInputRegions[objID] = append([]fakeRegionRect(nil), fc.regionRects[regID]...)
			}
		case "destroy":
			delete(fc.surfPendingBuf, objID)
			delete(fc.surfCommittedBuf, objID)
			delete(fc.surfPendingScale, objID)
			delete(fc.surfCommittedScale, objID)
			delete(fc.surfHasVP, objID)
		case "commit":
			bufID, hasAttach := fc.surfPendingBuf[objID]
			if hasAttach {
				delete(fc.surfPendingBuf, objID)
				if fc.surfCommittedBuf == nil {
					fc.surfCommittedBuf = map[uint32]uint32{}
				}
				if bufID == 0 {
					delete(fc.surfCommittedBuf, objID)
				} else {
					fc.surfCommittedBuf[objID] = bufID
				}
			}
			if sc, hasScale := fc.surfPendingScale[objID]; hasScale {
				delete(fc.surfPendingScale, objID)
				if fc.surfCommittedScale == nil {
					fc.surfCommittedScale = map[uint32]int32{}
				}
				fc.surfCommittedScale[objID] = sc
			}
			if !fc.surfHasVP[objID] {
				if sc := fc.surfCommittedScale[objID]; sc > 1 {
					if curBuf := fc.surfCommittedBuf[objID]; curBuf != 0 {
						if sz, ok := fc.bufSizes[curBuf]; ok && (sz[0]%sc != 0 || sz[1]%sc != 0) {
							fc.recordViolationLocked(objID, 2,
								fmt.Sprintf("wl_surface#%d: buffer %d (%dx%d) not divisible by buffer_scale %d (invalid_size)", objID, curBuf, sz[0], sz[1], sc))
						}
					}
				}
			}
			if xs := fc.surfXdg[objID]; xs != nil {
				unmappedNow := false
				if hasAttach {
					if bufID != 0 && !xs.acked {
						fc.recordViolationLocked(xs.xdgSurfID, 3,
							fmt.Sprintf("xdg_surface#%d: must ack the initial configure before attaching buffer %d", xs.xdgSurfID, bufID))
					} else if bufID == 0 && xs.acked {
						// Wayland xdg-shell: committing a null buffer unmaps the surface and resets configure state.
						xs.acked = false
						xs.initialSent = false
						unmappedNow = true
					}
				}
				if fc.autoConfigure && !xs.initialSent && !unmappedNow {
					if xs.toplevelID != 0 {
						xs.initialSent = true
						_ = fc.sendEvent(xs.toplevelID, &wlxdg.ToplevelInterface, "configure", int32(0), int32(0), []uint32{wlxdg.ToplevelStateActivated})
						_ = fc.sendEvent(xs.xdgSurfID, &wlxdg.SurfaceInterface, "configure", fc.nextSerial())
					} else if xs.popupID != 0 {
						xs.initialSent = true
						_ = fc.sendEvent(xs.popupID, &wlxdg.PopupInterface, "configure", int32(0), int32(0), xs.popupW, xs.popupH)
						_ = fc.sendEvent(xs.xdgSurfID, &wlxdg.SurfaceInterface, "configure", fc.nextSerial())
					}
				}
			}
			if lsID := fc.surfLayer[objID]; lsID != 0 && fc.autoConfigure && !fc.layerInitSent[lsID] {
				fc.layerInitSent[lsID] = true
				_ = fc.sendEvent(lsID, &wlr.LayerSurfaceV1Interface, "configure", fc.nextSerial(), uint32(320), uint32(200))
			}
		}

	case wlxdg.WmBaseInterface.Name:
		if req.Name == "get_xdg_surface" {
			xdgID := args[0].(uint32)
			surfID := args[1].(uint32)
			xs := &fakeXdgState{xdgSurfID: xdgID, wlSurfID: surfID}
			fc.surfXdg[surfID] = xs
			fc.xdgByID[xdgID] = xs
		}

	case wlxdg.PositionerInterface.Name:
		if req.Name == "set_size" {
			fc.posSizes[objID] = [2]int32{args[0].(int32), args[1].(int32)}
		}

	case wlxdg.SurfaceInterface.Name:
		switch req.Name {
		case "get_toplevel":
			topID := args[0].(uint32)
			if xs := fc.xdgByID[objID]; xs != nil {
				xs.toplevelID = topID
				fc.toplevelToXdg[topID] = xs
			}
		case "get_popup":
			popID := args[0].(uint32)
			parentXdg := args[1].(uint32)
			posID := args[2].(uint32)
			if len(fc.popupStack) > 0 {
				topPopupID := fc.popupStack[len(fc.popupStack)-1]
				topXdg := fc.popupToXdg[topPopupID]
				if topXdg != nil && parentXdg != 0 && parentXdg != topXdg.xdgSurfID {
					fc.recordViolationLocked(popID, 2,
						fmt.Sprintf("xdg_popup#%d was not created on the topmost popup (parent xdg=%d, topmost xdg=%d)", popID, parentXdg, topXdg.xdgSurfID))
				}
			}
			if xs := fc.xdgByID[objID]; xs != nil {
				xs.popupID = popID
				xs.parentXdgID = parentXdg
				if sz, ok := fc.posSizes[posID]; ok {
					xs.popupW, xs.popupH = sz[0], sz[1]
				}
				fc.popupToXdg[popID] = xs
			}
			fc.popupStack = append(fc.popupStack, popID)
		case "ack_configure":
			if xs := fc.xdgByID[objID]; xs != nil {
				xs.acked = true
				xs.lastAckSerial = args[0].(uint32)
			}
		case "destroy":
			if xs := fc.xdgByID[objID]; xs != nil {
				if fc.surfXdg[xs.wlSurfID] == xs {
					delete(fc.surfXdg, xs.wlSurfID)
				}
				delete(fc.xdgByID, objID)
			}
		}

	case wlxdg.PopupInterface.Name:
		if req.Name == "destroy" {
			if len(fc.popupStack) == 0 || fc.popupStack[len(fc.popupStack)-1] != objID {
				fc.recordViolationLocked(objID, 2,
					fmt.Sprintf("xdg_popup#%d destroyed out of order (stack=%v)", objID, fc.popupStack))
			} else {
				fc.popupStack = fc.popupStack[:len(fc.popupStack)-1]
			}
			delete(fc.popupToXdg, objID)
		}

	case wlxdg.ToplevelInterface.Name:
		if req.Name == "destroy" {
			delete(fc.toplevelToXdg, objID)
		}

	case wlr.LayerShellV1Interface.Name:
		if req.Name == "get_layer_surface" {
			lsID := args[0].(uint32)
			surfID := args[1].(uint32)
			fc.layerToSurf[lsID] = surfID
			fc.surfLayer[surfID] = lsID
		}

	case wlr.LayerSurfaceV1Interface.Name:
		if req.Name == "destroy" {
			if surfID := fc.layerToSurf[objID]; surfID != 0 {
				delete(fc.surfLayer, surfID)
				delete(fc.layerToSurf, objID)
			}
		}

	case wlxdg.ExporterV2Interface.Name:
		if req.Name == "export_toplevel" {
			expID := args[0].(uint32)
			_ = fc.sendEvent(expID, &wlxdg.ExportedV2Interface, "handle", fmt.Sprintf("fake-export-%d", expID))
		}

	case wlxdg.ActivationTokenV1Interface.Name:
		if req.Name == "commit" {
			_ = fc.sendEvent(objID, &wlxdg.ActivationTokenV1Interface, "done", fmt.Sprintf("fake-token-%d", objID))
		}
	}

	if req.IsDestructor {
		delete(fc.objects, objID)
		fc.destroyed[objID] = true
		if objID < 0xff000000 {
			_ = fc.sendEvent(1, &core.DisplayInterface, "delete_id", objID)
		}
	}
}

func (fc *fakeCompositor) fireFramesFor(surfID uint32, ts uint32) int {
	fc.mu.Lock()
	cbs := append([]uint32(nil), fc.pendingFrames[surfID]...)
	delete(fc.pendingFrames, surfID)
	fc.mu.Unlock()
	for _, cbID := range cbs {
		_ = fc.sendEvent(cbID, &core.CallbackInterface, "done", ts)
		_ = fc.sendEvent(1, &core.DisplayInterface, "delete_id", cbID)
	}
	return len(cbs)
}

func (fc *fakeCompositor) sendSelectionOffer(mimes map[string][]byte) uint32 {
	fc.mu.Lock()
	ddID := fc.dataDevID
	offerID := fc.nextSrvID
	fc.nextSrvID++
	fc.objects[offerID] = &core.DataOfferInterface
	fc.serverOffers[offerID] = &fakeOfferData{mimes: mimes}
	fc.mu.Unlock()

	_ = fc.sendEvent(ddID, &core.DataDeviceInterface, "data_offer", offerID)
	for mime := range mimes {
		_ = fc.sendEvent(offerID, &core.DataOfferInterface, "offer", mime)
	}
	_ = fc.sendEvent(ddID, &core.DataDeviceInterface, "selection", offerID)
	return offerID
}

func (fc *fakeCompositor) startServerDnDOffer(mimes map[string][]byte, surfID uint32, x, y float64, actions uint32) (uint32, uint32) {
	fc.mu.Lock()
	ddID := fc.dataDevID
	offerID := fc.nextSrvID
	fc.nextSrvID++
	serial := fc.nextSerial()
	fc.objects[offerID] = &core.DataOfferInterface
	fc.serverOffers[offerID] = &fakeOfferData{mimes: mimes}
	fc.mu.Unlock()

	_ = fc.sendEvent(ddID, &core.DataDeviceInterface, "data_offer", offerID)
	for mime := range mimes {
		_ = fc.sendEvent(offerID, &core.DataOfferInterface, "offer", mime)
	}
	_ = fc.sendEvent(offerID, &core.DataOfferInterface, "source_actions", actions)
	_ = fc.sendEvent(offerID, &core.DataOfferInterface, "action", uint32(core.DataDeviceManagerDndActionCopy))
	_ = fc.sendEvent(ddID, &core.DataDeviceInterface, "enter", serial, surfID, x, y, offerID)
	return offerID, serial
}

// withFakeBackend initializes a real Backend connected to fc and cleans it up.
func withFakeBackend(t *testing.T, fc *fakeCompositor, ah driver.AppHandler) *Backend {
	t.Helper()
	b := New().(*Backend)
	if ah == nil {
		ah = noopAppHandler{}
	}
	if err := b.Init(ah, driver.AppOptions{Name: "FakeWLTest"}); err != nil {
		t.Fatalf("Backend.Init against fakeCompositor failed: %v", err)
	}
	t.Cleanup(func() {
		b.cleanup()
		fc.assertNoViolations(t)
	})
	return b
}
