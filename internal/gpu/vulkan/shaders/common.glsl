// Etch Common GLSL 460 Structures & Helpers — ABI matched to internal/gfx/scene/abi.go.

const uint KIND_RECT      = 0u;
const uint KIND_GRADIENT  = 1u;
const uint KIND_SHADOW    = 2u;
const uint KIND_GLYPH     = 3u;
const uint KIND_BEZIER    = 4u;
const uint KIND_GLYPH_RUN = 5u;
const uint KIND_CURVE     = 6u;
const uint KIND_IMAGE     = 7u;
const uint KIND_CUSTOM    = 8u;
const uint KIND_BACKDROP  = 9u;

const uint FLAG_OPAQUE_RECT    = 1u << 0;
const uint FLAG_PARAM_COLOR    = 1u << 1;
const uint FLAG_COLOR_EMOJI    = 1u << 2;
const uint FLAG_SQUIRCLE       = 1u << 3;
const uint FLAG_BEVEL          = 1u << 4;
const uint FLAG_RADII4_PACKED  = 1u << 5;
const uint FLAG_INSET_SHADOW   = 1u << 6;
const uint FLAG_BORDER_DASHED  = 1u << 7;
const uint FLAG_CURVE_EVENODD  = 1u << 12;
const uint FLAG_SUBPIXEL       = 1u << 13;
const uint FLAG_FILTER_NEAREST = 1u << 14;
const uint FLAG_EXTERNAL_TEX   = 1u << 15;

const uint SCENE_FLAG_HAS_AXIS_CLIP = 1u << 0;
const uint SCENE_FLAG_DIRTY_EMPTY   = 1u << 1;

const uint CULL_DOMAIN_VIEWPORT_DIRTY = 0u;
const uint CULL_DOMAIN_TARGET_ROI     = 1u;
const uint CULL_DOMAIN_NONE           = 2u;

const uint CLIP_FLAG_SQUIRCLE  = 1u << 0;
const uint CLIP_FLAG_BEVEL     = 1u << 1;
const uint CLIP_FLAG_UNIFORM   = 1u << 2;
const uint CLIP_FLAG_AXIS_RECT = 1u << 3;

const uint MASK_ALPHA          = 1u;
const uint MASK_LUMINANCE      = 2u;
const uint MASK_INVERTED_ALPHA = 3u;

const uint TEX_FLAG_A8         = 1u << 1;
const uint TEX_FLAG_NV12       = 1u << 2;
const uint TEX_FLAG_BT601      = 1u << 3;
const uint TEX_FLAG_BT2020     = 1u << 4;
const uint TEX_FLAG_FULL_RANGE = 1u << 5;
const uint TEX_FLAG_I420       = 1u << 6;

const float SLUG_EARLY_BREAK_PAD = 1.5;
const float SLUG_BAND_BBOX_EPS   = 1e-3;
const float PI                   = 3.14159265358979323846;

struct Item {
    vec4  geom;
    vec4  color0;
    vec4  param;
    uint  kind;
    int   clipIdx;
    float extra0;
    uint  xfFlags;
};

struct ParamEntry {
    vec4 color;
    vec4 scalars;
};

struct CullBounds {
    float lx0, ly0, lx1, ly1;
    uint  xfFlags, glyphCount, spanId, psoBucket;
};

struct TransformGPU {
    vec4  H[3];
    vec4  InvH[3];
    uint  isPersp, isAxisAligned;
    float invScaleMax;
    uint  frontFacing;
};

struct ClipNode {
    vec4 rect, radii;
    int  parentIdx;
    uint xfIdx, flags, pad0;
};

struct GlyphMetric {
    float u0, v0, du, dv, w, h;
    uint  page, atlasKind;
};

// BrushGPU matches Go 64B layout (color0 at byte offset 24 via scalar float arrays).
struct BrushGPU {
    uint  kind, flags;
    vec2  p0, p1;
    float color0[4];
    float color1[4];
    float stops[2];
};

struct GradientStopGPU {
    vec4  color;
    float offset;
    float pad0, pad1, pad2;
};

struct CurveSegGPU   { vec2 p0, p1, p2, pad; };
struct CurveBandGPU  { uint start, count; };
struct CurveShapeGPU { vec4 bbox; uint hBandStart, vBandStart, segStart, counts; };

struct FrameUniforms {
    uint  itemCount, spanCount;
    float vpW, vpH, scale;
    uint  dirtyRectCount, reserved0, chunkCount;
    float originX, originY, targetW, targetH, dstOffX, dstOffY;
    uint  backdropCount, sceneFlags;
};

struct SpanDescGPU      { uint firstItem, itemCount, chunkStart, chunkCount; vec4 cullRect; };
struct SpanChunkGPU     { uint firstItem, itemCount, spanIdx, cullDomain; };
struct IndirectDrawArgs { uint vertexCount, instanceCount, firstVertex, firstInstance; };
struct TexMeta          { uint texIdx, uvTexIdx, flags, vTexIdx; vec4 roiRect; };

vec3 xform_fwd(TransformGPU xf, vec2 p) {
    return vec3(xf.H[0].x * p.x + xf.H[0].y * p.y + xf.H[0].w,
                xf.H[1].x * p.x + xf.H[1].y * p.y + xf.H[1].w,
                xf.H[2].x * p.x + xf.H[2].y * p.y + xf.H[2].w);
}

vec2 xform_inv(TransformGPU xf, vec2 sp) {
    if (xf.isAxisAligned != 0u) {
        return vec2(xf.InvH[0].x * sp.x + xf.InvH[0].w, xf.InvH[1].y * sp.y + xf.InvH[1].w);
    }
    float wx = xf.InvH[0].x * sp.x + xf.InvH[0].y * sp.y + xf.InvH[0].w;
    float wy = xf.InvH[1].x * sp.x + xf.InvH[1].y * sp.y + xf.InvH[1].w;
    float ww = xf.InvH[2].x * sp.x + xf.InvH[2].y * sp.y + xf.InvH[2].w;
    return (xf.isPersp != 0u) ? (vec2(wx, wy) / max(ww, 1e-5)) : vec2(wx, wy);
}

vec2 dip_to_ndc_xy(vec2 homXY, float ww, FrameUniforms u) {
    vec2 tgt = homXY + (vec2(u.dstOffX, u.dstOffY) - vec2(u.originX, u.originY)) * ww;
    return vec2((tgt.x / max(u.targetW, 1.0)) * 2.0 - ww,
                (tgt.y / max(u.targetH, 1.0)) * 2.0 - ww);
}

vec4 unpack_radii4(float extra0, uint flags) {
    if ((flags & FLAG_RADII4_PACKED) == 0u) return vec4(max(extra0, 0.0));
    uint rp = floatBitsToUint(extra0);
    return vec4(float(rp & 0xFFu), float((rp >> 8u) & 0xFFu), float((rp >> 16u) & 0xFFu), float((rp >> 24u) & 0xFFu));
}

float sd_rounded_box(vec2 p, vec2 b, float r) {
    float rr = min(max(r, 0.0), min(b.x, b.y));
    vec2 q = abs(p) - b + rr;
    return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - rr;
}

float sd_rounded_box4_ext(vec2 p, vec2 b, vec4 r, bool isSquircle, bool isBevel) {
    vec2 rx = (p.x >= 0.0) ? r.yz : r.xw;
    float mmin = min(b.x, b.y);
    float rad = clamp((p.y >= 0.0) ? rx.y : rx.x, 0.0, mmin);
    if (rad <= 0.001) {
        vec2 q0 = abs(p) - b;
        return length(max(q0, 0.0)) + min(max(q0.x, q0.y), 0.0);
    }
    if (isBevel) {
        vec2 q = abs(p) - b + rad;
        vec2 m = max(q, 0.0);
        if (q.x > 0.0 && q.y > 0.0) return (m.x + m.y - rad) * 0.70710678;
        return length(m) + min(max(q.x, q.y), 0.0) - rad;
    }
    if (isSquircle) {
        float s = min(rad * 1.528665, mmin);
        vec2 q = abs(p) - b + s;
        if (q.x > 0.0 && q.y > 0.0) {
            float t = s / rad;
            if (t <= 1.0005) return length(q) - s;
            float invN = -log2(1.0 - 0.29289322 / t);
            float n = 1.0 / invN;
            vec2 u = q / s;
            float g = pow(pow(u.x, n) + pow(u.y, n), invN);
            vec2 ug = u / g;
            float nm1 = n - 1.0;
            vec2 grad = vec2(pow(ug.x, nm1), pow(ug.y, nm1));
            float denom = mix(1.0, length(grad), min(g, 1.0));
            return (g - 1.0) * s / max(denom, 1e-4);
        }
        return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - s;
    }
    vec2 q = abs(p) - b + rad;
    return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - rad;
}

float eval_rect_sdf(vec2 p, vec2 hs, float extra0, uint flags) {
    if ((flags & (FLAG_RADII4_PACKED | FLAG_SQUIRCLE | FLAG_BEVEL)) == 0u) {
        if (extra0 <= 0.0) {
            vec2 q = abs(p) - hs;
            return max(q.x, q.y);
        }
        return sd_rounded_box(p, hs, extra0);
    }
    return sd_rounded_box4_ext(p, hs, unpack_radii4(extra0, flags), (flags & FLAG_SQUIRCLE) != 0u, (flags & FLAG_BEVEL) != 0u);
}
