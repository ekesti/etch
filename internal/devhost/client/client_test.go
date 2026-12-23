package client

import (
	"encoding/json/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

type testAppHandler struct {
	readyCh chan struct{}
}

func (a *testAppHandler) Ready() {
	if a.readyCh != nil {
		select {
		case a.readyCh <- struct{}{}:
		default:
		}
	}
}
func (*testAppHandler) Dispatch()                           {}
func (*testAppHandler) Post(func()) bool                    { return true }
func (*testAppHandler) QuitRequested() bool                 { return true }
func (*testAppHandler) Terminating()                        {}
func (*testAppHandler) Activated(bool)                      {}
func (*testAppHandler) DidBecomeActive()                    {}
func (*testAppHandler) DidResignActive()                    {}
func (*testAppHandler) OpenURLs([]string)                   {}
func (*testAppHandler) OpenFiles([]string)                  {}
func (*testAppHandler) MenuItemClicked(int)                 {}
func (*testAppHandler) ThemeChanged()                       {}
func (*testAppHandler) DisplaysChanged()                    {}
func (*testAppHandler) LocaleChanged()                      {}
func (*testAppHandler) PowerEvent(string)                   {}
func (*testAppHandler) NetworkChanged(driver.NetworkStatus) {}
func (*testAppHandler) HotkeyPressed(int)                   {}
func (*testAppHandler) HotkeyBound(int, string)             {}
func (*testAppHandler) NotificationClicked(string)          {}
func (*testAppHandler) MemoryWarning()                      {}

type testWinHandler struct {
	onEvent func(driver.SurfaceEvent) driver.EventOutcome
}

func (*testWinHandler) ShouldClose() bool   { return true }
func (*testWinHandler) Closed()             {}
func (*testWinHandler) Focused()            {}
func (*testWinHandler) Blurred()            {}
func (*testWinHandler) MenuItemClicked(int) {}
func (*testWinHandler) Resized()            {}
func (*testWinHandler) Moved()              {}
func (*testWinHandler) Minimized()          {}
func (*testWinHandler) Restored()           {}
func (*testWinHandler) Maximized()          {}
func (*testWinHandler) Unmaximized()        {}
func (*testWinHandler) EnteredFullScreen()  {}
func (*testWinHandler) LeftFullScreen()     {}
func (*testWinHandler) TitleBarChanged()    {}
func (w *testWinHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if w.onEvent != nil {
		return w.onEvent(ev)
	}
	return driver.OutcomeHandled
}

type mockHost struct {
	ln       net.Listener
	addr     string
	shm      *proto.SHMRing
	conn     net.Conn
	connMu   sync.Mutex
	fw       *proto.FrameWriter
	fwMu     sync.Mutex
	lastSlot int32
	lastFull bool
	ackDelay atomic.Int64
	vaultMu  sync.Mutex
	vault    map[string][]byte
	errCh    chan error
}

func testListenIPC(tb testing.TB) (net.Listener, string, string) {
	tb.Helper()
	if runtime.GOOS == "windows" {
		dir := tb.TempDir()
		ln, addr, err := proto.Listen("127.0.0.1:0")
		if err != nil {
			tb.Fatal(err)
		}
		return ln, addr, dir
	}
	dir, err := os.MkdirTemp("/tmp", "edc-")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, addr, err := proto.Listen(filepath.Join(dir, "s.sock"))
	if err != nil {
		tb.Fatal(err)
	}
	return ln, addr, dir
}

func startMockHost(tb testing.TB, shmSlotSize int) *mockHost {
	tb.Helper()
	ln, addr, dir := testListenIPC(tb)
	var shm *proto.SHMRing
	if shmSlotSize > 0 {
		var err error
		shm, err = proto.CreateSHM(filepath.Join(dir, "ring.shm"), shmSlotSize)
		if err != nil {
			_ = ln.Close()
			tb.Skipf("SHM unavailable: %v", err)
		}
	}

	h := &mockHost{
		ln:    ln,
		addr:  addr,
		shm:   shm,
		vault: make(map[string][]byte),
		errCh: make(chan error, 1),
	}

	go h.serve()
	tb.Cleanup(func() {
		h.close()
	})
	return h
}

func (h *mockHost) serve() {
	conn, err := h.ln.Accept()
	if err != nil {
		h.errCh <- nil
		return
	}
	h.connMu.Lock()
	h.conn = conn
	h.fw = proto.NewFrameWriter(conn)
	h.connMu.Unlock()

	fr := proto.NewFrameReader(conn)
	for {
		kind, payload, err := fr.ReadFrame()
		if err != nil {
			h.errCh <- nil
			return
		}
		switch kind {
		case proto.MsgHello:
			ack := proto.HelloAck{
				Dark:        true,
				RefreshRate: 120,
				Scale:       2,
			}
			if h.shm != nil {
				ack.SHMPath = h.shm.Path()
				ack.SHMSlotSize = h.shm.SlotSize()
			}
			raw, _ := json.Marshal(ack)
			h.fwMu.Lock()
			werr := h.fw.WriteFrame(proto.MsgHelloAck, raw)
			h.fwMu.Unlock()
			if werr != nil {
				h.errCh <- werr
				return
			}
		case proto.MsgCreateWindow:
			cw, err := proto.DecodeJSON[proto.CreateWindow](payload)
			if err != nil {
				h.errCh <- err
				return
			}
			reply := proto.WindowCreated{
				WinID: 1,
				Metrics: proto.WindowMetrics{
					SurfWidth:  float64(max(cw.Width, 1)),
					SurfHeight: float64(max(cw.Height, 1)),
					Scale:      2,
					Visible:    true,
					Caps:       driver.CapMetalLayer | driver.CapEmbeddedViews | driver.CapDirectComposition,
				},
			}
			raw, _ := json.Marshal(reply)
			h.fwMu.Lock()
			werr := h.fw.WriteFrame(proto.MsgWindowCreated, raw)
			h.fwMu.Unlock()
			if werr != nil {
				h.errCh <- werr
				return
			}
		case proto.MsgStatePut:
			sp, err := proto.DecodeStatePut(payload)
			if err == nil {
				h.vaultMu.Lock()
				if sp.Delete {
					delete(h.vault, sp.Key)
				} else {
					h.vault[sp.Key] = append([]byte(nil), sp.Value...)
				}
				h.vaultMu.Unlock()
			}
		case proto.MsgStateGet:
			sg, err := proto.DecodeStateGet(payload)
			if err == nil {
				rep := proto.StateReply{ReqID: sg.ReqID}
				h.vaultMu.Lock()
				if sg.All {
					rep.Found = len(h.vault) > 0
					for k, v := range h.vault {
						rep.Entries = append(rep.Entries, proto.StateEntry{Key: k, Value: append([]byte(nil), v...)})
					}
				} else if v, ok := h.vault[sg.Key]; ok {
					rep.Found = true
					rep.Entries = []proto.StateEntry{{Key: sg.Key, Value: append([]byte(nil), v...)}}
				}
				h.vaultMu.Unlock()
				h.fwMu.Lock()
				werr := h.fw.WriteFrame(proto.MsgStateReply, proto.EncodeStateReply(rep))
				h.fwMu.Unlock()
				if werr != nil {
					h.errCh <- werr
					return
				}
			}
		case proto.MsgStateClear:
			h.vaultMu.Lock()
			clear(h.vault)
			h.vaultMu.Unlock()
		case proto.MsgQuit:
			h.errCh <- nil
			return
		}
	}
}

func (h *mockHost) close() {
	_ = h.ln.Close()
	h.connMu.Lock()
	c := h.conn
	h.conn = nil
	h.connMu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	if h.shm != nil {
		h.shm.Close()
		h.shm = nil
	}
}

func TestClientSurfaceEventSyncReplyAndConcurrentQuit(t *testing.T) {
	t.Parallel()
	ln, addr, _ := testListenIPC(t)
	defer ln.Close()

	srvDone := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvDone <- err
			return
		}
		defer conn.Close()

		fr := proto.NewFrameReader(conn)
		fw := proto.NewFrameWriter(conn)

		// Hello
		if k, _, err := fr.ReadFrame(); err != nil || k != proto.MsgHello {
			srvDone <- err
			return
		}
		rawAck, _ := json.Marshal(proto.HelloAck{Version: 2, Scale: 2})
		_ = fw.WriteFrame(proto.MsgHelloAck, rawAck)

		// CreateWindow
		if k, _, err := fr.ReadFrame(); err != nil || k != proto.MsgCreateWindow {
			srvDone <- err
			return
		}
		rawWC, _ := json.Marshal(proto.WindowCreated{WinID: 1, Metrics: proto.WindowMetrics{SurfWidth: 400, SurfHeight: 300, Scale: 2, Visible: true}})
		_ = fw.WriteFrame(proto.MsgWindowCreated, rawWC)

		// Send synchronous SurfaceEvent requiring SyncReply
		evPkt := proto.EncodeSurfaceEvent(proto.SurfaceEventMsg{
			WinID: 1,
			ReqID: 77,
			Event: driver.SurfaceEvent{Kind: driver.PointerMove, X: 15, Y: 25},
		})
		_ = fw.WriteFrame(proto.MsgSurfaceEvent, evPkt)

		k, p, err := fr.ReadFrame()
		if err != nil || k != proto.MsgSyncReply {
			srvDone <- err
			return
		}
		sr, err := proto.DecodeSyncReply(p)
		if err != nil || sr.ReqID != 77 || sr.Outcome != driver.OutcomeHandled {
			srvDone <- proto.ErrBadPayload
			return
		}
		srvDone <- nil
	}()

	b := NewBackend(addr)
	if err := b.Init(&testAppHandler{}, driver.AppOptions{Name: "evtest"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	gotEv := make(chan driver.SurfaceEvent, 1)
	win, err := b.NewWindow(&driver.WindowOptions{Width: 400, Height: 300, Surface: true}, &testWinHandler{
		onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
			gotEv <- ev
			return driver.OutcomeHandled
		},
	})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b.Step()
		select {
		case err := <-srvDone:
			if err != nil {
				t.Fatalf("server error: %v", err)
			}
			select {
			case ev := <-gotEv:
				if ev.Kind != driver.PointerMove || ev.X != 15 || ev.Y != 25 {
					t.Fatalf("unexpected event: %+v", ev)
				}
			default:
				t.Fatal("missing SurfaceEvent delivery")
			}
			// Concurrent Quit while RequestFrame/Render is exercised.
			win.Surface().RequestFrame(driver.FramePaced)
			b.Quit()
			return
		default:
		}
	}
	t.Fatal("timed out waiting for SurfaceEvent -> SyncReply round-trip")
}

func TestClientStateVaultRoundTrip(t *testing.T) {
	h := startMockHost(t, 4096)
	b := NewBackend(h.addr)
	if err := b.Init(&testAppHandler{}, driver.AppOptions{Name: "vault-client"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if ActiveBackend() != b {
		t.Fatalf("expected ActiveBackend() == b, got %v", ActiveBackend())
	}
	defer func() {
		b.Quit()
		if ActiveBackend() != nil {
			t.Fatalf("expected ActiveBackend() == nil after Quit")
		}
	}()

	if err := b.StatePut("tab", []byte(`"billing"`)); err != nil {
		t.Fatalf("StatePut tab: %v", err)
	}
	if err := b.StatePut("scroll", []byte{1, 2, 3, 4}); err != nil {
		t.Fatalf("StatePut scroll: %v", err)
	}

	got, found, err := b.StateGet("tab")
	if err != nil || !found || string(got) != `"billing"` {
		t.Fatalf("StateGet tab: got=%q found=%v err=%v", got, found, err)
	}
	if _, found, err := b.StateGet("missing"); err != nil || found {
		t.Fatalf("StateGet missing: found=%v err=%v", found, err)
	}

	if err := b.StatePut("tab", []byte(`"security"`)); err != nil {
		t.Fatalf("StatePut overwrite: %v", err)
	}
	if err := b.StateDelete("scroll"); err != nil {
		t.Fatalf("StateDelete scroll: %v", err)
	}

	all, err := b.StateGetAll()
	if err != nil || len(all) != 1 || string(all["tab"]) != `"security"` {
		t.Fatalf("StateGetAll: got=%v err=%v", all, err)
	}

	if err := b.StateClear(); err != nil {
		t.Fatalf("StateClear: %v", err)
	}
	allAfter, err := b.StateGetAll()
	if err != nil || len(allAfter) != 0 {
		t.Fatalf("expected empty vault after clear, got=%v err=%v", allAfter, err)
	}
}

func TestClientClockRebaseAndRefreshPeriod(t *testing.T) {
	t.Parallel()
	runCase := func(t *testing.T, name string, makeHelloAck func(localNow time.Duration) proto.HelloAck, makeEvents func(hostMonoNS int64) []driver.SurfaceEvent, check func(t *testing.T, before, after time.Duration, got []driver.SurfaceEvent)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ln, addr, _ := testListenIPC(t)
			defer ln.Close()

			srvErr := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					srvErr <- err
					return
				}
				defer conn.Close()
				fr := proto.NewFrameReader(conn)
				fw := proto.NewFrameWriter(conn)

				if k, _, err := fr.ReadFrame(); err != nil || k != proto.MsgHello {
					srvErr <- err
					return
				}
				ack := makeHelloAck(driver.MonotonicNow())
				rawAck, _ := json.Marshal(ack)
				if err := fw.WriteFrame(proto.MsgHelloAck, rawAck); err != nil {
					srvErr <- err
					return
				}

				if k, _, err := fr.ReadFrame(); err != nil || k != proto.MsgCreateWindow {
					srvErr <- err
					return
				}
				rawWC, _ := json.Marshal(proto.WindowCreated{
					WinID: 1,
					Metrics: proto.WindowMetrics{
						SurfWidth:   400,
						SurfHeight:  300,
						Scale:       2,
						RefreshRate: 120,
						Visible:     true,
					},
				})
				if err := fw.WriteFrame(proto.MsgWindowCreated, rawWC); err != nil {
					srvErr <- err
					return
				}

				for _, ev := range makeEvents(ack.HostMonoNS) {
					pkt := proto.EncodeSurfaceEvent(proto.SurfaceEventMsg{WinID: 1, Event: ev})
					if err := fw.WriteFrame(proto.MsgSurfaceEvent, pkt); err != nil {
						srvErr <- err
						return
					}
				}
				srvErr <- nil
				_, _, _ = fr.ReadFrame() // keep conn open until client Quit()
			}()

			before := driver.MonotonicNow()
			b := NewBackend(addr)
			if err := b.Init(&testAppHandler{}, driver.AppOptions{Name: "clock"}); err != nil {
				t.Fatalf("Init: %v", err)
			}
			defer b.Quit()

			events := makeEvents(0)
			gotCh := make(chan driver.SurfaceEvent, len(events))
			if _, err := b.NewWindow(&driver.WindowOptions{Width: 400, Height: 300, Surface: true}, &testWinHandler{
				onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
					gotCh <- ev
					return driver.OutcomeHandled
				},
			}); err != nil {
				t.Fatalf("NewWindow: %v", err)
			}

			runDone := make(chan error, 1)
			go func() {
				runDone <- b.Run()
			}()

			got := make([]driver.SurfaceEvent, 0, len(events))
			for range events {
				got = append(got, <-gotCh)
			}
			after := driver.MonotonicNow()
			b.Quit()
			if err := <-runDone; err != nil {
				t.Fatalf("Run: %v", err)
			}
			if err := <-srvErr; err != nil {
				t.Fatalf("server: %v", err)
			}
			check(t, before, after, got)
		})
	}

	runCase(t, "host_ahead_10s_and_clamp",
		func(localNow time.Duration) proto.HelloAck {
			return proto.HelloAck{
				Version:    2,
				Scale:      2,
				HostMonoNS: (localNow + 10*time.Second).Nanoseconds(),
			}
		},
		func(hostMonoNS int64) []driver.SurfaceEvent {
			hostNow := time.Duration(hostMonoNS)
			return []driver.SurfaceEvent{
				{
					Kind:          driver.SurfaceFrame,
					Paced:         true,
					Timestamp:     hostNow + 5*time.Millisecond,
					TargetPresent: hostNow + 21*time.Millisecond,
					RefreshPeriod: 8333333 * time.Nanosecond,
				},
				{
					Kind:          driver.SurfaceFrame,
					Paced:         true,
					Timestamp:     1 * time.Millisecond,
					TargetPresent: 2 * time.Millisecond,
					RefreshPeriod: 0, // fallback to WindowMetrics.RefreshRate (120Hz)
				},
			}
		},
		func(t *testing.T, before, after time.Duration, got []driver.SurfaceEvent) {
			ev0 := got[0]
			if ev0.Timestamp < before || ev0.Timestamp > after+50*time.Millisecond {
				t.Fatalf("rebased Timestamp out of local range [%v, %v]: got %v", before, after+50*time.Millisecond, ev0.Timestamp)
			}
			if ev0.TargetPresent-ev0.Timestamp != 16*time.Millisecond {
				t.Fatalf("TargetPresent-Timestamp = %v, want 16ms", ev0.TargetPresent-ev0.Timestamp)
			}
			if ev0.RefreshPeriod != 8333333*time.Nanosecond {
				t.Fatalf("RefreshPeriod = %v, want 8333333ns", ev0.RefreshPeriod)
			}

			ev1 := got[1]
			if ev1.Timestamp != 1 || ev1.TargetPresent != 1 {
				t.Fatalf("expected negative rebased timestamps clamped to 1ns, got ts=%v tp=%v", ev1.Timestamp, ev1.TargetPresent)
			}
			wantPeriod := time.Second / 120
			if ev1.RefreshPeriod != wantPeriod {
				t.Fatalf("fallback RefreshPeriod = %v, want %v", ev1.RefreshPeriod, wantPeriod)
			}
		},
	)

	runCase(t, "host_behind",
		func(localNow time.Duration) proto.HelloAck {
			// Ensure positive HostMonoNS well behind local clock.
			return proto.HelloAck{
				Version:    2,
				Scale:      2,
				HostMonoNS: 1,
			}
		},
		func(hostMonoNS int64) []driver.SurfaceEvent {
			return []driver.SurfaceEvent{
				{
					Kind:          driver.SurfaceFrame,
					Paced:         true,
					Timestamp:     5 * time.Millisecond,
					TargetPresent: 21 * time.Millisecond,
					RefreshPeriod: 16666667 * time.Nanosecond,
				},
			}
		},
		func(t *testing.T, before, after time.Duration, got []driver.SurfaceEvent) {
			ev := got[0]
			if ev.Timestamp < before+4*time.Millisecond || ev.Timestamp > after+50*time.Millisecond {
				t.Fatalf("rebased behind-host Timestamp out of local range [%v, %v]: got %v", before+4*time.Millisecond, after+50*time.Millisecond, ev.Timestamp)
			}
			if ev.TargetPresent-ev.Timestamp != 16*time.Millisecond {
				t.Fatalf("TargetPresent-Timestamp = %v, want 16ms", ev.TargetPresent-ev.Timestamp)
			}
		},
	)
}

func TestClientScrollBurstCoalescing(t *testing.T) {
	t.Parallel()
	b := NewBackend("")
	var got []driver.SurfaceEvent
	w := &remoteWindow{
		b:  b,
		id: 1,
		h: &testWinHandler{
			onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
				got = append(got, ev)
				return driver.OutcomeHandled
			},
		},
		metrics: proto.WindowMetrics{RefreshRate: 120},
	}
	b.winMu.Lock()
	b.wins[1] = w
	b.single = w
	b.winMu.Unlock()

	enqueue := func(ev driver.SurfaceEvent) {
		b.pushIncoming(incomingMsg{
			kind: proto.MsgSurfaceEvent,
			surface: proto.SurfaceEventMsg{
				WinID: 1,
				Event: ev,
			},
		})
	}

	// 1-3: matching PointerScroll burst -> coalesced into one event.
	enqueue(driver.SurfaceEvent{
		Kind:          driver.PointerScroll,
		ScrollPhase:   driver.ScrollPhaseChanged,
		Precise:       true,
		Mods:          driver.ModShift,
		X:             10,
		Y:             20,
		DX:            1.5,
		DY:            -2.0,
		Timestamp:     10 * time.Millisecond,
		TargetPresent: 18 * time.Millisecond,
		RefreshPeriod: 8 * time.Millisecond,
	})
	enqueue(driver.SurfaceEvent{
		Kind:          driver.PointerScroll,
		ScrollPhase:   driver.ScrollPhaseChanged,
		Precise:       true,
		Mods:          driver.ModShift,
		X:             11,
		Y:             21,
		DX:            2.5,
		DY:            -3.0,
		Timestamp:     12 * time.Millisecond,
		TargetPresent: 20 * time.Millisecond,
		RefreshPeriod: 8 * time.Millisecond,
	})
	enqueue(driver.SurfaceEvent{
		Kind:          driver.PointerScroll,
		ScrollPhase:   driver.ScrollPhaseChanged,
		Precise:       true,
		Mods:          driver.ModShift,
		X:             12,
		Y:             22,
		DX:            1.0,
		DY:            -5.0,
		Timestamp:     14 * time.Millisecond,
		TargetPresent: 22 * time.Millisecond,
		RefreshPeriod: 16 * time.Millisecond,
	})
	// 4: ScrollPhase change stops coalescing and stays in FIFO order.
	enqueue(driver.SurfaceEvent{
		Kind:        driver.PointerScroll,
		ScrollPhase: driver.ScrollPhaseEnded,
		Precise:     true,
		Mods:        driver.ModShift,
		X:           13,
		Y:           23,
		DX:          0.5,
		DY:          -1.0,
		Timestamp:   15 * time.Millisecond,
	})
	// 5: PointerDown stops coalescing and stays in FIFO order.
	enqueue(driver.SurfaceEvent{
		Kind:   driver.PointerDown,
		Button: 1,
		X:      13,
		Y:      23,
	})
	// 6-7: another matching scroll pair after PointerDown.
	enqueue(driver.SurfaceEvent{
		Kind:        driver.PointerScroll,
		ScrollPhase: driver.ScrollPhaseBegan,
		X:           14,
		Y:           24,
		DX:          3.0,
		DY:          4.0,
	})
	enqueue(driver.SurfaceEvent{
		Kind:        driver.PointerScroll,
		ScrollPhase: driver.ScrollPhaseBegan,
		X:           15,
		Y:           25,
		DX:          2.0,
		DY:          1.0,
	})
	// 8: scroll with nonzero ReqID stops coalescing and preserves FIFO order.
	b.pushIncoming(incomingMsg{
		kind: proto.MsgSurfaceEvent,
		surface: proto.SurfaceEventMsg{
			WinID: 1,
			ReqID: 99,
			Event: driver.SurfaceEvent{
				Kind:        driver.PointerScroll,
				ScrollPhase: driver.ScrollPhaseBegan,
				X:           16,
				Y:           26,
				DX:          9.0,
				DY:          8.0,
			},
		},
	})

	for range 5 {
		b.Step()
	}

	if len(got) != 5 {
		t.Fatalf("got %d dispatched events, want 5: %+v", len(got), got)
	}
	if got[0].Kind != driver.PointerScroll || got[0].ScrollPhase != driver.ScrollPhaseChanged ||
		got[0].DX != 5.0 || got[0].DY != -10.0 ||
		got[0].X != 12 || got[0].Y != 22 ||
		got[0].Timestamp != 14*time.Millisecond || got[0].TargetPresent != 22*time.Millisecond ||
		got[0].RefreshPeriod != 16*time.Millisecond {
		t.Fatalf("coalesced event 0 mismatch: %+v", got[0])
	}
	if got[1].Kind != driver.PointerScroll || got[1].ScrollPhase != driver.ScrollPhaseEnded || got[1].DX != 0.5 || got[1].DY != -1.0 {
		t.Fatalf("event 1 mismatch: %+v", got[1])
	}
	if got[2].Kind != driver.PointerDown || got[2].X != 13 || got[2].Y != 23 {
		t.Fatalf("event 2 mismatch: %+v", got[2])
	}
	if got[3].Kind != driver.PointerScroll || got[3].ScrollPhase != driver.ScrollPhaseBegan ||
		got[3].DX != 5.0 || got[3].DY != 5.0 || got[3].X != 15 || got[3].Y != 25 {
		t.Fatalf("coalesced event 3 mismatch: %+v", got[3])
	}
	if got[4].Kind != driver.PointerScroll || got[4].DX != 9.0 || got[4].DY != 8.0 || got[4].X != 16 || got[4].Y != 26 {
		t.Fatalf("sync scroll event 4 mismatch: %+v", got[4])
	}
}

func TestClientRequestFrameNeverLatched(t *testing.T) {
	t.Parallel()
	ln, addr, _ := testListenIPC(t)
	defer ln.Close()

	opsCh := make(chan proto.SurfaceOp, 4)
	srvErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		defer conn.Close()
		fr := proto.NewFrameReader(conn)
		fw := proto.NewFrameWriter(conn)

		if k, _, err := fr.ReadFrame(); err != nil || k != proto.MsgHello {
			srvErr <- err
			return
		}
		rawAck, _ := json.Marshal(proto.HelloAck{Version: 2, Scale: 2})
		if err := fw.WriteFrame(proto.MsgHelloAck, rawAck); err != nil {
			srvErr <- err
			return
		}
		if k, _, err := fr.ReadFrame(); err != nil || k != proto.MsgCreateWindow {
			srvErr <- err
			return
		}
		rawWC, _ := json.Marshal(proto.WindowCreated{WinID: 1, Metrics: proto.WindowMetrics{SurfWidth: 400, SurfHeight: 300, Scale: 2, Visible: true}})
		if err := fw.WriteFrame(proto.MsgWindowCreated, rawWC); err != nil {
			srvErr <- err
			return
		}

		for range 3 {
			k, p, err := fr.ReadFrame()
			if err != nil {
				srvErr <- err
				return
			}
			if k != proto.MsgSurfaceOp {
				srvErr <- proto.ErrBadPayload
				return
			}
			op, err := proto.DecodeJSON[proto.SurfaceOp](p)
			if err != nil {
				srvErr <- err
				return
			}
			opsCh <- op
		}
		srvErr <- nil
	}()

	b := NewBackend(addr)
	if err := b.Init(&testAppHandler{}, driver.AppOptions{Name: "reqframe"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer b.Quit()

	win, err := b.NewWindow(&driver.WindowOptions{Width: 400, Height: 300, Surface: true}, &testWinHandler{})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}

	// Send repeated FramePaced requests without any SurfaceFrame tick arriving in between.
	surf := win.Surface()
	surf.RequestFrame(driver.FramePaced)
	surf.RequestFrame(driver.FramePaced)
	surf.RequestFrame(driver.FramePaced)

	if err := <-srvErr; err != nil {
		t.Fatalf("server: %v", err)
	}
	for i := range 3 {
		op := <-opsCh
		if op.Kind != proto.SurfOpRequestFrame || op.Urgency != driver.FramePaced {
			t.Fatalf("op[%d] = %+v, want SurfOpRequestFrame FramePaced", i, op)
		}
	}
}

func TestRemoteWindowForwardsAccessibilityOn(t *testing.T) {
	t.Parallel()
	var got []driver.SurfaceEventKind
	w := &remoteWindow{
		h: &testWinHandler{
			onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
				got = append(got, ev.Kind)
				return driver.OutcomeHandled
			},
		},
	}

	w.handleSurfaceEvent(proto.SurfaceEventMsg{
		WinID: 1,
		Event: driver.SurfaceEvent{Kind: driver.AccessibilityOn},
	})
	w.handleSurfaceEvent(proto.SurfaceEventMsg{
		WinID: 1,
		Event: driver.SurfaceEvent{Kind: driver.AccessibilityOff},
	})
	w.handleSurfaceEvent(proto.SurfaceEventMsg{
		WinID: 1,
		Event: driver.SurfaceEvent{Kind: driver.SurfaceFrame},
	})

	if len(got) != 3 || got[0] != driver.AccessibilityOn || got[1] != driver.AccessibilityOff || got[2] != driver.SurfaceFrame {
		t.Fatalf("delivered SurfaceEvents = %v, want [AccessibilityOn AccessibilityOff SurfaceFrame]", got)
	}
}

func TestRemoteRendererReadyBackpressureAndWake(t *testing.T) {
	t.Parallel()
	b := NewBackend("127.0.0.1:0")
	r := &RemoteRenderer{b: b}
	if !r.Ready(nil) {
		t.Fatal("expected Ready=true when inFlight=0")
	}
	b.inFlight.Store(2)
	woke := false
	if r.Ready(func() { woke = true }) {
		t.Fatal("expected Ready=false when inFlight=2")
	}
	b.inFlight.Store(1)
	b.fireReadyWake()
	if !woke {
		t.Fatal("expected wake callback to fire once frame ack lowers inFlight < 2")
	}
	if !r.Ready(nil) {
		t.Fatal("expected Ready=true after inFlight drops below 2")
	}
}

func TestRemoteWindowSetTextInputDedup(t *testing.T) {
	t.Parallel()
	var ops []proto.SurfaceOp
	srv, cli := net.Pipe()
	defer srv.Close()
	defer cli.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		fr := proto.NewFrameReader(srv)
		for {
			kind, payload, err := fr.ReadFrame()
			if err != nil {
				return
			}
			if kind == proto.MsgSurfaceOp {
				if op, derr := proto.DecodeJSON[proto.SurfaceOp](payload); derr == nil {
					ops = append(ops, op)
				}
			}
		}
	}()

	b := NewBackend("127.0.0.1:0")
	b.conn = cli
	b.writer = proto.NewFrameWriter(cli)
	w := &remoteWindow{b: b, id: 1, surface: true}

	// Initial inactive state should be suppressed (no IPC).
	w.SetTextInput(driver.TextInputState{Active: false})
	// Active state sends once; identical repeat is deduplicated.
	st1 := driver.TextInputState{Active: true, Caret: geom.RectF{X: 10, Y: 20, W: 1, H: 16}, Text: "a", Start: 1, End: 1}
	w.SetTextInput(st1)
	w.SetTextInput(st1)
	// Changed caret sends again.
	st2 := driver.TextInputState{Active: true, Caret: geom.RectF{X: 18, Y: 20, W: 1, H: 16}, Text: "ab", Start: 2, End: 2}
	w.SetTextInput(st2)
	// Inactive sends once; second inactive is deduplicated.
	w.SetTextInput(driver.TextInputState{Active: false})
	w.SetTextInput(driver.TextInputState{Active: false})

	_ = cli.Close()
	<-done
	if len(ops) != 3 {
		t.Fatalf("expected 3 deduplicated SurfOpSetTextInput packets, got %d: %+v", len(ops), ops)
	}
}

func TestRemoteRendererStreamsInPlaceImageUpdate(t *testing.T) {
	t.Parallel()

	rr := NewWindowRenderer(nil, 1)
	srcImgs := gpu.NewImageCache(64 * 1024)
	dstImgs := gpu.NewImageCache(64 * 1024)

	red := []byte{255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255}
	blue := []byte{0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255}
	h, ok := srcImgs.AllocHandle(2, 2, 8, gpu.FormatRGBA8Premul, red)
	if !ok {
		t.Fatal("AllocHandle failed")
	}
	id, gen := gpu.ImageHandleParts(h)

	// Frame 1: initial upload delta streamed and applied to host mirror.
	rr.pkt.Resources.Images = rr.pkt.Resources.Images[:0]
	rr.collectImageDeltas(gpu.Resources{Images: srcImgs})
	rr.sentFirst = true
	if len(rr.pkt.Resources.Images) != 1 {
		t.Fatalf("frame 1 image deltas = %d, want 1", len(rr.pkt.Resources.Images))
	}
	proto.ApplyResourcesWithOffset(gpu.Resources{Images: dstImgs}, rr.pkt.Resources, 100)
	e1, ok := dstImgs.Get(id, 0)
	if !ok || e1.Generation != gen+100 || e1.Pix[0] != 255 || e1.Pix[2] != 0 {
		t.Fatalf("host mirror after frame 1 = (%+v, %v), want gen=%d red", e1, ok, gen+100)
	}

	// Steady frame: zero deltas.
	rr.pkt.Resources.Images = rr.pkt.Resources.Images[:0]
	rr.collectImageDeltas(gpu.Resources{Images: srcImgs})
	if len(rr.pkt.Resources.Images) != 0 {
		t.Fatalf("steady frame image deltas = %d, want 0", len(rr.pkt.Resources.Images))
	}

	// Frame 2: in-place UpdateHandle preserves Generation and bumps Version.
	evictBefore := dstImgs.EvictEpoch()
	if err := srcImgs.UpdateHandle(h, 2, 2, 8, gpu.FormatRGBA8Premul, blue); err != nil {
		t.Fatalf("UpdateHandle failed: %v", err)
	}
	rr.pkt.Resources.Images = rr.pkt.Resources.Images[:0]
	rr.collectImageDeltas(gpu.Resources{Images: srcImgs})
	if len(rr.pkt.Resources.Images) != 1 {
		t.Fatalf("in-place update image deltas = %d, want 1", len(rr.pkt.Resources.Images))
	}
	proto.ApplyResourcesWithOffset(gpu.Resources{Images: dstImgs}, rr.pkt.Resources, 100)
	e2, ok := dstImgs.Get(id, 0)
	if !ok || e2.Generation != e1.Generation || e2.Version <= e1.Version || e2.Pix[0] != 0 || e2.Pix[2] != 255 {
		t.Fatalf("host mirror after UpdateHandle = (%+v, %v), want gen=%d ver>%d blue", e2, ok, e1.Generation, e1.Version)
	}
	if dstImgs.EvictEpoch() != evictBefore {
		t.Fatalf("same-gen host mirror PutSnapshot unexpectedly bumped EvictEpoch: %d -> %d", evictBefore, dstImgs.EvictEpoch())
	}
}

func TestRemoteRendererDropsRawGPUHandlesAndDowngradesCPUFallback(t *testing.T) {
	t.Parallel()

	rr := NewWindowRenderer(nil, 1)
	srcTex := gpu.NewTextureRegistry()
	defer srcTex.Close()

	// 1. GPU-only handle with no CPU fallback planes must NOT be serialized across IPC.
	gpuOnlyHandle, ok := srcTex.Register(gpu.ExternalTextureDesc{
		Kind:      gpu.ExternalHandleIOSurface,
		Width:     4,
		Height:    4,
		Format:    gpu.TexFormatBGRA8Premul,
		Handle:    0xdeadbeef,
		AuxHandle: 0x1234,
	})
	if !ok {
		t.Fatal("Register gpuOnlyHandle failed")
	}
	gpuOnlyID, _ := gpu.TextureHandleParts(gpuOnlyHandle)

	// 2. GPU handle carrying valid CPU fallback planes must be downgraded to SoftwareBuffer with zeroed handles.
	fallbackHandle, ok := srcTex.Register(gpu.ExternalTextureDesc{
		Kind:      gpu.ExternalHandleIOSurface,
		Width:     1,
		Height:    1,
		Format:    gpu.TexFormatRGBA8Premul,
		Handle:    0xcafebabe,
		AuxHandle: 0x5678,
		CPUStride: 4,
		CPUPixels: []byte{10, 20, 30, 255},
	})
	if !ok {
		t.Fatal("Register fallbackHandle failed")
	}
	fallbackID, _ := gpu.TextureHandleParts(fallbackHandle)

	rr.pkt.Resources.Textures = rr.pkt.Resources.Textures[:0]
	rr.collectTextureDeltas(gpu.Resources{Textures: srcTex})

	if len(rr.pkt.Resources.Textures) != 1 {
		t.Fatalf("serialized textures = %d, want 1: %+v", len(rr.pkt.Resources.Textures), rr.pkt.Resources.Textures)
	}
	tx := rr.pkt.Resources.Textures[0]
	if tx.ID == gpuOnlyID || tx.ID != fallbackID {
		t.Fatalf("unexpected serialized texture ID %d (want fallbackID=%d, gpuOnlyID=%d)", tx.ID, fallbackID, gpuOnlyID)
	}
	if tx.Kind != gpu.ExternalHandleSoftwareBuffer {
		t.Fatalf("downgraded texture Kind = %v, want ExternalHandleSoftwareBuffer", tx.Kind)
	}
	if tx.Handle != 0 || tx.AuxHandle != 0 {
		t.Fatalf("downgraded texture leaked raw handles: Handle=%#x AuxHandle=%#x", tx.Handle, tx.AuxHandle)
	}

	dstTex := gpu.NewTextureRegistry()
	defer dstTex.Close()
	proto.ApplyResources(gpu.Resources{Textures: dstTex}, rr.pkt.Resources)
	got, exists := dstTex.Get(fallbackID)
	if !exists || got.Desc.Kind != gpu.ExternalHandleSoftwareBuffer || got.Desc.FD != -1 || got.Desc.Handle != 0 {
		t.Fatalf("host mirror texture mismatch: exists=%v desc=%+v", exists, got.Desc)
	}
}

func TestClientBackendStoppingOverridesStub(t *testing.T) {
	b := NewBackend("127.0.0.1:0")
	var sb driver.StoppingBackend = b
	if sb.Stopping() {
		t.Fatal("live devhost client.Backend inherited stub.Backend.Stopping()=true")
	}

	// Verify host.AwaitOK pumps a live client.Backend instead of failing immediately.
	origBackend := host.Backend
	origIsMain := host.IsMainThread
	origStopped := host.Stopped
	origDone := host.Done
	t.Cleanup(func() {
		host.Backend = origBackend
		host.IsMainThread = origIsMain
		host.Stopped = origStopped
		host.Done = origDone
	})
	host.Backend = func() driver.Backend { return b }
	host.IsMainThread = func() bool { return true }
	host.Stopped = func() bool { return false }
	host.Done = nil

	ch := make(chan int, 1)
	go func() {
		time.Sleep(10 * time.Millisecond)
		host.Deliver(ch, 99)
	}()
	if v, ok := host.AwaitOK(ch); !ok || v != 99 {
		t.Fatalf("host.AwaitOK on live client.Backend = (%d, %v), want (99, true)", v, ok)
	}

	b.Quit()
	if !sb.Stopping() {
		t.Fatal("devhost client.Backend.Stopping() = false after Quit(), want true")
	}
	if v, ok := host.AwaitOK(make(chan int, 1)); ok || v != 0 {
		t.Fatalf("host.AwaitOK after client.Backend.Quit() = (%d, %v), want (0, false)", v, ok)
	}
}
