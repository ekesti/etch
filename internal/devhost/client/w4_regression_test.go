package client

import (
	"encoding/json/v2"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

func TestDEVHOST04AwaitFrameAckTimeoutRecoversInFlightAndReady(t *testing.T) {
	c1, c2 := net.Pipe()
	b := NewBackend("")
	b.conn = c1
	b.writer = proto.NewFrameWriter(c1)
	go b.readLoop()
	defer b.Quit()
	defer c1.Close()
	defer c2.Close()

	// Server goroutine receives frames and withholds acks until signaled.
	releaseAcks := make(chan struct{})
	var gotSeqs []uint64
	var seqMu sync.Mutex
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		fr := proto.NewFrameReader(c2)
		fw := proto.NewFrameWriter(c2)
		for i := 0; i < 3; i++ {
			kind, payload, err := fr.ReadFrame()
			if err != nil {
				return
			}
			if kind != proto.MsgFrame {
				continue
			}
			ready, _, err := proto.DecodeFrameReady(payload)
			if err != nil {
				return
			}
			seqMu.Lock()
			gotSeqs = append(gotSeqs, ready.FrameSeq)
			seqMu.Unlock()
		}
		<-releaseAcks
		seqMu.Lock()
		seqs := append([]uint64(nil), gotSeqs...)
		seqMu.Unlock()
		var buf [proto.FrameAckBytes]byte
		for _, seq := range seqs {
			_ = fw.WriteFrame(proto.MsgFrameAck, proto.AppendFrameAck(buf[:0], proto.FrameAck{
				WinID:    1,
				FrameSeq: seq,
			}))
		}
	}()

	rr := NewWindowRenderer(b, 1)
	pkt := &proto.FramePacket{}
	pkt.Scene.LayoutWidth = 100
	pkt.Scene.LayoutHeight = 100

	// Send 2 frames so inFlight reaches 2 and Ready() returns false.
	seq1, err := b.SendFrameAsync(1, pkt)
	if err != nil {
		t.Fatalf("SendFrameAsync 1: %v", err)
	}
	pkt.Header.FrameSeq = 0
	seq2, err := b.SendFrameAsync(1, pkt)
	if err != nil {
		t.Fatalf("SendFrameAsync 2: %v", err)
	}

	var woke atomic.Int32
	if rr.Ready(func() { woke.Add(1) }) {
		t.Fatal("expected Ready() == false with 2 frames in flight")
	}

	// Simulate an SHM slot held by seq1 so we verify delayed ack still releases it.
	b.shmSlotMu.Lock()
	b.shmSlotSeq[0] = seq1
	b.shmSlotMu.Unlock()

	// Time out both AwaitFrameAck calls: inFlight must recover to 0 and fire readyWake.
	if _, err := b.AwaitFrameAck(seq1, 25*time.Millisecond); err == nil {
		t.Fatal("expected timeout error for seq1")
	}
	if woke.Load() == 0 {
		t.Fatal("expected Ready wake callback to fire after timeout freed an inFlight slot")
	}
	if _, err := b.AwaitFrameAck(seq2, 25*time.Millisecond); err == nil {
		t.Fatal("expected timeout error for seq2")
	}
	if got := b.inFlight.Load(); got != 0 {
		t.Fatalf("inFlight after 2 timeouts = %d, want 0", got)
	}
	if !rr.Ready(nil) {
		t.Fatal("expected Ready() == true after timeouts recovered inFlight")
	}

	// Send a 3rd frame and release delayed acks for all 3 frames.
	pkt.Header.FrameSeq = 0
	seq3, err := b.SendFrameAsync(1, pkt)
	if err != nil {
		t.Fatalf("SendFrameAsync 3: %v", err)
	}
	close(releaseAcks)

	if _, err := b.AwaitFrameAck(seq3, 2*time.Second); err != nil {
		t.Fatalf("AwaitFrameAck 3 failed: %v", err)
	}
	<-serverDone

	// Late acks for seq1/seq2 must NOT drive inFlight negative, and MUST release shmSlotSeq[0].
	if got := b.inFlight.Load(); got != 0 {
		t.Fatalf("inFlight after late acks = %d, want 0", got)
	}
	b.shmSlotMu.Lock()
	slot0 := b.shmSlotSeq[0]
	b.shmSlotMu.Unlock()
	if slot0 != 0 {
		t.Fatalf("expected late FrameAck to release shmSlotSeq[0], still %d", slot0)
	}
}

func TestDEVHOST05UnboundedQueueAvoidsABBADeadlockAndPreservesPopupMenuFIFO(t *testing.T) {
	c1, c2 := net.Pipe()
	b := NewBackend("")
	b.conn = c1
	b.writer = proto.NewFrameWriter(c1)
	defer b.Quit()
	defer c1.Close()
	defer c2.Close()

	var clickCount atomic.Int32
	var menuOrder []string
	var orderMu sync.Mutex
	w := &remoteWindow{
		b:  b,
		id: 1,
		h: &testWinHandler{
			onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
				if ev.Kind == driver.PointerDown {
					clickCount.Add(1)
				}
				return driver.OutcomeHandled
			},
		},
	}
	b.h = &menuTestAppHandler{
		onMenuClick: func(id int) {
			orderMu.Lock()
			menuOrder = append(menuOrder, "click")
			orderMu.Unlock()
		},
	}
	b.winMu.Lock()
	b.wins[1] = w
	b.single = w
	b.winMu.Unlock()
	b.mainID.Store(goroutineID())

	go b.readLoop()

	// Server bursts 400 discrete PointerDown events (> old 256 evCh cap) BEFORE answering RPC.
	const burstCount = 400
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		fw := proto.NewFrameWriter(c2)
		fr := proto.NewFrameReader(c2)
		for i := range burstCount {
			raw := proto.EncodeSurfaceEvent(proto.SurfaceEventMsg{
				WinID: 1,
				Event: driver.SurfaceEvent{Kind: driver.PointerDown, Button: 1, X: float64(i)},
			})
			if err := fw.WriteFrame(proto.MsgSurfaceEvent, raw); err != nil {
				return
			}
		}
		// Now read sync RPC and answer it; without unbounded queue readLoop would be blocked above.
		kind, payload, err := fr.ReadFrame()
		if err != nil || kind != proto.MsgHostRPCReq {
			return
		}
		req, err := proto.DecodeJSON[proto.HostRPCReq](payload)
		if err != nil {
			return
		}
		rep, _ := json.Marshal(proto.HostRPCReply{ReqID: req.ReqID, Text: "ok"})
		_ = fw.WriteFrame(proto.MsgHostRPCReply, rep)

		// Next read menu.popup RPC and emit MsgMenuClick BEFORE MsgHostRPCReply.
		kind, payload, err = fr.ReadFrame()
		if err != nil || kind != proto.MsgHostRPCReq {
			return
		}
		req2, err := proto.DecodeJSON[proto.HostRPCReq](payload)
		if err != nil {
			return
		}
		mc, _ := json.Marshal(proto.MenuClickMsg{ItemID: 42})
		_ = fw.WriteFrame(proto.MsgMenuClick, mc)
		rep2, _ := json.Marshal(proto.HostRPCReply{ReqID: req2.ReqID})
		_ = fw.WriteFrame(proto.MsgHostRPCReply, rep2)
	}()

	// Call sync RPC while main goroutine hasn't drained any of the 400 queued discrete events!
	rep, err := b.callRPC(proto.HostRPCReq{Op: "test.ping"})
	if err != nil || rep.Text != "ok" {
		t.Fatalf("callRPC deadlocked or failed under >256 event burst: err=%v rep=%+v", err, rep)
	}

	// PopupMenu must dispatch MsgMenuClick BEFORE returning on the main thread.
	b.PopupMenu(&driver.Menu{}, w, nil)
	orderMu.Lock()
	menuOrder = append(menuOrder, "popup_return")
	gotOrder := append([]string(nil), menuOrder...)
	orderMu.Unlock()
	if len(gotOrder) != 2 || gotOrder[0] != "click" || gotOrder[1] != "popup_return" {
		t.Fatalf("PopupMenu FIFO violated: got order %v, want [click popup_return]", gotOrder)
	}
	if clickCount.Load() != burstCount {
		t.Fatalf("expected all %d discrete burst events drained without loss/stranding, got %d", burstCount, clickCount.Load())
	}
	<-srvDone
}

type menuTestAppHandler struct {
	testAppHandler
	onMenuClick func(int)
}

func (h *menuTestAppHandler) MenuItemClicked(id int) {
	if h.onMenuClick != nil {
		h.onMenuClick(id)
	}
}

func TestDEVHOST16CreateWindowReqIDMatchingErrorEchoAndOrphanClose(t *testing.T) {
	c1, c2 := net.Pipe()
	b := NewBackend("")
	b.conn = c1
	b.writer = proto.NewFrameWriter(c1)
	go b.readLoop()
	defer b.Quit()
	defer c1.Close()
	defer c2.Close()

	orphanClosed := make(chan uint32, 1)
	go func() {
		fr := proto.NewFrameReader(c2)
		fw := proto.NewFrameWriter(c2)
		var reqs []proto.CreateWindow
		for len(reqs) < 2 {
			kind, payload, err := fr.ReadFrame()
			if err != nil {
				return
			}
			if kind == proto.MsgCreateWindow {
				cw, err := proto.DecodeJSON[proto.CreateWindow](payload)
				if err != nil {
					return
				}
				reqs = append(reqs, cw)
			}
		}
		// Reply out-of-order: req[1] fails with error echoing ReqID; req[0] succeeds with WinID=7.
		errPayload, _ := json.Marshal(proto.WindowCreated{ReqID: reqs[1].ReqID, Error: "boom"})
		_ = fw.WriteFrame(proto.MsgWindowCreated, errPayload)
		okPayload, _ := json.Marshal(proto.WindowCreated{ReqID: reqs[0].ReqID, WinID: 7})
		_ = fw.WriteFrame(proto.MsgWindowCreated, okPayload)

		// Also send a late unmatched WindowCreated (simulating timed-out caller) for WinID=9.
		orphanPayload, _ := json.Marshal(proto.WindowCreated{ReqID: 99999, WinID: 9})
		_ = fw.WriteFrame(proto.MsgWindowCreated, orphanPayload)

		for {
			kind, payload, err := fr.ReadFrame()
			if err != nil {
				return
			}
			if kind == proto.MsgWindowOp {
				op, err := proto.DecodeJSON[proto.WindowOp](payload)
				if err == nil && op.Kind == proto.WinOpClose && op.WinID == 9 {
					orphanClosed <- op.WinID
					return
				}
			}
		}
	}()

	var wg sync.WaitGroup
	var win1 driver.Window
	var err1, err2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		win1, err1 = b.NewWindow(&driver.WindowOptions{Title: "first", Surface: true}, nil)
	}()
	go func() {
		defer wg.Done()
		_, err2 = b.NewWindow(&driver.WindowOptions{Title: "second", Surface: true}, nil)
	}()
	wg.Wait()

	// Exactly one succeeds with WinID 7, and the other fails with "boom" (depending on send order).
	if (err1 == nil && err2 == nil) || (err1 != nil && err2 != nil) {
		t.Fatalf("expected one success and one error across concurrent NewWindow: err1=%v err2=%v", err1, err2)
	}
	if err1 == nil && win1.Handle() != 7 {
		t.Fatalf("win1 handle = %d, want 7", win1.Handle())
	}

	select {
	case id := <-orphanClosed:
		if id != 9 {
			t.Fatalf("expected orphan close for WinID 9, got %d", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WinOpClose on orphaned late MsgWindowCreated")
	}
}

func TestDEVHOST17DeferredDeltaRollbackOnSendFailure(t *testing.T) {
	b := NewBackend("")
	// Leave b.writer == nil so first Render fails with errClosed inside SendFrameAsync.
	rr := NewWindowRenderer(b, 1)

	pa := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 32, MaxPageSize: 64, MaxPages: 2})
	slot, ok := pa.Alloc(4, 4, 1)
	if !ok {
		t.Fatal("atlas Alloc failed")
	}
	pa.Put(slot, make([]byte, 16), 4)

	imgs := gpu.NewImageCache(0)
	imgH, ok := imgs.AllocHandle(2, 2, 8, gpu.FormatRGBA8Premul, make([]byte, 16))
	if !ok {
		t.Fatal("ImageCache AllocHandle failed")
	}
	_ = imgH

	texs := gpu.NewTextureRegistry()
	defer texs.Close()
	_, ok = texs.Register(gpu.ExternalTextureDesc{
		Kind:      gpu.ExternalHandleSoftwareBuffer,
		Width:     2,
		Height:    2,
		Format:    gpu.TexFormatRGBA8Premul,
		CPUStride: 8,
		CPUPixels: make([]byte, 16),
	})
	if !ok {
		t.Fatal("TextureRegistry Register failed")
	}

	res := gpu.Resources{MaskAtlas: pa, Images: imgs, Textures: texs}
	sc := &scene.GPUScene{LayoutWidth: 100, LayoutHeight: 100, Scale: 1}

	// Render 1 fails -> all delta state + sentFirst MUST roll back.
	if _, err := rr.Render(sc, nil, res); err == nil {
		t.Fatal("expected Render 1 to fail when writer is nil")
	}
	if rr.sentFirst {
		t.Fatal("sentFirst must stay false after failed SendFrameAsync")
	}
	if len(rr.sentPage) != 0 || len(rr.sentImages) != 0 || len(rr.sentTextures) != 0 {
		t.Fatalf("delta maps not rolled back: pages=%d imgs=%d texs=%d", len(rr.sentPage), len(rr.sentImages), len(rr.sentTextures))
	}

	// Attach a live pipe and verify Render 2 sends ALL deltas cleanly!
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	b.conn = c1
	b.writer = proto.NewFrameWriter(c1)

	readOne := func() *proto.FramePacket {
		fr := proto.NewFrameReader(c2)
		kind, payload, err := fr.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		if kind != proto.MsgFrame {
			t.Fatalf("kind = %v, want MsgFrame", kind)
		}
		_, inline, err := proto.DecodeFrameReady(payload)
		if err != nil {
			t.Fatalf("DecodeFrameReady: %v", err)
		}
		pkt, err := proto.DecodeETCHFRM2(inline)
		if err != nil {
			t.Fatalf("DecodeETCHFRM2: %v", err)
		}
		return pkt
	}

	pktCh := make(chan *proto.FramePacket, 1)
	go func() { pktCh <- readOne() }()
	if _, err := rr.Render(sc, nil, res); err != nil {
		t.Fatalf("Render 2 failed: %v", err)
	}
	pkt2 := <-pktCh
	if len(pkt2.Resources.Pages) == 0 || len(pkt2.Resources.Images) == 0 || len(pkt2.Resources.Textures) == 0 {
		t.Fatalf("expected full resources re-sent after rollback: pages=%d imgs=%d texs=%d",
			len(pkt2.Resources.Pages), len(pkt2.Resources.Images), len(pkt2.Resources.Textures))
	}

	// Now add a second image, fail Render 3, and verify Render 4 sends ONLY the new delta WITHOUT FrameFlagFullReset!
	_, ok = imgs.AllocHandle(2, 2, 8, gpu.FormatRGBA8Premul, make([]byte, 16))
	if !ok {
		t.Fatal("ImageCache AllocHandle 2 failed")
	}
	b.sendMu.Lock()
	savedWriter := b.writer
	b.writer = nil
	b.sendMu.Unlock()
	if _, err := rr.Render(sc, nil, res); err == nil {
		t.Fatal("expected Render 3 to fail")
	}
	b.sendMu.Lock()
	b.writer = savedWriter
	b.sendMu.Unlock()

	go func() { pktCh <- readOne() }()
	if _, err := rr.Render(sc, nil, res); err != nil {
		t.Fatalf("Render 4 failed: %v", err)
	}
	pkt4 := <-pktCh
	if pkt4.Header.Flags&proto.FrameFlagFullReset != 0 {
		t.Fatal("mid-session retry MUST NOT set FrameFlagFullReset")
	}
	if len(pkt4.Resources.Images) != 1 {
		t.Fatalf("expected exactly 1 rolled-back image delta on retry, got %d", len(pkt4.Resources.Images))
	}
}
