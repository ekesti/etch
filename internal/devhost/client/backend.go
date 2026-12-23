package client

import (
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/stub"
)

var (
	errClosed    = errors.New("devhost/client: connection closed")
	activeClient atomic.Pointer[Backend]
)

// ActiveBackend returns the currently initialized live-host client backend, if any.
func ActiveBackend() *Backend {
	return activeClient.Load()
}

type rpcResult struct {
	kind    proto.MsgKind
	payload []byte
	err     error
}

type frameAckWaiter struct {
	ch    chan proto.FrameAck
	winID uint32
}

const maxEvQueueLen = 65536

// Backend implements driver.Backend over Process A's Scene Host socket + SHM ring.
type Backend struct {
	stub.Backend

	addr   string
	h      driver.AppHandler
	mainID atomic.Uint64

	conn         net.Conn
	sendMu       sync.Mutex
	writer       *proto.FrameWriter
	writeScratch []byte
	shmMu        sync.RWMutex
	shm          *proto.SHMRing
	shmSlotMu    sync.Mutex
	shmSlotSeq   [2]uint64

	ackMu          sync.RWMutex
	ack            proto.HelloAck
	clockOffset    time.Duration
	hasClockOffset bool
	winMu          sync.RWMutex
	wins           map[uint32]*remoteWindow
	single         *remoteWindow // current primary window when single-window mode

	initMu           sync.Mutex
	pendingWait      map[proto.MsgKind]chan rpcResult
	winCreateMu      sync.Mutex
	nextWinCreateReq uint64
	winCreateWait    map[uint64]chan rpcResult
	stateMu          sync.Mutex
	nextStateReq     uint64
	stateWait        map[uint64]chan proto.StateReply
	rpcMu            sync.Mutex
	nextRPCReq       uint64
	rpcWait          map[uint64]chan proto.HostRPCReply
	rpcAsync         map[uint64]asyncRPCWaiter

	frameMu      sync.Mutex
	frameScratch []byte
	nextFrameSeq atomic.Uint64
	frameAckMu   sync.Mutex
	frameAckWait map[uint64]frameAckWaiter
	activeWinID  atomic.Uint32
	inFlight     atomic.Int32
	readyMu      sync.Mutex
	readyWake    func()

	signalCh chan struct{}
	wakeCh   chan struct{}
	evMu     sync.Mutex
	evQueue  []incomingMsg
	evHead   int
	evWake   chan struct{}
	hasPeek  bool
	peek     incomingMsg
	quitCh   chan struct{}
	quitOnce sync.Once
	closed   atomic.Bool
}

type incomingMsg struct {
	kind    proto.MsgKind
	payload []byte
	surface proto.SurfaceEventMsg
}

// NewBackend constructs a remote client backend dialing addr on Init.
func NewBackend(addr string) *Backend {
	return &Backend{
		addr:          addr,
		wins:          make(map[uint32]*remoteWindow),
		pendingWait:   make(map[proto.MsgKind]chan rpcResult),
		winCreateWait: make(map[uint64]chan rpcResult),
		stateWait:     make(map[uint64]chan proto.StateReply),
		rpcWait:       make(map[uint64]chan proto.HostRPCReply),
		rpcAsync:      make(map[uint64]asyncRPCWaiter),
		frameAckWait:  make(map[uint64]frameAckWaiter),
		signalCh:      make(chan struct{}, 1),
		wakeCh:        make(chan struct{}, 1),
		evWake:        make(chan struct{}, 1),
		quitCh:        make(chan struct{}),
	}
}

var (
	_ driver.CapabilityBackend = (*Backend)(nil)
	_ driver.StoppingBackend   = (*Backend)(nil)
)

const proxiedCapabilities = driver.CapLoginItem | driver.CapPreviewItem | driver.CapTrash | driver.CapRecentDocuments | driver.CapAppMenu | driver.CapWindowMenu

func (b *Backend) Name() string { return "devhost/remote" }

// Capabilities reports only optional desktop capabilities supported by the host
// AND proxied over the devhost IPC boundary. Unproxied capabilities (tray,
// global shortcuts, secrets, clipboard watch, jump list) truthfully report false.
func (b *Backend) Capabilities() driver.Capability {
	if b == nil {
		return 0
	}
	return b.snapshotAck().Capabilities & proxiedCapabilities
}

func (b *Backend) Init(h driver.AppHandler, opts driver.AppOptions) error {
	b.h = h
	b.mainID.Store(goroutineID())

	conn, err := proto.Dial(b.addr)
	if err != nil {
		return err
	}
	b.conn = conn
	b.sendMu.Lock()
	b.writer = proto.NewFrameWriter(conn)
	b.sendMu.Unlock()

	helloCh := b.armWaiter(proto.MsgHelloAck)
	dropHello := func() {
		b.initMu.Lock()
		if b.pendingWait[proto.MsgHelloAck] == helloCh {
			delete(b.pendingWait, proto.MsgHelloAck)
		}
		b.initMu.Unlock()
	}
	go b.readLoop()

	t0 := driver.MonotonicNow()
	if err := b.writeJSON(proto.MsgHello, proto.Hello{
		PID:          os.Getpid(),
		AppName:      opts.Name,
		ClientMonoNS: int64(t0),
	}); err != nil {
		dropHello()
		b.closeConn()
		return err
	}

	helloTimer := time.NewTimer(5 * time.Second)
	defer helloTimer.Stop()
	var res rpcResult
	select {
	case res = <-helloCh:
	case <-b.quitCh:
		dropHello()
		b.closeConn()
		return errClosed
	case <-helloTimer.C:
		dropHello()
		b.closeConn()
		return errors.New("devhost/client: hello handshake timed out")
	}
	t1 := driver.MonotonicNow()
	if res.err != nil {
		b.closeConn()
		return res.err
	}
	ack, err := proto.DecodeJSON[proto.HelloAck](res.payload)
	if err != nil {
		b.closeConn()
		return err
	}
	b.ackMu.Lock()
	b.ack = ack
	b.ackMu.Unlock()
	if ack.HostMonoNS > 0 {
		tMid := t0 + (t1-t0)/2
		b.clockOffset = tMid - time.Duration(ack.HostMonoNS)
		b.hasClockOffset = true
	}
	if ack.SHMPath != "" && ack.SHMSlotSize > 0 {
		if shm, err := proto.OpenSHM(ack.SHMPath, ack.SHMSlotSize); err == nil {
			b.shmMu.Lock()
			b.shm = shm
			b.shmMu.Unlock()
		}
	}
	activeClient.Store(b)
	return nil
}

func (b *Backend) Run() error {
	b.mainID.Store(goroutineID())
	if b.h != nil {
		b.h.Ready()
	}
	for {
		select {
		case <-b.quitCh:
			b.closeConn()
			return nil
		default:
		}
		if msg, ok := b.nextIncomingNonBlock(); ok {
			b.handleIncomingOrCoalesce(msg)
			continue
		}
		select {
		case <-b.quitCh:
			b.closeConn()
			return nil
		case <-b.signalCh:
			if b.h != nil {
				b.h.Dispatch()
			}
		case <-b.evWake:
			if msg, ok := b.nextIncomingNonBlock(); ok {
				b.handleIncomingOrCoalesce(msg)
			}
		case <-b.wakeCh:
		}
	}
}

func (b *Backend) Quit() {
	b.quitOnce.Do(func() {
		close(b.quitCh)
	})
	_ = b.writeMsg(proto.MsgQuit, nil)
	b.closeConn()
}

// Stopping reports whether the remote host connection has closed or quit.
func (b *Backend) Stopping() bool {
	if b == nil || b.closed.Load() {
		return true
	}
	select {
	case <-b.quitCh:
		return true
	default:
		return false
	}
}

func (b *Backend) IsMainThread() bool {
	mid := b.mainID.Load()
	return mid == 0 || goroutineID() == mid
}

func (b *Backend) Signal() {
	select {
	case b.signalCh <- struct{}{}:
	default:
	}
}

func (b *Backend) Step() {
	if msg, ok := b.nextIncomingNonBlock(); ok {
		b.handleIncomingOrCoalesce(msg)
		return
	}
	t := time.NewTimer(25 * time.Millisecond)
	defer t.Stop()
	select {
	case <-b.signalCh:
		if b.h != nil {
			b.h.Dispatch()
		}
	case <-b.evWake:
		if msg, ok := b.nextIncomingNonBlock(); ok {
			b.handleIncomingOrCoalesce(msg)
		}
	case <-b.wakeCh:
	case <-b.quitCh:
	case <-t.C:
	}
}

func (b *Backend) Wake() {
	select {
	case b.wakeCh <- struct{}{}:
	default:
	}
}

func (b *Backend) Screen() driver.Screen { return remoteScreen{b: b} }
func (b *Backend) Theme() driver.Theme   { return remoteTheme{b: b} }

func (b *Backend) snapshotAck() proto.HelloAck {
	b.ackMu.RLock()
	ack := b.ack
	b.ackMu.RUnlock()
	return ack
}

func (b *Backend) releaseSHMSlot(seq uint64) {
	if b == nil || seq == 0 {
		return
	}
	b.shmSlotMu.Lock()
	for i := range b.shmSlotSeq {
		if b.shmSlotSeq[i] == seq {
			b.shmSlotSeq[i] = 0
		}
	}
	b.shmSlotMu.Unlock()
}

func (b *Backend) armWaiter(kind proto.MsgKind) chan rpcResult {
	ch := make(chan rpcResult, 1)
	b.initMu.Lock()
	b.pendingWait[kind] = ch
	b.initMu.Unlock()
	return ch
}

func (b *Backend) armWinCreateWaiter() (uint64, chan rpcResult) {
	ch := make(chan rpcResult, 1)
	b.winCreateMu.Lock()
	if b.winCreateWait == nil {
		b.winCreateWait = make(map[uint64]chan rpcResult)
	}
	b.nextWinCreateReq++
	reqID := b.nextWinCreateReq
	b.winCreateWait[reqID] = ch
	b.winCreateMu.Unlock()
	return reqID, ch
}

func (b *Backend) dropWinCreateWaiter(reqID uint64) {
	b.winCreateMu.Lock()
	delete(b.winCreateWait, reqID)
	b.winCreateMu.Unlock()
}

func isCoalescableIncoming(msg incomingMsg) bool {
	if msg.kind != proto.MsgSurfaceEvent || msg.surface.ReqID != 0 {
		return false
	}
	switch msg.surface.Event.Kind {
	case driver.PointerMove, driver.PointerScroll, driver.SurfaceResize:
		return true
	default:
		return false
	}
}

func tryCoalesceTail(tail *incomingMsg, nxt incomingMsg) bool {
	if tail.kind != proto.MsgSurfaceEvent || nxt.kind != proto.MsgSurfaceEvent {
		return false
	}
	if tail.surface.ReqID != 0 || nxt.surface.ReqID != 0 || tail.surface.WinID != nxt.surface.WinID {
		return false
	}
	a := &tail.surface.Event
	b := nxt.surface.Event
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case driver.PointerMove:
		if a.Pointer == b.Pointer && a.Mods == b.Mods && a.Buttons == b.Buttons {
			*a = b
			return true
		}
	case driver.SurfaceResize:
		*a = b
		return true
	case driver.PointerScroll:
		if canCoalesceScroll(tail.surface, nxt) {
			a.DX += b.DX
			a.DY += b.DY
			a.X = b.X
			a.Y = b.Y
			a.Timestamp = b.Timestamp
			a.TargetPresent = b.TargetPresent
			a.RefreshPeriod = b.RefreshPeriod
			return true
		}
	}
	return false
}

func (b *Backend) pushIncoming(msg incomingMsg) bool {
	select {
	case <-b.quitCh:
		return false
	default:
	}
	b.evMu.Lock()
	n := len(b.evQueue)
	if n > b.evHead && tryCoalesceTail(&b.evQueue[n-1], msg) {
		b.evMu.Unlock()
		select {
		case b.evWake <- struct{}{}:
		default:
		}
		return true
	}
	if n-b.evHead >= maxEvQueueLen {
		// Shed the oldest coalescable non-discrete event so readLoop never blocks or OOMs.
		dropped := false
		for i := b.evHead; i < n; i++ {
			if isCoalescableIncoming(b.evQueue[i]) {
				copy(b.evQueue[i:], b.evQueue[i+1:])
				b.evQueue[n-1] = incomingMsg{}
				b.evQueue = b.evQueue[:n-1]
				dropped = true
				break
			}
		}
		if !dropped && isCoalescableIncoming(msg) {
			b.evMu.Unlock()
			return true
		}
	}
	b.evQueue = append(b.evQueue, msg)
	b.evMu.Unlock()
	select {
	case b.evWake <- struct{}{}:
	default:
	}
	return true
}

func (b *Backend) popIncoming() (incomingMsg, bool) {
	b.evMu.Lock()
	if b.evHead >= len(b.evQueue) {
		b.evMu.Unlock()
		return incomingMsg{}, false
	}
	msg := b.evQueue[b.evHead]
	b.evQueue[b.evHead] = incomingMsg{}
	b.evHead++
	remaining := len(b.evQueue) - b.evHead
	if remaining == 0 {
		if cap(b.evQueue) > 4096 {
			b.evQueue = nil
		} else {
			b.evQueue = b.evQueue[:0]
		}
		b.evHead = 0
	} else if b.evHead >= 256 && b.evHead*2 >= len(b.evQueue) {
		copy(b.evQueue, b.evQueue[b.evHead:])
		clear(b.evQueue[remaining:])
		b.evQueue = b.evQueue[:remaining]
		b.evHead = 0
	}
	b.evMu.Unlock()
	if remaining > 0 {
		select {
		case b.evWake <- struct{}{}:
		default:
		}
	}
	return msg, true
}

func (b *Backend) closeConn() {
	if b.closed.Swap(true) {
		return
	}
	activeClient.CompareAndSwap(b, nil)
	if b.conn != nil {
		_ = b.conn.Close()
	}
	b.shmMu.Lock()
	shm := b.shm
	b.shm = nil
	b.shmMu.Unlock()
	if shm != nil {
		shm.Close()
	}
}

func (b *Backend) writeMsg(kind proto.MsgKind, payload []byte) error {
	if b.closed.Load() {
		return errClosed
	}
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	if b.writer != nil {
		return b.writer.WriteFrame(kind, payload)
	}
	if b.conn == nil {
		return errClosed
	}
	return proto.WriteMsg(b.conn, kind, payload)
}

func (b *Backend) writeSyncReply(sr proto.SyncReply) error {
	if b.closed.Load() {
		return errClosed
	}
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	if b.writer == nil {
		return errClosed
	}
	b.writeScratch = proto.AppendSyncReply(b.writeScratch[:0], sr)
	return b.writer.WriteFrame(proto.MsgSyncReply, b.writeScratch)
}

// StatePut stores val under key in Process A's persistent Session State Vault.
func (b *Backend) StatePut(key string, val []byte) error {
	if key == "" {
		return errors.New("devhost/client: empty state vault key")
	}
	if b == nil || b.closed.Load() {
		return errClosed
	}
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	if b.writer == nil {
		return errClosed
	}
	b.writeScratch = proto.AppendStatePut(b.writeScratch[:0], proto.StatePut{Key: key, Value: val})
	return b.writer.WriteFrame(proto.MsgStatePut, b.writeScratch)
}

// StateDelete removes key from Process A's persistent Session State Vault.
func (b *Backend) StateDelete(key string) error {
	if key == "" {
		return nil
	}
	if b == nil || b.closed.Load() {
		return errClosed
	}
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	if b.writer == nil {
		return errClosed
	}
	b.writeScratch = proto.AppendStatePut(b.writeScratch[:0], proto.StatePut{Key: key, Delete: true})
	return b.writer.WriteFrame(proto.MsgStatePut, b.writeScratch)
}

// StateClear empties Process A's persistent Session State Vault.
func (b *Backend) StateClear() error {
	if b == nil {
		return errClosed
	}
	return b.writeMsg(proto.MsgStateClear, nil)
}

// StateGet fetches key from Process A's persistent Session State Vault.
func (b *Backend) StateGet(key string) ([]byte, bool, error) {
	if key == "" {
		return nil, false, nil
	}
	rep, err := b.queryStateVault(false, key)
	if err != nil {
		return nil, false, err
	}
	if !rep.Found || len(rep.Entries) == 0 {
		return nil, false, nil
	}
	return rep.Entries[0].Value, true, nil
}

// StateGetAll fetches all entries stored in Process A's persistent Session State Vault.
func (b *Backend) StateGetAll() (map[string][]byte, error) {
	rep, err := b.queryStateVault(true, "")
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(rep.Entries))
	for _, e := range rep.Entries {
		out[e.Key] = e.Value
	}
	return out, nil
}

func (b *Backend) queryStateVault(all bool, key string) (proto.StateReply, error) {
	if b == nil || b.closed.Load() {
		return proto.StateReply{}, errClosed
	}
	ch := make(chan proto.StateReply, 1)
	b.stateMu.Lock()
	b.nextStateReq++
	reqID := b.nextStateReq
	b.stateWait[reqID] = ch
	b.stateMu.Unlock()

	b.sendMu.Lock()
	var werr error
	if b.writer == nil {
		werr = errClosed
	} else {
		b.writeScratch = proto.AppendStateGet(b.writeScratch[:0], proto.StateGet{
			ReqID: reqID,
			All:   all,
			Key:   key,
		})
		werr = b.writer.WriteFrame(proto.MsgStateGet, b.writeScratch)
	}
	b.sendMu.Unlock()
	if werr != nil {
		b.stateMu.Lock()
		delete(b.stateWait, reqID)
		b.stateMu.Unlock()
		return proto.StateReply{}, werr
	}

	t := time.NewTimer(2 * time.Second)
	defer t.Stop()
	select {
	case rep, ok := <-ch:
		if !ok {
			return proto.StateReply{}, errClosed
		}
		return rep, nil
	case <-b.quitCh:
		b.stateMu.Lock()
		delete(b.stateWait, reqID)
		b.stateMu.Unlock()
		return proto.StateReply{}, errClosed
	case <-t.C:
		b.stateMu.Lock()
		delete(b.stateWait, reqID)
		b.stateMu.Unlock()
		return proto.StateReply{}, errors.New("devhost/client: state vault query timed out")
	}
}

func (b *Backend) writeJSON(kind proto.MsgKind, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.writeMsg(kind, raw)
}

func (b *Backend) readLoop() {
	defer func() {
		b.initMu.Lock()
		for k, ch := range b.pendingWait {
			delete(b.pendingWait, k)
			ch <- rpcResult{err: io.EOF}
		}
		b.initMu.Unlock()

		b.winCreateMu.Lock()
		for id, ch := range b.winCreateWait {
			delete(b.winCreateWait, id)
			ch <- rpcResult{err: io.EOF}
		}
		b.winCreateMu.Unlock()

		b.stateMu.Lock()
		for id, ch := range b.stateWait {
			delete(b.stateWait, id)
			close(ch)
		}
		b.stateMu.Unlock()

		b.failPendingRPCs()

		b.shmSlotMu.Lock()
		b.shmSlotSeq = [2]uint64{}
		b.shmSlotMu.Unlock()

		b.frameAckMu.Lock()
		for id, w := range b.frameAckWait {
			delete(b.frameAckWait, id)
			if w.ch != nil {
				close(w.ch)
			}
		}
		b.inFlight.Store(0)
		b.frameAckMu.Unlock()
		b.fireReadyWake()

		b.quitOnce.Do(func() {
			close(b.quitCh)
		})
	}()

	fr := proto.NewFrameReader(b.conn)
	for {
		kind, payload, err := fr.ReadFrame()
		if err != nil {
			return
		}
		switch kind {
		case proto.MsgHelloAck:
			b.initMu.Lock()
			ch := b.pendingWait[kind]
			delete(b.pendingWait, kind)
			b.initMu.Unlock()
			if ch != nil {
				cp := append([]byte(nil), payload...)
				ch <- rpcResult{kind: kind, payload: cp}
			}
		case proto.MsgWindowCreated:
			cp := append([]byte(nil), payload...)
			created, decErr := proto.DecodeJSON[proto.WindowCreated](cp)
			var ch chan rpcResult
			if decErr == nil && created.ReqID != 0 {
				b.winCreateMu.Lock()
				ch = b.winCreateWait[created.ReqID]
				delete(b.winCreateWait, created.ReqID)
				b.winCreateMu.Unlock()
			} else {
				b.winCreateMu.Lock()
				if len(b.winCreateWait) == 1 {
					for id, wch := range b.winCreateWait {
						ch = wch
						delete(b.winCreateWait, id)
					}
				}
				b.winCreateMu.Unlock()
				if ch == nil {
					b.initMu.Lock()
					ch = b.pendingWait[kind]
					delete(b.pendingWait, kind)
					b.initMu.Unlock()
				}
			}
			if ch != nil {
				ch <- rpcResult{kind: kind, payload: cp}
			} else if decErr == nil && created.Error == "" && created.WinID > 1 {
				// Late reply after caller timed out: close orphaned host window without blocking readLoop.
				orphanID := created.WinID
				go func() {
					_ = b.writeJSON(proto.MsgWindowOp, proto.WindowOp{WinID: orphanID, Kind: proto.WinOpClose})
				}()
			}
		case proto.MsgSurfaceEvent:
			if ev, err := proto.DecodeSurfaceEvent(payload); err == nil {
				if !b.pushIncoming(incomingMsg{kind: proto.MsgSurfaceEvent, surface: ev}) {
					return
				}
			}
		case proto.MsgStateReply:
			if rep, err := proto.DecodeStateReply(payload); err == nil {
				b.stateMu.Lock()
				ch := b.stateWait[rep.ReqID]
				delete(b.stateWait, rep.ReqID)
				b.stateMu.Unlock()
				if ch != nil {
					ch <- rep
				}
			}
		case proto.MsgFrameAck:
			if ack, err := proto.DecodeFrameAck(payload); err == nil {
				if ack.WinID <= 1 {
					b.releaseSHMSlot(ack.FrameSeq)
				}
				b.frameAckMu.Lock()
				w, hadWaiter := b.frameAckWait[ack.FrameSeq]
				delete(b.frameAckWait, ack.FrameSeq)
				wake := false
				if hadWaiter && w.winID <= 1 {
					if b.inFlight.Add(-1) < 0 {
						b.inFlight.Store(0)
					}
					wake = true
				}
				b.frameAckMu.Unlock()
				if wake {
					b.fireReadyWake()
				}
				if hadWaiter && w.ch != nil {
					w.ch <- ack
				}
			}
		case proto.MsgHostRPCReply:
			if !b.deliverHostRPCReply(payload) {
				return
			}
		case proto.MsgQuit:
			b.quitOnce.Do(func() {
				close(b.quitCh)
			})
			return
		default:
			cp := append([]byte(nil), payload...)
			if !b.pushIncoming(incomingMsg{kind: kind, payload: cp}) {
				return
			}
		}
	}
}

func (b *Backend) fireReadyWake() {
	if b == nil {
		return
	}
	b.readyMu.Lock()
	fn := b.readyWake
	b.readyWake = nil
	b.readyMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (b *Backend) lookupWindow(winID uint32) *remoteWindow {
	b.winMu.RLock()
	w := b.wins[winID]
	if w == nil && (winID == 0 || (winID == 1 && b.single != nil && b.single.id <= 1)) {
		w = b.single
	}
	b.winMu.RUnlock()
	return w
}

func (b *Backend) nextIncomingNonBlock() (incomingMsg, bool) {
	if b.hasPeek {
		msg := b.peek
		b.peek = incomingMsg{}
		b.hasPeek = false
		return msg, true
	}
	return b.popIncoming()
}

func canCoalesceScroll(cur proto.SurfaceEventMsg, nxt incomingMsg) bool {
	if nxt.kind != proto.MsgSurfaceEvent || nxt.surface.ReqID != 0 || nxt.surface.WinID != cur.WinID {
		return false
	}
	a := cur.Event
	b := nxt.surface.Event
	return b.Kind == driver.PointerScroll &&
		b.ScrollPhase == a.ScrollPhase &&
		b.Precise == a.Precise &&
		b.Momentum == a.Momentum &&
		b.Swipe == a.Swipe &&
		b.Mods == a.Mods
}

func (b *Backend) handleIncomingOrCoalesce(msg incomingMsg) {
	if msg.kind == proto.MsgSurfaceEvent && msg.surface.ReqID == 0 && msg.surface.Event.Kind == driver.PointerScroll {
		for {
			nxt, ok := b.nextIncomingNonBlock()
			if !ok {
				break
			}
			if !canCoalesceScroll(msg.surface, nxt) {
				b.peek = nxt
				b.hasPeek = true
				break
			}
			msg.surface.Event.DX += nxt.surface.Event.DX
			msg.surface.Event.DY += nxt.surface.Event.DY
			msg.surface.Event.X = nxt.surface.Event.X
			msg.surface.Event.Y = nxt.surface.Event.Y
			msg.surface.Event.Timestamp = nxt.surface.Event.Timestamp
			msg.surface.Event.TargetPresent = nxt.surface.Event.TargetPresent
			msg.surface.Event.RefreshPeriod = nxt.surface.Event.RefreshPeriod
		}
	}
	b.handleIncoming(msg)
}

func (b *Backend) handleIncoming(msg incomingMsg) {
	switch msg.kind {
	case proto.MsgWindowEvent:
		ev, err := proto.DecodeJSON[proto.WindowEvent](msg.payload)
		if err != nil {
			return
		}
		w := b.lookupWindow(ev.WinID)
		if w == nil {
			return
		}
		w.handleWindowEvent(ev)
	case proto.MsgSurfaceEvent:
		ev := msg.surface
		w := b.lookupWindow(ev.WinID)
		if w == nil {
			return
		}
		w.handleSurfaceEvent(ev)
	case proto.MsgDragDone:
		dd, err := proto.DecodeJSON[proto.DragDone](msg.payload)
		if err != nil {
			return
		}
		w := b.lookupWindow(dd.WinID)
		if w == nil {
			return
		}
		w.handleDragDone(dd)
	case proto.MsgMenuClick:
		mc, err := proto.DecodeJSON[proto.MenuClickMsg](msg.payload)
		if err != nil {
			return
		}
		b.handleMenuClick(mc)
	case proto.MsgAppEvent:
		ae, err := proto.DecodeJSON[proto.AppEventMsg](msg.payload)
		if err != nil {
			return
		}
		b.handleAppEvent(ae)
	case proto.MsgHostRPCReply:
		b.dispatchAsyncHostRPCReply(msg.payload)
	}
}

func (b *Backend) handleAppEvent(ae proto.AppEventMsg) {
	if ae.Dark != nil || ae.Prefs != nil || ae.UIFont != nil || ae.FontRendering != nil || ae.Displays != nil || ae.Scale > 0 {
		b.ackMu.Lock()
		if ae.Dark != nil {
			b.ack.Dark = *ae.Dark
		}
		if ae.Prefs != nil {
			b.ack.Prefs = *ae.Prefs
		}
		if ae.UIFont != nil {
			b.ack.UIFont = *ae.UIFont
		}
		if ae.FontRendering != nil {
			b.ack.FontRendering = *ae.FontRendering
		}
		if ae.Displays != nil {
			b.ack.Displays = append([]driver.Display(nil), ae.Displays...)
		}
		if ae.Scale > 0 {
			b.ack.Scale = ae.Scale
		}
		b.ackMu.Unlock()
	}
	if b.h == nil {
		return
	}
	switch ae.Kind {
	case "activated":
		b.h.Activated(ae.Bool)
	case "become_active":
		b.h.DidBecomeActive()
	case "resign_active":
		b.h.DidResignActive()
	case "open_urls":
		b.h.OpenURLs(ae.Strings)
	case "open_files":
		b.h.OpenFiles(ae.Strings)
	case "theme_changed":
		b.h.ThemeChanged()
	case "displays_changed":
		b.h.DisplaysChanged()
	case "locale_changed":
		b.h.LocaleChanged()
	case "power":
		b.h.PowerEvent(ae.Text)
	case "network":
		b.h.NetworkChanged(ae.Network)
	case "hotkey_pressed":
		b.h.HotkeyPressed(ae.Int)
	case "hotkey_bound":
		b.h.HotkeyBound(ae.Int, ae.Text)
	case "notification_clicked":
		b.h.NotificationClicked(ae.Text)
	case "memory_warning":
		b.h.MemoryWarning()
	case "terminating":
		b.h.Terminating()
	}
}

type remoteScreen struct{ b *Backend }

func (s remoteScreen) Displays() []driver.Display {
	ack := s.b.snapshotAck()
	if len(ack.Displays) > 0 {
		return append([]driver.Display(nil), ack.Displays...)
	}
	sc := ack.Scale
	if sc <= 0 {
		sc = 2
	}
	return []driver.Display{{
		ID:          1,
		Label:       "Live Display",
		Bounds:      driver.Rect{Width: 1920, Height: 1080},
		WorkArea:    driver.Rect{Width: 1920, Height: 1040},
		ScaleFactor: sc,
		Primary:     true,
	}}
}

func (s remoteScreen) CursorPoint() driver.Point {
	var pt driver.Point
	if rep, err := s.b.callRPC(proto.HostRPCReq{Op: "screen.cursor_point"}); err == nil && len(rep.Data) > 0 {
		_ = json.Unmarshal(rep.Data, &pt)
	}
	return pt
}

type remoteTheme struct{ b *Backend }

func (t remoteTheme) IsDark() bool { return t.b.snapshotAck().Dark }
func (t remoteTheme) SetSource(source string) {
	if rep, err := t.b.callRPC(proto.HostRPCReq{Op: "theme.set_source", Text: source}); err == nil {
		t.b.ackMu.Lock()
		t.b.ack.Dark = rep.Bool
		t.b.ackMu.Unlock()
	}
}
func (t remoteTheme) UIFont() string                      { return t.b.snapshotAck().UIFont }
func (t remoteTheme) FontRendering() driver.FontRendering { return t.b.snapshotAck().FontRendering }
func (t remoteTheme) Preferences() driver.Preferences     { return t.b.snapshotAck().Prefs }

func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	var id uint64
	for i := len("goroutine "); i < n; i++ {
		c := buf[i]
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}
