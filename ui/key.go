package ui

import (
	"fmt"
	"math"
	"reflect"
	"sync"
	"unsafe"
)

// Key scopes all child nodes, ui.Use/ui.UseState slots, animations,
// and ui.Presence calls within fn under key k relative to the active parent path.
func Key[K comparable](c *Ctx, k K, fn func()) {
	if fn == nil {
		return
	}
	if c == nil || c.v == nil || len(c.buildFrames) == 0 {
		fn()
		return
	}
	idx := len(c.buildFrames) - 1
	fr := &c.buildFrames[idx]
	prevHash := fr.pathHash
	prevDepth := fr.keyDepth
	prevKeyOrd := fr.keyOrd
	prevUseOrd := fr.useOrd
	prevMotionOrd := fr.motionOrd

	fr.pathHash = mixComparableHash(prevHash, k)
	fr.keyDepth = prevDepth + 1
	fr.keyOrd = 0
	fr.useOrd = 0
	fr.motionOrd = 0

	fn()

	fr = &c.buildFrames[idx]
	fr.pathHash = prevHash
	fr.keyDepth = prevDepth
	fr.keyOrd = prevKeyOrd
	fr.useOrd = prevUseOrd
	fr.motionOrd = prevMotionOrd
}

const (
	fnvOffset64 uint64 = 14695981039346656037
	fnvPrime64  uint64 = 1099511628211
)

func fnvMixByte(h uint64, b byte) uint64 {
	return (h ^ uint64(b)) * fnvPrime64
}

func fnvMixU32(h uint64, v uint32) uint64 {
	h = (h ^ uint64(byte(v))) * fnvPrime64
	h = (h ^ uint64(byte(v>>8))) * fnvPrime64
	h = (h ^ uint64(byte(v>>16))) * fnvPrime64
	h = (h ^ uint64(byte(v>>24))) * fnvPrime64
	return h
}

func fnvMixU64(h, v uint64) uint64 {
	for i := range 8 {
		h = (h ^ uint64(byte(v>>(8*i)))) * fnvPrime64
	}
	return h
}

func fnvMixStr(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * fnvPrime64
	}
	return h
}

type keyHashEntry struct {
	fn func(h uint64, p unsafe.Pointer) uint64
}

var keyHashCache sync.Map // map[reflect.Type]keyHashEntry

func keyHashFunc[K comparable]() func(h uint64, p unsafe.Pointer) uint64 {
	t := reflect.TypeFor[K]()
	if t == nil {
		return nil
	}
	if cached, ok := keyHashCache.Load(t); ok {
		return cached.(keyHashEntry).fn
	}
	fn := buildKeyHashFunc(t)
	keyHashCache.Store(t, keyHashEntry{fn: fn})
	return fn
}

func buildKeyHashFunc(t reflect.Type) func(h uint64, p unsafe.Pointer) uint64 {
	var fields []forEqField
	if !appendForEqFields(t, 0, &fields) {
		return nil
	}
	typeSig := fnvMixStr(fnvMixStr(fnvMixByte(fnvOffset64, 15), t.PkgPath()), t.Name())
	if len(fields) == 0 {
		return func(h uint64, _ unsafe.Pointer) uint64 {
			return fnvMixU64(h, typeSig)
		}
	}
	if len(fields) == 1 && fields[0].off == 0 {
		f := fields[0]
		switch f.kind {
		case forEqBytes:
			switch f.size {
			case 1:
				return func(h uint64, p unsafe.Pointer) uint64 {
					return fnvMixByte(fnvMixU64(h, typeSig), *(*byte)(p))
				}
			case 2:
				return func(h uint64, p unsafe.Pointer) uint64 {
					return fnvMixU32(fnvMixU64(h, typeSig), uint32(*(*uint16)(p)))
				}
			case 4:
				return func(h uint64, p unsafe.Pointer) uint64 {
					return fnvMixU32(fnvMixU64(h, typeSig), *(*uint32)(p))
				}
			case 8:
				return func(h uint64, p unsafe.Pointer) uint64 {
					return fnvMixU64(fnvMixU64(h, typeSig), *(*uint64)(p))
				}
			}
		case forEqString:
			return func(h uint64, p unsafe.Pointer) uint64 {
				return fnvMixStr(fnvMixU64(h, typeSig), *(*string)(p))
			}
		}
	}
	return func(h uint64, p unsafe.Pointer) uint64 {
		h = fnvMixU64(h, typeSig)
		for _, f := range fields {
			fp := unsafe.Add(p, f.off)
			switch f.kind {
			case forEqBytes:
				switch f.size {
				case 1:
					h = fnvMixByte(h, *(*byte)(fp))
				case 2:
					h = fnvMixU32(h, uint32(*(*uint16)(fp)))
				case 4:
					h = fnvMixU32(h, *(*uint32)(fp))
				case 8:
					h = fnvMixU64(h, *(*uint64)(fp))
				default:
					for _, b := range unsafe.Slice((*byte)(fp), f.size) {
						h = fnvMixByte(h, b)
					}
				}
			case forEqString:
				s := *(*string)(fp)
				h = fnvMixStr(fnvMixU32(h, uint32(len(s))), s)
			case forEqFloat32:
				h = fnvMixF32(h, *(*float32)(fp))
			case forEqFloat64:
				fv := *(*float64)(fp)
				if fv == 0 {
					h = fnvMixU64(h, 0)
				} else {
					h = fnvMixU64(h, math.Float64bits(fv))
				}
			case forEqComplex64:
				cv := *(*complex64)(fp)
				h = fnvMixF32(fnvMixF32(h, real(cv)), imag(cv))
			case forEqComplex128:
				cv := *(*complex128)(fp)
				r, im := real(cv), imag(cv)
				if r == 0 {
					h = fnvMixU64(h, 0)
				} else {
					h = fnvMixU64(h, math.Float64bits(r))
				}
				if im == 0 {
					h = fnvMixU64(h, 0)
				} else {
					h = fnvMixU64(h, math.Float64bits(im))
				}
			case forEqAny:
				h = mixAnyHash(h, *(*any)(fp))
			}
		}
		return h
	}
}

func mixAnyHash(h uint64, key any) uint64 {
	rt := reflect.TypeOf(key)
	if rt != nil {
		h = fnvMixByte(h, 15)
		h = fnvMixStr(h, rt.PkgPath())
		h = fnvMixStr(h, rt.Name())
		if rt.Kind() == reflect.Pointer {
			return fnvMixU64(h, uint64(reflect.ValueOf(key).Pointer()))
		}
	}
	if st, ok := key.(interface{ String() string }); ok {
		return fnvMixStr(h, st.String())
	}
	return fnvMixStr(h, fmt.Sprint(key))
}

func mixComparableHash[K comparable](base uint64, key K) uint64 {
	if base == 0 {
		base = fnvOffset64
	}
	switch p := any(&key).(type) {
	case *int:
		return fnvMixU64(fnvMixByte(base, 2), uint64(*p))
	case *string:
		return fnvMixStr(fnvMixByte(base, 1), *p)
	case *uint64:
		return fnvMixU64(fnvMixByte(base, 3), *p)
	case *int64:
		return fnvMixU64(fnvMixByte(base, 5), uint64(*p))
	case *uint32:
		return fnvMixU32(fnvMixByte(base, 10), *p)
	case *int32:
		return fnvMixU32(fnvMixByte(base, 6), uint32(*p))
	case *int16:
		return fnvMixU32(fnvMixByte(base, 7), uint32(uint16(*p)))
	case *int8:
		return fnvMixByte(fnvMixByte(base, 8), byte(*p))
	case *uint:
		return fnvMixU64(fnvMixByte(base, 9), uint64(*p))
	case *uint16:
		return fnvMixU32(fnvMixByte(base, 11), uint32(*p))
	case *uint8:
		return fnvMixByte(fnvMixByte(base, 12), *p)
	case *uintptr:
		return fnvMixU64(fnvMixByte(base, 13), uint64(*p))
	case *bool:
		if *p {
			return fnvMixByte(fnvMixByte(base, 14), 1)
		}
		return fnvMixByte(fnvMixByte(base, 14), 0)
	case *NodeKey:
		return fnvMixU64(fnvMixByte(base, 4), uint64(*p))
	default:
		return mixComparableHashSlow(base, key)
	}
}

//go:noinline
func mixComparableHashSlow[K comparable](base uint64, key K) uint64 {
	if hf := keyHashFunc[K](); hf != nil {
		return hf(base, unsafe.Pointer(&key))
	}
	return mixAnyHash(base, key)
}

func maskNodeKey(h uint64, keyed bool) NodeKey {
	if keyed {
		h &^= uint64(1) << 63
		if h == 0 {
			h = 1
		}
	} else {
		h |= uint64(1) << 63
	}
	return NodeKey(h)
}

func derivePathKey(pathHash uint64, kind uint8, ord uint32, keyed bool) NodeKey {
	return maskNodeKey(fnvMixU32(fnvMixByte(pathHash, kind), ord), keyed)
}

func derivePathSlotKey(pathHash uint64, domain uint8, ord uint32, keyed bool) NodeKey {
	return derivePathKey(pathHash, 0x80|domain, ord, keyed)
}

func deriveDuplicateSlotKey(nk NodeKey, occ uint32) NodeKey {
	return maskNodeKey(fnvMixU32(fnvMixByte(uint64(nk), 0x7f), occ), uint64(nk)&(uint64(1)<<63) == 0)
}

func derivePathComparableKey[K comparable](pathHash uint64, key K) NodeKey {
	return maskNodeKey(mixComparableHash(pathHash, key), true)
}
