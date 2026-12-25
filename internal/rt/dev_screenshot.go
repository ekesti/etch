package rt

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	igpu "ekesti.dev/etch/internal/gpu"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

// ScreenshotCapture holds raw premultiplied RGBA8 pixels and metadata produced
// by either a non-live Surface or a --live devhost Host.
type ScreenshotCapture struct {
	RGBA    []byte
	Stride  int
	FullW   int
	FullH   int
	Scale   float32
	Backend string
	Seq     uint64
}

// ScreenshotDeps injects the surface/host pixel capture and optional L2 node
// bounds resolver into ExecuteScreenshot so --live and non-live share one
// canonical implementation.
type ScreenshotDeps struct {
	ResolveNodeBounds func(nodeID uint64) (ctl.Rect, error)
	CapturePixels     func(ctx context.Context, reqBackend string, scaleOverride float32) (ScreenshotCapture, error)
}

// ResolveNodeBoundsFromTreeJSON locates nodeID inside the JSON array returned
// by the L2 `tree` control command and returns its layout bounds in DIPs.
func ResolveNodeBoundsFromTreeJSON(treeJSON []byte, nodeID uint64) (ctl.Rect, error) {
	if len(treeJSON) == 0 {
		return ctl.Rect{}, errors.New("screenshot: empty tree response")
	}
	var nodes []struct {
		ID     uint64 `json:"id"`
		Bounds struct {
			X float32 `json:"x"`
			Y float32 `json:"y"`
			W float32 `json:"w"`
			H float32 `json:"h"`
		} `json:"bounds"`
	}
	if err := json.Unmarshal(treeJSON, &nodes); err != nil {
		return ctl.Rect{}, fmt.Errorf("screenshot: decode tree: %w", err)
	}
	for _, n := range nodes {
		if n.ID == nodeID {
			return ctl.Rect{X: n.Bounds.X, Y: n.Bounds.Y, W: n.Bounds.W, H: n.Bounds.H}, nil
		}
	}
	return ctl.Rect{}, fmt.Errorf("screenshot: node %d not found", nodeID)
}

// ExecuteScreenshot parses args/rawArgs, captures RGBA8 pixels via deps, applies
// any node/DIP/physical crop, encodes PNG, optionally writes -o, and returns
// the canonical ctl.ScreenshotResult.
func ExecuteScreenshot(ctx context.Context, args []string, rawArgs string, deps ScreenshotDeps) (ctl.ScreenshotResult, error) {
	if deps.CapturePixels == nil {
		return ctl.ScreenshotResult{}, errors.New("screenshot: capture backend unavailable")
	}
	req, err := ctl.ParseScreenshotArgs(args, rawArgs)
	if err != nil {
		return ctl.ScreenshotResult{}, err
	}

	var nodeBounds *ctl.Rect
	if req.NodeID > 0 {
		if deps.ResolveNodeBounds == nil {
			return ctl.ScreenshotResult{}, errors.New("screenshot: node tree unavailable for --node crop")
		}
		rect, nerr := deps.ResolveNodeBounds(req.NodeID)
		if nerr != nil {
			return ctl.ScreenshotResult{}, nerr
		}
		nodeBounds = &rect
	}

	capData, capErr := deps.CapturePixels(ctx, req.Backend, req.Scale)
	if capErr != nil {
		return ctl.ScreenshotResult{}, capErr
	}

	var cropPtr *[4]float32
	if req.Crop != nil {
		c := [4]float32{req.Crop.X, req.Crop.Y, req.Crop.W, req.Crop.H}
		cropPtr = &c
	}
	var nodeCrop *igpu.CropRect
	if nodeBounds != nil {
		nodeCrop = &igpu.CropRect{X: nodeBounds.X, Y: nodeBounds.Y, W: nodeBounds.W, H: nodeBounds.H}
	}
	cropPx, clampedCrop, err := igpu.ResolveCropRect(igpu.CropRequest{
		NodeID: req.NodeID,
		Pad:    req.Pad,
		Crop:   cropPtr,
		CropPx: req.CropPx,
	}, capData.FullW, capData.FullH, capData.Scale, nodeCrop)
	if err != nil {
		return ctl.ScreenshotResult{}, err
	}

	pngBytes, shaHex, encDur, err := igpu.EncodeScreenshotPNG(capData.RGBA, capData.Stride, capData.FullW, capData.FullH, cropPx)
	if err != nil {
		return ctl.ScreenshotResult{}, err
	}

	outPath := strings.TrimSpace(req.Out)
	if outPath != "" {
		if err := igpu.WriteScreenshotFile(outPath, pngBytes); err != nil {
			return ctl.ScreenshotResult{}, err
		}
	}

	res := ctl.ScreenshotResult{
		Path:       outPath,
		Bytes:      len(pngBytes),
		SHA256:     shaHex,
		Width:      cropPx.Dx(),
		Height:     cropPx.Dy(),
		FullWidth:  capData.FullW,
		FullHeight: capData.FullH,
		Scale:      capData.Scale,
		Backend:    capData.Backend,
		Format:     "png",
		FrameSeq:   capData.Seq,
		NodeID:     req.NodeID,
		EncodeMS:   float64(encDur) / float64(time.Millisecond),
	}
	if clampedCrop != nil {
		res.Crop = &ctl.Rect{X: clampedCrop.X, Y: clampedCrop.Y, W: clampedCrop.W, H: clampedCrop.H}
	}
	if req.Inline {
		res.PNGBase64 = base64.StdEncoding.EncodeToString(pngBytes)
	}
	return res, nil
}
