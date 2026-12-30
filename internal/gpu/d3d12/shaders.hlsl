// Etch Unified HLSL SM 5.1 Shader — ABI matched to internal/gfx/scene/abi.go.

static const uint KIND_RECT      = 0u;
static const uint KIND_GRADIENT  = 1u;
static const uint KIND_SHADOW    = 2u;
static const uint KIND_GLYPH     = 3u;
static const uint KIND_BEZIER    = 4u;
static const uint KIND_GLYPH_RUN = 5u;
static const uint KIND_CURVE     = 6u;
static const uint KIND_IMAGE     = 7u;
static const uint KIND_BACKDROP  = 9u;

static const uint FLAG_OPAQUE_RECT    = 1u << 0;
static const uint FLAG_PARAM_COLOR    = 1u << 1;
static const uint FLAG_COLOR_EMOJI    = 1u << 2;
static const uint FLAG_SQUIRCLE       = 1u << 3;
static const uint FLAG_BEVEL          = 1u << 4;
static const uint FLAG_RADII4_PACKED  = 1u << 5;
static const uint FLAG_INSET_SHADOW   = 1u << 6;
static const uint FLAG_BORDER_DASHED  = 1u << 7;
static const uint FLAG_CURVE_EVENODD  = 1u << 12;
static const uint FLAG_SUBPIXEL       = 1u << 13;
static const uint FLAG_FILTER_NEAREST = 1u << 14;
static const uint FLAG_EXTERNAL_TEX   = 1u << 15;

static const uint SCENE_FLAG_HAS_AXIS_CLIP = 1u << 0;
static const uint SCENE_FLAG_DIRTY_EMPTY   = 1u << 1;

static const uint CULL_DOMAIN_VIEWPORT_DIRTY = 0u;
static const uint CULL_DOMAIN_TARGET_ROI     = 1u;
static const uint CULL_DOMAIN_NONE           = 2u;

static const uint CLIP_FLAG_SQUIRCLE  = 1u << 0;
static const uint CLIP_FLAG_BEVEL     = 1u << 1;
static const uint CLIP_FLAG_UNIFORM   = 1u << 2;
static const uint CLIP_FLAG_AXIS_RECT = 1u << 3;

static const uint MASK_ALPHA          = 1u;
static const uint MASK_LUMINANCE      = 2u;
static const uint MASK_INVERTED_ALPHA = 3u;

static const uint TEX_FLAG_A8         = 1u << 1;
static const uint TEX_FLAG_NV12       = 1u << 2;
static const uint TEX_FLAG_BT601      = 1u << 3;
static const uint TEX_FLAG_BT2020     = 1u << 4;
static const uint TEX_FLAG_FULL_RANGE = 1u << 5;
static const uint TEX_FLAG_I420       = 1u << 6;

static const float SLUG_EARLY_BREAK_PAD = 1.5;
static const float SLUG_BAND_BBOX_EPS   = 1e-3;
static const float PI_F                 = 3.14159265359;

static const uint ATLAS_COLOR_BASE = 16u;
static const uint ATLAS_SHAPE_BASE = 32u;
static const uint BOUND_TEX_BASE   = 48u;

struct Item {
    float4 geom;
    float4 color0;
    float4 param;
    uint   kind;
    int    clipIdx;
    float  extra0;
    uint   xfFlags;
};

struct ParamEntry {
    float4 color;
    float4 scalars;
};

struct CullBounds {
    float lx0, ly0, lx1, ly1;
    uint  xfFlags, glyphCount, spanId, psoBucket;
};

struct TransformGPU {
    float4 H[3];
    float4 InvH[3];
    uint   isPersp, isAxisAligned;
    float  invScaleMax;
    uint   frontFacing;
};

struct ClipNode {
    float4 rect;
    float4 radii;
    int    parentIdx;
    uint   xfIdx, flags, pad0;
};

struct GlyphInst {
    uint dxyQ4;
    uint metFlags;
};

struct GlyphMetric {
    float u0, v0, du, dv, w, h;
    uint  page, atlasKind;
};

struct BrushGPU {
    uint   kind, flags;
    float2 p0, p1;
    float4 color0;
    float4 color1;
    float2 stops;
};

struct GradientStopGPU {
    float4 color;
    float  offset;
    float3 pad;
};

struct CurveSegGPU {
    float2 p0, p1, p2, pad;
};

struct CurveBandGPU {
    uint start, count;
};

struct CurveShapeGPU {
    float4 bbox;
    uint   hBandStart, vBandStart, segStart, counts;
};

struct SpanDescGPU {
    uint   firstItem, itemCount, chunkStart, chunkCount;
    float4 cullRect;
};

struct SpanChunkGPU {
    uint firstItem, itemCount, spanIdx, cullDomain;
};

struct IndirectCmdArgs {
    uint baseInstance;
    uint vertexCount;
    uint instanceCount;
    uint vertexStart;
    uint baseInstanceArg;
};

struct TexMeta {
    uint   texIdx, uvTexIdx, flags, vTexIdx;
    float4 roiRect;
};

struct FrameUniforms {
    uint  itemCount, spanCount;
    float vpW, vpH, scale;
    uint  dirtyRectCount, reserved0, chunkCount;
    float originX, originY, targetW, targetH, dstOffX, dstOffY;
    uint  backdropCount, sceneFlags;
};

struct GroupOpUniforms {
    float4 rect, atlasRect, maskRect, colorFilter;
    float  vpW, vpH, alpha;
    uint   blendMode, maskMode, dstSlot, srcSlot, maskSlot;
    float  scratchW, scratchH, effectPad, pad0;
};

struct ClearUniforms {
    float4 rectDIP, color;
    float  vpW, vpH, pad0, pad1;
};

struct BlurParams {
    int2   roiOriginPx, srcSizePx, dstSizePx;
    float  radiusPx, progStartFrac;
    float4 copyROI;
    float4 layerBounds;
    float2 progDir;
    float2 sigmaScaleXY;
};

cbuffer RootCB : register(b0, space0) {
    float4 g_cb[8];
};

cbuffer RootIdx : register(b1, space0) {
    uint4 g_idx[2];
};

SamplerState kLinSampler  : register(s0, space0);
SamplerState kNearSampler : register(s1, space0);

// Frame buffer SRVs (t0..t21, space0)
StructuredBuffer<Item>            g_items        : register(t0,  space0);
StructuredBuffer<CullBounds>      g_bounds       : register(t1,  space0);
StructuredBuffer<TransformGPU>    g_xforms       : register(t2,  space0);
StructuredBuffer<ClipNode>        g_clips        : register(t3,  space0);
StructuredBuffer<ParamEntry>      g_params       : register(t4,  space0);
StructuredBuffer<GlyphInst>       g_glyphInsts   : register(t5,  space0);
StructuredBuffer<GlyphMetric>     g_glyphMetrics : register(t6,  space0);
StructuredBuffer<CurveShapeGPU>   g_curveShapes  : register(t7,  space0);
StructuredBuffer<CurveSegGPU>     g_curveSegs    : register(t8,  space0);
StructuredBuffer<CurveBandGPU>    g_curveBands   : register(t9,  space0);
StructuredBuffer<uint>            g_curveIndices : register(t10, space0);
StructuredBuffer<BrushGPU>        g_brushes      : register(t11, space0);
StructuredBuffer<GradientStopGPU> g_gradStops    : register(t12, space0);
StructuredBuffer<uint>            g_texSlotMap   : register(t13, space0);
StructuredBuffer<TexMeta>         g_texMetas     : register(t14, space0);
StructuredBuffer<uint>            g_visAll       : register(t15, space0);
StructuredBuffer<uint>            g_visOpq       : register(t16, space0);
StructuredBuffer<float4>          g_dirtyRects   : register(t17, space0);
StructuredBuffer<SpanDescGPU>     g_spans        : register(t18, space0);
StructuredBuffer<SpanChunkGPU>    g_chunks       : register(t19, space0);
StructuredBuffer<uint>            g_cullCounts   : register(t20, space0);
StructuredBuffer<uint>            g_cullOffsets  : register(t21, space0);

// Frame buffer UAVs (u0..u4, space0)
RWStructuredBuffer<uint>            g_cullCountsUAV  : register(u0, space0);
RWStructuredBuffer<uint>            g_cullOffsetsUAV : register(u1, space0);
RWStructuredBuffer<uint>            g_visAllUAV      : register(u2, space0);
RWStructuredBuffer<uint>            g_visOpqUAV      : register(u3, space0);
RWStructuredBuffer<IndirectCmdArgs> g_indArgsUAV     : register(u4, space0);

// Pass-local textures (t0..t2, space1; u0, space1)
Texture2D<float4>   g_passTex0 : register(t0, space1);
Texture2D<float4>   g_passTex1 : register(t1, space1);
Texture2D<float4>   g_passTex2 : register(t2, space1);
RWTexture2D<float4> g_passUAV0 : register(u0, space1);

// Unified frame texture table (t0..t95, space2): 0..15 Mask, 16..31 Color, 32..47 Shape, 48..95 Images/Backdrops
Texture2D<float4> g_textures[96] : register(t0, space2);

FrameUniforms get_frame_uni() {
    FrameUniforms u;
    u.itemCount      = asuint(g_cb[0].x);
    u.spanCount      = asuint(g_cb[0].y);
    u.vpW            = g_cb[0].z;
    u.vpH            = g_cb[0].w;
    u.scale          = g_cb[1].x;
    u.dirtyRectCount = asuint(g_cb[1].y);
    u.reserved0      = asuint(g_cb[1].z);
    u.chunkCount     = asuint(g_cb[1].w);
    u.originX        = g_cb[2].x;
    u.originY        = g_cb[2].y;
    u.targetW        = g_cb[2].z;
    u.targetH        = g_cb[2].w;
    u.dstOffX        = g_cb[3].x;
    u.dstOffY        = g_cb[3].y;
    u.backdropCount  = asuint(g_cb[3].z);
    u.sceneFlags     = asuint(g_cb[3].w);
    return u;
}

GroupOpUniforms get_group_uni() {
    GroupOpUniforms g;
    g.rect        = g_cb[0];
    g.atlasRect   = g_cb[1];
    g.maskRect    = g_cb[2];
    g.colorFilter = g_cb[3];
    g.vpW         = g_cb[4].x;
    g.vpH         = g_cb[4].y;
    g.alpha       = g_cb[4].z;
    g.blendMode   = asuint(g_cb[4].w);
    g.maskMode    = asuint(g_cb[5].x);
    g.dstSlot     = asuint(g_cb[5].y);
    g.srcSlot     = asuint(g_cb[5].z);
    g.maskSlot    = asuint(g_cb[5].w);
    g.scratchW    = g_cb[6].x;
    g.scratchH    = g_cb[6].y;
    g.effectPad   = g_cb[6].z;
    g.pad0        = g_cb[6].w;
    return g;
}

ClearUniforms get_clear_uni() {
    ClearUniforms c;
    c.rectDIP = g_cb[0];
    c.color   = g_cb[1];
    c.vpW     = g_cb[2].x;
    c.vpH     = g_cb[2].y;
    c.pad0    = g_cb[2].z;
    c.pad1    = g_cb[2].w;
    return c;
}

BlurParams get_blur_uni() {
    BlurParams bp;
    bp.roiOriginPx   = asint(g_cb[0].xy);
    bp.srcSizePx     = asint(g_cb[0].zw);
    bp.dstSizePx     = asint(g_cb[1].xy);
    bp.radiusPx      = g_cb[1].z;
    bp.progStartFrac = g_cb[1].w;
    bp.copyROI       = g_cb[2];
    bp.layerBounds   = g_cb[3];
    bp.progDir       = g_cb[4].xy;
    bp.sigmaScaleXY  = g_cb[4].zw;
    return bp;
}

float3 xform_fwd(TransformGPU xf, float2 p) {
    return float3(xf.H[0].x * p.x + xf.H[0].y * p.y + xf.H[0].w,
                  xf.H[1].x * p.x + xf.H[1].y * p.y + xf.H[1].w,
                  xf.H[2].x * p.x + xf.H[2].y * p.y + xf.H[2].w);
}

float2 xform_inv(TransformGPU xf, float2 sp) {
    if (xf.isAxisAligned != 0u) {
        return float2(xf.InvH[0].x * sp.x + xf.InvH[0].w, xf.InvH[1].y * sp.y + xf.InvH[1].w);
    }
    float wx = xf.InvH[0].x * sp.x + xf.InvH[0].y * sp.y + xf.InvH[0].w;
    float wy = xf.InvH[1].x * sp.x + xf.InvH[1].y * sp.y + xf.InvH[1].w;
    float ww = xf.InvH[2].x * sp.x + xf.InvH[2].y * sp.y + xf.InvH[2].w;
    return (xf.isPersp != 0u) ? (float2(wx, wy) / max(ww, 1e-5)) : float2(wx, wy);
}

float4 unpack_radii4(float extra0, uint flags) {
    if ((flags & FLAG_RADII4_PACKED) == 0u) {
        float r = max(extra0, 0.0);
        return float4(r, r, r, r);
    }
    uint rp = asuint(extra0);
    return float4(float(rp & 0xFFu), float((rp >> 8u) & 0xFFu), float((rp >> 16u) & 0xFFu), float((rp >> 24u) & 0xFFu));
}

float sd_rounded_box(float2 p, float2 b, float r) {
    float rr = min(max(r, 0.0), min(b.x, b.y));
    float2 q = abs(p) - b + rr;
    return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - rr;
}

float sd_rounded_box4_ext(float2 p, float2 b, float4 r, bool isSquircle, bool isBevel) {
    float2 rx = (p.x >= 0.0) ? r.yz : r.xw;
    float mmin = min(b.x, b.y);
    float rad = clamp((p.y >= 0.0) ? rx.y : rx.x, 0.0, mmin);
    if (rad <= 0.001) {
        float2 q0 = abs(p) - b;
        return length(max(q0, 0.0)) + min(max(q0.x, q0.y), 0.0);
    }
    if (isBevel) {
        float2 q = abs(p) - b + rad;
        float2 m = max(q, 0.0);
        if (q.x > 0.0 && q.y > 0.0) return (m.x + m.y - rad) * 0.70710678;
        return length(m) + min(max(q.x, q.y), 0.0) - rad;
    }
    if (isSquircle) {
        float s = min(rad * 1.528665, mmin);
        float2 q = abs(p) - b + s;
        if (q.x > 0.0 && q.y > 0.0) {
            float t = s / rad;
            if (t <= 1.0005) return length(q) - s;
            float invN = -log2(1.0 - 0.29289322 / t);
            float n = 1.0 / invN;
            float2 u = q / s;
            float g = pow(pow(u.x, n) + pow(u.y, n), invN);
            float2 ug = u / g;
            float nm1 = n - 1.0;
            float2 grad = float2(pow(ug.x, nm1), pow(ug.y, nm1));
            float denom = lerp(1.0, length(grad), min(g, 1.0));
            return (g - 1.0) * s / max(denom, 1e-4);
        }
        return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - s;
    }
    float2 q = abs(p) - b + rad;
    return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - rad;
}

float eval_rect_sdf(float2 p, float2 hs, float extra0, uint flags) {
    if ((flags & (FLAG_RADII4_PACKED | FLAG_SQUIRCLE | FLAG_BEVEL)) == 0u) {
        if (extra0 <= 0.0) {
            float2 q = abs(p) - hs;
            return max(q.x, q.y);
        }
        return sd_rounded_box(p, hs, extra0);
    }
    return sd_rounded_box4_ext(p, hs, unpack_radii4(extra0, flags), (flags & FLAG_SQUIRCLE) != 0u, (flags & FLAG_BEVEL) != 0u);
}

float erf_approx(float x) {
    float s = sign(x);
    x = abs(x);
    float t = 1.0 / (1.0 + 0.3275911 * x);
    float y = 1.0 - (((((1.061405429 * t - 1.453152027) * t + 1.421413741) * t - 0.284496736) * t + 0.254829592) * t) * exp(-x * x);
    return s * y;
}

float eval_shadow_gauss(float dist, float blur, float pxPerDIP) {
    float sigma = max(blur * 0.5, 0.5 / max(pxPerDIP, 1e-4));
    return 0.5 * (1.0 - erf_approx(dist / (sigma * 1.41421356237)));
}

float eval_box_shadow_item(float2 px, Item it, uint flags, float pxPerDIP) {
    float2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
    bool isInset = (flags & FLAG_INSET_SHADOW) != 0u;
    float blur = max(it.param.x, 0.0), spread = it.param.y, rad = max(it.param.z, 0.0);
    float2 b = isInset ? max(hs - spread, float2(0.0, 0.0)) : max(hs + spread, float2(0.0, 0.0));
    bool hasR4 = (flags & FLAG_RADII4_PACKED) != 0u;
    bool sq = (flags & FLAG_SQUIRCLE) != 0u, bv = (flags & FLAG_BEVEL) != 0u;
    bool extR = hasR4 || sq || bv;
    float4 baseR4 = hasR4 ? unpack_radii4(it.extra0, flags) : float4(rad, rad, rad, rad);
    float4 sr = isInset ? max(baseR4 - spread, 0.0) : max(baseR4 + spread * 0.5, 0.0);
    if (isInset) {
        float dBox = extR ? sd_rounded_box4_ext(p, hs, baseR4, sq, bv) : sd_rounded_box(p, hs, rad);
        float covOut = saturate(0.5 - dBox * pxPerDIP);
        if (covOut <= 0.0) return 0.0;
        float dIn = (b.x > 0.0 && b.y > 0.0) ? (extR ? sd_rounded_box4_ext(p, b, sr, sq, bv) : sd_rounded_box(p, b, sr.x)) : max(hs.x, hs.y);
        return covOut * (1.0 - eval_shadow_gauss(dIn, blur, pxPerDIP));
    }
    if (b.x <= 0.0 || b.y <= 0.0) return 0.0;
    float d = extR ? sd_rounded_box4_ext(p, b, sr, sq, bv) : sd_rounded_box(p, b, sr.x);
    return eval_shadow_gauss(d, blur, pxPerDIP);
}

float sd_quad_bezier(float2 pos, float2 A, float2 B, float2 C) {
    float2 a = B - A, b = A - 2.0 * B + C, c = a * 2.0, d = A - pos;
    float bb = dot(b, b), ee = dot(C - A, C - A), coord2 = max(dot(A, A), dot(C, C));
    if (bb <= max(ee * 1e-6, coord2 * 1e-11) || bb < 1e-12) {
        float t = (ee > 1e-12) ? saturate(dot(pos - A, C - A) / ee) : 0.0;
        float2 dp = (A + (C - A) * t) - pos;
        return length(dp);
    }
    float kk = 1.0 / bb;
    float kx = kk * dot(a, b), ky = kk * (2.0 * dot(a, a) + dot(d, b)) / 3.0, kz = kk * dot(d, a);
    float p = ky - kx * kx, q = kx * (2.0 * kx * kx - 3.0 * ky) + kz, h = q * q + 4.0 * p * p * p;
    float res;
    if (h >= 0.0) {
        h = sqrt(h);
        float2 x = (float2(h, -h) - q) * 0.5;
        float2 uv = sign(x) * pow(max(abs(x), 1e-12), 1.0 / 3.0);
        float t = saturate(uv.x + uv.y - kx);
        float2 v = d + (c + b * t) * t;
        res = dot(v, v);
    } else {
        float z = sqrt(-p), v = acos(clamp(q / (p * z * 2.0), -1.0, 1.0)) / 3.0;
        float m = cos(v), n = sin(v) * 1.732050808;
        float3 t = saturate(float3(m + m, -n - m, n - m) * z - kx);
        float2 d1 = d + (c + b * t.x) * t.x, d2 = d + (c + b * t.y) * t.y;
        res = min(dot(d1, d1), dot(d2, d2));
    }
    return sqrt(res);
}

bool solve_quad_roots(float y0, float y1, float y2, uint mask, out float t1, out float t2) {
    t1 = 0.0; t2 = 0.0;
    float disc2 = y1 * y1 - y0 * y2;
    if (mask == 3u && disc2 <= 0.0) return false;
    float a = y0 - 2.0 * y1 + y2, b = y0 - y1, c = y0, disc = sqrt(max(disc2, 0.0));
    if (b >= 0.0) {
        float denom = b + disc;
        t1 = (denom > 1e-20) ? saturate(c / denom) : 0.0;
        t2 = (abs(a) > 1e-20) ? saturate(denom / a) : t1;
    } else {
        float denom = b - disc;
        t2 = (denom < -1e-20) ? saturate(c / denom) : 0.0;
        t1 = (abs(a) > 1e-20) ? saturate(denom / a) : t2;
    }
    return true;
}

float eval_curve_sample(float2 q, float px_per_unit, bool even_odd, CurveShapeGPU shape) {
    uint h_count = shape.counts & 0xffu, v_count = (shape.counts >> 8u) & 0xffu;
    float4 bbox = shape.bbox;
    float eb = SLUG_EARLY_BREAK_PAD / max(px_per_unit, 1e-4);
    float w_h = 0.0, min_dh = 1e6, w_v = 0.0, min_dv = 1e6;

    if (h_count > 0u && q.y >= bbox.y - SLUG_BAND_BBOX_EPS && q.y <= bbox.w + SLUG_BAND_BBOX_EPS) {
        int hb = clamp(int(floor((q.y - bbox.y) / max(bbox.w - bbox.y, 1e-6) * float(h_count))), 0, int(h_count) - 1);
        CurveBandGPU band = g_curveBands[shape.hBandStart + uint(hb)];
        for (uint i = 0u; i < band.count; i++) {
            CurveSegGPU s = g_curveSegs[g_curveIndices[band.start + i]];
            float2 p0 = s.p0 - q, p1 = s.p1 - q, p2 = s.p2 - q;
            if (max(p0.x, max(p1.x, p2.x)) < -eb) break;
            uint code = ((p0.y > 0.0) ? 1u : 0u) | ((p1.y > 0.0) ? 2u : 0u) | ((p2.y > 0.0) ? 4u : 0u);
            uint mask = (0x2E74u >> (code * 2u)) & 3u;
            if (mask == 0u) continue;
            if (min(p0.x, min(p1.x, p2.x)) >= eb) {
                if (mask == 1u) w_h -= 1.0; else if (mask == 2u) w_h += 1.0;
                continue;
            }
            float t1, t2;
            if (!solve_quad_roots(p0.y, p1.y, p2.y, mask, t1, t2)) continue;
            if ((mask & 1u) != 0u) {
                float x1 = (p0.x - 2.0 * p1.x + p2.x) * t1 * t1 - 2.0 * (p0.x - p1.x) * t1 + p0.x;
                w_h -= saturate(0.5 + x1 * px_per_unit);
                min_dh = min(min_dh, abs(x1) * px_per_unit);
            }
            if ((mask & 2u) != 0u) {
                float x2 = (p0.x - 2.0 * p1.x + p2.x) * t2 * t2 - 2.0 * (p0.x - p1.x) * t2 + p0.x;
                w_h += saturate(0.5 + x2 * px_per_unit);
                min_dh = min(min_dh, abs(x2) * px_per_unit);
            }
        }
    }

    if (v_count > 0u && q.x >= bbox.x - SLUG_BAND_BBOX_EPS && q.x <= bbox.z + SLUG_BAND_BBOX_EPS) {
        int vb = clamp(int(floor((q.x - bbox.x) / max(bbox.z - bbox.x, 1e-6) * float(v_count))), 0, int(v_count) - 1);
        CurveBandGPU band = g_curveBands[shape.vBandStart + uint(vb)];
        for (uint i = 0u; i < band.count; i++) {
            CurveSegGPU s = g_curveSegs[g_curveIndices[band.start + i]];
            float2 p0 = s.p0 - q, p1 = s.p1 - q, p2 = s.p2 - q;
            if (max(p0.y, max(p1.y, p2.y)) < -eb) break;
            uint code = ((p0.x > 0.0) ? 1u : 0u) | ((p1.x > 0.0) ? 2u : 0u) | ((p2.x > 0.0) ? 4u : 0u);
            uint mask = (0x2E74u >> (code * 2u)) & 3u;
            if (mask == 0u) continue;
            if (min(p0.y, min(p1.y, p2.y)) >= eb) {
                if (mask == 1u) w_v -= 1.0; else if (mask == 2u) w_v += 1.0;
                continue;
            }
            float t1, t2;
            if (!solve_quad_roots(p0.x, p1.x, p2.x, mask, t1, t2)) continue;
            if ((mask & 1u) != 0u) {
                float y1 = (p0.y - 2.0 * p1.y + p2.y) * t1 * t1 - 2.0 * (p0.y - p1.y) * t1 + p0.y;
                w_v -= saturate(0.5 + y1 * px_per_unit);
                min_dv = min(min_dv, abs(y1) * px_per_unit);
            }
            if ((mask & 2u) != 0u) {
                float y2 = (p0.y - 2.0 * p1.y + p2.y) * t2 * t2 - 2.0 * (p0.y - p1.y) * t2 + p0.y;
                w_v += saturate(0.5 + y2 * px_per_unit);
                min_dv = min(min_dv, abs(y2) * px_per_unit);
            }
        }
    }

    float cov_h = even_odd ? (1.0 - abs(fmod(abs(w_h), 2.0) - 1.0)) : saturate(abs(w_h));
    float cov_v = even_odd ? (1.0 - abs(fmod(abs(w_v), 2.0) - 1.0)) : saturate(abs(w_v));
    float wh = saturate(1.0 - max(min_dh - 0.5, 0.0)) + 1e-4;
    float wv = saturate(1.0 - max(min_dv - 0.5, 0.0)) + 1e-4;
    return (cov_h * wh + cov_v * wv) / (wh + wv);
}

float eval_curve_fill_banded(float2 q, float px_per_unit, bool even_odd, CurveShapeGPU shape) {
    if (px_per_unit >= 1.9) {
        return eval_curve_sample(q, px_per_unit, even_odd, shape);
    }
    float inv = 1.0 / max(px_per_unit, 1e-4);
    float sPx = px_per_unit * 2.0;
    float c0 = eval_curve_sample(q + float2(-0.125, -0.375) * inv, sPx, even_odd, shape);
    float c1 = eval_curve_sample(q + float2( 0.375, -0.125) * inv, sPx, even_odd, shape);
    float c2 = eval_curve_sample(q + float2(-0.375,  0.125) * inv, sPx, even_odd, shape);
    float c3 = eval_curve_sample(q + float2( 0.125,  0.375) * inv, sPx, even_odd, shape);
    float cov = 0.25 * (c0 + c1 + c2 + c3);
    float minExtPx = min(shape.bbox.z - shape.bbox.x, shape.bbox.w - shape.bbox.y) * px_per_unit;
    if (minExtPx < 36.0 && cov > 0.0 && cov < 1.0) {
        float k = 0.45 * saturate(1.0 - max(minExtPx - 20.0, 0.0) / 16.0);
        cov = (cov * (k + 1.0)) / (cov * k + 1.0);
    }
    return cov;
}

float eval_clip_chain(float2 screenDIP, int clipIdx, float scale) {
    float cov = 1.0;
    int idx = clipIdx;
    for (int depth = 0; depth < 16 && idx >= 0; depth++) {
        ClipNode cn = g_clips[idx];
        TransformGPU xf = g_xforms[cn.xfIdx];
        float2 lp = xform_inv(xf, screenDIP);
        float pxPerDIP = scale / max(xf.invScaleMax, 1e-4);
        float2 hs = cn.rect.zw * 0.5, p = (lp - cn.rect.xy) - hs;
        float d = ((cn.flags & (CLIP_FLAG_SQUIRCLE | CLIP_FLAG_BEVEL)) == 0u && (cn.flags & CLIP_FLAG_UNIFORM) != 0u)
            ? sd_rounded_box(p, hs, cn.radii.x)
            : sd_rounded_box4_ext(p, hs, cn.radii, (cn.flags & CLIP_FLAG_SQUIRCLE) != 0u, (cn.flags & CLIP_FLAG_BEVEL) != 0u);
        cov *= saturate(0.5 - d * pxPerDIP);
        if (cov <= 0.001) return 0.0;
        idx = cn.parentIdx;
    }
    return cov;
}

float3 oklab_to_linear_srgb(float L, float a, float b) {
    float l_ = L + 0.3963377774 * a + 0.2158037573 * b;
    float m_ = L - 0.1055613458 * a - 0.0638541728 * b;
    float s_ = L - 0.0894841775 * a - 1.2914855480 * b;
    float l3 = l_ * l_ * l_, m3 = m_ * m_ * m_, s3 = s_ * s_ * s_;
    return saturate(float3(
        +4.0767416621 * l3 - 3.3077115913 * m3 + 0.2309699292 * s3,
        -1.2684380046 * l3 + 2.6097574011 * m3 - 0.3413193965 * s3,
        -0.0041960863 * l3 - 0.7034186147 * m3 + 1.7076147010 * s3));
}

float srgb_to_linear(float c) {
    c = saturate(c);
    return (c <= 0.04045) ? (c / 12.92) : pow((c + 0.055) / 1.055, 2.4);
}
float linear_to_srgb(float c) {
    c = saturate(c);
    return (c <= 0.0031308) ? (c * 12.92) : (1.055 * pow(c, 1.0 / 2.4) - 0.055);
}
float3 linear_to_srgb3(float3 c) {
    return float3(linear_to_srgb(c.x), linear_to_srgb(c.y), linear_to_srgb(c.z));
}
float signed_cbrt(float x) { return (x < 0.0) ? -pow(-x, 1.0 / 3.0) : pow(x, 1.0 / 3.0); }

float4 mix_grad_colors(float4 c0, float4 c1, float frac, bool isOklab, bool isLinear) {
    if (!isOklab && !isLinear) return lerp(c0, c1, frac);
    float a = lerp(c0.a, c1.a, frac);
    if (a <= 1e-6) return float4(0.0, 0.0, 0.0, 0.0);
    float3 rgb0 = (c0.a > 1e-6) ? (c0.rgb / c0.a) : (c1.rgb / max(c1.a, 1e-6));
    float3 rgb1 = (c1.a > 1e-6) ? (c1.rgb / c1.a) : rgb0;
    float tCol = saturate((frac * c1.a) / a);
    float3 lr0 = float3(srgb_to_linear(rgb0.r), srgb_to_linear(rgb0.g), srgb_to_linear(rgb0.b));
    float3 lr1 = float3(srgb_to_linear(rgb1.r), srgb_to_linear(rgb1.g), srgb_to_linear(rgb1.b));
    if (isOklab) {
        float3 lms0 = float3(signed_cbrt(dot(lr0, float3(0.4122214708, 0.5363325363, 0.0514459929))),
                             signed_cbrt(dot(lr0, float3(0.2119034982, 0.6806995451, 0.1073969566))),
                             signed_cbrt(dot(lr0, float3(0.0883024619, 0.2817188376, 0.6299787005))));
        float3 lms1 = float3(signed_cbrt(dot(lr1, float3(0.4122214708, 0.5363325363, 0.0514459929))),
                             signed_cbrt(dot(lr1, float3(0.2119034982, 0.6806995451, 0.1073969566))),
                             signed_cbrt(dot(lr1, float3(0.0883024619, 0.2817188376, 0.6299787005))));
        float3 lab0 = float3(dot(lms0, float3(0.2104542553, 0.7936177850, -0.0040720468)),
                             dot(lms0, float3(1.9779984951, -2.4285922050, 0.4505937099)),
                             dot(lms0, float3(0.0259040371, 0.7827717662, -0.8086757660)));
        float3 lab1 = float3(dot(lms1, float3(0.2104542553, 0.7936177850, -0.0040720468)),
                             dot(lms1, float3(1.9779984951, -2.4285922050, 0.4505937099)),
                             dot(lms1, float3(0.0259040371, 0.7827717662, -0.8086757660)));
        float3 lab = lerp(lab0, lab1, tCol);
        return float4(linear_to_srgb3(oklab_to_linear_srgb(lab.x, lab.y, lab.z)) * a, a);
    }
    return float4(linear_to_srgb3(lerp(lr0, lr1, tCol)) * a, a);
}

float4 sample_grad_stops(float t, uint stopStart, uint stopCount, bool isOklab) {
    float x = saturate(t);
    GradientStopGPU prev = g_gradStops[stopStart];
    float4 c = prev.color;
    if (x > prev.offset && stopCount > 1u) {
        c = g_gradStops[stopStart + stopCount - 1u].color;
        for (uint i = 1u; i < min(stopCount, 255u); i++) {
            GradientStopGPU cur = g_gradStops[stopStart + i];
            if (x <= cur.offset) {
                c = lerp(prev.color, cur.color, (x - prev.offset) / max(cur.offset - prev.offset, 1e-5));
                break;
            }
            prev = cur;
        }
    }
    if (!isOklab) return c;
    return float4(linear_to_srgb3(oklab_to_linear_srgb(c.x, c.y, c.z)) * c.w, c.w);
}

float4 eval_brush_gpu(BrushGPU b, float2 px) {
    float rawT = 0.0;
    if (b.kind == 1u || b.kind == 4u) {
        float2 d = b.p1 - b.p0;
        rawT = dot(px - b.p0, d) / max(dot(d, d), 1e-8);
    } else if (b.kind == 2u) {
        float dist = length(px - b.p0), span = b.p1.y - b.p1.x;
        rawT = (abs(span) > 1e-6) ? ((dist - b.p1.x) / span) : ((dist >= b.p1.y) ? 1.0 : 0.0);
    } else if (b.kind == 3u) {
        float2 d = px - b.p0;
        float a = ((abs(d.x) >= 1e-6 || abs(d.y) >= 1e-6) ? atan2(d.y, d.x) : 0.0) - b.p1.x;
        float twoPi = 2.0 * PI_F;
        a = a - twoPi * floor(a / twoPi);
        rawT = a / ((b.p1.y <= 1e-6) ? twoPi : b.p1.y);
    } else {
        return b.color0;
    }
    float u = rawT;
    if (b.kind != 4u) {
        float s0 = b.stops.x, s1 = (b.stops.x == 0.0 && b.stops.y == 0.0) ? 1.0 : b.stops.y, stopSpan = s1 - s0;
        u = (abs(stopSpan) > 1e-6) ? ((rawT - s0) / stopSpan) : ((rawT >= s1) ? 1.0 : 0.0);
    }
    uint spreadMode = b.flags & 3u;
    float t = (spreadMode == 1u) ? (u - floor(u)) : ((spreadMode == 2u) ? (1.0 - abs(u - 2.0 * floor(u * 0.5) - 1.0)) : saturate(u));
    if ((b.flags & (1u << 4)) != 0u) {
        uint off = (b.flags >> 8u) & 0xFFFFu, cnt = (b.flags >> 24u) & 0xFFu;
        if (cnt > 0u) return sample_grad_stops(t, off, cnt, (b.flags & (1u << 2)) != 0u);
    }
    if (b.kind == 4u) {
        float duty = (b.stops.x > 0.0 && b.stops.x < 1.0) ? b.stops.x : 0.5;
        return (t < duty) ? b.color0 : b.color1;
    }
    return mix_grad_colors(b.color0, b.color1, t, (b.flags & (1u << 2)) != 0u, (b.flags & (1u << 3)) != 0u);
}

float4 sample_tex_item(TexMeta meta, float2 uv, bool nearest) {
    uint tSlot = BOUND_TEX_BASE + min(meta.texIdx, 47u);
    if ((meta.flags & (TEX_FLAG_NV12 | TEX_FLAG_I420)) == 0u) {
        float4 c = nearest
            ? g_textures[NonUniformResourceIndex(tSlot)].SampleLevel(kNearSampler, uv, 0.0)
            : g_textures[NonUniformResourceIndex(tSlot)].SampleLevel(kLinSampler, uv, 0.0);
        return ((meta.flags & TEX_FLAG_A8) != 0u) ? float4(c.r, c.r, c.r, c.r) : c;
    }
    float yVal = nearest
        ? g_textures[NonUniformResourceIndex(tSlot)].SampleLevel(kNearSampler, uv, 0.0).r
        : g_textures[NonUniformResourceIndex(tSlot)].SampleLevel(kLinSampler, uv, 0.0).r;
    float cbVal, crVal;
    if ((meta.flags & TEX_FLAG_I420) != 0u) {
        uint uSlot = BOUND_TEX_BASE + min(meta.uvTexIdx, 47u);
        uint vSlot = BOUND_TEX_BASE + min(meta.vTexIdx, 47u);
        cbVal = nearest
            ? g_textures[NonUniformResourceIndex(uSlot)].SampleLevel(kNearSampler, uv, 0.0).r
            : g_textures[NonUniformResourceIndex(uSlot)].SampleLevel(kLinSampler, uv, 0.0).r;
        crVal = nearest
            ? g_textures[NonUniformResourceIndex(vSlot)].SampleLevel(kNearSampler, uv, 0.0).r
            : g_textures[NonUniformResourceIndex(vSlot)].SampleLevel(kLinSampler, uv, 0.0).r;
    } else {
        uint uvSlot = BOUND_TEX_BASE + min(meta.uvTexIdx, 47u);
        float2 uvSamp = nearest
            ? g_textures[NonUniformResourceIndex(uvSlot)].SampleLevel(kNearSampler, uv, 0.0).rg
            : g_textures[NonUniformResourceIndex(uvSlot)].SampleLevel(kLinSampler, uv, 0.0).rg;
        cbVal = uvSamp.x; crVal = uvSamp.y;
    }
    float y, cb, cr;
    if ((meta.flags & TEX_FLAG_FULL_RANGE) != 0u) {
        y = yVal; cb = cbVal - 0.5; cr = crVal - 0.5;
    } else {
        y = saturate((yVal - 16.0 / 255.0) * (255.0 / 219.0));
        cb = (cbVal - 128.0 / 255.0) * (255.0 / 224.0);
        cr = (crVal - 128.0 / 255.0) * (255.0 / 224.0);
    }
    float3 rgb;
    if ((meta.flags & TEX_FLAG_BT601) != 0u) {
        rgb = float3(y + 1.402 * cr, y - 0.34413629 * cb - 0.71413629 * cr, y + 1.772 * cb);
    } else if ((meta.flags & TEX_FLAG_BT2020) != 0u) {
        rgb = float3(y + 1.4746 * cr, y - 0.16455313 * cb - 0.57135313 * cr, y + 1.8814 * cb);
    } else {
        rgb = float3(y + 1.5748 * cr, y - 0.18732427 * cb - 0.46812427 * cr, y + 1.8556 * cb);
    }
    return float4(saturate(rgb), 1.0);
}

// ---- Compute Kernels: Cull, ROI Blur ----

bool cull_project_hit(CullBounds b, Item it, uint cullDomain, float4 cullRect, FrameUniforms uni) {
    if (cullDomain == CULL_DOMAIN_VIEWPORT_DIRTY && (uni.sceneFlags & SCENE_FLAG_DIRTY_EMPTY) != 0u) return false;
    if (cullDomain == CULL_DOMAIN_TARGET_ROI && (cullRect.z <= 0.0 || cullRect.w <= 0.0)) return false;
    if (b.lx1 <= b.lx0 || b.ly1 <= b.ly0) return false;
    TransformGPU xf = g_xforms[b.xfFlags & 0xFFFFu];
    if (xf.frontFacing == 0u) return false;
    float sx0, sy0, sx1, sy1;
    if (xf.isAxisAligned != 0u && xf.isPersp == 0u) {
        float px0 = xf.H[0].x * b.lx0 + xf.H[0].w, py0 = xf.H[1].y * b.ly0 + xf.H[1].w;
        float px1 = xf.H[0].x * b.lx1 + xf.H[0].w, py1 = xf.H[1].y * b.ly1 + xf.H[1].w;
        sx0 = min(px0, px1); sx1 = max(px0, px1);
        sy0 = min(py0, py1); sy1 = max(py0, py1);
        if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u && it.clipIdx >= 0 && g_clips[it.clipIdx].parentIdx < 0 && (g_clips[it.clipIdx].flags & CLIP_FLAG_AXIS_RECT) != 0u) {
            float4 cr = g_clips[it.clipIdx].rect;
            sx0 = max(sx0, cr.x); sy0 = max(sy0, cr.y);
            sx1 = min(sx1, cr.x + cr.z); sy1 = min(sy1, cr.y + cr.w);
            if (sx1 <= sx0 || sy1 <= sy0) return false;
        }
    } else {
        float3 inPoly[4];
        inPoly[0] = xform_fwd(xf, float2(b.lx0, b.ly0));
        inPoly[1] = xform_fwd(xf, float2(b.lx1, b.ly0));
        inPoly[2] = xform_fwd(xf, float2(b.lx1, b.ly1));
        inPoly[3] = xform_fwd(xf, float2(b.lx0, b.ly1));
        float3 outPoly[8];
        uint outN = 0u;
        float3 prev = inPoly[3];
        bool prevIn = prev.z >= 1e-3;
        for (uint k = 0u; k < 4u; k++) {
            float3 cur = inPoly[k];
            bool curIn = cur.z >= 1e-3;
            if (curIn != prevIn) {
                float f = (1e-3 - prev.z) / (cur.z - prev.z);
                outPoly[outN++] = float3(prev.x + f * (cur.x - prev.x), prev.y + f * (cur.y - prev.y), 1e-3);
            }
            if (curIn) outPoly[outN++] = cur;
            prev = cur;
            prevIn = curIn;
        }
        if (outN < 3u) return false;
        sx0 = 1e9; sy0 = 1e9; sx1 = -1e9; sy1 = -1e9;
        for (uint k2 = 0u; k2 < outN; k2++) {
            float2 p = outPoly[k2].xy / outPoly[k2].z;
            sx0 = min(sx0, p.x); sy0 = min(sy0, p.y); sx1 = max(sx1, p.x); sy1 = max(sy1, p.y);
        }
    }
    if (cullDomain == CULL_DOMAIN_NONE) return true;
    if (cullDomain == CULL_DOMAIN_TARGET_ROI) {
        return sx1 > cullRect.x && sx0 < cullRect.x + cullRect.z && sy1 > cullRect.y && sy0 < cullRect.y + cullRect.w;
    }
    if (sx1 <= 0.0 || sx0 >= uni.vpW || sy1 <= 0.0 || sy0 >= uni.vpH) return false;
    if (uni.dirtyRectCount == 0u) return true;
    for (uint d = 0u; d < uni.dirtyRectCount; d++) {
        float4 dr = g_dirtyRects[d];
        if (sx1 > dr.x && sx0 < dr.x + dr.z && sy1 > dr.y && sy0 < dr.y + dr.w) return true;
    }
    return false;
}

bool is_earlyz_opaque(Item it, uint xfFlags, FrameUniforms uni) {
    uint flags = xfFlags >> 16u;
    if ((it.kind & 0xFFu) != KIND_RECT || (flags & FLAG_OPAQUE_RECT) == 0u || it.param.x != 0.0) return false;
    if ((flags & FLAG_PARAM_COLOR) != 0u) {
        uint pid = (it.kind >> 8u) & 0xFFFFu;
        if (pid == 0u || g_params[pid].color.w < 0.999) return false;
    }
    if (it.clipIdx < 0) return true;
    if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) == 0u) return false;
    TransformGPU xf = g_xforms[xfFlags & 0xFFFFu];
    ClipNode cn = g_clips[it.clipIdx];
    return xf.isAxisAligned != 0u && xf.isPersp == 0u && cn.parentIdx < 0 && (cn.flags & CLIP_FLAG_AXIS_RECT) != 0u;
}

groupshared uint gs_all[64];
groupshared uint gs_opq[64];

[numthreads(64, 1, 1)]
void cs_cull(uint3 tgid3 : SV_GroupID, uint3 lid3 : SV_GroupThreadID) {
    uint tgid = tgid3.x, lid = lid3.x;
    FrameUniforms uni = get_frame_uni();

    uint gAll = 0u, gOpq = 0u;
    if (tgid < uni.chunkCount) {
        SpanChunkGPU ck = g_chunks[tgid];
        float4 cullRect = float4(0.0, 0.0, 0.0, 0.0);
        if (ck.cullDomain == CULL_DOMAIN_TARGET_ROI && ck.spanIdx < uni.spanCount) {
            cullRect = g_spans[ck.spanIdx].cullRect;
        }
        if (lid < ck.itemCount) {
            uint i = ck.firstItem + lid;
            CullBounds b = g_bounds[i];
            Item it = g_items[i];
            if (cull_project_hit(b, it, ck.cullDomain, cullRect, uni)) {
                gAll = max(b.glyphCount, 1u);
                if (is_earlyz_opaque(it, b.xfFlags, uni)) gOpq = 1u;
            }
        }
    }
    gs_all[lid] = gAll;
    gs_opq[lid] = gOpq;
    GroupMemoryBarrierWithGroupSync();
    [unroll]
    for (uint stride = 32u; stride > 0u; stride >>= 1u) {
        if (lid < stride) {
            gs_all[lid] += gs_all[lid + stride];
            gs_opq[lid] += gs_opq[lid + stride];
        }
        GroupMemoryBarrierWithGroupSync();
    }
    if (lid == 0u && tgid < uni.chunkCount) {
        g_cullCountsUAV[tgid * 2u] = gs_all[0];
        g_cullCountsUAV[tgid * 2u + 1u] = gs_opq[0];
    }
}

[numthreads(1, 1, 1)]
void cs_cull_spans(uint3 tid : SV_DispatchThreadID) {
    if (tid.x != 0u) return;
    FrameUniforms uni = get_frame_uni();

    uint sumAll = 0u, sumOpq = 0u;
    if (uni.spanCount == 0u) {
        for (uint c = 0u; c < uni.chunkCount; c++) {
            g_cullOffsetsUAV[c * 2u] = sumAll;
            g_cullOffsetsUAV[c * 2u + 1u] = sumOpq;
            sumAll += g_cullCounts[c * 2u];
            sumOpq += g_cullCounts[c * 2u + 1u];
        }
        IndirectCmdArgs a0;
        a0.baseInstance = 0u; a0.vertexCount = 4u; a0.instanceCount = sumAll; a0.vertexStart = 0u; a0.baseInstanceArg = 0u;
        IndirectCmdArgs a1;
        a1.baseInstance = 0u; a1.vertexCount = 4u; a1.instanceCount = sumOpq; a1.vertexStart = 0u; a1.baseInstanceArg = 0u;
        g_indArgsUAV[0] = a0;
        g_indArgsUAV[1] = a1;
        return;
    }
    for (uint s = 0u; s < uni.spanCount; s++) {
        SpanDescGPU sp = g_spans[s];
        uint spAllStart = sumAll, spOpqStart = sumOpq;
        uint cEnd = min(sp.chunkStart + sp.chunkCount, uni.chunkCount);
        for (uint c = sp.chunkStart; c < cEnd; c++) {
            g_cullOffsetsUAV[c * 2u] = sumAll;
            g_cullOffsetsUAV[c * 2u + 1u] = sumOpq;
            sumAll += g_cullCounts[c * 2u];
            sumOpq += g_cullCounts[c * 2u + 1u];
        }
        IndirectCmdArgs allCmd;
        allCmd.baseInstance = spAllStart; allCmd.vertexCount = 4u; allCmd.instanceCount = sumAll - spAllStart; allCmd.vertexStart = 0u; allCmd.baseInstanceArg = 0u;
        IndirectCmdArgs opqCmd;
        opqCmd.baseInstance = spOpqStart; opqCmd.vertexCount = 4u; opqCmd.instanceCount = sumOpq - spOpqStart; opqCmd.vertexStart = 0u; opqCmd.baseInstanceArg = 0u;
        g_indArgsUAV[s * 2u + 0u] = allCmd;
        g_indArgsUAV[s * 2u + 1u] = opqCmd;
    }
}

[numthreads(64, 1, 1)]
void cs_cull_scatter(uint3 tgid3 : SV_GroupID, uint3 lid3 : SV_GroupThreadID) {
    uint tgid = tgid3.x, lid = lid3.x;
    FrameUniforms uni = get_frame_uni();

    uint gAll = 0u, gOpq = 0u, idx = 0u;
    if (tgid < uni.chunkCount) {
        SpanChunkGPU ck = g_chunks[tgid];
        float4 cullRect = float4(0.0, 0.0, 0.0, 0.0);
        if (ck.cullDomain == CULL_DOMAIN_TARGET_ROI && ck.spanIdx < uni.spanCount) {
            cullRect = g_spans[ck.spanIdx].cullRect;
        }
        idx = ck.firstItem + lid;
        if (lid < ck.itemCount) {
            CullBounds b = g_bounds[idx];
            Item it = g_items[idx];
            if (cull_project_hit(b, it, ck.cullDomain, cullRect, uni)) {
                gAll = max(b.glyphCount, 1u);
                if (is_earlyz_opaque(it, b.xfFlags, uni)) gOpq = 1u;
            }
        }
    }
    gs_all[lid] = gAll;
    gs_opq[lid] = gOpq;
    GroupMemoryBarrierWithGroupSync();
    [unroll]
    for (uint step = 1u; step < 64u; step <<= 1u) {
        uint a = (lid >= step) ? gs_all[lid - step] : 0u;
        uint o = (lid >= step) ? gs_opq[lid - step] : 0u;
        GroupMemoryBarrierWithGroupSync();
        gs_all[lid] += a;
        gs_opq[lid] += o;
        GroupMemoryBarrierWithGroupSync();
    }
    uint pAll = gs_all[lid] - gAll;
    uint pOpq = gs_opq[lid] - gOpq;
    if (tgid < uni.chunkCount) {
        if (gAll > 0u) {
            uint wAll = g_cullOffsets[tgid * 2u] + pAll;
            for (uint g = 0u; g < gAll; g++) g_visAllUAV[wAll + g] = idx | (g << 20u);
        }
        if (gOpq > 0u) {
            uint wOpq = g_cullOffsets[tgid * 2u + 1u] + pOpq;
            g_visOpqUAV[wOpq] = idx;
        }
    }
}

groupshared float4 gs_tile[24][24];
groupshared float4 gs_tileH[24][16];

float eval_prog_frac(float2 dstCoord, BlurParams bp) {
    float2 lbXY = (bp.layerBounds.z > 0.0 && bp.layerBounds.w > 0.0) ? bp.layerBounds.xy : bp.copyROI.xy;
    float2 lbZW = (bp.layerBounds.z > 0.0 && bp.layerBounds.w > 0.0) ? bp.layerBounds.zw : bp.copyROI.zw;
    float2 screenDIP = bp.copyROI.xy + ((dstCoord + float2(0.5, 0.5)) / max(float2(bp.dstSizePx), float2(1.0, 1.0))) * bp.copyROI.zw;
    float2 uv = saturate((screenDIP - lbXY) / max(lbZW, float2(1e-4, 1e-4)));
    float2 d = bp.progDir;
    float denom = max(abs(d.x) + abs(d.y), 1e-4);
    float t = saturate(dot(uv - float2(0.5, 0.5), d) / denom + 0.5);
    float sf = saturate(bp.progStartFrac);
    return saturate((t - sf) / max(1.0 - sf, 1e-4));
}

[numthreads(16, 16, 1)]
void cs_roi_blur(uint3 gid3 : SV_DispatchThreadID, uint3 lid3 : SV_GroupThreadID, uint3 tgid3 : SV_GroupID) {
    uint2 gid = gid3.xy, lid = lid3.xy, tgid = tgid3.xy;
    BlurParams bp = get_blur_uni();

    const int kApron = 4, kTile = 16, kShared = 24;
    float2 scaleXY = float2(bp.srcSizePx) / max(float2(bp.dstSizePx), float2(1.0, 1.0));
    uint sw, sh;
    g_passTex0.GetDimensions(sw, sh);
    float2 srcSz = max(float2(float(sw), float(sh)), float2(1.0, 1.0));
    float2 minUV = (float2(bp.roiOriginPx) + 0.5) / srcSz;
    float2 maxUV = max((float2(bp.roiOriginPx + bp.srcSizePx) - 0.5) / srcSz, minUV);
    int2 base = int2(tgid * uint(kTile)) - int2(kApron, kApron);
    uint flat = lid.y * uint(kTile) + lid.x;
    for (uint idx = flat; idx < uint(kShared * kShared); idx += uint(kTile * kTile)) {
        int sy = int(idx / uint(kShared)), sx = int(idx % uint(kShared));
        float2 uv = (float2(bp.roiOriginPx) + (float2(base + int2(sx, sy)) + 0.5) * scaleXY) / srcSz;
        gs_tile[sy][sx] = g_passTex0.SampleLevel(kLinSampler, clamp(uv, minUV, maxUV), 0.0);
    }
    GroupMemoryBarrierWithGroupSync();

    float2 sigScale = float2(
        (bp.sigmaScaleXY.x > 0.0) ? bp.sigmaScaleXY.x : (1.0 / max(scaleXY.x, 1.0)),
        (bp.sigmaScaleXY.y > 0.0) ? bp.sigmaScaleXY.y : (1.0 / max(scaleXY.y, 1.0))
    );
    bool isProg = (bp.progDir.x != 0.0 || bp.progDir.y != 0.0);
    if (!isProg) {
        float fullSigma = max(bp.radiusPx * 0.5, 0.0);
        if (fullSigma < 0.25) {
            if (int(gid.x) < bp.dstSizePx.x && int(gid.y) < bp.dstSizePx.y) {
                g_passUAV0[gid] = gs_tile[int(lid.y) + kApron][int(lid.x) + kApron];
            }
            return;
        }
        float sigmaH = fullSigma * sigScale.x;
        float invTwoSig2H = 0.5 / max(sigmaH * sigmaH, 1e-4);
        float weightsH[5];
        weightsH[0] = 1.0;
        float wsumH = 1.0;
        for (int kh = 1; kh <= 4; kh++) {
            float w = (sigmaH < 0.05) ? 0.0 : exp(-float(kh * kh) * invTwoSig2H);
            weightsH[kh] = w;
            wsumH += 2.0 * w;
        }
        float invWSumH = 1.0 / wsumH;
        for (int khi = 0; khi <= 4; khi++) weightsH[khi] *= invWSumH;

        float sigmaV = fullSigma * sigScale.y;
        float invTwoSig2V = 0.5 / max(sigmaV * sigmaV, 1e-4);
        float weightsV[5];
        weightsV[0] = 1.0;
        float wsumV = 1.0;
        for (int kv0 = 1; kv0 <= 4; kv0++) {
            float w = (sigmaV < 0.05) ? 0.0 : exp(-float(kv0 * kv0) * invTwoSig2V);
            weightsV[kv0] = w;
            wsumV += 2.0 * w;
        }
        float invWSumV = 1.0 / wsumV;
        for (int kvi = 0; kvi <= 4; kvi++) weightsV[kvi] *= invWSumV;

        for (uint row = lid.y; row < uint(kShared); row += uint(kTile)) {
            int cx = int(lid.x) + kApron;
            float4 acc = gs_tile[row][cx] * weightsH[0];
            for (int k2 = 1; k2 <= 4; k2++) acc += (gs_tile[row][cx - k2] + gs_tile[row][cx + k2]) * weightsH[k2];
            gs_tileH[row][lid.x] = acc;
        }
        GroupMemoryBarrierWithGroupSync();
        if (int(gid.x) < bp.dstSizePx.x && int(gid.y) < bp.dstSizePx.y) {
            int cy = int(lid.y) + kApron;
            float4 acc = gs_tileH[cy][lid.x] * weightsV[0];
            for (int k3 = 1; k3 <= 4; k3++) acc += (gs_tileH[cy - k3][lid.x] + gs_tileH[cy + k3][lid.x]) * weightsV[k3];
            g_passUAV0[gid] = acc;
        }
        return;
    }

    float maxFullSigma = max(bp.radiusPx * 0.5, 0.0);
    for (uint rowP = lid.y; rowP < uint(kShared); rowP += uint(kTile)) {
        int cx = int(lid.x) + kApron;
        float pf = eval_prog_frac(float2(float(gid.x), float(base.y + int(rowP))), bp);
        float fullSigma = maxFullSigma * pf;
        if (fullSigma < 0.25) {
            gs_tileH[rowP][lid.x] = gs_tile[rowP][cx];
        } else {
            float sigma = fullSigma * sigScale.x;
            float invTwoSig2 = 0.5 / max(sigma * sigma, 1e-4);
            float4 acc = gs_tile[rowP][cx];
            float wsum = 1.0;
            for (int kp = 1; kp <= 4; kp++) {
                float w = (sigma < 0.05) ? 0.0 : exp(-float(kp * kp) * invTwoSig2);
                acc += (gs_tile[rowP][cx - kp] + gs_tile[rowP][cx + kp]) * w;
                wsum += 2.0 * w;
            }
            gs_tileH[rowP][lid.x] = acc * (1.0 / wsum);
        }
    }
    GroupMemoryBarrierWithGroupSync();
    if (int(gid.x) < bp.dstSizePx.x && int(gid.y) < bp.dstSizePx.y) {
        int cy = int(lid.y) + kApron;
        float pf = eval_prog_frac(float2(float(gid.x), float(gid.y)), bp);
        float fullSigma = maxFullSigma * pf;
        if (fullSigma < 0.25) {
            g_passUAV0[gid] = gs_tileH[cy][lid.x];
        } else {
            float sigma = fullSigma * sigScale.y;
            float invTwoSig2 = 0.5 / max(sigma * sigma, 1e-4);
            float4 acc = gs_tileH[cy][lid.x];
            float wsum = 1.0;
            for (int kv = 1; kv <= 4; kv++) {
                float w = (sigma < 0.05) ? 0.0 : exp(-float(kv * kv) * invTwoSig2);
                acc += (gs_tileH[cy - kv][lid.x] + gs_tileH[cy + kv][lid.x]) * w;
                wsum += 2.0 * w;
            }
            g_passUAV0[gid] = acc * (1.0 / wsum);
        }
    }
}

// ---- Vertex & Fragment Shaders: EarlyZ, Unified, Custom, Clear, Layer ----

struct VSOut {
    float4 pos   : SV_Position;
    nointerpolation uint rawId : TEXCOORD0;
};

struct OpaqueVSOut {
    float4 pos   : SV_Position;
    nointerpolation float4 color : COLOR0;
};

struct LayerVSOut {
    float4 pos     : SV_Position;
    float2 atlasPx : TEXCOORD0;
    float2 maskPx  : TEXCOORD1;
    float2 dstPx   : TEXCOORD2;
};

struct CustomOut {
    float2 uv                       : LOC0;
    float2 local_px                 : LOC1;
    nointerpolation float2 size_px  : LOC2;
    nointerpolation float4 color    : LOC3;
    nointerpolation float4 u0       : LOC4;
    nointerpolation float4 u1       : LOC5;
    nointerpolation float4 u2       : LOC6;
    nointerpolation float4 radii_px : LOC7;
    nointerpolation uint   pflags   : LOC8;
    nointerpolation int    clipIdx  : LOC9;
    float2 screen_dip               : LOC10;
    nointerpolation float  scale    : LOC11;
    float4 position                 : SV_Position;
};

float2 dip_to_ndc_xy(float2 homXY, float ww, FrameUniforms uni) {
    float2 tgt = homXY + (float2(uni.dstOffX, uni.dstOffY) - float2(uni.originX, uni.originY)) * ww;
    return float2((tgt.x / max(uni.targetW, 1.0)) * 2.0 - ww,
                  ww - (tgt.y / max(uni.targetH, 1.0)) * 2.0);
}

float4 item_bbox(Item it, uint subIdx, float padLocal) {
    uint kind = it.kind & 0xFFu, flags = it.xfFlags >> 16u;
    if (kind == KIND_GLYPH_RUN) {
        GlyphInst gi = g_glyphInsts[asuint(it.param.x) + subIdx];
        int dxQ4 = (int(gi.dxyQ4 << 16u)) >> 16;
        int dyQ4 = (int(gi.dxyQ4)) >> 16;
        uint metIdx = gi.metFlags & 0xFFFFu;
        GlyphMetric gm = g_glyphMetrics[metIdx];
        float sc = it.param.z > 0.0 ? it.param.z : 1.0;
        float gx = it.geom.x + float(dxQ4) * 0.0625 * sc;
        float gy = it.geom.y + float(dyQ4) * 0.0625 * sc;
        return float4(gx - padLocal, gy - padLocal, gm.w * sc + 2.0 * padLocal, gm.h * sc + 2.0 * padLocal);
    } else if (kind == KIND_GLYPH) {
        return float4(it.geom.x - padLocal, it.geom.y - padLocal, it.geom.z + 2.0 * padLocal, it.geom.w + 2.0 * padLocal);
    } else if (kind == KIND_SHADOW) {
        bool isInset = (flags & FLAG_INSET_SHADOW) != 0u;
        float sigma = max(max(it.param.x, 0.0) * 0.5, padLocal * (1.0 / 3.0));
        float pad = isInset ? padLocal : (max(it.param.y, 0.0) + 3.0 * sigma + 1.0 + padLocal);
        return float4(it.geom.x - pad, it.geom.y - pad, it.geom.z + 2.0 * pad, it.geom.w + 2.0 * pad);
    } else if (kind == KIND_BEZIER) {
        float2 p0 = it.geom.xy, p1 = it.geom.zw, p2 = it.param.xy;
        float p = max(it.param.z, 0.0) + padLocal;
        float2 mn = min(p0, min(p1, p2)) - p, mx = max(p0, max(p1, p2)) + p;
        return float4(mn.x, mn.y, mx.x - mn.x, mx.y - mn.y);
    } else if (kind == KIND_CURVE) {
        CurveShapeGPU sh = g_curveShapes[asuint(it.param.x)];
        return float4(sh.bbox.x - padLocal, sh.bbox.y - padLocal,
                      (sh.bbox.z - sh.bbox.x) + 2.0 * padLocal, (sh.bbox.w - sh.bbox.y) + 2.0 * padLocal);
    }
    return float4(it.geom.x - padLocal, it.geom.y - padLocal, it.geom.z + 2.0 * padLocal, it.geom.w + 2.0 * padLocal);
}

OpaqueVSOut vs_earlyz(uint vid : SV_VertexID, uint iid : SV_InstanceID) {
    FrameUniforms uni = get_frame_uni();

    uint itemIdx = g_visOpq[g_idx[0].x + iid];
    Item it = g_items[itemIdx];
    TransformGPU xf = g_xforms[it.xfFlags & 0xFFFFu];
    uint flags = it.xfFlags >> 16u, paramID = (it.kind >> 8u) & 0xFFFFu;
    float4 r4 = unpack_radii4(it.extra0, flags);
    float inset = ceil(max(max(r4.x, r4.y), max(r4.z, r4.w))) + 1.5 * xf.invScaleMax / max(uni.scale, 1e-4);
    float4 bb = float4(it.geom.x + inset, it.geom.y + inset, max(0.0, it.geom.z - 2.0 * inset), max(0.0, it.geom.w - 2.0 * inset));
    OpaqueVSOut o;
    if (bb.z <= 0.0 || bb.w <= 0.0) {
        o.pos = float4(-2.0, -2.0, 1.0, 1.0);
        o.color = float4(0.0, 0.0, 0.0, 0.0);
        return o;
    }
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    float3 w;
    if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u && it.clipIdx >= 0 && xf.isAxisAligned != 0u && xf.isPersp == 0u &&
        g_clips[it.clipIdx].parentIdx < 0 && (g_clips[it.clipIdx].flags & CLIP_FLAG_AXIS_RECT) != 0u) {
        float3 p0 = xform_fwd(xf, bb.xy), p1 = xform_fwd(xf, bb.xy + bb.zw);
        float4 cr = g_clips[it.clipIdx].rect;
        float2 w0 = max(min(p0.xy, p1.xy), cr.xy), w1 = min(max(p0.xy, p1.xy), cr.xy + cr.zw);
        if (w1.x <= w0.x || w1.y <= w0.y) {
            o.pos = float4(-2.0, -2.0, 1.0, 1.0);
            o.color = float4(0.0, 0.0, 0.0, 0.0);
            return o;
        }
        w = float3(lerp(w0, w1, c), p0.z);
    } else {
        w = xform_fwd(xf, bb.xy + c * bb.zw);
    }
    // Early-Z 0.25-step forward bias: z_A = 1 - (seq + 1.25) / (N + 2)
    float zA = (1.0 - (float(itemIdx) + 1.25) / float(uni.itemCount + 2u)) * w.z;
    float4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? g_params[paramID].color : it.color0;
    o.pos = float4(dip_to_ndc_xy(w.xy, w.z, uni), zA, w.z);
    o.color = baseColF;
    return o;
}

float4 ps_earlyz(OpaqueVSOut inp) : SV_Target { return inp.color; }

VSOut vs_unified(uint vid : SV_VertexID, uint iid : SV_InstanceID) {
    FrameUniforms uni = get_frame_uni();

    uint raw = g_visAll[g_idx[0].x + iid], itemIdx = raw & 0xFFFFFu;
    Item it = g_items[itemIdx];
    TransformGPU xf = g_xforms[it.xfFlags & 0xFFFFu];
    float4 bb = item_bbox(it, (raw >> 20u) & 0x7FFu, 1.5 * xf.invScaleMax / max(uni.scale, 1e-4));
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    VSOut o;
    float3 w;
    bool axisClipped = false;
    if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u && it.clipIdx >= 0 && xf.isAxisAligned != 0u && xf.isPersp == 0u &&
        g_clips[it.clipIdx].parentIdx < 0 && (g_clips[it.clipIdx].flags & CLIP_FLAG_AXIS_RECT) != 0u) {
        float3 p0 = xform_fwd(xf, bb.xy), p1 = xform_fwd(xf, bb.xy + bb.zw);
        float4 cr = g_clips[it.clipIdx].rect;
        float2 w0 = max(min(p0.xy, p1.xy), cr.xy), w1 = min(max(p0.xy, p1.xy), cr.xy + cr.zw);
        if (w1.x <= w0.x || w1.y <= w0.y) {
            o.pos = float4(-2.0, -2.0, 1.0, 1.0);
            o.rawId = raw;
            return o;
        }
        w = float3(lerp(w0, w1, c), p0.z);
        axisClipped = true;
    } else {
        w = xform_fwd(xf, bb.xy + c * bb.zw);
    }
    float zB = (1.0 - (float(itemIdx) + 1.0) / float(uni.itemCount + 2u)) * w.z;
    o.pos = float4(dip_to_ndc_xy(w.xy, w.z, uni), zB, w.z);
    o.rawId = raw | (axisClipped ? 0x80000000u : 0u);
    return o;
}

struct BackdropEval {
    float4 tainted;
    float  cov;
};

struct BackdropOut {
    float4 c0 : SV_Target0;
    float4 c1 : SV_Target1;
};

BackdropEval eval_backdrop_item(VSOut inp) {
    FrameUniforms uni = get_frame_uni();
    BackdropEval outB;
    outB.tainted = float4(0.0, 0.0, 0.0, 0.0);
    outB.cov = 0.0;

    uint itemIdx = inp.rawId & 0xFFFFFu;
    Item it = g_items[itemIdx];
    float2 screenDIP = (inp.pos.xy / max(uni.scale, 1e-4) - float2(uni.dstOffX, uni.dstOffY)) + float2(uni.originX, uni.originY);
    TransformGPU xf = g_xforms[it.xfFlags & 0xFFFFu];
    float clipCov = 1.0;
    if ((inp.rawId & 0x80000000u) == 0u && it.clipIdx >= 0) {
        clipCov = eval_clip_chain(screenDIP, it.clipIdx, uni.scale);
        if (clipCov <= 0.001) return outB;
    }
    float2 px = xform_inv(xf, screenDIP);
    float pxPerDIP = uni.scale / max(xf.invScaleMax, 1e-4);
    uint flags = it.xfFlags >> 16u, paramID = (it.kind >> 8u) & 0xFFFFu, aux = (it.kind >> 24u) & 0xFFu;
    float4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? g_params[paramID].color : it.color0;
    float2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
    float cov = saturate(0.5 - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP);
    if (it.param.y != 0.0 || it.param.z != 0.0) {
        float2 uv = saturate((px - it.geom.xy) / max(it.geom.zw, float2(1e-4, 1e-4)));
        float2 d = it.param.yz;
        float denom = max(abs(d.x) + abs(d.y), 1e-4);
        float t = saturate(dot(uv - float2(0.5, 0.5), d) / denom + 0.5);
        float sf = saturate(it.param.w);
        float progFrac = saturate((t - sf) / max(1.0 - sf, 1e-4));
        cov *= smoothstep(0.0, 0.25, progFrac);
    }
    cov *= clipCov;
    if (cov <= 0.0) return outB;

    uint slot = (aux > 0u && aux < 8u) ? aux : ((paramID > 0u && paramID < 8u) ? paramID : 0u);
    if (slot == 0u && uni.backdropCount > 0u) {
        float3 w0 = xform_fwd(xf, it.geom.xy), w1 = xform_fwd(xf, it.geom.xy + float2(it.geom.z, 0.0));
        float3 w2 = xform_fwd(xf, it.geom.xy + float2(0.0, it.geom.w)), w3 = xform_fwd(xf, it.geom.xy + it.geom.zw);
        float2 bMin = min(min(w0.xy / max(w0.z, 1e-4), w1.xy / max(w1.z, 1e-4)), min(w2.xy / max(w2.z, 1e-4), w3.xy / max(w3.z, 1e-4)));
        float2 bMax = max(max(w0.xy / max(w0.z, 1e-4), w1.xy / max(w1.z, 1e-4)), max(w2.xy / max(w2.z, 1e-4), w3.xy / max(w3.z, 1e-4)));
        uint maxB = min(uni.backdropCount, 7u);
        for (uint bi = maxB; bi >= 1u; bi--) {
            float4 r = g_texMetas[bi].roiRect;
            if (bMax.x > r.x && bMin.x < r.x + r.z && bMax.y > r.y && bMin.y < r.y + r.w) { slot = bi; break; }
        }
        if (slot == 0u) slot = maxB;
    }
    if (slot == 0u) return outB;

    TexMeta tm = g_texMetas[slot];
    uint bSlot = BOUND_TEX_BASE + min(tm.texIdx, 47u);
    uint bw, bh;
    g_textures[NonUniformResourceIndex(bSlot)].GetDimensions(bw, bh);
    float2 texSz = max(float2(float(bw), float(bh)), float2(1.0, 1.0));
    float2 validPx = (tm.uvTexIdx > 0u && tm.vTexIdx > 0u) ? float2(float(tm.uvTexIdx), float(tm.vTexIdx)) : texSz;
    float2 norm = saturate((screenDIP - tm.roiRect.xy) / max(tm.roiRect.zw, float2(1e-4, 1e-4)));
    float2 buv = clamp(norm * validPx, float2(0.5, 0.5), max(validPx - float2(0.5, 0.5), float2(0.5, 0.5))) / texSz;
    float4 bg = ((flags & FLAG_FILTER_NEAREST) != 0u)
        ? g_textures[NonUniformResourceIndex(bSlot)].SampleLevel(kNearSampler, buv, 0.0)
        : g_textures[NonUniformResourceIndex(bSlot)].SampleLevel(kLinSampler, buv, 0.0);
    outB.tainted = bg * (1.0 - baseColF.a) + baseColF;
    outB.cov = cov;
    return outB;
}

BackdropOut ps_backdrop(VSOut inp) {
    BackdropEval b = eval_backdrop_item(inp);
    if (b.cov <= 0.0) discard;
    BackdropOut o;
    o.c0 = b.tainted * b.cov;
    o.c1 = float4(0.0, 0.0, 0.0, b.cov);
    return o;
}

BackdropOut ps_unified(VSOut inp) {
    FrameUniforms uni = get_frame_uni();

    BackdropOut o;
    o.c0 = float4(0.0, 0.0, 0.0, 0.0);
    o.c1 = float4(0.0, 0.0, 0.0, 0.0);

    uint itemIdx = inp.rawId & 0xFFFFFu, subIdx = (inp.rawId >> 20u) & 0x7FFu;
    Item it = g_items[itemIdx];
    float2 screenDIP = (inp.pos.xy / max(uni.scale, 1e-4) - float2(uni.dstOffX, uni.dstOffY)) + float2(uni.originX, uni.originY);
    TransformGPU xf = g_xforms[it.xfFlags & 0xFFFFu];
    float clipCov = 1.0;
    if ((inp.rawId & 0x80000000u) == 0u && it.clipIdx >= 0) {
        clipCov = eval_clip_chain(screenDIP, it.clipIdx, uni.scale);
        if (clipCov <= 0.001) return o;
    }
    float2 px = xform_inv(xf, screenDIP);
    float pxPerDIP = uni.scale / max(xf.invScaleMax, 1e-4);
    uint flags = it.xfFlags >> 16u, kind = it.kind & 0xFFu, paramID = (it.kind >> 8u) & 0xFFFFu, aux = (it.kind >> 24u) & 0xFFu;
    float4 baseColF = ((flags & FLAG_PARAM_COLOR) != 0u && paramID != 0u) ? g_params[paramID].color : it.color0;
    float4 col = float4(0.0, 0.0, 0.0, 0.0);

    if (kind == KIND_RECT) {
        float2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
        float d = eval_rect_sdf(p, hs, it.extra0, flags);
        float outerCov = saturate(0.5 - d * pxPerDIP);
        if (it.param.x > 0.0) {
            float innerCov = saturate(0.5 - (d + it.param.x) * pxPerDIP);
            float ba = (aux == 0u) ? ((baseColF.w > 0.0) ? baseColF.w : saturate(max(it.param.y, max(it.param.z, it.param.w)))) : ((aux == 1u) ? 0.0 : (float(aux - 1u) / 254.0));
            float4 borderC = float4(it.param.yzw, ba);
            if ((flags & FLAG_BORDER_DASHED) != 0u) borderC *= step(0.0, sin((p.x + p.y) * 0.45));
            float4 borderOverBg = borderC + baseColF * (1.0 - borderC.a);
            col = lerp(borderOverBg, baseColF, innerCov) * outerCov;
        } else {
            col = baseColF * outerCov;
        }
    } else if (kind == KIND_GRADIENT) {
        if (paramID != 0u && (flags & FLAG_PARAM_COLOR) == 0u) {
            float2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
            float cov = saturate(0.5 - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP);
            col = eval_brush_gpu(g_brushes[paramID], px) * cov;
        }
    } else if (kind == KIND_SHADOW) {
        col = baseColF * eval_box_shadow_item(px, it, flags, pxPerDIP);
    } else if (kind == KIND_GLYPH || kind == KIND_GLYPH_RUN) {
        float2 gPos = it.geom.xy, gSize = it.geom.zw;
        float4 uvRect = it.param;
        uint page = uint(max(it.extra0, 0.0));
        uint aKind = aux;
        bool isSubpixel = (flags & FLAG_SUBPIXEL) != 0u;
        bool isEmoji = !isSubpixel && ((flags & FLAG_COLOR_EMOJI) != 0u);
        if (kind == KIND_GLYPH_RUN) {
            GlyphInst gi = g_glyphInsts[asuint(it.param.x) + subIdx];
            int dxQ4 = (int(gi.dxyQ4 << 16u)) >> 16;
            int dyQ4 = (int(gi.dxyQ4)) >> 16;
            uint metIdx = gi.metFlags & 0xFFFFu;
            uint giFlags = gi.metFlags >> 16u;
            GlyphMetric gm = g_glyphMetrics[metIdx];
            float sc = it.param.z > 0.0 ? it.param.z : 1.0;
            gPos = it.geom.xy + float2(float(dxQ4), float(dyQ4)) * 0.0625 * sc;
            gSize = float2(gm.w, gm.h) * sc;
            uvRect = float4(gm.u0, gm.v0, gm.du, gm.dv);
            page = (gm.page != 0u || it.extra0 <= 0.0) ? gm.page : uint(it.extra0);
            aKind = gm.atlasKind;
            isSubpixel = (giFlags & FLAG_SUBPIXEL) != 0u;
            isEmoji = !isSubpixel && (((giFlags & FLAG_COLOR_EMOJI) != 0u) || (gm.atlasKind == 2u));
        }
        float2 rel = (px - gPos) / max(gSize, float2(1e-4, 1e-4));
        if (rel.x >= 0.0 && rel.x <= 1.0 && rel.y >= 0.0 && rel.y <= 1.0) {
            float2 uv = uvRect.xy + rel * uvRect.zw;
            uint pIdx = min(page, 15u);
            if (isSubpixel) {
                uint cSlot = ATLAS_COLOR_BASE + pIdx;
                float4 sub = g_textures[NonUniformResourceIndex(cSlot)].SampleLevel(kLinSampler, uv, 0.0);
                float3 covRGB = max(sub.rgb, 0.0) * clipCov;
                float covA = max(sub.a, 0.0) * clipCov;
                o.c0 = float4(baseColF.rgb * covRGB, baseColF.a * covA);
                o.c1 = float4(baseColF.a * covRGB, baseColF.a * covA);
                return o;
            } else if (isEmoji || aKind == 2u) {
                uint cSlot = ATLAS_COLOR_BASE + pIdx;
                col = g_textures[NonUniformResourceIndex(cSlot)].SampleLevel(kLinSampler, uv, 0.0) * baseColF.a;
            } else {
                uint mSlot = (aKind == 1u) ? (ATLAS_SHAPE_BASE + pIdx) : pIdx;
                float mv = max(g_textures[NonUniformResourceIndex(mSlot)].SampleLevel(kLinSampler, uv, 0.0).r, 0.0);
                col = baseColF * mv;
            }
        }
    } else if (kind == KIND_IMAGE) {
        float2 hs = it.geom.zw * 0.5, p = (px - it.geom.xy) - hs;
        float cov = saturate(0.5 - eval_rect_sdf(p, hs, it.extra0, flags) * pxPerDIP);
        float2 uv = it.param.xy + saturate((px - it.geom.xy) / max(it.geom.zw, float2(1e-4, 1e-4))) * it.param.zw;
        uint word = g_texSlotMap[paramID >> 1u];
        uint packedSlot = ((paramID & 1u) != 0u) ? (word >> 16u) : (word & 0xFFFFu);
        uint slot = ((flags & FLAG_EXTERNAL_TEX) != 0u) ? (packedSlot >> 8u) : (packedSlot & 0xFFu);
        if (slot > 0u) col = sample_tex_item(g_texMetas[min(slot, 63u)], uv, (flags & FLAG_FILTER_NEAREST) != 0u) * baseColF * cov;
    } else if (kind == KIND_BACKDROP) {
        BackdropEval be = eval_backdrop_item(inp);
        float4 bc = be.tainted * be.cov;
        o.c0 = bc;
        o.c1 = float4(bc.a, bc.a, bc.a, bc.a);
        return o;
    } else if (kind == KIND_BEZIER) {
        float d = sd_quad_bezier(px, it.geom.xy, it.geom.zw, it.param.xy);
        col = baseColF * saturate(0.5 - (d - max(it.param.z, 0.0)) * pxPerDIP);
    } else if (kind == KIND_CURVE) {
        CurveShapeGPU sh = g_curveShapes[asuint(it.param.x)];
        col = baseColF * eval_curve_fill_banded(px, pxPerDIP, (flags & FLAG_CURVE_EVENODD) != 0u, sh);
    }
    col *= clipCov;
    o.c0 = col;
    o.c1 = float4(col.a, col.a, col.a, col.a);
    return o;
}

// ---- 21 W3C BlendModes + ColorFilter + MaskLayer + LayerPush/Pop + Clear ----

float lum_f(float3 c) { return 0.3 * c.r + 0.59 * c.g + 0.11 * c.b; }
float sat_f(float3 c) { return max(c.r, max(c.g, c.b)) - min(c.r, min(c.g, c.b)); }

float3 clip_color_f(float3 c) {
    float l = lum_f(c), n = min(c.r, min(c.g, c.b)), x = max(c.r, max(c.g, c.b));
    if (n < 0.0) c = l + ((c - l) * l) / max(l - n, 1e-6);
    if (x > 1.0) c = l + ((c - l) * (1.0 - l)) / max(x - l, 1e-6);
    return c;
}
float3 set_lum_f(float3 c, float l) { return clip_color_f(c + (l - lum_f(c))); }
float3 set_sat_f(float3 c, float s) {
    float mn = min(c.r, min(c.g, c.b)), mx = max(c.r, max(c.g, c.b));
    return (mx > mn) ? (((c - mn) * s) / (mx - mn)) : float3(0.0, 0.0, 0.0);
}

float4 apply_blend_21(float4 src, float4 dst, uint mode) {
    if (mode == 0u)  return src + dst * (1.0 - src.a);
    if (mode == 16u || mode == 20u) return min(float4(1.0, 1.0, 1.0, 1.0), src + dst);
    if (mode == 17u) return src * dst.a;
    if (mode == 18u) return dst * src.a;
    if (mode == 19u) return src * (1.0 - dst.a);

    float sa = src.a, da = dst.a;
    float3 Cs = (sa > 1e-6) ? saturate(src.rgb / sa) : float3(0.0, 0.0, 0.0);
    float3 Cd = (da > 1e-6) ? saturate(dst.rgb / da) : float3(0.0, 0.0, 0.0);
    float3 B = Cs;
    switch (mode) {
        case 1u:  B = Cs * Cd; break;
        case 2u:  B = Cs + Cd - Cs * Cd; break;
        case 3u:  B = (Cd <= 0.5) ? (2.0 * Cs * Cd) : (1.0 - 2.0 * (1.0 - Cs) * (1.0 - Cd)); break;
        case 4u:  B = min(Cs, Cd); break;
        case 5u:  B = max(Cs, Cd); break;
        case 6u:  B = (Cd <= 1e-6) ? float3(0.0, 0.0, 0.0) : ((Cs >= 0.9999) ? float3(1.0, 1.0, 1.0) : min(float3(1.0, 1.0, 1.0), Cd / max(1.0 - Cs, float3(1e-6, 1e-6, 1e-6)))); break;
        case 7u:  B = (Cd >= 0.9999) ? float3(1.0, 1.0, 1.0) : ((Cs <= 1e-6) ? float3(0.0, 0.0, 0.0) : (1.0 - min(float3(1.0, 1.0, 1.0), (1.0 - Cd) / max(Cs, float3(1e-6, 1e-6, 1e-6))))); break;
        case 8u:  B = (Cs <= 0.5) ? (2.0 * Cs * Cd) : (1.0 - 2.0 * (1.0 - Cs) * (1.0 - Cd)); break;
        case 9u: {
            float3 d = (Cd <= 0.25) ? (((16.0 * Cd - 12.0) * Cd + 4.0) * Cd) : sqrt(max(Cd, float3(0.0, 0.0, 0.0)));
            B = (Cs <= 0.5) ? (Cd - (1.0 - 2.0 * Cs) * Cd * (1.0 - Cd)) : (Cd + (2.0 * Cs - 1.0) * (d - Cd));
            break;
        }
        case 10u: B = abs(Cd - Cs); break;
        case 11u: B = Cd + Cs - 2.0 * Cd * Cs; break;
        case 12u: B = set_lum_f(set_sat_f(Cs, sat_f(Cd)), lum_f(Cd)); break;
        case 13u: B = set_lum_f(set_sat_f(Cd, sat_f(Cs)), lum_f(Cd)); break;
        case 14u: B = set_lum_f(Cs, lum_f(Cd)); break;
        case 15u: B = set_lum_f(Cd, lum_f(Cs)); break;
        default: break;
    }
    float3 outRGB = (1.0 - da) * src.rgb + (1.0 - sa) * dst.rgb + sa * da * B;
    float outA = saturate(sa + da - sa * da);
    return float4(clamp(outRGB, 0.0, outA), outA);
}

float4 apply_color_filter(float4 c, float4 cf) {
    if (cf.w == 0.0 || c.a <= 1e-5) return c;
    float a = c.a;
    float3 rgb = c.rgb / a;
    float lum = dot(rgb, float3(0.2126, 0.7152, 0.0722));
    return float4(saturate(rgb * cf.x + lum * cf.y + cf.z) * a, a);
}

float eval_mask_cov(float4 m, uint maskMode) {
    if (maskMode == MASK_ALPHA)          return m.a;
    if (maskMode == MASK_LUMINANCE)      return saturate(dot(m.rgb, float3(0.2126, 0.7152, 0.0722)));
    if (maskMode == MASK_INVERTED_ALPHA) return 1.0 - m.a;
    return 1.0;
}

LayerVSOut vs_layer(uint vid : SV_VertexID) {
    GroupOpUniforms g = get_group_uni();
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    float2 px = g.rect.xy + c * g.rect.zw;
    float2 ndc = (px / max(float2(g.vpW, g.vpH), float2(1.0, 1.0))) * float2(2.0, -2.0) + float2(-1.0, 1.0);
    LayerVSOut o;
    o.pos = float4(ndc, 0.0, 1.0);
    o.atlasPx = g.atlasRect.xy + c * g.atlasRect.zw;
    o.maskPx  = g.maskRect.xy + c * g.maskRect.zw;
    o.dstPx   = c * g.atlasRect.zw;
    return o;
}

float4 ps_layer_scratch(LayerVSOut inp) : SV_Target {
    GroupOpUniforms g = get_group_uni();

    uint sw, sh;
    g_passTex0.GetDimensions(sw, sh);
    float2 srcSz = max(float2(float(sw), float(sh)), float2(1.0, 1.0));
    float2 uvMin = (g.atlasRect.xy + float2(0.5, 0.5)) / srcSz;
    float2 uvMax = max(uvMin, (g.atlasRect.xy + g.atlasRect.zw - float2(0.5, 0.5)) / srcSz);
    float4 grp = g_passTex0.SampleLevel(kLinSampler, clamp(inp.atlasPx / srcSz, uvMin, uvMax), 0.0);
    float mc = 1.0;
    if (g.maskMode != 0u) {
        uint mw, mh;
        g_passTex1.GetDimensions(mw, mh);
        float2 maskSz = max(float2(float(mw), float(mh)), float2(1.0, 1.0));
        float2 mMin = (g.maskRect.xy + float2(0.5, 0.5)) / maskSz;
        float2 mMax = max(mMin, (g.maskRect.xy + g.maskRect.zw - float2(0.5, 0.5)) / maskSz);
        mc = eval_mask_cov(g_passTex1.SampleLevel(kLinSampler, clamp(inp.maskPx / maskSz, mMin, mMax), 0.0), g.maskMode);
    }
    float4 src = apply_color_filter(grp * g.alpha * mc, g.colorFilter);
    if (g.blendMode == 0u) return src;
    uint dw, dh;
    g_passTex2.GetDimensions(dw, dh);
    int2 dp = clamp(int2(inp.pos.xy) - int2(int(g_idx[1].z), int(g_idx[1].w)), int2(0, 0), int2(int(dw) - 1, int(dh) - 1));
    float4 dst = g_passTex2.Load(int3(dp, 0));
    return apply_blend_21(src, dst, g.blendMode);
}

float4 ps_blit(LayerVSOut inp) : SV_Target {
    GroupOpUniforms g = get_group_uni();
    uint sw, sh;
    g_passTex0.GetDimensions(sw, sh);
    int maxX = (g.scratchW > 0.0) ? (int(g.scratchW) - 1) : (int(sw) - 1);
    int maxY = (g.scratchH > 0.0) ? (int(g.scratchH) - 1) : (int(sh) - 1);
    int2 ac = clamp(int2(inp.atlasPx), int2(0, 0), max(int2(maxX, maxY), int2(0, 0)));
    return g_passTex0.Load(int3(ac, 0));
}

float4 ps_blit_linear(LayerVSOut inp) : SV_Target {
    GroupOpUniforms g = get_group_uni();
    uint sw, sh;
    g_passTex0.GetDimensions(sw, sh);
    float2 srcSz = max(float2(float(sw), float(sh)), float2(1.0, 1.0));
    float2 valid = float2((g.scratchW > 0.0) ? g.scratchW : srcSz.x, (g.scratchH > 0.0) ? g.scratchH : srcSz.y);
    float2 uvMin = float2(0.5, 0.5) / srcSz;
    float2 uvMax = max((valid - float2(0.5, 0.5)) / srcSz, uvMin);
    return g_passTex0.SampleLevel(kLinSampler, clamp(inp.atlasPx / srcSz, uvMin, uvMax), 0.0);
}

float4 vs_clear(uint vid : SV_VertexID) : SV_Position {
    ClearUniforms cu = get_clear_uni();
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    float2 px = cu.rectDIP.xy + c * cu.rectDIP.zw;
    return float4((px / max(float2(cu.vpW, cu.vpH), float2(1.0, 1.0))) * float2(2.0, -2.0) + float2(-1.0, 1.0), 1.0, 1.0);
}

float4 ps_clear() : SV_Target {
    return get_clear_uni().color;
}

CustomOut vs_custom(uint vid : SV_VertexID, uint iid : SV_InstanceID) {
    FrameUniforms uni = get_frame_uni();

    uint itemIdx = g_visAll[g_idx[0].x + iid] & 0xFFFFFu;
    Item it = g_items[itemIdx];
    TransformGPU xf = g_xforms[it.xfFlags & 0xFFFFu];
    uint flags = it.xfFlags >> 16u, paramID = (it.kind >> 8u) & 0xFFFFu;
    float pad = 1.5 * xf.invScaleMax / max(uni.scale, 1e-4);
    float4 bb = float4(it.geom.x - pad, it.geom.y - pad, it.geom.z + 2.0 * pad, it.geom.w + 2.0 * pad);
    float2 c = float2(float(vid & 1u), float(vid >> 1u));
    CustomOut o = (CustomOut)0;
    float3 w;
    bool axisClipped = false;
    if ((uni.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u && it.clipIdx >= 0 && xf.isAxisAligned != 0u && xf.isPersp == 0u &&
        g_clips[it.clipIdx].parentIdx < 0 && (g_clips[it.clipIdx].flags & CLIP_FLAG_AXIS_RECT) != 0u) {
        float3 p0 = xform_fwd(xf, bb.xy), p1 = xform_fwd(xf, bb.xy + bb.zw);
        float4 cr = g_clips[it.clipIdx].rect;
        float2 w0 = max(min(p0.xy, p1.xy), cr.xy), w1 = min(max(p0.xy, p1.xy), cr.xy + cr.zw);
        if (w1.x <= w0.x || w1.y <= w0.y) {
            o.position = float4(-2.0, -2.0, 1.0, 1.0);
            o.clipIdx = -1;
            o.scale = uni.scale;
            return o;
        }
        w = float3(lerp(w0, w1, c), p0.z);
        axisClipped = true;
    } else {
        w = xform_fwd(xf, bb.xy + c * bb.zw);
    }
    float2 screenDIP = w.xy / max(w.z, 1e-4);
    float2 localDIP = xform_inv(xf, screenDIP);
    float zB = (1.0 - (float(itemIdx) + 1.0) / float(uni.itemCount + 2u)) * w.z;
    float2 localOffPx = (localDIP - it.geom.xy) * uni.scale, sizePx = max(it.geom.zw * uni.scale, float2(1e-4, 1e-4));
    ParamEntry pe = (ParamEntry)0;
    if (paramID != 0u) pe = g_params[paramID];
    o.position = float4(dip_to_ndc_xy(w.xy, w.z, uni), zB, w.z);
    o.uv = localOffPx / sizePx;
    o.local_px = localOffPx;
    o.size_px = sizePx;
    o.color = it.color0;
    o.u0 = it.param;
    o.u1 = pe.color;
    o.u2 = pe.scalars;
    o.radii_px = unpack_radii4(it.extra0, flags) * uni.scale;
    o.pflags = flags;
    o.screen_dip = screenDIP;
    o.clipIdx = axisClipped ? -1 : it.clipIdx;
    o.scale = uni.scale;
    return o;
}
