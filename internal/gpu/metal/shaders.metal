#include <metal_stdlib>
using namespace metal;

// Etch Unified MSL 3.0 Shader — ABI matched to internal/gfx/scene/abi.go.

constant uint KIND_RECT      = 0u;
constant uint KIND_GRADIENT  = 1u;
constant uint KIND_SHADOW    = 2u;
constant uint KIND_GLYPH     = 3u;
constant uint KIND_BEZIER    = 4u;
constant uint KIND_GLYPH_RUN = 5u;
constant uint KIND_CURVE     = 6u;
constant uint KIND_IMAGE     = 7u;
constant uint KIND_BACKDROP  = 9u;

constant uint FLAG_OPAQUE_RECT    = 1u << 0;
constant uint FLAG_PARAM_COLOR    = 1u << 1;
constant uint FLAG_COLOR_EMOJI    = 1u << 2;
constant uint FLAG_SQUIRCLE       = 1u << 3;
constant uint FLAG_BEVEL          = 1u << 4;
constant uint FLAG_RADII4_PACKED  = 1u << 5;
constant uint FLAG_INSET_SHADOW   = 1u << 6;
constant uint FLAG_BORDER_DASHED  = 1u << 7;
constant uint FLAG_CURVE_EVENODD  = 1u << 12;
constant uint FLAG_SUBPIXEL       = 1u << 13;
constant uint FLAG_FILTER_NEAREST = 1u << 14;
constant uint FLAG_EXTERNAL_TEX   = 1u << 15;

constant uint CLIP_FLAG_SQUIRCLE  = 1u << 0;
constant uint CLIP_FLAG_BEVEL     = 1u << 1;
constant uint CLIP_FLAG_UNIFORM   = 1u << 2;
constant uint CLIP_FLAG_AXIS_RECT = 1u << 3;

constant uint SCENE_FLAG_HAS_AXIS_CLIP = 1u << 0;
constant uint SCENE_FLAG_DIRTY_EMPTY   = 1u << 1;

constant uint CULL_DOMAIN_VIEWPORT_DIRTY = 0u;
constant uint CULL_DOMAIN_TARGET_ROI     = 1u;
constant uint CULL_DOMAIN_NONE           = 2u;

constant uint MASK_ALPHA          = 1u;
constant uint MASK_LUMINANCE      = 2u;
constant uint MASK_INVERTED_ALPHA = 3u;

constant uint TEX_FLAG_A8         = 1u << 1;
constant uint TEX_FLAG_NV12       = 1u << 2;
constant uint TEX_FLAG_BT601      = 1u << 3;
constant uint TEX_FLAG_BT2020     = 1u << 4;
constant uint TEX_FLAG_FULL_RANGE = 1u << 5;
constant uint TEX_FLAG_I420       = 1u << 6;

constant float SLUG_EARLY_BREAK_PAD = 1.5f;
constant float SLUG_BAND_BBOX_EPS   = 1e-3f;

struct Item {
    float4 geom, color0, param;
    uint   kind;
    int    clipIdx;
    float  extra0;
    uint   xfFlags;
};

struct ParamEntry { float4 color, scalars; };

struct CullBounds {
    float lx0, ly0, lx1, ly1;
    uint  xfFlags, glyphCount, spanId, psoBucket;
};

struct TransformGPU {
    float4 H[3], InvH[3];
    uint   isPersp, isAxisAligned;
    float  invScaleMax;
    uint   frontFacing;
};

struct ClipNode {
    float4 rect, radii;
    int    parentIdx;
    uint   xfIdx, flags, pad0;
};

struct GlyphInst   { short dxQ4, dyQ4; ushort metricIdx, flags; };
struct GlyphMetric { float u0, v0, du, dv, w, h; uint page, atlasKind; };

struct BrushGPU {
    uint   kind, flags;
    float2 p0, p1;
    float  color0[4], color1[4], stops[2];
};

struct GradientStopGPU { float4 color; float offset; float pad[3]; };
struct CurveSegGPU     { float2 p0, p1, p2, pad; };
struct CurveBandGPU    { uint start, count; };
struct CurveShapeGPU   { float4 bbox; uint hBandStart, vBandStart, segStart, counts; };

static_assert(sizeof(Item) == 64, "Item 64B");
static_assert(sizeof(ParamEntry) == 32, "ParamEntry 32B");
static_assert(sizeof(CullBounds) == 32, "CullBounds 32B");
static_assert(sizeof(TransformGPU) == 112, "TransformGPU 112B");
static_assert(sizeof(ClipNode) == 48, "ClipNode 48B");
static_assert(sizeof(GlyphInst) == 8, "GlyphInst 8B");
static_assert(sizeof(GlyphMetric) == 32, "GlyphMetric 32B");
static_assert(sizeof(BrushGPU) == 64, "BrushGPU 64B");
static_assert(sizeof(GradientStopGPU) == 32, "GradientStopGPU 32B");
static_assert(sizeof(CurveSegGPU) == 32, "CurveSegGPU 32B");
static_assert(sizeof(CurveBandGPU) == 8, "CurveBandGPU 8B");
static_assert(sizeof(CurveShapeGPU) == 32, "CurveShapeGPU 32B");
static_assert(__builtin_offsetof(BrushGPU, color0) == 24, "BrushGPU.color0 offset");

struct FrameUniforms {
    uint  itemCount, spanCount;
    float vpW, vpH, scale;
    uint  dirtyRectCount, pad0, chunkCount;
    float originX, originY, targetW, targetH, dstOffX, dstOffY;
    uint  backdropCount, sceneFlags;
};

struct SpanDescGPU      { uint firstItem, itemCount, chunkStart, chunkCount; float4 cullRect; };
struct SpanChunkGPU     { uint firstItem, itemCount, spanIdx, cullDomain; };
static_assert(sizeof(SpanDescGPU) == 32, "SpanDescGPU 32B");
static_assert(sizeof(SpanChunkGPU) == 16, "SpanChunkGPU 16B");
struct IndirectDrawArgs { uint vertexCount, instanceCount, vertexStart, baseInstance; };
struct TexMeta          { uint texIdx, uvTexIdx, flags, pad; float4 roiRect; };
struct TexTable         { array<texture2d<half>, 64> maskPages; array<texture2d<half>, 64> shapePages; array<texture2d<half>, 64> colorPages; array<texture2d<half>, 48> boundTexs; };

struct GroupOpUniforms {
    float4 rect, atlasRect, maskRect, colorFilter;
    float  vpW, vpH, alpha;
    uint   blendMode, maskMode, dstSlot, srcSlot, maskSlot;
    float  scratchW, scratchH, effectPad, pad0;
};

struct ClearUniforms { float4 rectDIP, color; float vpW, vpH, pad0, pad1; };
struct BlurParams {
    int2   roiOriginPx, srcSizePx, dstSizePx;
    float  radiusPx, progStartFrac;
    float4 copyROI;
    float4 layerBounds;
    float2 progDir;
    float2 sigmaScaleXY;
};
static_assert(sizeof(BlurParams) == 80, "BlurParams 80B");

constexpr sampler kLinSampler(coord::normalized, address::clamp_to_edge, filter::linear);
constexpr sampler kNearSampler(coord::normalized, address::clamp_to_edge, filter::nearest);

static inline float3 xform_fwd(const device TransformGPU& xf, float2 p) {
    return float3(xf.H[0].x * p.x + xf.H[0].y * p.y + xf.H[0].w,
                  xf.H[1].x * p.x + xf.H[1].y * p.y + xf.H[1].w,
                  xf.H[2].x * p.x + xf.H[2].y * p.y + xf.H[2].w);
}

static inline float2 xform_inv(const device TransformGPU& xf, float2 sp) {
    if (xf.isAxisAligned != 0u) {
        return float2(xf.InvH[0].x * sp.x + xf.InvH[0].w, xf.InvH[1].y * sp.y + xf.InvH[1].w);
    }
    float wx = xf.InvH[0].x * sp.x + xf.InvH[0].y * sp.y + xf.InvH[0].w;
    float wy = xf.InvH[1].x * sp.x + xf.InvH[1].y * sp.y + xf.InvH[1].w;
    float ww = xf.InvH[2].x * sp.x + xf.InvH[2].y * sp.y + xf.InvH[2].w;
    return (xf.isPersp != 0u) ? (float2(wx, wy) / max(ww, 1e-5f)) : float2(wx, wy);
}

static inline float4 unpack_radii4(float extra0, uint flags) {
    if ((flags & FLAG_RADII4_PACKED) == 0u) return float4(max(extra0, 0.0f));
    uint rp = as_type<uint>(extra0);
    return float4(float(rp & 0xFFu), float((rp >> 8u) & 0xFFu), float((rp >> 16u) & 0xFFu), float((rp >> 24u) & 0xFFu));
}

static inline float sd_rounded_box(float2 p, float2 b, float r) {
    float rr = min(max(r, 0.0f), min(b.x, b.y));
    float2 q = abs(p) - b + rr;
    return length(max(q, 0.0f)) + min(max(q.x, q.y), 0.0f) - rr;
}

static inline float sd_rounded_box4_ext(float2 p, float2 b, float4 r, bool isSquircle, bool isBevel) {
    float2 rx = (p.x >= 0.0f) ? r.yz : r.xw;
    float mmin = min(b.x, b.y);
    float rad = clamp((p.y >= 0.0f) ? rx.y : rx.x, 0.0f, mmin);
    if (rad <= 0.001f) {
        float2 q0 = abs(p) - b;
        return length(max(q0, 0.0f)) + min(max(q0.x, q0.y), 0.0f);
    }
    if (isBevel) {
        float2 q = abs(p) - b + rad;
        float2 m = max(q, 0.0f);
        if (q.x > 0.0f && q.y > 0.0f) return (m.x + m.y - rad) * 0.70710678f;
        return length(m) + min(max(q.x, q.y), 0.0f) - rad;
    }
    if (isSquircle) {
        float s = min(rad * 1.528665f, mmin);
        float2 q = abs(p) - b + s;
        if (q.x > 0.0f && q.y > 0.0f) {
            float t = s / rad;
            if (t <= 1.0005f) return length(q) - s;
            float invN = -log2(1.0f - 0.29289322f / t);
            float n = 1.0f / invN;
            float2 u = q / s;
            float g = pow(pow(u.x, n) + pow(u.y, n), invN);
            float2 ug = u / g;
            float nm1 = n - 1.0f;
            float2 grad = float2(pow(ug.x, nm1), pow(ug.y, nm1));
            float denom = mix(1.0f, length(grad), min(g, 1.0f));
            return (g - 1.0f) * s / max(denom, 1e-4f);
        }
        return length(max(q, 0.0f)) + min(max(q.x, q.y), 0.0f) - s;
    }
    float2 q = abs(p) - b + rad;
    return length(max(q, 0.0f)) + min(max(q.x, q.y), 0.0f) - rad;
}

static inline float eval_rect_sdf(float2 p, float2 hs, float extra0, uint flags) {
    if ((flags & (FLAG_RADII4_PACKED | FLAG_SQUIRCLE | FLAG_BEVEL)) == 0u) {
        if (extra0 <= 0.0f) {
            float2 q = abs(p) - hs;
            return max(q.x, q.y);
        }
        return sd_rounded_box(p, hs, extra0);
    }
    return sd_rounded_box4_ext(p, hs, unpack_radii4(extra0, flags), (flags & FLAG_SQUIRCLE) != 0u, (flags & FLAG_BEVEL) != 0u);
}

static inline float erf_approx(float x) {
    float s = sign(x); x = fabs(x);
    float t = 1.0f / (1.0f + 0.3275911f * x);
    float y = 1.0f - (((((1.061405429f*t - 1.453152027f)*t + 1.421413741f)*t - 0.284496736f)*t + 0.254829592f)*t) * exp(-x*x);
    return s * y;
}

static inline float eval_shadow_gauss(float d, float blur, float pxPerDIP) {
    float sigma = max(blur * 0.5f, 0.5f / max(pxPerDIP, 1e-4f));
    return 0.5f * (1.0f - erf_approx(d / (sigma * 1.41421356237f)));
}

static inline half eval_box_shadow_item(float2 px, Item it, uint flags, float pxPerDIP) {
    float blur = max(it.param.x, 0.0f), spread = it.param.y, rad = max(it.param.z, 0.0f);
    float2 hs = it.geom.zw * 0.5f, p = (px - it.geom.xy) - hs;
    if ((flags & (FLAG_INSET_SHADOW | FLAG_RADII4_PACKED | FLAG_SQUIRCLE | FLAG_BEVEL)) == 0u) {
        float2 b = max(hs + spread, 0.0f);
        if (b.x <= 0.0f || b.y <= 0.0f) return half(0.0h);
        float rr = max(rad + spread * 0.5f, 0.0f);
        return half(eval_shadow_gauss(sd_rounded_box(p, b, rr), blur, pxPerDIP));
    }
    bool isInset = (flags & FLAG_INSET_SHADOW) != 0u;
    bool isSquircle = (flags & FLAG_SQUIRCLE) != 0u;
    bool isBevel = (flags & FLAG_BEVEL) != 0u;
    bool hasR4 = (flags & FLAG_RADII4_PACKED) != 0u;
    float2 b = isInset ? max(hs - spread, 0.0f) : max(hs + spread, 0.0f);
    float4 baseR4 = hasR4 ? unpack_radii4(it.extra0, flags) : float4(rad);
    float4 sRadii = isInset ? max(baseR4 - spread, 0.0f) : max(baseR4 + spread * 0.5f, 0.0f);
    if (isInset) {
        float dBox = (hasR4 || isSquircle || isBevel) ? sd_rounded_box4_ext(p, hs, baseR4, isSquircle, isBevel) : sd_rounded_box(p, hs, rad);
        half covOut = saturate(half(0.5f - dBox * pxPerDIP));
        if (covOut <= half(0.0h)) return half(0.0h);
        float dIn = max(hs.x, hs.y);
        if (b.x > 0.0f && b.y > 0.0f) {
            dIn = (hasR4 || isSquircle || isBevel)
                ? sd_rounded_box4_ext(p, b, sRadii, isSquircle, isBevel)
                : sd_rounded_box(p, b, sRadii.x);
        }
        return covOut * half(1.0f - eval_shadow_gauss(dIn, blur, pxPerDIP));
    }
    if (b.x <= 0.0f || b.y <= 0.0f) return half(0.0h);
    float d = sd_rounded_box4_ext(p, b, sRadii, isSquircle, isBevel);
    return half(eval_shadow_gauss(d, blur, pxPerDIP));
}

static inline float sd_quad_bezier(float2 pos, float2 A, float2 B, float2 C) {
    float2 a = B - A, b = A - 2.0f * B + C, c = a * 2.0f, d = A - pos;
    float bb = dot(b, b);
    if (bb < 1e-6f) {
        float2 ac = C - A;
        float len2 = dot(ac, ac);
        float t = (len2 > 1e-12f) ? clamp(dot(pos - A, ac) / len2, 0.0f, 1.0f) : 0.0f;
        return length((A + ac * t) - pos);
    }
    float kk = 1.0f / bb;
    float kx = kk * dot(a, b), ky = kk * (2.0f * dot(a, a) + dot(d, b)) / 3.0f, kz = kk * dot(d, a);
    float p = ky - kx * kx, q = kx * (2.0f * kx * kx - 3.0f * ky) + kz, h = q * q + 4.0f * p * p * p;
    float res;
    if (h >= 0.0f) {
        h = sqrt(h);
        float2 x = (float2(h, -h) - q) * 0.5f;
        float2 uv = sign(x) * pow(abs(x), float2(1.0f / 3.0f));
        float t = clamp(uv.x + uv.y - kx, 0.0f, 1.0f);
        float2 v = d + (c + b * t) * t;
        res = dot(v, v);
    } else {
        float z = sqrt(-p), v = acos(clamp(q / (p * z * 2.0f), -1.0f, 1.0f)) / 3.0f;
        float m = cos(v), n = sin(v) * 1.732050808f;
        float3 t = clamp(float3(m + m, -n - m, n - m) * z - kx, 0.0f, 1.0f);
        float2 d1 = d + (c + b * t.x) * t.x, d2 = d + (c + b * t.y) * t.y;
        res = min(dot(d1, d1), dot(d2, d2));
    }
    return sqrt(res);
}

// ---- Slug 16x16 H/V Banded Curve Evaluator (-1.5*invPx + 1e-3 bbox eps) ----

static inline bool solve_quad_roots(float y0, float y1, float y2, uint mask, thread float &t1, thread float &t2) {
    float disc2 = y1 * y1 - y0 * y2;
    if (mask == 3u && disc2 <= 0.0f) return false;
    float a = y0 - 2.0f * y1 + y2, b = y0 - y1, c = y0, disc = sqrt(max(disc2, 0.0f));
    if (b >= 0.0f) {
        float denom = b + disc;
        t1 = (denom > 1e-20f) ? clamp(c / denom, 0.0f, 1.0f) : 0.0f;
        t2 = (fabs(a) > 1e-20f) ? clamp(denom / a, 0.0f, 1.0f) : t1;
    } else {
        float denom = b - disc;
        t2 = (denom < -1e-20f) ? clamp(c / denom, 0.0f, 1.0f) : 0.0f;
        t1 = (fabs(a) > 1e-20f) ? clamp(denom / a, 0.0f, 1.0f) : t2;
    }
    return true;
}

static inline float eval_curve_sample(float2 q, float px_per_unit, bool even_odd, CurveShapeGPU shape,
                                      const device CurveSegGPU* segs, const device CurveBandGPU* bands,
                                      const device uint* indices) {
    uint h_count = shape.counts & 0xffu, v_count = (shape.counts >> 8u) & 0xffu;
    float4 bbox = shape.bbox;
    float eb = SLUG_EARLY_BREAK_PAD / max(px_per_unit, 1e-4f);
    float w_h = 0.0f, min_dh = 1e6f, w_v = 0.0f, min_dv = 1e6f;

    if (h_count > 0u && q.y >= bbox.y - SLUG_BAND_BBOX_EPS && q.y <= bbox.w + SLUG_BAND_BBOX_EPS) {
        int hb = clamp(int(floor((q.y - bbox.y) / max(bbox.w - bbox.y, 1e-6f) * float(h_count))), 0, int(h_count) - 1);
        CurveBandGPU band = bands[shape.hBandStart + uint(hb)];
        for (uint i = 0u; i < band.count; i++) {
            CurveSegGPU s = segs[indices[band.start + i]];
            float2 p0 = s.p0 - q, p1 = s.p1 - q, p2 = s.p2 - q;
            if (max(p0.x, max(p1.x, p2.x)) < -eb) break;
            uint code = ((p0.y > 0.0f) ? 1u : 0u) | ((p1.y > 0.0f) ? 2u : 0u) | ((p2.y > 0.0f) ? 4u : 0u);
            uint mask = (0x2E74u >> (code * 2u)) & 3u;
            if (mask == 0u) continue;
            if (min(p0.x, min(p1.x, p2.x)) >= eb) {
                if (mask == 1u) w_h -= 1.0f; else if (mask == 2u) w_h += 1.0f;
                continue;
            }
            float t1 = 0.0f, t2 = 0.0f;
            if (!solve_quad_roots(p0.y, p1.y, p2.y, mask, t1, t2)) continue;
            if ((mask & 1u) != 0u) {
                float x1 = (p0.x - 2.0f * p1.x + p2.x) * t1 * t1 - 2.0f * (p0.x - p1.x) * t1 + p0.x;
                w_h -= clamp(0.5f + x1 * px_per_unit, 0.0f, 1.0f);
                min_dh = min(min_dh, fabs(x1) * px_per_unit);
            }
            if ((mask & 2u) != 0u) {
                float x2 = (p0.x - 2.0f * p1.x + p2.x) * t2 * t2 - 2.0f * (p0.x - p1.x) * t2 + p0.x;
                w_h += clamp(0.5f + x2 * px_per_unit, 0.0f, 1.0f);
                min_dh = min(min_dh, fabs(x2) * px_per_unit);
            }
        }
    }

    if (v_count > 0u && q.x >= bbox.x - SLUG_BAND_BBOX_EPS && q.x <= bbox.z + SLUG_BAND_BBOX_EPS) {
        int vb = clamp(int(floor((q.x - bbox.x) / max(bbox.z - bbox.x, 1e-6f) * float(v_count))), 0, int(v_count) - 1);
        CurveBandGPU band = bands[shape.vBandStart + uint(vb)];
        for (uint i = 0u; i < band.count; i++) {
            CurveSegGPU s = segs[indices[band.start + i]];
            float2 p0 = s.p0 - q, p1 = s.p1 - q, p2 = s.p2 - q;
            if (max(p0.y, max(p1.y, p2.y)) < -eb) break;
            uint code = ((p0.x > 0.0f) ? 1u : 0u) | ((p1.x > 0.0f) ? 2u : 0u) | ((p2.x > 0.0f) ? 4u : 0u);
            uint mask = (0x2E74u >> (code * 2u)) & 3u;
            if (mask == 0u) continue;
            if (min(p0.y, min(p1.y, p2.y)) >= eb) {
                if (mask == 1u) w_v -= 1.0f; else if (mask == 2u) w_v += 1.0f;
                continue;
            }
            float t1 = 0.0f, t2 = 0.0f;
            if (!solve_quad_roots(p0.x, p1.x, p2.x, mask, t1, t2)) continue;
            if ((mask & 1u) != 0u) {
                float y1 = (p0.y - 2.0f * p1.y + p2.y) * t1 * t1 - 2.0f * (p0.y - p1.y) * t1 + p0.y;
                w_v -= clamp(0.5f + y1 * px_per_unit, 0.0f, 1.0f);
                min_dv = min(min_dv, fabs(y1) * px_per_unit);
            }
            if ((mask & 2u) != 0u) {
                float y2 = (p0.y - 2.0f * p1.y + p2.y) * t2 * t2 - 2.0f * (p0.y - p1.y) * t2 + p0.y;
                w_v += clamp(0.5f + y2 * px_per_unit, 0.0f, 1.0f);
                min_dv = min(min_dv, fabs(y2) * px_per_unit);
            }
        }
    }

    float cov_h = even_odd ? (1.0f - fabs(fmod(fabs(w_h), 2.0f) - 1.0f)) : clamp(fabs(w_h), 0.0f, 1.0f);
    float cov_v = even_odd ? (1.0f - fabs(fmod(fabs(w_v), 2.0f) - 1.0f)) : clamp(fabs(w_v), 0.0f, 1.0f);
    float wh = clamp(1.0f - max(min_dh - 0.5f, 0.0f), 0.0f, 1.0f) + 1e-4f;
    float wv = clamp(1.0f - max(min_dv - 0.5f, 0.0f), 0.0f, 1.0f) + 1e-4f;
    return (cov_h * wh + cov_v * wv) / (wh + wv);
}

static inline float eval_curve_fill_banded(float2 q, float px_per_unit, bool even_odd, CurveShapeGPU shape,
                                           const device CurveSegGPU* segs, const device CurveBandGPU* bands,
                                           const device uint* indices) {
    if (px_per_unit >= 1.9f) {
        return eval_curve_sample(q, px_per_unit, even_odd, shape, segs, bands, indices);
    }
    float inv = 1.0f / max(px_per_unit, 1e-4f);
    float sPx = px_per_unit * 2.0f;
    float c0 = eval_curve_sample(q + float2(-0.125f, -0.375f) * inv, sPx, even_odd, shape, segs, bands, indices);
    float c1 = eval_curve_sample(q + float2( 0.375f, -0.125f) * inv, sPx, even_odd, shape, segs, bands, indices);
    float c2 = eval_curve_sample(q + float2(-0.375f,  0.125f) * inv, sPx, even_odd, shape, segs, bands, indices);
    float c3 = eval_curve_sample(q + float2( 0.125f,  0.375f) * inv, sPx, even_odd, shape, segs, bands, indices);
    float cov = 0.25f * (c0 + c1 + c2 + c3);
    float minExtPx = min(shape.bbox.z - shape.bbox.x, shape.bbox.w - shape.bbox.y) * px_per_unit;
    if (minExtPx < 36.0f && cov > 0.0f && cov < 1.0f) {
        float k = 0.45f * clamp(1.0f - max(minExtPx - 20.0f, 0.0f) / 16.0f, 0.0f, 1.0f);
        cov = (cov * (k + 1.0f)) / (cov * k + 1.0f);
    }
    return cov;
}

static inline half eval_clip_chain(float2 screenDIP, int clipIdx, float scale,
                                   const device ClipNode* clips, const device TransformGPU* xforms) {
    half cov = half(1.0h);
    for (int depth = 0, idx = clipIdx; depth < 16 && idx >= 0; depth++) {
        ClipNode cn = clips[idx];
        const device TransformGPU& xf = xforms[cn.xfIdx];
        float2 lp = xform_inv(xf, screenDIP);
        float pxPerDIP = scale / max(xf.invScaleMax, 1e-4f);
        float2 hs = cn.rect.zw * 0.5f, p = (lp - cn.rect.xy) - hs;
        float d = ((cn.flags & (CLIP_FLAG_SQUIRCLE | CLIP_FLAG_BEVEL)) == 0u && (cn.flags & CLIP_FLAG_UNIFORM) != 0u)
            ? sd_rounded_box(p, hs, cn.radii.x)
            : sd_rounded_box4_ext(p, hs, cn.radii, (cn.flags & CLIP_FLAG_SQUIRCLE) != 0u, (cn.flags & CLIP_FLAG_BEVEL) != 0u);
        cov *= saturate(half(0.5f - d * pxPerDIP));
        if (cov <= half(0.001h)) return half(0.0h);
        idx = cn.parentIdx;
    }
    return cov;
}

static inline float3 oklab_to_linear_srgb(float L, float a, float b) {
    float l_ = L + 0.3963377774f * a + 0.2158037573f * b;
    float m_ = L - 0.1055613458f * a - 0.0638541728f * b;
    float s_ = L - 0.0894841775f * a - 1.2914855480f * b;
    float l3 = l_ * l_ * l_, m3 = m_ * m_ * m_, s3 = s_ * s_ * s_;
    return saturate(float3(
        +4.0767416621f * l3 - 3.3077115913f * m3 + 0.2309699292f * s3,
        -1.2684380046f * l3 + 2.6097574011f * m3 - 0.3413193965f * s3,
        -0.0041960863f * l3 - 0.7034186147f * m3 + 1.7076147010f * s3));
}

static inline float linear_to_srgb(float c) {
    c = clamp(c, 0.0f, 1.0f);
    return (c <= 0.0031308f) ? (c * 12.92f) : (1.055f * pow(c, 1.0f / 2.4f) - 0.055f);
}

static inline float3 linear_to_srgb3(float3 c) {
    return float3(linear_to_srgb(c.x), linear_to_srgb(c.y), linear_to_srgb(c.z));
}

static inline float srgb_to_linear(float c) {
    c = clamp(c, 0.0f, 1.0f);
    return (c <= 0.04045f) ? (c * (1.0f / 12.92f)) : pow((c + 0.055f) * (1.0f / 1.055f), 2.4f);
}
static inline float signed_cbrt(float x) {
    return (x < 0.0f) ? -pow(-x, 1.0f / 3.0f) : pow(x, 1.0f / 3.0f);
}

static inline half4 mix_gradient_colors(float4 c0, float4 c1, float frac, bool isOklab, bool isLinear) {
    if (!isOklab && !isLinear) return half4(mix(c0, c1, frac));
    float a = c0.w + (c1.w - c0.w) * frac;
    if (a <= 1e-6f) return half4(0.0h);
    float3 rgb0 = (c0.w > 1e-6f) ? (c0.xyz / c0.w) : float3(0.0f);
    float3 rgb1 = (c1.w > 1e-6f) ? (c1.xyz / c1.w) : float3(0.0f);
    if (c0.w <= 1e-6f) rgb0 = rgb1;
    else if (c1.w <= 1e-6f) rgb1 = rgb0;
    float tCol = clamp((frac * c1.w) / a, 0.0f, 1.0f);
    float3 l0 = float3(srgb_to_linear(rgb0.x), srgb_to_linear(rgb0.y), srgb_to_linear(rgb0.z));
    float3 l1 = float3(srgb_to_linear(rgb1.x), srgb_to_linear(rgb1.y), srgb_to_linear(rgb1.z));
    if (isOklab) {
        float l0c = signed_cbrt(0.4122214708f*l0.x + 0.5363325363f*l0.y + 0.0514459929f*l0.z);
        float m0c = signed_cbrt(0.2119034982f*l0.x + 0.6806995451f*l0.y + 0.1073969566f*l0.z);
        float s0c = signed_cbrt(0.0883024619f*l0.x + 0.2817188376f*l0.y + 0.6299787005f*l0.z);
        float3 lab0 = float3(0.2104542553f*l0c + 0.7936177850f*m0c - 0.0040720468f*s0c,
                             1.9779984951f*l0c - 2.4285922050f*m0c + 0.4505937099f*s0c,
                             0.0259040371f*l0c + 0.7827717662f*m0c - 0.8086757660f*s0c);
        float l1c = signed_cbrt(0.4122214708f*l1.x + 0.5363325363f*l1.y + 0.0514459929f*l1.z);
        float m1c = signed_cbrt(0.2119034982f*l1.x + 0.6806995451f*l1.y + 0.1073969566f*l1.z);
        float s1c = signed_cbrt(0.0883024619f*l1.x + 0.2817188376f*l1.y + 0.6299787005f*l1.z);
        float3 lab1 = float3(0.2104542553f*l1c + 0.7936177850f*m1c - 0.0040720468f*s1c,
                             1.9779984951f*l1c - 2.4285922050f*m1c + 0.4505937099f*s1c,
                             0.0259040371f*l1c + 0.7827717662f*m1c - 0.8086757660f*s1c);
        float3 lab = mix(lab0, lab1, tCol);
        return half4(half3(linear_to_srgb3(oklab_to_linear_srgb(lab.x, lab.y, lab.z)) * a), half(a));
    }
    return half4(half3(linear_to_srgb3(mix(l0, l1, tCol)) * a), half(a));
}

static inline half4 sample_grad_stops(float t, uint stopStart, uint stopCount, bool isOklab,
                                      const device GradientStopGPU* stops) {
    float x = clamp(t, 0.0f, 1.0f);
    GradientStopGPU prev = stops[stopStart];
    float4 c = prev.color;
    if (x > prev.offset && stopCount > 1u) {
        c = stops[stopStart + stopCount - 1u].color;
        for (uint i = 1u; i < min(stopCount, 255u); i++) {
            GradientStopGPU cur = stops[stopStart + i];
            if (x <= cur.offset) {
                c = mix(prev.color, cur.color, (x - prev.offset) / max(cur.offset - prev.offset, 1e-5f));
                break;
            }
            prev = cur;
        }
    }
    if (!isOklab) return half4(c);
    return half4(half3(linear_to_srgb3(oklab_to_linear_srgb(c.x, c.y, c.z)) * c.w), half(c.w));
}

static inline half4 eval_brush_gpu(const device BrushGPU& b, float2 px, const device GradientStopGPU* stops) {
    uint bkind = b.kind, bflags = b.flags;
    float rawT = 0.0f;
    if (bkind == 1u || bkind == 4u) {
        float2 d = b.p1 - b.p0;
        rawT = dot(px - b.p0, d) / max(dot(d, d), 1e-8f);
    } else if (bkind == 2u) {
        float dist = length(px - b.p0), span = b.p1.y - b.p1.x;
        rawT = (fabs(span) > 1e-6f) ? ((dist - b.p1.x) / span) : ((dist >= b.p1.y) ? 1.0f : 0.0f);
    } else if (bkind == 3u) {
        float2 d = px - b.p0;
        float a = ((fabs(d.x) >= 1e-6f || fabs(d.y) >= 1e-6f) ? atan2(d.y, d.x) : 0.0f) - b.p1.x;
        float twoPi = 2.0f * M_PI_F;
        a = a - twoPi * floor(a / twoPi);
        rawT = a / ((b.p1.y <= 1e-6f) ? twoPi : b.p1.y);
    } else {
        return half4(half(b.color0[0]), half(b.color0[1]), half(b.color0[2]), half(b.color0[3]));
    }
    float u = rawT;
    if (bkind != 4u) {
        float s0 = b.stops[0], s1 = (b.stops[0] == 0.0f && b.stops[1] == 0.0f) ? 1.0f : b.stops[1], sp = s1 - s0;
        u = (fabs(sp) > 1e-6f) ? ((rawT - s0) / sp) : ((rawT >= s1) ? 1.0f : 0.0f);
    }
    uint sp = bflags & 3u;
    float t = (sp == 1u) ? (u - floor(u)) : ((sp == 2u) ? (1.0f - fabs(u - 2.0f * floor(u * 0.5f) - 1.0f)) : clamp(u, 0.0f, 1.0f));
    if ((bflags & (1u << 4)) != 0u) {
        uint off = (bflags >> 8u) & 0xFFFFu, cnt = (bflags >> 24u) & 0xFFu;
        if (cnt > 0u) return sample_grad_stops(t, off, cnt, (bflags & (1u << 2)) != 0u, stops);
    }
    float4 c0 = float4(b.color0[0], b.color0[1], b.color0[2], b.color0[3]);
    float4 c1 = float4(b.color1[0], b.color1[1], b.color1[2], b.color1[3]);
    if (bkind == 4u) {
        float duty = (b.stops[0] > 0.0f && b.stops[0] < 1.0f) ? b.stops[0] : 0.5f;
        return half4((t < duty) ? c0 : c1);
    }
    if ((bflags & ((1u << 2) | (1u << 3))) == 0u) return half4(mix(c0, c1, t));
    return mix_gradient_colors(c0, c1, t, (bflags & (1u << 2)) != 0u, (bflags & (1u << 3)) != 0u);
}

static inline half4 sample_tex_item(TexMeta meta, float2 uv, bool nearest, constant TexTable& texs) {
    texture2d<half> t0 = texs.boundTexs[min(meta.texIdx, 47u)];
    sampler samp = nearest ? kNearSampler : kLinSampler;
    bool isNV12 = (meta.flags & TEX_FLAG_NV12) != 0u;
    bool isI420 = (meta.flags & TEX_FLAG_I420) != 0u;
    if (!isNV12 && !isI420) {
        half4 c = t0.sample(samp, uv);
        return ((meta.flags & TEX_FLAG_A8) != 0u) ? half4(c.r) : c;
    }
    float yVal = float(t0.sample(samp, uv).r);
    float2 uvSamp;
    if (isI420) {
        texture2d<half> tU = texs.boundTexs[min(meta.uvTexIdx, 47u)];
        texture2d<half> tV = texs.boundTexs[min(meta.pad, 47u)];
        uvSamp = float2(float(tU.sample(samp, uv).r), float(tV.sample(samp, uv).r));
    } else {
        texture2d<half> tUV = texs.boundTexs[min(meta.uvTexIdx, 47u)];
        uvSamp = float2(tUV.sample(samp, uv).rg);
    }
    float y, cb, cr;
    if ((meta.flags & TEX_FLAG_FULL_RANGE) != 0u) {
        y = yVal; cb = uvSamp.x - 0.5f; cr = uvSamp.y - 0.5f;
    } else {
        y = clamp((yVal - 16.0f / 255.0f) * (255.0f / 219.0f), 0.0f, 1.0f);
        cb = (uvSamp.x - 128.0f / 255.0f) * (255.0f / 224.0f);
        cr = (uvSamp.y - 128.0f / 255.0f) * (255.0f / 224.0f);
    }
    float3 rgb;
    if ((meta.flags & TEX_FLAG_BT601) != 0u) {
        rgb = float3(y + 1.402f * cr, y - 0.34413629f * cb - 0.71413629f * cr, y + 1.772f * cb);
    } else if ((meta.flags & TEX_FLAG_BT2020) != 0u) {
        rgb = float3(y + 1.4746f * cr, y - 0.16455313f * cb - 0.57135313f * cr, y + 1.8814f * cb);
    } else {
        rgb = float3(y + 1.5748f * cr, y - 0.18732427f * cb - 0.46812427f * cr, y + 1.8556f * cb);
    }
    return half4(half3(clamp(rgb, 0.0f, 1.0f)), half(1.0h));
}

// ---- Compute Kernels: Cull, ROI Blur ----

static inline bool cull_project_hit(CullBounds b, int clipIdx, uint cullDomain, float4 cullRect,
                                    const device TransformGPU* xforms, const device ClipNode* clips,
                                    const device float4* dirtyRects, constant FrameUniforms& uni) {
    if (cullDomain == CULL_DOMAIN_VIEWPORT_DIRTY && (uni.sceneFlags & SCENE_FLAG_DIRTY_EMPTY) != 0u) return false;
    if (cullDomain == CULL_DOMAIN_TARGET_ROI && (cullRect.z <= 0.0f || cullRect.w <= 0.0f)) return false;
    if (b.lx1 <= b.lx0 || b.ly1 <= b.ly0) return false;
    const device TransformGPU& xf = xforms[b.xfFlags & 0xFFFFu];
    if (xf.frontFacing == 0u) return false;
    float sx0, sy0, sx1, sy1;
    if (xf.isAxisAligned != 0u && xf.isPersp == 0u) {
        float px0 = xf.H[0].x * b.lx0 + xf.H[0].w, py0 = xf.H[1].y * b.ly0 + xf.H[1].w;
        float px1 = xf.H[0].x * b.lx1 + xf.H[0].w, py1 = xf.H[1].y * b.ly1 + xf.H[1].w;
        sx0 = min(px0, px1); sx1 = max(px0, px1);
        sy0 = min(py0, py1); sy1 = max(py0, py1);
        if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u && clipIdx >= 0 && clips[clipIdx].parentIdx < 0 && (clips[clipIdx].flags & CLIP_FLAG_AXIS_RECT) != 0u) {
            float4 cr = clips[clipIdx].rect;
            sx0 = max(sx0, cr.x); sy0 = max(sy0, cr.y);
            sx1 = min(sx1, cr.x + cr.z); sy1 = min(sy1, cr.y + cr.w);
            if (sx1 <= sx0 || sy1 <= sy0) return false;
        }
    } else {
        float3 inPoly[4] = {
            xform_fwd(xf, float2(b.lx0, b.ly0)),
            xform_fwd(xf, float2(b.lx1, b.ly0)),
            xform_fwd(xf, float2(b.lx1, b.ly1)),
            xform_fwd(xf, float2(b.lx0, b.ly1)),
        };
        float3 outPoly[8];
        uint outN = 0u;
        float3 prev = inPoly[3];
        bool prevIn = prev.z >= 1e-3f;
        for (uint k = 0u; k < 4u; k++) {
            float3 cur = inPoly[k];
            bool curIn = cur.z >= 1e-3f;
            if (curIn != prevIn) {
                float f = (1e-3f - prev.z) / (cur.z - prev.z);
                outPoly[outN++] = float3(prev.x + f * (cur.x - prev.x), prev.y + f * (cur.y - prev.y), 1e-3f);
            }
            if (curIn) outPoly[outN++] = cur;
            prev = cur;
            prevIn = curIn;
        }
        if (outN < 3u) return false;
        sx0 = 1e9f; sy0 = 1e9f; sx1 = -1e9f; sy1 = -1e9f;
        for (uint k = 0u; k < outN; k++) {
            float2 p = outPoly[k].xy / outPoly[k].z;
            sx0 = min(sx0, p.x); sy0 = min(sy0, p.y); sx1 = max(sx1, p.x); sy1 = max(sy1, p.y);
        }
    }
    if (cullDomain == CULL_DOMAIN_NONE) return true;
    if (cullDomain == CULL_DOMAIN_TARGET_ROI) {
        return sx1 > cullRect.x && sx0 < cullRect.x + cullRect.z && sy1 > cullRect.y && sy0 < cullRect.y + cullRect.w;
    }
    if (sx1 <= 0.0f || sx0 >= uni.vpW || sy1 <= 0.0f || sy0 >= uni.vpH) return false;
    if (uni.dirtyRectCount == 0u) return true;
    for (uint d = 0u; d < uni.dirtyRectCount; d++) {
        float4 dr = dirtyRects[d];
        if (sx1 > dr.x && sx0 < dr.x + dr.z && sy1 > dr.y && sy0 < dr.y + dr.w) return true;
    }
    return false;
}

static inline bool is_earlyz_opaque(uint idx, uint xfFlags, const device Item* items,
                                    const device ClipNode* clips, const device TransformGPU* xforms,
                                    const device ParamEntry* params, constant FrameUniforms& uni) {
    uint flags = xfFlags >> 16u;
    if ((flags & FLAG_OPAQUE_RECT) == 0u) return false;
    Item it = items[idx];
    if ((it.kind & 0xFFu) != KIND_RECT || it.param.x != 0.0f) return false;
    if ((flags & FLAG_PARAM_COLOR) != 0u) {
        uint pid = (it.kind >> 8u) & 0xFFFFu;
        if (pid == 0u || params[pid].color.w < 0.999f) return false;
    }
    if (it.clipIdx < 0) return true;
    if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) == 0u) return false;
    const device TransformGPU& xf = xforms[xfFlags & 0xFFFFu];
    ClipNode cn = clips[it.clipIdx];
    return xf.isAxisAligned != 0u && xf.isPersp == 0u && cn.parentIdx < 0 && (cn.flags & CLIP_FLAG_AXIS_RECT) != 0u;
}

kernel void cs_cull(const device CullBounds* bounds [[buffer(0)]], const device TransformGPU* xforms [[buffer(1)]],
                    const device float4* dirtyRects [[buffer(2)]], device uint* counts [[buffer(3)]],
                    const device Item* items [[buffer(4)]], const device SpanChunkGPU* chunks [[buffer(5)]],
                    constant FrameUniforms& uni [[buffer(6)]], const device ClipNode* clips [[buffer(7)]],
                    const device ParamEntry* params [[buffer(8)]], const device SpanDescGPU* spans [[buffer(9)]],
                    uint tgid [[threadgroup_position_in_grid]], uint lid [[thread_position_in_threadgroup]],
                    uint lane [[thread_index_in_simdgroup]], uint sg [[simdgroup_index_in_threadgroup]],
                    uint numSG [[simdgroups_per_threadgroup]]) {
    threadgroup uint sgAll[8], sgOpq[8];
    if (tgid >= uni.chunkCount) return;
    SpanChunkGPU ck = chunks[tgid];
    float4 cullRect = float4(0.0f);
    if (ck.cullDomain == CULL_DOMAIN_TARGET_ROI && ck.spanIdx < uni.spanCount) {
        cullRect = spans[ck.spanIdx].cullRect;
    }
    uint gAll = 0u, gOpq = 0u;
    if (lid < ck.itemCount) {
        uint i = ck.firstItem + lid;
        CullBounds b = bounds[i];
        int clipIdx = ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u) ? items[i].clipIdx : -1;
        if (cull_project_hit(b, clipIdx, ck.cullDomain, cullRect, xforms, clips, dirtyRects, uni)) {
            gAll = max(b.glyphCount, 1u);
            if (is_earlyz_opaque(i, b.xfFlags, items, clips, xforms, params, uni)) gOpq = 1u;
        }
    }
    uint sAll = simd_sum(gAll), sOpq = simd_sum(gOpq);
    if (lane == 0u) { sgAll[sg] = sAll; sgOpq[sg] = sOpq; }
    threadgroup_barrier(mem_flags::mem_threadgroup);
    if (lid == 0u) {
        uint tAll = 0u, tOpq = 0u;
        for (uint s = 0u; s < numSG; s++) { tAll += sgAll[s]; tOpq += sgOpq[s]; }
        counts[tgid * 2u] = tAll; counts[tgid * 2u + 1u] = tOpq;
    }
}

kernel void cs_cull_spans(const device uint* counts [[buffer(0)]], device uint* offsets [[buffer(1)]],
                          device IndirectDrawArgs* indArgs [[buffer(2)]], const device SpanDescGPU* spans [[buffer(3)]],
                          constant FrameUniforms& uni [[buffer(4)]], uint tid [[thread_position_in_grid]]) {
    if (tid != 0u) return;
    uint sumAll = 0u, sumOpq = 0u;
    if (uni.spanCount == 0u) {
        for (uint c = 0u; c < uni.chunkCount; c++) {
            offsets[c * 2u] = sumAll; offsets[c * 2u + 1u] = sumOpq;
            sumAll += counts[c * 2u]; sumOpq += counts[c * 2u + 1u];
        }
        indArgs[0] = {4u, sumAll, 0u, 0u}; indArgs[1] = {4u, sumOpq, 0u, 0u};
        return;
    }
    for (uint s = 0u; s < uni.spanCount; s++) {
        SpanDescGPU sp = spans[s];
        uint spAllStart = sumAll, spOpqStart = sumOpq, cEnd = min(sp.chunkStart + sp.chunkCount, uni.chunkCount);
        for (uint c = sp.chunkStart; c < cEnd; c++) {
            offsets[c * 2u] = sumAll; offsets[c * 2u + 1u] = sumOpq;
            sumAll += counts[c * 2u]; sumOpq += counts[c * 2u + 1u];
        }
        indArgs[s * 2u + 0u] = {4u, sumAll - spAllStart, 0u, spAllStart};
        indArgs[s * 2u + 1u] = {4u, sumOpq - spOpqStart, 0u, spOpqStart};
    }
}

kernel void cs_cull_scatter(const device CullBounds* bounds [[buffer(0)]], const device TransformGPU* xforms [[buffer(1)]],
                            const device float4* dirtyRects [[buffer(2)]], const device uint* offsets [[buffer(3)]],
                            device uint* visAllIds [[buffer(4)]], device uint* visOpqIds [[buffer(5)]],
                            const device Item* items [[buffer(6)]], const device SpanChunkGPU* chunks [[buffer(7)]],
                            constant FrameUniforms& uni [[buffer(8)]], const device ClipNode* clips [[buffer(9)]],
                            const device ParamEntry* params [[buffer(10)]], const device SpanDescGPU* spans [[buffer(11)]],
                            uint tgid [[threadgroup_position_in_grid]], uint lid [[thread_position_in_threadgroup]],
                            uint lane [[thread_index_in_simdgroup]], uint sg [[simdgroup_index_in_threadgroup]]) {
    threadgroup uint sgAllBase[8], sgOpqBase[8];
    if (tgid >= uni.chunkCount) return;
    SpanChunkGPU ck = chunks[tgid];
    float4 cullRect = float4(0.0f);
    if (ck.cullDomain == CULL_DOMAIN_TARGET_ROI && ck.spanIdx < uni.spanCount) {
        cullRect = spans[ck.spanIdx].cullRect;
    }
    uint gAll = 0u, gOpq = 0u, idx = ck.firstItem + lid;
    if (lid < ck.itemCount) {
        CullBounds b = bounds[idx];
        int clipIdx = ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u) ? items[idx].clipIdx : -1;
        if (cull_project_hit(b, clipIdx, ck.cullDomain, cullRect, xforms, clips, dirtyRects, uni)) {
            gAll = max(b.glyphCount, 1u);
            if (is_earlyz_opaque(idx, b.xfFlags, items, clips, xforms, params, uni)) gOpq = 1u;
        }
    }
    uint pAll = simd_prefix_exclusive_sum(gAll), pOpq = simd_prefix_exclusive_sum(gOpq);
    uint sAll = simd_sum(gAll), sOpq = simd_sum(gOpq);
    if (lane == 0u) { sgAllBase[sg] = sAll; sgOpqBase[sg] = sOpq; }
    threadgroup_barrier(mem_flags::mem_threadgroup);
    if (gAll > 0u) {
        uint wAll = offsets[tgid * 2u] + pAll;
        for (uint s = 0u; s < sg; s++) wAll += sgAllBase[s];
        for (uint g = 0u; g < gAll; g++) visAllIds[wAll + g] = idx | (g << 20u);
    }
    if (gOpq > 0u) {
        uint wOpq = offsets[tgid * 2u + 1u] + pOpq;
        for (uint s = 0u; s < sg; s++) wOpq += sgOpqBase[s];
        visOpqIds[wOpq] = idx;
    }
}

static inline float eval_prog_frac(float2 uv, float2 d, float startFrac) {
    float denom = max(fabs(d.x) + fabs(d.y), 1e-4f);
    float t = saturate(dot(uv - float2(0.5f), d) / denom + 0.5f);
    float sf = saturate(startFrac);
    return saturate((t - sf) / max(1.0f - sf, 1e-4f));
}

kernel void cs_roi_blur_fused(texture2d<half, access::sample> srcTex [[texture(0)]],
                              texture2d<half, access::write> dstTex [[texture(1)]],
                              constant BlurParams& bp [[buffer(0)]],
                              uint2 gid [[thread_position_in_grid]], uint2 lid [[thread_position_in_threadgroup]],
                              uint2 tgid [[threadgroup_position_in_grid]]) {
    constexpr int kApron = 4, kTile = 16, kShared = 24;
    threadgroup half4 tile[24][24];
    threadgroup half4 tileH[24][16];

    float2 scaleXY = float2(bp.srcSizePx) / max(float2(bp.dstSizePx), float2(1.0f));
    float2 srcSz = max(float2(srcTex.get_width(), srcTex.get_height()), float2(1.0f));
    float2 minUV = (float2(bp.roiOriginPx) + 0.5f) / srcSz;
    float2 maxUV = max((float2(bp.roiOriginPx + bp.srcSizePx) - 0.5f) / srcSz, minUV);
    int2 base = int2(tgid * uint(kTile)) - int2(kApron);
    uint flat = lid.y * uint(kTile) + lid.x;
    for (uint idx = flat; idx < uint(kShared * kShared); idx += uint(kTile * kTile)) {
        int sy = int(idx / uint(kShared)), sx = int(idx % uint(kShared));
        float2 uv = (float2(bp.roiOriginPx) + (float2(base + int2(sx, sy)) + 0.5f) * scaleXY) / srcSz;
        tile[sy][sx] = srcTex.sample(kLinSampler, clamp(uv, minUV, maxUV));
    }
    threadgroup_barrier(mem_flags::mem_threadgroup);

    float2 sigScale = float2(
        (bp.sigmaScaleXY.x > 0.0f) ? bp.sigmaScaleXY.x : (1.0f / max(scaleXY.x, 1.0f)),
        (bp.sigmaScaleXY.y > 0.0f) ? bp.sigmaScaleXY.y : (1.0f / max(scaleXY.y, 1.0f))
    );
    bool isProg = (bp.progDir.x != 0.0f || bp.progDir.y != 0.0f);
    if (!isProg) {
        float fullSigma = max(bp.radiusPx * 0.5f, 0.0f);
        if (fullSigma < 0.25f) {
            if (int(gid.x) < bp.dstSizePx.x && int(gid.y) < bp.dstSizePx.y) {
                dstTex.write(tile[int(lid.y) + kApron][int(lid.x) + kApron], gid);
            }
            return;
        }
        float sigmaH = fullSigma * sigScale.x;
        float invTwoSig2H = 0.5f / max(sigmaH * sigmaH, 1e-4f);
        float weightsH[5], wsumH = 1.0f;
        weightsH[0] = 1.0f;
        for (int k = 1; k <= 4; k++) {
            float w = (sigmaH < 0.05f) ? 0.0f : exp(-float(k * k) * invTwoSig2H);
            weightsH[k] = w; wsumH += 2.0f * w;
        }
        float invWSumH = 1.0f / wsumH;
        for (int k = 0; k <= 4; k++) weightsH[k] *= invWSumH;

        float sigmaV = fullSigma * sigScale.y;
        float invTwoSig2V = 0.5f / max(sigmaV * sigmaV, 1e-4f);
        float weightsV[5], wsumV = 1.0f;
        weightsV[0] = 1.0f;
        for (int k = 1; k <= 4; k++) {
            float w = (sigmaV < 0.05f) ? 0.0f : exp(-float(k * k) * invTwoSig2V);
            weightsV[k] = w; wsumV += 2.0f * w;
        }
        float invWSumV = 1.0f / wsumV;
        for (int k = 0; k <= 4; k++) weightsV[k] *= invWSumV;

        for (uint row = lid.y; row < uint(kShared); row += uint(kTile)) {
            int cx = int(lid.x) + kApron;
            float4 acc = float4(tile[row][cx]) * weightsH[0];
            for (int k = 1; k <= 4; k++) acc += (float4(tile[row][cx - k]) + float4(tile[row][cx + k])) * weightsH[k];
            tileH[row][lid.x] = half4(acc);
        }
        threadgroup_barrier(mem_flags::mem_threadgroup);
        if (int(gid.x) < bp.dstSizePx.x && int(gid.y) < bp.dstSizePx.y) {
            int cy = int(lid.y) + kApron;
            float4 acc = float4(tileH[cy][lid.x]) * weightsV[0];
            for (int k = 1; k <= 4; k++) acc += (float4(tileH[cy - k][lid.x]) + float4(tileH[cy + k][lid.x])) * weightsV[k];
            dstTex.write(half4(acc), gid);
        }
        return;
    }

    float4 lb = (bp.layerBounds.z > 0.0f && bp.layerBounds.w > 0.0f) ? bp.layerBounds : bp.copyROI;
    float2 invDst = 1.0f / max(float2(bp.dstSizePx), float2(1.0f));
    float2 invLB = 1.0f / max(lb.zw, float2(1e-4f));
    float maxFullSigma = max(bp.radiusPx * 0.5f, 0.0f);

    for (uint row = lid.y; row < uint(kShared); row += uint(kTile)) {
        int cx = int(lid.x) + kApron;
        float2 pixCoord = float2(float(gid.x) + 0.5f, float(base.y + int(row)) + 0.5f);
        float2 screenDIP = bp.copyROI.xy + (pixCoord * invDst) * bp.copyROI.zw;
        float2 uv = saturate((screenDIP - lb.xy) * invLB);
        float pf = eval_prog_frac(uv, bp.progDir, bp.progStartFrac);
        float fullSigma = maxFullSigma * pf;
        if (fullSigma < 0.25f) {
            tileH[row][lid.x] = tile[row][cx];
        } else {
            float sigma = fullSigma * sigScale.x;
            float invTwoSig2 = 0.5f / max(sigma * sigma, 1e-4f);
            float4 acc = float4(tile[row][cx]);
            float wsum = 1.0f;
            for (int k = 1; k <= 4; k++) {
                float w = (sigma < 0.05f) ? 0.0f : exp(-float(k * k) * invTwoSig2);
                acc += (float4(tile[row][cx - k]) + float4(tile[row][cx + k])) * w;
                wsum += 2.0f * w;
            }
            tileH[row][lid.x] = half4(acc * (1.0f / wsum));
        }
    }
    threadgroup_barrier(mem_flags::mem_threadgroup);
    if (int(gid.x) < bp.dstSizePx.x && int(gid.y) < bp.dstSizePx.y) {
        int cy = int(lid.y) + kApron;
        float2 pixCoord = float2(float(gid.x) + 0.5f, float(gid.y) + 0.5f);
        float2 screenDIP = bp.copyROI.xy + (pixCoord * invDst) * bp.copyROI.zw;
        float2 uv = saturate((screenDIP - lb.xy) * invLB);
        float pf = eval_prog_frac(uv, bp.progDir, bp.progStartFrac);
        float fullSigma = maxFullSigma * pf;
        if (fullSigma < 0.25f) {
            dstTex.write(tileH[cy][lid.x], gid);
        } else {
            float sigma = fullSigma * sigScale.y;
            float invTwoSig2 = 0.5f / max(sigma * sigma, 1e-4f);
            float4 acc = float4(tileH[cy][lid.x]);
            float wsum = 1.0f;
            for (int k = 1; k <= 4; k++) {
                float w = (sigma < 0.05f) ? 0.0f : exp(-float(k * k) * invTwoSig2);
                acc += (float4(tileH[cy - k][lid.x]) + float4(tileH[cy + k][lid.x])) * w;
                wsum += 2.0f * w;
            }
            dstTex.write(half4(acc * (1.0f / wsum)), gid);
        }
    }
}

// ---- Vertex & Fragment Shaders: EarlyZ, Unified, Custom, Clear, LayerPush/Pop ----

struct VSOut { float4 pos [[position]]; uint rawId [[flat]]; };

static inline float2 dip_to_ndc_xy(float2 homXY, float ww, constant FrameUniforms& uni) {
    float2 tgt = homXY + (float2(uni.dstOffX, uni.dstOffY) - float2(uni.originX, uni.originY)) * ww;
    return float2((tgt.x / max(uni.targetW, 1.0f)) * 2.0f - ww,
                  ww - (tgt.y / max(uni.targetH, 1.0f)) * 2.0f);
}

static inline float4 item_bbox(Item it, uint subIdx, const device GlyphInst* glyphInsts,
                               const device GlyphMetric* glyphMetrics, const device CurveShapeGPU* curveShapes, float padLocal) {
    uint kind = it.kind & 0xFFu, flags = it.xfFlags >> 16u;
    if (kind == KIND_GLYPH_RUN) {
        GlyphInst gi = glyphInsts[as_type<uint>(it.param.x) + subIdx];
        GlyphMetric gm = glyphMetrics[gi.metricIdx];
        float sc = it.param.z > 0.0f ? it.param.z : 1.0f;
        float gx = it.geom.x + float(gi.dxQ4) * 0.0625f * sc;
        float gy = it.geom.y + float(gi.dyQ4) * 0.0625f * sc;
        return float4(gx - padLocal, gy - padLocal, gm.w * sc + 2.0f * padLocal, gm.h * sc + 2.0f * padLocal);
    } else if (kind == KIND_GLYPH) {
        return float4(it.geom.x - padLocal, it.geom.y - padLocal, it.geom.z + 2.0f * padLocal, it.geom.w + 2.0f * padLocal);
    } else if (kind == KIND_SHADOW) {
        // Outer shadows: eval_shadow_gauss uses sigma = max(blur/2, 0.5px); 0.5*erfc beyond 3*sigma + 1 DIP is
        // < 2.5e-4 (< 0.07 LSB at 8 bits), so the quad stops there instead of the former 6*sigma overdraw ring.
        bool isInset = (flags & FLAG_INSET_SHADOW) != 0u;
        float sigma = max(max(it.param.x, 0.0f) * 0.5f, padLocal * (1.0f / 3.0f));
        float pad = isInset ? padLocal : (max(it.param.y, 0.0f) + 3.0f * sigma + 1.0f + padLocal);
        return float4(it.geom.x - pad, it.geom.y - pad, it.geom.z + 2.0f * pad, it.geom.w + 2.0f * pad);
    } else if (kind == KIND_BEZIER) {
        float2 p0 = it.geom.xy, p1 = it.geom.zw, p2 = it.param.xy;
        float p = max(it.param.z, 0.0f) + padLocal;
        float2 mn = min(p0, min(p1, p2)) - p, mx = max(p0, max(p1, p2)) + p;
        return float4(mn.x, mn.y, mx.x - mn.x, mx.y - mn.y);
    } else if (kind == KIND_CURVE) {
        CurveShapeGPU sh = curveShapes[as_type<uint>(it.param.x)];
        return float4(sh.bbox.x - padLocal, sh.bbox.y - padLocal,
                      (sh.bbox.z - sh.bbox.x) + 2.0f * padLocal, (sh.bbox.w - sh.bbox.y) + 2.0f * padLocal);
    }
    return float4(it.geom.x - padLocal, it.geom.y - padLocal, it.geom.z + 2.0f * padLocal, it.geom.w + 2.0f * padLocal);
}

struct OpaqueVSOut { float4 pos [[position]]; half4 color [[flat]]; };

static inline float3 clamp_axis_clip_vertex(Item it, const device TransformGPU& xf, float4 bb, float2 c,
                                              const device ClipNode* clips, constant FrameUniforms& uni, thread bool& culled, thread bool& axisClipped) {
    if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u && it.clipIdx >= 0 && xf.isAxisAligned != 0u && xf.isPersp == 0u &&
        clips[it.clipIdx].parentIdx < 0 && (clips[it.clipIdx].flags & CLIP_FLAG_AXIS_RECT) != 0u) {
        axisClipped = true;
        float3 p0 = xform_fwd(xf, bb.xy), p1 = xform_fwd(xf, bb.xy + bb.zw);
        float4 cr = clips[it.clipIdx].rect;
        float2 w0 = max(min(p0.xy, p1.xy), cr.xy);
        float2 w1 = min(max(p0.xy, p1.xy), cr.xy + cr.zw);
        if (w1.x <= w0.x || w1.y <= w0.y) {
            culled = true;
            return float3(0.0f);
        }
        return float3(mix(w0, w1, c), p0.z);
    }
    return xform_fwd(xf, bb.xy + c * bb.zw);
}

vertex OpaqueVSOut vs_earlyz(uint vid [[vertex_id]], uint iid [[instance_id]],
                            const device Item* items [[buffer(0)]], const device TransformGPU* xforms [[buffer(1)]],
                            const device uint* drawIndices [[buffer(5)]], constant FrameUniforms& uni [[buffer(6)]],
                            const device ParamEntry* params [[buffer(7)]], const device ClipNode* clips [[buffer(8)]]) {
    uint itemIdx = drawIndices[iid];
    Item it = items[itemIdx];
    const device TransformGPU& xf = xforms[it.xfFlags & 0xFFFFu];
    uint flags = it.xfFlags >> 16u, paramID = (it.kind >> 8u) & 0xFFFFu;
    float4 r4 = unpack_radii4(it.extra0, flags);
    float inset = ceil(max(max(r4.x, r4.y), max(r4.z, r4.w))) + 1.5f * xf.invScaleMax / max(uni.scale, 1e-4f);
    float4 bb = float4(it.geom.x + inset, it.geom.y + inset, max(0.0f, it.geom.z - 2.0f * inset), max(0.0f, it.geom.w - 2.0f * inset));
    if (bb.z <= 0.0f || bb.w <= 0.0f) return { float4(-2.0f, -2.0f, 1.0f, 1.0f), half4(0.0h) };
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    bool culled = false, axisClipped = false;
    float3 w = clamp_axis_clip_vertex(it, xf, bb, c, clips, uni, culled, axisClipped);
    if (culled) return { float4(-2.0f, -2.0f, 1.0f, 1.0f), half4(0.0h) };
    float zA = (1.0f - (float(itemIdx) + 1.25f) / float(uni.itemCount + 2u)) * w.z;
    float4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? params[paramID].color : it.color0;
    return { float4(dip_to_ndc_xy(w.xy, w.z, uni), zA, w.z), half4(baseColF) };
}

fragment half4 fs_earlyz(OpaqueVSOut in [[stage_in]]) { return in.color; }

vertex VSOut vs_unified(uint vid [[vertex_id]], uint iid [[instance_id]],
                        const device Item* items [[buffer(0)]], const device TransformGPU* xforms [[buffer(1)]],
                        const device GlyphInst* glyphInsts [[buffer(2)]], const device GlyphMetric* glyphMetrics [[buffer(3)]],
                        const device CurveShapeGPU* curveShapes [[buffer(4)]], const device uint* drawIndices [[buffer(5)]],
                        constant FrameUniforms& uni [[buffer(6)]], const device ClipNode* clips [[buffer(8)]]) {
    uint raw = drawIndices[iid], itemIdx = raw & 0xFFFFFu;
    Item it = items[itemIdx];
    const device TransformGPU& xf = xforms[it.xfFlags & 0xFFFFu];
    float4 bb = item_bbox(it, raw >> 20u, glyphInsts, glyphMetrics, curveShapes, 1.5f * xf.invScaleMax / max(uni.scale, 1e-4f));
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    bool culled = false, axisClipped = false;
    float3 w = clamp_axis_clip_vertex(it, xf, bb, c, clips, uni, culled, axisClipped);
    if (culled) return { float4(-2.0f, -2.0f, 1.0f, 1.0f), raw };
    float zB = (1.0f - (float(itemIdx) + 1.0f) / float(uni.itemCount + 2u)) * w.z;
    return { float4(dip_to_ndc_xy(w.xy, w.z, uni), zB, w.z), raw | (axisClipped ? 0x80000000u : 0u) };
}

struct BackdropEval { half4 tainted; half cov; };

static inline BackdropEval eval_backdrop_item(uint rawId, float2 fragPosPx,
                                              const device Item* items, const device TransformGPU* xforms,
                                              const device ClipNode* clips, const device ParamEntry* params,
                                              const device TexMeta* texMetas, constant FrameUniforms& uni,
                                              constant TexTable& texs) {
    uint itemIdx = rawId & 0xFFFFFu;
    Item it = items[itemIdx];
    float2 screenDIP = (fragPosPx / max(uni.scale, 1e-4f) - float2(uni.dstOffX, uni.dstOffY)) + float2(uni.originX, uni.originY);
    half clipCov = ((rawId & 0x80000000u) == 0u && it.clipIdx >= 0) ? eval_clip_chain(screenDIP, it.clipIdx, uni.scale, clips, xforms) : half(1.0h);
    if (clipCov <= half(0.001h)) return { half4(0.0h), half(0.0h) };

    const device TransformGPU& xf = xforms[it.xfFlags & 0xFFFFu];
    float2 px = xform_inv(xf, screenDIP);
    float pxPerDIP = uni.scale / max(xf.invScaleMax, 1e-4f);
    uint flags = it.xfFlags >> 16u, paramID = (it.kind >> 8u) & 0xFFFFu;
    float4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? params[paramID].color : it.color0;
    float2 hs = it.geom.zw * 0.5f, p = (px - it.geom.xy) - hs;
    half cov = saturate(half(0.5f - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP));
    if (it.param.y != 0.0f || it.param.z != 0.0f) {
        float2 uv = saturate((px - it.geom.xy) / max(it.geom.zw, float2(1e-4f)));
        float progFrac = eval_prog_frac(uv, it.param.yz, it.param.w);
        cov *= half(smoothstep(0.0f, 0.25f, progFrac));
    }
    cov *= clipCov;
    if (cov <= half(0.0h)) return { half4(0.0h), half(0.0h) };

    uint aux = (it.kind >> 24u) & 0xFFu;
    uint slot = (aux > 0u && aux < 8u) ? aux : ((paramID > 0u && paramID < 8u) ? paramID : 0u);
    if (slot == 0u && uni.backdropCount > 0u) {
        float3 w0 = xform_fwd(xf, it.geom.xy);
        float3 w1 = xform_fwd(xf, it.geom.xy + float2(it.geom.z, 0.0f));
        float3 w2 = xform_fwd(xf, it.geom.xy + float2(0.0f, it.geom.w));
        float3 w3 = xform_fwd(xf, it.geom.xy + it.geom.zw);
        float2 p0 = w0.xy / max(w0.z, 1e-4f), p1 = w1.xy / max(w1.z, 1e-4f);
        float2 p2 = w2.xy / max(w2.z, 1e-4f), p3 = w3.xy / max(w3.z, 1e-4f);
        float2 mn = min(min(p0, p1), min(p2, p3));
        float2 mx = max(max(p0, p1), max(p2, p3));
        for (int bi = int(min(uni.backdropCount, 7u)); bi >= 1; bi--) {
            float4 r = texMetas[bi].roiRect;
            if (r.x < mx.x && r.x + r.z > mn.x && r.y < mx.y && r.y + r.w > mn.y) { slot = uint(bi); break; }
        }
        if (slot == 0u) slot = min(uni.backdropCount, 7u);
    }
    if (slot == 0u) return { half4(0.0h), half(0.0h) };
    TexMeta tm = texMetas[slot];
    texture2d<half> bt = texs.boundTexs[min(tm.texIdx, 47u)];
    float2 texSz = max(float2(bt.get_width(), bt.get_height()), float2(1.0f));
    float2 validPx = (tm.uvTexIdx > 0u && tm.pad > 0u) ? float2(float(tm.uvTexIdx), float(tm.pad)) : texSz;
    float2 norm = saturate((screenDIP - tm.roiRect.xy) / max(tm.roiRect.zw, float2(1e-4f)));
    float2 buv = clamp(norm * validPx, float2(0.5f), max(validPx - 0.5f, float2(0.5f))) / texSz;
    half4 bg = bt.sample(((flags & FLAG_FILTER_NEAREST) != 0u) ? kNearSampler : kLinSampler, buv);
    half4 tainted = bg * half(1.0h - half(baseColF.a)) + half4(baseColF);
    return { tainted, cov };
}

static inline half4 eval_unified_item(uint rawId, float2 fragPosPx,
                                      const device Item* items, const device TransformGPU* xforms,
                                      const device ClipNode* clips, const device ParamEntry* params,
                                      const device GlyphInst* glyphInsts, const device GlyphMetric* glyphMetrics,
                                      const device CurveShapeGPU* curveShapes, const device CurveSegGPU* curveSegs,
                                      const device CurveBandGPU* curveBands, const device uint* curveIndices,
                                      const device BrushGPU* brushes, const device GradientStopGPU* gradStops,
                                      const device ushort* texSlotMap, const device TexMeta* texMetas,
                                      constant FrameUniforms& uni, constant TexTable& texs) {
    uint itemIdx = rawId & 0xFFFFFu, subIdx = (rawId >> 20u) & 0x7FFu;
    Item it = items[itemIdx];
    float2 screenDIP = (fragPosPx / max(uni.scale, 1e-4f) - float2(uni.dstOffX, uni.dstOffY)) + float2(uni.originX, uni.originY);
    half clipCov = ((rawId & 0x80000000u) == 0u && it.clipIdx >= 0) ? eval_clip_chain(screenDIP, it.clipIdx, uni.scale, clips, xforms) : half(1.0h);
    if (clipCov <= half(0.001h)) return half4(0.0h);

    const device TransformGPU& xf = xforms[it.xfFlags & 0xFFFFu];
    float2 px = xform_inv(xf, screenDIP);
    float pxPerDIP = uni.scale / max(xf.invScaleMax, 1e-4f);
    uint flags = it.xfFlags >> 16u, kind = it.kind & 0xFFu, paramID = (it.kind >> 8u) & 0xFFFFu;
    float4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? params[paramID].color : it.color0;
    half4 col = half4(0.0h);

    if (kind == KIND_RECT) {
        float2 hs = it.geom.zw * 0.5f, p = (px - it.geom.xy) - hs;
        float d = eval_rect_sdf(p, hs, it.extra0, flags);
        half outerCov = saturate(half(0.5f - d * pxPerDIP));
        if (it.param.x > 0.0f) {
            half innerCov = saturate(half(0.5f - (d + it.param.x) * pxPerDIP));
            uint aux = (it.kind >> 24u) & 0xFFu;
            float ba = (aux == 0u) ? ((baseColF.w > 0.0f) ? baseColF.w : clamp(max(it.param.y, max(it.param.z, it.param.w)), 0.0f, 1.0f))
                                   : ((aux == 1u) ? 0.0f : (float(aux - 1u) / 254.0f));
            half4 borderC = half4(half3(it.param.yzw), half(ba));
            if ((flags & FLAG_BORDER_DASHED) != 0u) borderC *= half(step(0.0f, sin((p.x + p.y) * 0.45f)));
            half4 bgC = half4(baseColF);
            half4 borderOverBg = borderC + bgC * (half(1.0h) - borderC.a);
            col = mix(borderOverBg, bgC, innerCov) * outerCov;
        } else {
            col = half4(baseColF) * outerCov;
        }
    } else if (kind == KIND_GRADIENT) {
        if (paramID != 0u && (flags & FLAG_PARAM_COLOR) == 0u) {
            float2 hs = it.geom.zw * 0.5f, p = (px - it.geom.xy) - hs;
            half cov = saturate(half(0.5f - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP));
            col = eval_brush_gpu(brushes[paramID], px, gradStops) * cov;
        }
    } else if (kind == KIND_SHADOW) {
        col = half4(baseColF) * eval_box_shadow_item(px, it, flags, pxPerDIP);
    } else if (kind == KIND_GLYPH || kind == KIND_GLYPH_RUN) {
        float2 gPos = it.geom.xy, gSize = it.geom.zw;
        float4 uvRect = it.param;
        uint page = uint(max(it.extra0, 0.0f));
        uint aKind = (it.kind >> 24u) & 0xFFu;
        bool isSubpixel = (flags & FLAG_SUBPIXEL) != 0u;
        bool isEmoji = !isSubpixel && ((flags & FLAG_COLOR_EMOJI) != 0u || aKind == 2u);
        if (kind == KIND_GLYPH_RUN) {
            GlyphInst gi = glyphInsts[as_type<uint>(it.param.x) + subIdx];
            GlyphMetric gm = glyphMetrics[gi.metricIdx];
            float sc = it.param.z > 0.0f ? it.param.z : 1.0f;
            gPos = it.geom.xy + float2(float(gi.dxQ4), float(gi.dyQ4)) * 0.0625f * sc;
            gSize = float2(gm.w, gm.h) * sc; uvRect = float4(gm.u0, gm.v0, gm.du, gm.dv);
            page = (gm.page != 0u || it.extra0 <= 0.0f) ? gm.page : uint(it.extra0);
            aKind = gm.atlasKind;
            isSubpixel = (uint(gi.flags) & FLAG_SUBPIXEL) != 0u;
            isEmoji = !isSubpixel && (((uint(gi.flags) & FLAG_COLOR_EMOJI) != 0u) || (aKind == 2u));
        }
        float2 rel = (px - gPos) / max(gSize, float2(1e-4f));
        if (rel.x >= 0.0f && rel.x <= 1.0f && rel.y >= 0.0f && rel.y <= 1.0f) {
            float2 uv = uvRect.xy + rel * uvRect.zw;
            uint pIdx = min(page, 63u);
            if (isSubpixel) {
                half aCov = texs.colorPages[pIdx].sample(kLinSampler, uv).a;
                col = half4(baseColF) * max(aCov, half(0.0h));
            } else if (isEmoji || aKind == 2u) {
                col = texs.colorPages[pIdx].sample(kLinSampler, uv) * half(baseColF.a);
            } else {
                half aCov = (aKind == 1u) ? texs.shapePages[pIdx].sample(kLinSampler, uv).r : texs.maskPages[pIdx].sample(kLinSampler, uv).r;
                col = half4(baseColF) * max(aCov, half(0.0h));
            }
        }
    } else if (kind == KIND_IMAGE) {
        float2 hs = it.geom.zw * 0.5f, p = (px - it.geom.xy) - hs;
        half cov = saturate(half(0.5f - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP));
        float2 uv = it.param.xy + saturate((px - it.geom.xy) / max(it.geom.zw, float2(1e-4f))) * it.param.zw;
        ushort packedSlot = texSlotMap[paramID];
        uint slot = ((flags & FLAG_EXTERNAL_TEX) != 0u) ? uint(packedSlot >> 8u) : uint(packedSlot & 0xFFu);
        if (slot > 0u) col = sample_tex_item(texMetas[min(slot, 63u)], uv, (flags & FLAG_FILTER_NEAREST) != 0u, texs) * half4(baseColF) * cov;
    } else if (kind == KIND_BACKDROP) {
        BackdropEval be = eval_backdrop_item(rawId, fragPosPx, items, xforms, clips, params, texMetas, uni, texs);
        return be.tainted * be.cov;
    } else if (kind == KIND_BEZIER) {
        float d = sd_quad_bezier(px, it.geom.xy, it.geom.zw, it.param.xy);
        col = half4(baseColF) * saturate(half(0.5f - (d - max(it.param.z, 0.0f)) * pxPerDIP));
    } else if (kind == KIND_CURVE) {
        CurveShapeGPU sh = curveShapes[as_type<uint>(it.param.x)];
        col = half4(baseColF) * half(eval_curve_fill_banded(px, pxPerDIP, (flags & FLAG_CURVE_EVENODD) != 0u, sh, curveSegs, curveBands, curveIndices));
    }
    return col * clipCov;
}

fragment half4 fs_unified(VSOut in [[stage_in]],
                          const device Item* items [[buffer(0)]], const device TransformGPU* xforms [[buffer(1)]],
                          const device ClipNode* clips [[buffer(2)]], const device ParamEntry* params [[buffer(3)]],
                          const device GlyphInst* glyphInsts [[buffer(4)]], const device GlyphMetric* glyphMetrics [[buffer(5)]],
                          const device CurveShapeGPU* curveShapes [[buffer(6)]], const device CurveSegGPU* curveSegs [[buffer(7)]],
                          const device CurveBandGPU* curveBands [[buffer(8)]], const device uint* curveIndices [[buffer(9)]],
                          const device BrushGPU* brushes [[buffer(10)]], const device GradientStopGPU* gradStops [[buffer(11)]],
                          const device ushort* texSlotMap [[buffer(12)]], const device TexMeta* texMetas [[buffer(13)]],
                          constant FrameUniforms& uni [[buffer(14)]], constant TexTable& texs [[buffer(16)]]) {
    return eval_unified_item(in.rawId, in.pos.xy, items, xforms, clips, params, glyphInsts, glyphMetrics,
                             curveShapes, curveSegs, curveBands, curveIndices, brushes, gradStops,
                             texSlotMap, texMetas, uni, texs);
}

struct TBDR2Out     { half4 c0 [[color(0)]]; half4 c1 [[color(1)]]; };
struct TBDR3Out     { half4 c0 [[color(0)]]; half4 c1 [[color(1)]]; half4 c2 [[color(2)]]; };
struct TBDRColorOut { half4 c0 [[color(0)]]; half4 c1 [[color(1)]]; half4 c2 [[color(2)]]; half4 c3 [[color(3)]]; half4 c4 [[color(4)]]; };

fragment TBDR2Out fs_earlyz_tbdr2(OpaqueVSOut in [[stage_in]]) { return { in.color, in.color }; }
fragment TBDR3Out fs_earlyz_tbdr3(OpaqueVSOut in [[stage_in]]) { return { in.color, in.color, in.color }; }
fragment TBDRColorOut fs_earlyz_tbdr(OpaqueVSOut in [[stage_in]]) { return { in.color, in.color, in.color, in.color, in.color }; }

#define UNIFIED_ARGS VSOut in [[stage_in]], \
    const device Item* items [[buffer(0)]], const device TransformGPU* xforms [[buffer(1)]], \
    const device ClipNode* clips [[buffer(2)]], const device ParamEntry* params [[buffer(3)]], \
    const device GlyphInst* glyphInsts [[buffer(4)]], const device GlyphMetric* glyphMetrics [[buffer(5)]], \
    const device CurveShapeGPU* curveShapes [[buffer(6)]], const device CurveSegGPU* curveSegs [[buffer(7)]], \
    const device CurveBandGPU* curveBands [[buffer(8)]], const device uint* curveIndices [[buffer(9)]], \
    const device BrushGPU* brushes [[buffer(10)]], const device GradientStopGPU* gradStops [[buffer(11)]], \
    const device ushort* texSlotMap [[buffer(12)]], const device TexMeta* texMetas [[buffer(13)]], \
    constant FrameUniforms& uni [[buffer(14)]], constant TexTable& texs [[buffer(16)]]
#define EVAL_U eval_unified_item(in.rawId, in.pos.xy, items, xforms, clips, params, glyphInsts, glyphMetrics, curveShapes, curveSegs, curveBands, curveIndices, brushes, gradStops, texSlotMap, texMetas, uni, texs)
#define EVAL_B eval_backdrop_item(in.rawId, in.pos.xy, items, xforms, clips, params, texMetas, uni, texs)

fragment TBDR2Out     fs_unified_tbdr2(UNIFIED_ARGS) { half4 v = EVAL_U; return { v, v }; }
fragment TBDR3Out     fs_unified_tbdr3(UNIFIED_ARGS) { half4 v = EVAL_U; return { v, v, v }; }
fragment TBDRColorOut fs_unified_tbdr(UNIFIED_ARGS)  { half4 v = EVAL_U; return { v, v, v, v, v }; }

struct DualSrcOut { half4 c0 [[color(0), index(0)]]; half4 c1 [[color(0), index(1)]]; };

fragment half4 fs_backdrop_fbf(UNIFIED_ARGS, half4 dst [[color(0)]]) {
    BackdropEval b = EVAL_B;
    if (b.cov <= half(0.0h)) discard_fragment();
    return mix(dst, b.tainted, b.cov);
}

fragment DualSrcOut fs_backdrop_dualsrc(UNIFIED_ARGS) {
    BackdropEval b = EVAL_B;
    if (b.cov <= half(0.0h)) discard_fragment();
    return { b.tainted * b.cov, half4(half3(0.0h), b.cov) };
}

fragment TBDR2Out fs_backdrop_tbdr2(UNIFIED_ARGS, half4 c0 [[color(0)]], half4 c1 [[color(1)]]) {
    BackdropEval b = EVAL_B;
    if (b.cov <= half(0.0h)) discard_fragment();
    return { mix(c0, b.tainted, b.cov), mix(c1, b.tainted, b.cov) };
}

fragment TBDR3Out fs_backdrop_tbdr3(UNIFIED_ARGS, half4 c0 [[color(0)]], half4 c1 [[color(1)]], half4 c2 [[color(2)]]) {
    BackdropEval b = EVAL_B;
    if (b.cov <= half(0.0h)) discard_fragment();
    return { mix(c0, b.tainted, b.cov), mix(c1, b.tainted, b.cov), mix(c2, b.tainted, b.cov) };
}

fragment TBDRColorOut fs_backdrop_tbdr(UNIFIED_ARGS, half4 c0 [[color(0)]], half4 c1 [[color(1)]], half4 c2 [[color(2)]], half4 c3 [[color(3)]], half4 c4 [[color(4)]]) {
    BackdropEval b = EVAL_B;
    if (b.cov <= half(0.0h)) discard_fragment();
    return { mix(c0, b.tainted, b.cov), mix(c1, b.tainted, b.cov), mix(c2, b.tainted, b.cov), mix(c3, b.tainted, b.cov), mix(c4, b.tainted, b.cov) };
}

// ---- 21 W3C BlendModes + ColorFilter + MaskLayer + LayerPush/Pop + Clear ----

static inline float lum_f(float3 c) { return 0.3f * c.r + 0.59f * c.g + 0.11f * c.b; }
static inline float sat_f(float3 c) { return max(c.r, max(c.g, c.b)) - min(c.r, min(c.g, c.b)); }

static inline float3 clip_color_f(float3 c) {
    float l = lum_f(c), n = min(c.r, min(c.g, c.b)), x = max(c.r, max(c.g, c.b));
    if (n < 0.0f) c = l + ((c - l) * l) / max(l - n, 1e-6f);
    if (x > 1.0f) c = l + ((c - l) * (1.0f - l)) / max(x - l, 1e-6f);
    return c;
}
static inline float3 set_lum_f(float3 c, float l) { return clip_color_f(c + (l - lum_f(c))); }
static inline float3 set_sat_f(float3 c, float s) {
    float mn = min(c.r, min(c.g, c.b)), mx = max(c.r, max(c.g, c.b));
    return (mx > mn) ? (((c - mn) * s) / (mx - mn)) : float3(0.0f);
}

static inline half4 apply_blend_21(half4 src, half4 dst, uint mode) {
    if (mode == 0u)  return src + dst * (half(1.0h) - src.a);
    if (mode == 16u || mode == 20u) return min(half4(1.0h), src + dst);
    if (mode == 17u) return src * dst.a;
    if (mode == 18u) return dst * src.a;
    if (mode == 19u) return src * (half(1.0h) - dst.a);

    float sa = float(src.a), da = float(dst.a);
    float3 Cs = (sa > 1e-6f) ? clamp(float3(src.rgb) / sa, 0.0f, 1.0f) : float3(0.0f);
    float3 Cd = (da > 1e-6f) ? clamp(float3(dst.rgb) / da, 0.0f, 1.0f) : float3(0.0f);
    float3 B = Cs;
    switch (mode) {
        case 1u:  B = Cs * Cd; break;
        case 2u:  B = Cs + Cd - Cs * Cd; break;
        case 3u:  B = select(1.0f - 2.0f * (1.0f - Cs) * (1.0f - Cd), 2.0f * Cs * Cd, Cd <= 0.5f); break;
        case 4u:  B = min(Cs, Cd); break;
        case 5u:  B = max(Cs, Cd); break;
        case 6u:  B = select(select(min(1.0f, Cd / max(1.0f - Cs, 1e-6f)), float3(1.0f), Cs >= 0.9999f), float3(0.0f), Cd <= 1e-6f); break;
        case 7u:  B = select(select(1.0f - min(1.0f, (1.0f - Cd) / max(Cs, 1e-6f)), float3(0.0f), Cs <= 1e-6f), float3(1.0f), Cd >= 0.9999f); break;
        case 8u:  B = select(1.0f - 2.0f * (1.0f - Cs) * (1.0f - Cd), 2.0f * Cs * Cd, Cs <= 0.5f); break;
        case 9u: {
            float3 d = select(sqrt(max(Cd, 0.0f)), ((16.0f * Cd - 12.0f) * Cd + 4.0f) * Cd, Cd <= 0.25f);
            B = select(Cd + (2.0f * Cs - 1.0f) * (d - Cd), Cd - (1.0f - 2.0f * Cs) * Cd * (1.0f - Cd), Cs <= 0.5f); break;
        }
        case 10u: B = abs(Cd - Cs); break;
        case 11u: B = Cd + Cs - 2.0f * Cd * Cs; break;
        case 12u: B = set_lum_f(set_sat_f(Cs, sat_f(Cd)), lum_f(Cd)); break;
        case 13u: B = set_lum_f(set_sat_f(Cd, sat_f(Cs)), lum_f(Cd)); break;
        case 14u: B = set_lum_f(Cs, lum_f(Cd)); break;
        case 15u: B = set_lum_f(Cd, lum_f(Cs)); break;
        default: break;
    }
    float3 outRGB = (1.0f - da) * float3(src.rgb) + (1.0f - sa) * float3(dst.rgb) + sa * da * B;
    float outA = clamp(sa + da - sa * da, 0.0f, 1.0f);
    return half4(half3(clamp(outRGB, 0.0f, outA)), half(outA));
}

static inline half4 apply_color_filter(half4 c, float4 cf) {
    if (cf.w == 0.0f || c.a <= half(1e-5h)) return c;
    float a = float(c.a);
    float3 rgb = float3(c.rgb) / a;
    float lum = dot(rgb, float3(0.2126f, 0.7152f, 0.0722f));
    return half4(half3(clamp(rgb * cf.x + lum * cf.y + cf.z, 0.0f, 1.0f) * a), c.a);
}

static inline half eval_mask_cov(half4 m, uint maskMode) {
    if (maskMode == MASK_ALPHA)          return m.a;
    if (maskMode == MASK_LUMINANCE)      return clamp(dot(m.rgb, half3(0.2126h, 0.7152h, 0.0722h)), half(0.0h), half(1.0h));
    if (maskMode == MASK_INVERTED_ALPHA) return half(1.0h) - m.a;
    return half(1.0h);
}

struct LayerVSOut { float4 pos [[position]]; float2 atlasPx, maskPx; };

vertex LayerVSOut vs_layer_op(uint vid [[vertex_id]], constant GroupOpUniforms& g [[buffer(15)]]) {
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    float2 px = g.rect.xy + c * g.rect.zw;
    float2 ndc = (px / max(float2(g.vpW, g.vpH), 1.0f)) * float2(2.0f, -2.0f) + float2(-1.0f, 1.0f);
    return { float4(ndc, 0.0f, 1.0f), g.atlasRect.xy + c * g.atlasRect.zw, g.maskRect.xy + c * g.maskRect.zw };
}

static inline half4 eval_layer_pop5(constant GroupOpUniforms& g, half4 c0, half4 c1, half4 c2, half4 c3, half4 c4) {
    half4 slots[5] = { c0, c1, c2, c3, c4 };
    half4 dst = slots[min(g.dstSlot, 4u)], grp = slots[min(g.srcSlot, 4u)];
    half mc = (g.maskMode != 0u) ? eval_mask_cov(slots[min(g.maskSlot, 4u)], g.maskMode) : half(1.0h);
    return apply_blend_21(apply_color_filter(grp * half(g.alpha) * mc, g.colorFilter), dst, g.blendMode);
}

fragment TBDR2Out     fs_layer_push2() { return { half4(0.0h), half4(0.0h) }; }
fragment TBDR3Out     fs_layer_push3() { return { half4(0.0h), half4(0.0h), half4(0.0h) }; }
fragment TBDRColorOut fs_layer_push()  { return { half4(0.0h), half4(0.0h), half4(0.0h), half4(0.0h), half4(0.0h) }; }

fragment TBDR2Out fs_layer_pop2(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                half4 c0 [[color(0)]], half4 c1 [[color(1)]]) {
    half4 r = eval_layer_pop5(g, c0, c1, half4(0.0h), half4(0.0h), half4(0.0h)); return { r, r };
}
fragment TBDR3Out fs_layer_pop3(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                half4 c0 [[color(0)]], half4 c1 [[color(1)]], half4 c2 [[color(2)]]) {
    half4 r = eval_layer_pop5(g, c0, c1, c2, half4(0.0h), half4(0.0h)); return { r, r, r };
}
fragment TBDRColorOut fs_layer_pop(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                   half4 c0 [[color(0)]], half4 c1 [[color(1)]], half4 c2 [[color(2)]], half4 c3 [[color(3)]], half4 c4 [[color(4)]]) {
    half4 r = eval_layer_pop5(g, c0, c1, c2, c3, c4); return { r, r, r, r, r };
}

static inline half4 sample_scratch_clamped(LayerVSOut in, constant GroupOpUniforms& g,
                                           texture2d<half, access::sample> srcTex,
                                           texture2d<half, access::sample> maskTex, half4 dst) {
    float2 sz = max(float2(srcTex.get_width(), srcTex.get_height()), 1.0f);
    float2 mn = (g.atlasRect.xy + 0.5f) / sz;
    float2 mx = max((g.atlasRect.xy + g.atlasRect.zw - 0.5f) / sz, mn);
    half4 grp = srcTex.sample(kLinSampler, clamp(in.atlasPx / sz, mn, mx));
    half mc = half(1.0h);
    if (g.maskMode != 0u) {
        float2 msz = max(float2(maskTex.get_width(), maskTex.get_height()), 1.0f);
        float2 mmn = (g.maskRect.xy + 0.5f) / msz;
        float2 mmx = max((g.maskRect.xy + g.maskRect.zw - 0.5f) / msz, mmn);
        mc = eval_mask_cov(maskTex.sample(kLinSampler, clamp(in.maskPx / msz, mmn, mmx)), g.maskMode);
    }
    return apply_blend_21(apply_color_filter(grp * half(g.alpha) * mc, g.colorFilter), dst, g.blendMode);
}

fragment half4 fs_layer_pop_scratch(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                    texture2d<half, access::sample> srcTex [[texture(0)]],
                                    texture2d<half, access::sample> maskTex [[texture(1)]], half4 dst [[color(0)]]) {
    return sample_scratch_clamped(in, g, srcTex, maskTex, dst);
}

fragment half4 fs_layer_pop_scratch_nofbf(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                          texture2d<half, access::sample> srcTex [[texture(0)]],
                                          texture2d<half, access::sample> maskTex [[texture(1)]],
                                          texture2d<half, access::read> dstTex [[texture(2)]]) {
    uint2 dc = uint2(clamp(int2(in.pos.xy), int2(0), int2(dstTex.get_width() - 1, dstTex.get_height() - 1)));
    return sample_scratch_clamped(in, g, srcTex, maskTex, dstTex.read(dc));
}

fragment TBDR2Out fs_layer_pop_scratch_tbdr2(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                             texture2d<half, access::sample> srcTex [[texture(0)]],
                                             texture2d<half, access::sample> maskTex [[texture(1)]],
                                             half4 c0 [[color(0)]], half4 c1 [[color(1)]]) {
    half4 dst = (g.dstSlot == 1u) ? c1 : c0;
    half4 r = sample_scratch_clamped(in, g, srcTex, maskTex, dst);
    return (g.dstSlot == 1u) ? TBDR2Out{c0, r} : TBDR2Out{r, c1};
}
fragment TBDR3Out fs_layer_pop_scratch_tbdr3(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                             texture2d<half, access::sample> srcTex [[texture(0)]],
                                             texture2d<half, access::sample> maskTex [[texture(1)]],
                                             half4 c0 [[color(0)]], half4 c1 [[color(1)]], half4 c2 [[color(2)]]) {
    half4 slots[3] = { c0, c1, c2 };
    uint di = min(g.dstSlot, 2u);
    slots[di] = sample_scratch_clamped(in, g, srcTex, maskTex, slots[di]);
    return { slots[0], slots[1], slots[2] };
}
fragment TBDRColorOut fs_layer_pop_scratch_tbdr(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                                                texture2d<half, access::sample> srcTex [[texture(0)]],
                                                texture2d<half, access::sample> maskTex [[texture(1)]],
                                                half4 c0 [[color(0)]], half4 c1 [[color(1)]], half4 c2 [[color(2)]], half4 c3 [[color(3)]], half4 c4 [[color(4)]]) {
    half4 slots[5] = { c0, c1, c2, c3, c4 };
    uint di = min(g.dstSlot, 4u);
    slots[di] = sample_scratch_clamped(in, g, srcTex, maskTex, slots[di]);
    return { slots[0], slots[1], slots[2], slots[3], slots[4] };
}

fragment half4 fs_blit(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                       texture2d<half, access::read> srcTex [[texture(0)]]) {
    int2 maxC = int2((g.scratchW > 0.0f) ? int(g.scratchW) - 1 : int(srcTex.get_width()) - 1,
                     (g.scratchH > 0.0f) ? int(g.scratchH) - 1 : int(srcTex.get_height()) - 1);
    uint2 ac = uint2(clamp(int2(in.atlasPx), int2(0), max(maxC, int2(0))));
    return srcTex.read(ac);
}

fragment half4 fs_blit_linear(LayerVSOut in [[stage_in]], constant GroupOpUniforms& g [[buffer(15)]],
                              texture2d<half, access::sample> srcTex [[texture(0)]]) {
    float2 sz = max(float2(srcTex.get_width(), srcTex.get_height()), 1.0f);
    float2 valid = float2((g.scratchW > 0.0f) ? g.scratchW : sz.x, (g.scratchH > 0.0f) ? g.scratchH : sz.y);
    float2 mn = float2(0.5f) / sz;
    float2 mx = max((valid - 0.5f) / sz, mn);
    return srcTex.sample(kLinSampler, clamp(in.atlasPx / sz, mn, mx));
}

vertex float4 vs_clear(uint vid [[vertex_id]], constant ClearUniforms& cu [[buffer(15)]]) {
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    float2 px = cu.rectDIP.xy + c * cu.rectDIP.zw;
    return float4((px / max(float2(cu.vpW, cu.vpH), 1.0f)) * float2(2.0f, -2.0f) + float2(-1.0f, 1.0f), 1.0f, 1.0f);
}

fragment half4 fs_clear(constant ClearUniforms& cu [[buffer(15)]]) { return half4(cu.color); }

struct CustomOut {
    float4 position   [[position]];
    float2 uv         [[user(loc0)]];
    float2 local_px   [[user(loc1)]];
    float2 size_px    [[user(loc2), flat]];
    float4 color      [[user(loc3), flat]];
    float4 u0         [[user(loc4), flat]];
    float4 u1         [[user(loc5), flat]];
    float4 u2         [[user(loc6), flat]];
    float4 radii_px   [[user(loc7), flat]];
    uint   pflags     [[user(loc8), flat]];
    int    clipIdx    [[user(loc9), flat]];
    float2 screen_dip [[user(loc10)]];
    float  scale      [[user(loc11), flat]];
};

vertex CustomOut vs_custom(uint vid [[vertex_id]], uint iid [[instance_id]],
                           const device Item* items [[buffer(0)]], const device TransformGPU* xforms [[buffer(1)]],
                           const device ParamEntry* params [[buffer(2)]], const device uint* drawIndices [[buffer(3)]],
                           constant FrameUniforms& uni [[buffer(4)]], const device ClipNode* clips [[buffer(5)]]) {
    uint itemIdx = drawIndices[iid] & 0xFFFFFu;
    Item it = items[itemIdx];
    const device TransformGPU& xf = xforms[it.xfFlags & 0xFFFFu];
    uint flags = it.xfFlags >> 16u, paramID = (it.kind >> 8u) & 0xFFFFu;
    float pad = 1.5f * xf.invScaleMax / max(uni.scale, 1e-4f);
    float4 bb = float4(it.geom.x - pad, it.geom.y - pad, it.geom.z + 2.0f * pad, it.geom.w + 2.0f * pad);
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    bool culled = false, axisClipped = false;
    float3 w = clamp_axis_clip_vertex(it, xf, bb, c, clips, uni, culled, axisClipped);
    if (culled) {
        return { float4(-2.0f, -2.0f, 1.0f, 1.0f), float2(0.0f), float2(0.0f), float2(1.0f), float4(0.0f), float4(0.0f), float4(0.0f), float4(0.0f), float4(0.0f), 0u, -1, float2(0.0f), uni.scale };
    }
    float2 screenDIP = w.xy / max(w.z, 1e-4f);
    float2 localDIP = xform_inv(xf, screenDIP);
    float zB = (1.0f - (float(itemIdx) + 1.0f) / float(uni.itemCount + 2u)) * w.z;
    float2 localOffPx = (localDIP - it.geom.xy) * uni.scale, sizePx = max(it.geom.zw * uni.scale, 1e-4f);
    ParamEntry pe = (paramID != 0u) ? params[paramID] : ParamEntry{float4(0.0f), float4(0.0f)};
    int passClip = axisClipped ? -1 : it.clipIdx;
    return { float4(dip_to_ndc_xy(w.xy, w.z, uni), zB, w.z), localOffPx / sizePx, localOffPx, sizePx,
             it.color0, it.param, pe.color, pe.scalars, unpack_radii4(it.extra0, flags) * uni.scale, flags, passClip, screenDIP, uni.scale };
}
