package ctl

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
)

const (
	maxChainDepth      = 4
	defaultChainMS     = 15000
	maxChainTimeoutMS  = 120000
	defaultWaitUntilMS = 5000
	defaultPollMS      = 50
	minPollMS          = 10
)

func (s *Server) handleChain(_ []string, rawArgs string, depth int, observe bool, origin execOrigin) (any, error) {
	if depth >= maxChainDepth {
		return nil, fmt.Errorf("chain: nesting depth %d exceeds limit %d", depth, maxChainDepth)
	}
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		return nil, errors.New("usage: chain <json ChainSpec>")
	}
	var spec ChainSpec
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return nil, fmt.Errorf("chain: invalid JSON spec: %w", err)
	}
	if len(spec.Steps) == 0 {
		return nil, errors.New("chain: at least one step is required")
	}
	return s.runChain(spec, nil, depth+1, observe, origin)
}

func (s *Server) runChain(spec ChainSpec, trigCtx *TemplateContext, depth int, observe bool, origin execOrigin) (ChainResult, error) {
	if depth > maxChainDepth {
		return ChainResult{}, fmt.Errorf("chain: nesting depth %d exceeds limit %d", depth, maxChainDepth)
	}
	tStart := time.Now()
	stopOnErr := spec.StopOnErr == nil || *spec.StopOnErr
	timeoutMS := spec.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = defaultChainMS
	}
	if timeoutMS > maxChainTimeoutMS {
		timeoutMS = maxChainTimeoutMS
	}
	deadline := tStart.Add(time.Duration(timeoutMS) * time.Millisecond)

	var ctx TemplateContext
	if trigCtx != nil {
		ctx = *trigCtx
	}
	if len(spec.Vars) > 0 {
		merged := make(map[string]string, len(ctx.Vars)+len(spec.Vars))
		for k, v := range ctx.Vars {
			merged[k] = v
		}
		for k, v := range spec.Vars {
			merged[k] = v
		}
		ctx.Vars = merged
	}
	if ctx.Steps == nil {
		ctx.Steps = make(map[string]any, len(spec.Steps))
	}

	res := ChainResult{
		OK:    true,
		Steps: make([]ChainStepResult, 0, len(spec.Steps)),
	}

	for i, step := range spec.Steps {
		if time.Now().After(deadline) || s.closed.Load() {
			errMsg := "chain: deadline exceeded"
			if s.closed.Load() {
				errMsg = "chain: server closed"
			}
			res.OK = false
			res.Error = errMsg
			res.DurationMS = float64(time.Since(tStart).Microseconds()) / 1000.0
			return res, nil
		}

		evalRoot := map[string]any{
			"prev":    ctx.Prev,
			"steps":   ctx.Steps,
			"step":    ctx.Steps,
			"trigger": ctx.Trigger,
			"vars":    ctx.Vars,
			"frame":   ctx.Frame,
			"seq":     ctx.Seq,
			"rule":    ctx.RuleID,
			"hit":     ctx.Hit,
		}
		if step.If != "" {
			ok, err := EvalJSONPred(step.If, evalRoot)
			if err != nil {
				res.OK = false
				res.Failed++
				res.Error = fmt.Sprintf("step[%d] invalid if %q: %v", i, step.If, err)
				res.Steps = append(res.Steps, ChainStepResult{
					Index:  i,
					ID:     step.ID,
					Kind:   stepKind(step),
					Status: "error",
					Error:  res.Error,
				})
				res.DurationMS = float64(time.Since(tStart).Microseconds()) / 1000.0
				return res, nil
			}
			if !ok {
				res.Skipped++
				res.Steps = append(res.Steps, ChainStepResult{
					Index:  i,
					ID:     step.ID,
					Kind:   stepKind(step),
					Cmd:    step.Cmd,
					Status: "skipped",
					OK:     true,
				})
				continue
			}
		}
		if step.Unless != "" {
			ok, err := EvalJSONPred(step.Unless, evalRoot)
			if err != nil {
				res.OK = false
				res.Failed++
				res.Error = fmt.Sprintf("step[%d] invalid unless %q: %v", i, step.Unless, err)
				res.Steps = append(res.Steps, ChainStepResult{
					Index:  i,
					ID:     step.ID,
					Kind:   stepKind(step),
					Status: "error",
					Error:  res.Error,
				})
				res.DurationMS = float64(time.Since(tStart).Microseconds()) / 1000.0
				return res, nil
			}
			if ok {
				res.Skipped++
				res.Steps = append(res.Steps, ChainStepResult{
					Index:  i,
					ID:     step.ID,
					Kind:   stepKind(step),
					Cmd:    step.Cmd,
					Status: "skipped",
					OK:     true,
				})
				continue
			}
		}

		res.Executed++
		stepRes, stepVal := s.execChainStep(i, step, ctx, deadline, depth, observe, origin)
		res.Steps = append(res.Steps, stepRes)
		ctx.Prev = stepVal
		ctx.Steps[strconv.Itoa(i)] = stepVal
		if step.ID != "" {
			ctx.Steps[step.ID] = stepVal
		}

		if stepRes.OK {
			res.Succeeded++
			continue
		}
		res.Failed++
		cont := strings.EqualFold(step.OnError, "continue") || !stopOnErr
		if !cont {
			res.OK = false
			res.Error = stepRes.Error
			break
		}
		res.OK = false
		if res.Error == "" {
			res.Error = stepRes.Error
		}
	}

	res.DurationMS = float64(time.Since(tStart).Microseconds()) / 1000.0
	return res, nil
}

func stepKind(st ChainStep) string {
	switch {
	case st.WaitMS > 0:
		return "wait"
	case st.WaitFrames > 0:
		return "wait_frames"
	case st.WaitIdleMS > 0:
		return "wait_idle"
	case st.WaitUntil != nil:
		return "wait_until"
	default:
		return "cmd"
	}
}

func (s *Server) execChainStep(idx int, step ChainStep, ctx TemplateContext, chainDeadline time.Time, depth int, observe bool, origin execOrigin) (ChainStepResult, any) {
	t0 := time.Now()
	kind := stepKind(step)
	out := ChainStepResult{
		Index: idx,
		ID:    step.ID,
		Kind:  kind,
	}

	finishOK := func(data any) (ChainStepResult, any) {
		raw, _ := json.Marshal(data, ctlJSONOptions)
		out.Status = "ok"
		out.OK = true
		out.Data = jsontext.Value(raw)
		out.DurationMS = float64(time.Since(t0).Microseconds()) / 1000.0
		return out, buildStepContextVal(true, "", out.Data)
	}
	finishErr := func(msg string, raw jsontext.Value) (ChainStepResult, any) {
		out.Status = "error"
		out.OK = false
		out.Error = msg
		out.Data = raw
		out.DurationMS = float64(time.Since(t0).Microseconds()) / 1000.0
		return out, buildStepContextVal(false, msg, raw)
	}

	switch kind {
	case "wait":
		d := time.Duration(step.WaitMS) * time.Millisecond
		rem := time.Until(chainDeadline)
		if rem <= 0 {
			return finishErr("chain deadline exceeded before wait", nil)
		}
		if d > rem {
			if err := s.sleepUntil(chainDeadline); err != nil {
				return finishErr(err.Error(), nil)
			}
			return finishErr("wait interrupted by chain timeout", nil)
		}
		if err := s.sleepCancellable(d); err != nil {
			return finishErr(err.Error(), nil)
		}
		waitedMS := float64(time.Since(t0).Microseconds()) / 1000.0
		return finishOK(map[string]any{"waited_ms": waitedMS})

	case "wait_frames":
		frames, err := s.waitForFrames(step.WaitFrames, chainDeadline)
		if err != nil {
			return finishErr(err.Error(), nil)
		}
		return finishOK(map[string]any{"waited_frames": frames})

	case "wait_idle":
		stepDeadline := t0.Add(time.Duration(step.WaitIdleMS) * time.Millisecond)
		if chainDeadline.Before(stepDeadline) {
			stepDeadline = chainDeadline
		}
		return s.execWaitUntil(out, &WaitUntilSpec{
			Cmd:        CmdAudit + " idle",
			Predicate:  "idle == true",
			TimeoutMS:  step.WaitIdleMS,
			IntervalMS: 40,
		}, ctx, stepDeadline, depth, origin, t0)

	case "wait_until":
		ms := step.WaitUntil.TimeoutMS
		if ms <= 0 {
			ms = defaultWaitUntilMS
		}
		stepDeadline := t0.Add(time.Duration(ms) * time.Millisecond)
		if chainDeadline.Before(stepDeadline) {
			stepDeadline = chainDeadline
		}
		return s.execWaitUntil(out, step.WaitUntil, ctx, stepDeadline, depth, origin, t0)

	default:
		cmdLine := strings.TrimSpace(ExpandTemplate(step.Cmd, ctx))
		out.Cmd = cmdLine
		if cmdLine == "" {
			return finishErr("empty command", nil)
		}
		resp := s.execLineWithOrigin(cmdLine, depth, observe, origin)
		if !resp.OK {
			msg := resp.Error
			if msg == "" {
				msg = fmt.Sprintf("command %q failed", cmdLine)
			}
			return finishErr(msg, resp.Data)
		}
		if fields := strings.Fields(cmdLine); len(fields) > 0 && strings.EqualFold(fields[0], CmdChain) {
			var nested ChainResult
			if uerr := json.Unmarshal(resp.Data, &nested); uerr == nil && !nested.OK {
				msg := nested.Error
				if msg == "" {
					msg = "nested chain failed"
				}
				return finishErr(msg, resp.Data)
			}
		}
		out.Status = "ok"
		out.OK = true
		out.Data = resp.Data
		out.DurationMS = float64(time.Since(t0).Microseconds()) / 1000.0
		return out, buildStepContextVal(true, "", resp.Data)
	}
}

func (s *Server) execWaitUntil(out ChainStepResult, spec *WaitUntilSpec, ctx TemplateContext, deadline time.Time, depth int, origin execOrigin, t0 time.Time) (ChainStepResult, any) {
	cmdLine := strings.TrimSpace(ExpandTemplate(spec.Cmd, ctx))
	out.Cmd = cmdLine
	pred, err := CompileJSONPred(spec.Predicate)
	if err != nil {
		out.Status = "error"
		out.Error = fmt.Sprintf("invalid wait_until predicate: %v", err)
		out.DurationMS = float64(time.Since(t0).Microseconds()) / 1000.0
		return out, buildStepContextVal(false, out.Error, nil)
	}
	interval := spec.IntervalMS
	if interval <= 0 {
		interval = defaultPollMS
	}
	if interval < minPollMS {
		interval = minPollMS
	}
	pollDur := time.Duration(interval) * time.Millisecond

	var lastData jsontext.Value
	var lastErr string
	for {
		resp := s.execLineWithOrigin(cmdLine, depth, false, origin)
		lastData = resp.Data
		lastErr = resp.Error
		if resp.OK {
			var decoded any
			if len(resp.Data) > 0 {
				_ = json.Unmarshal(resp.Data, &decoded)
			}
			if pred.Eval(decoded) {
				out.Status = "ok"
				out.OK = true
				out.Data = resp.Data
				out.DurationMS = float64(time.Since(t0).Microseconds()) / 1000.0
				return out, buildStepContextVal(true, "", resp.Data)
			}
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			msg := fmt.Sprintf("wait_until %q timed out (%s)", spec.Predicate, cmdLine)
			if lastErr != "" && len(lastData) == 0 {
				msg = fmt.Sprintf("%s: last error: %s", msg, lastErr)
			}
			out.Status = "error"
			out.Error = msg
			out.Data = lastData
			out.DurationMS = float64(time.Since(t0).Microseconds()) / 1000.0
			return out, buildStepContextVal(false, msg, lastData)
		}
		sleep := min(pollDur, rem)
		if serr := s.sleepCancellable(sleep); serr != nil {
			out.Status = "error"
			out.Error = serr.Error()
			out.Data = lastData
			out.DurationMS = float64(time.Since(t0).Microseconds()) / 1000.0
			return out, buildStepContextVal(false, out.Error, lastData)
		}
	}
}

func (s *Server) waitForFrames(target int, deadline time.Time) (int, error) {
	if target <= 0 {
		return 0, nil
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return 0, errors.New("wait_frames: deadline exceeded")
	}

	if s.rec != nil {
		var seen atomic.Int32
		doneCh := make(chan struct{})
		var closeOnce sync.Once
		unsub := s.rec.Observe(probe.EventObserver{
			Mask: probe.MaskOff,
			OnFrame: func(_ probe.FrameRecord) {
				if int(seen.Add(1)) >= target {
					closeOnce.Do(func() { close(doneCh) })
				}
			},
		})
		defer unsub()

		timer := time.NewTimer(rem)
		defer timer.Stop()
		select {
		case <-doneCh:
			return target, nil
		case <-s.done:
			return int(seen.Load()), errors.New("wait_frames: server closed")
		case <-timer.C:
			return int(seen.Load()), fmt.Errorf("wait_frames: timed out after %d/%d frames", seen.Load(), target)
		}
	}

	// Host/aggregating mode without local probe.Recorder: listen on NotifyHostFrame
	// and also poll status as a low-overhead fallback.
	startSeq := s.hostFrameSeq.Load()
	goalSeq := startSeq + uint64(target)
	startUpFrames, hasUp := s.pollUpstreamFrames()

	wakeCh := make(chan struct{}, 1)
	unsub := s.registerFrameWaiter(wakeCh)
	defer unsub()

	timer := time.NewTimer(rem)
	defer timer.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		curSeq := s.hostFrameSeq.Load()
		if curSeq >= goalSeq {
			return target, nil
		}
		select {
		case <-wakeCh:
		case <-ticker.C:
			if hasUp {
				if curUp, ok := s.pollUpstreamFrames(); ok && curUp >= startUpFrames+uint64(target) {
					return target, nil
				}
			}
		case <-s.done:
			return int(s.hostFrameSeq.Load() - startSeq), errors.New("wait_frames: server closed")
		case <-timer.C:
			return int(s.hostFrameSeq.Load() - startSeq), fmt.Errorf("wait_frames: timed out waiting for %d frames", target)
		}
	}
}

func (s *Server) pollUpstreamFrames() (uint64, bool) {
	if s.fallback == nil {
		return 0, false
	}
	resp, handled, err := s.fallback("status")
	if err != nil || !handled || !resp.OK || len(resp.Data) == 0 {
		return 0, false
	}
	var st struct {
		Frames uint64 `json:"frames"`
	}
	if err := json.Unmarshal(resp.Data, &st); err != nil {
		return 0, false
	}
	return st.Frames, true
}

func (s *Server) sleepCancellable(d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-s.done:
		return errors.New("chain: server closed")
	case <-timer.C:
		return nil
	}
}

func (s *Server) sleepUntil(deadline time.Time) error {
	return s.sleepCancellable(time.Until(deadline))
}

func buildStepContextVal(ok bool, errMsg string, raw jsontext.Value) map[string]any {
	m := map[string]any{
		"ok":    ok,
		"error": errMsg,
	}
	if len(raw) > 0 {
		var v any
		if err := json.Unmarshal(raw, &v); err == nil {
			if inner, isMap := v.(map[string]any); isMap {
				for k, val := range inner {
					if k == "ok" || k == "error" {
						continue
					}
					m[k] = val
				}
				// Also preserve exact ok field from command JSON if present (e.g. audit-parity)
				if innerOK, hasOK := inner["ok"]; hasOK {
					m["ok"] = innerOK
				}
			} else {
				m["data"] = v
			}
		}
	}
	return m
}
