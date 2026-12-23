//go:build darwin && !ios

package darwin

import (
	"fmt"
	"math"

	"ekesti.dev/etch/internal/os/driver"
)

type darwinOverlay struct {
	clipLayer    id // non-zero when HasClip; parent of contentLayer
	contentLayer id
}

func (o *darwinOverlay) removeAndRelease() {
	if o == nil {
		return
	}
	if o.contentLayer != 0 {
		send(o.contentLayer, "removeAllAnimations")
		send(o.contentLayer, "removeFromSuperlayer")
		release(o.contentLayer)
		o.contentLayer = 0
	}
	if o.clipLayer != 0 {
		send(o.clipLayer, "removeFromSuperlayer")
		release(o.clipLayer)
		o.clipLayer = 0
	}
}

func (s *surface) destroyOverlays() {
	if s == nil {
		return
	}
	if len(s.overlays) > 0 || s.overlayRoot != 0 {
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", 1)
		for k, ov := range s.overlays {
			ov.removeAndRelease()
			delete(s.overlays, k)
		}
		if s.overlayRoot != 0 {
			send(s.overlayRoot, "removeFromSuperlayer")
			release(s.overlayRoot)
			s.overlayRoot = 0
		}
		send(class("CATransaction"), "commit")
	}
}

func (s *surface) syncOverlayRootGeometry() {
	if s == nil || s.overlayRoot == 0 || s.view == 0 {
		return
	}
	msgSetRect(s.overlayRoot, sel("setFrame:"), msgRect(s.view, sel("bounds")))
	msgSetFloat(s.overlayRoot, sel("setContentsScale:"), s.scale())
}

// SyncOverlays lowers eligible idle leaf animations directly to CoreAnimation
// CALayer sublayers with CABasicAnimation so the GPU render loop can pause at ~0% CPU.
func (s *surface) SyncOverlays(layers []driver.OverlayLayer) bool {
	if s == nil || s.view == 0 {
		return len(layers) == 0
	}
	if len(layers) == 0 && len(s.overlays) == 0 && s.overlayRoot == 0 {
		return true
	}

	var accepted bool
	withPool(func() {
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", 1)
		defer send(class("CATransaction"), "commit")

		for k, ov := range s.overlays {
			ov.removeAndRelease()
			delete(s.overlays, k)
		}

		if len(layers) == 0 {
			accepted = true
			return
		}

		root := send(s.view, "layer")
		if root == 0 {
			return
		}
		if s.overlayRoot == 0 {
			olRoot := send(class("CALayer"), "layer")
			if olRoot == 0 {
				return
			}
			send(olRoot, "setGeometryFlipped:", 1)
			send(olRoot, "setAutoresizingMask:", caLayerWidthHeightSizable)
			msgSetFloat(olRoot, sel("setZPosition:"), 1000)
			send(root, "addSublayer:", uintptr(olRoot))
			s.overlayRoot = retain(olRoot)
		}
		s.syncOverlayRootGeometry()

		if s.overlays == nil {
			s.overlays = make(map[uint64]*darwinOverlay, len(layers))
		}

		scale := s.scale()
		if scale <= 0 {
			scale = 1
		}
		nowCA := caCurrentMediaTime()

		for i, ol := range layers {
			if _, dup := s.overlays[ol.ID]; dup {
				break
			}
			ov := &darwinOverlay{}
			parent := s.overlayRoot
			localX, localY := ol.Rect.X, ol.Rect.Y
			if ol.HasClip {
				cl := send(class("CALayer"), "layer")
				if cl == 0 {
					break
				}
				send(cl, "setGeometryFlipped:", 1)
				send(cl, "setMasksToBounds:", 1)
				msgSetRect(cl, sel("setFrame:"), NSRect{
					Origin: NSPoint{X: ol.ClipRect.X, Y: ol.ClipRect.Y},
					Size:   NSSize{Width: ol.ClipRect.W, Height: ol.ClipRect.H},
				})
				msgSetFloat(cl, sel("setCornerRadius:"), float64(ol.ClipRadius))
				msgSetFloat(cl, sel("setContentsScale:"), scale)
				msgSetFloat(cl, sel("setZPosition:"), float64(i))
				send(s.overlayRoot, "addSublayer:", uintptr(cl))
				ov.clipLayer = retain(cl)
				parent = ov.clipLayer
				localX -= ol.ClipRect.X
				localY -= ol.ClipRect.Y
			}

			layer := send(class("CALayer"), "layer")
			if layer == 0 {
				ov.removeAndRelease()
				break
			}
			anchorX := float64(ol.AnchorX)
			anchorY := float64(ol.AnchorY)
			msgSetPoint(layer, sel("setAnchorPoint:"), NSPoint{X: anchorX, Y: anchorY})
			msgSetRect(layer, sel("setFrame:"), NSRect{
				Origin: NSPoint{X: localX, Y: localY},
				Size:   NSSize{Width: ol.Rect.W, Height: ol.Rect.H},
			})
			msgSetFloat(layer, sel("setContentsScale:"), scale)
			msgSetFloat(layer, sel("setCornerRadius:"), float64(ol.CornerRadius))
			msgSetFloat(layer, sel("setZPosition:"), float64(i))
			msgSetFloat32(layer, sel("setOpacity:"), ol.Opacity)

			r, g, b, a := unpremulRGBA(ol.Color)
			nsc := msgColor(class("NSColor"), sel("colorWithSRGBRed:green:blue:alpha:"), r, g, b, a)
			if nsc != 0 {
				send(layer, "setBackgroundColor:", uintptr(send(nsc, "CGColor")))
			}

			send(parent, "addSublayer:", uintptr(layer))
			ov.contentLayer = retain(layer)

			for j, anim := range ol.Anims {
				keyPath := caAnimKeyPath(anim.Prop)
				if keyPath == "" {
					continue
				}
				ca := buildCABasicAnimation(keyPath, anim, nowCA)
				if ca != 0 {
					animKey := fmt.Sprintf("etch.ov.%d.%d", ol.ID, j)
					send(ov.contentLayer, "addAnimation:forKey:", uintptr(ca), uintptr(nsString(animKey)))
				}
			}
			s.overlays[ol.ID] = ov
		}
		accepted = len(s.overlays) == len(layers)
		if !accepted {
			for k, ov := range s.overlays {
				ov.removeAndRelease()
				delete(s.overlays, k)
			}
		}
	})
	return accepted
}

func buildCABasicAnimation(keyPath string, anim driver.OverlayAnim, nowCA float64) id {
	ca := send(class("CABasicAnimation"), "animationWithKeyPath:", uintptr(nsString(keyPath)))
	if ca == 0 {
		return 0
	}
	send(ca, "setFromValue:", uintptr(msgFloatID(class("NSNumber"), sel("numberWithDouble:"), float64(anim.From))))
	send(ca, "setToValue:", uintptr(msgFloatID(class("NSNumber"), sel("numberWithDouble:"), float64(anim.To))))

	durSec := anim.Duration.Seconds()
	if durSec <= 0 {
		durSec = 0.001
	}
	switch anim.Curve {
	case driver.OverlayCurveCosine:
		// 0.5 + 0.5*cos(2*pi*t/P) halves the period with ease-in-out cubic Bezier + autoreverse.
		msgSetFloat(ca, sel("setDuration:"), durSec/2)
		send(ca, "setAutoreverses:", 1)
		tf := msgTimingCurve(class("CAMediaTimingFunction"), sel("functionWithControlPoints::::"), 0.37, 0, 0.63, 1)
		if tf != 0 {
			send(ca, "setTimingFunction:", uintptr(tf))
		}
	case driver.OverlayCurveBezier:
		msgSetFloat(ca, sel("setDuration:"), durSec)
		send(ca, "setAutoreverses:", boolArg(anim.Autoreverse))
		tf := msgTimingCurve(class("CAMediaTimingFunction"), sel("functionWithControlPoints::::"), anim.Bezier[0], anim.Bezier[1], anim.Bezier[2], anim.Bezier[3])
		if tf != 0 {
			send(ca, "setTimingFunction:", uintptr(tf))
		}
	default:
		msgSetFloat(ca, sel("setDuration:"), durSec)
		send(ca, "setAutoreverses:", boolArg(anim.Autoreverse))
		tf := send(class("CAMediaTimingFunction"), "functionWithName:", uintptr(nsString("linear")))
		if tf != 0 {
			send(ca, "setTimingFunction:", uintptr(tf))
		}
	}

	if anim.Repeat < 0 {
		msgSetFloat32(ca, sel("setRepeatCount:"), math.MaxFloat32)
	} else if anim.Repeat > 0 {
		msgSetFloat32(ca, sel("setRepeatCount:"), float32(anim.Repeat+1))
	}

	elapsedSec := anim.Elapsed.Seconds()
	if elapsedSec > 0 {
		msgSetFloat(ca, sel("setBeginTime:"), nowCA-elapsedSec)
	} else {
		msgSetFloat(ca, sel("setBeginTime:"), nowCA)
	}
	send(ca, "setFillMode:", uintptr(nsString("both")))
	send(ca, "setRemovedOnCompletion:", 0)
	return ca
}

func caAnimKeyPath(p driver.OverlayProp) string {
	switch p {
	case driver.OverlayPropOpacity:
		return "opacity"
	case driver.OverlayPropTranslateX:
		return "transform.translation.x"
	case driver.OverlayPropTranslateY:
		return "transform.translation.y"
	case driver.OverlayPropScaleX:
		return "transform.scale.x"
	case driver.OverlayPropScaleY:
		return "transform.scale.y"
	case driver.OverlayPropScale:
		return "transform.scale"
	case driver.OverlayPropRotate:
		return "transform.rotation.z"
	default:
		return ""
	}
}

func unpremulRGBA(c [4]float32) (r, g, b, a float64) {
	a = min(max(float64(c[3]), 0), 1)
	if a <= 0 {
		return 0, 0, 0, 0
	}
	inv := 1.0 / a
	r = min(max(float64(c[0])*inv, 0), 1)
	g = min(max(float64(c[1])*inv, 0), 1)
	b = min(max(float64(c[2])*inv, 0), 1)
	return r, g, b, a
}
