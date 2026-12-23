#version 460 core
#include "common.glsl"

layout(push_constant) uniform PC { FrameUniforms u; };

layout(std430, set = 0, binding = 0)  readonly buffer ItemsBuf  { Item items[]; };
layout(std430, set = 0, binding = 2)  readonly buffer XfBuf     { TransformGPU xforms[]; };
layout(std430, set = 0, binding = 3)  readonly buffer ClipBuf   { ClipNode clips[]; };
layout(std430, set = 0, binding = 5)  readonly buffer GlyphIBuf { uvec2 glyphInsts[]; };
layout(std430, set = 0, binding = 6)  readonly buffer GlyphMBuf { GlyphMetric glyphMetrics[]; };
layout(std430, set = 0, binding = 7)  readonly buffer ShapeBuf  { CurveShapeGPU curveShapes[]; };
layout(std430, set = 0, binding = 21) readonly buffer VisAllBuf { uint visAllIds[]; };

layout(location = 0) flat out uint v_rawId;

vec4 item_bbox(Item it, uint subIdx, TransformGPU xf, float padLocal) {
    uint kind = it.kind & 0xFFu, flags = it.xfFlags >> 16u;
    if (kind == KIND_GLYPH_RUN) {
        uvec2 gi = glyphInsts[floatBitsToUint(it.param.x) + subIdx];
        float dxQ4 = float(bitfieldExtract(int(gi.x), 0, 16));
        float dyQ4 = float(bitfieldExtract(int(gi.x), 16, 16));
        GlyphMetric gm = glyphMetrics[gi.y & 0xFFFFu];
        float sc = it.param.z > 0.0 ? it.param.z : 1.0;
        float gx = it.geom.x + dxQ4 * 0.0625 * sc;
        float gy = it.geom.y + dyQ4 * 0.0625 * sc;
        return vec4(gx - padLocal, gy - padLocal, gm.w * sc + 2.0 * padLocal, gm.h * sc + 2.0 * padLocal);
    } else if (kind == KIND_GLYPH) {
        vec2 gPos = it.geom.xy;
        return vec4(gPos.x - padLocal, gPos.y - padLocal, it.geom.z + 2.0 * padLocal, it.geom.w + 2.0 * padLocal);
    } else if (kind == KIND_SHADOW) {
        bool isInset = (flags & FLAG_INSET_SHADOW) != 0u;
        float sigma = max(max(it.param.x, 0.0) * 0.5, padLocal * (1.0 / 3.0));
        float pad = isInset ? padLocal : (max(it.param.y, 0.0) + 3.0 * sigma + 1.0 + padLocal);
        return vec4(it.geom.x - pad, it.geom.y - pad, it.geom.z + 2.0 * pad, it.geom.w + 2.0 * pad);
    } else if (kind == KIND_BEZIER) {
        vec2 p0 = it.geom.xy, p1 = it.geom.zw, p2 = it.param.xy;
        float p = max(it.param.z, 0.0) + padLocal;
        vec2 mn = min(p0, min(p1, p2)) - p, mx = max(p0, max(p1, p2)) + p;
        return vec4(mn.x, mn.y, mx.x - mn.x, mx.y - mn.y);
    } else if (kind == KIND_CURVE) {
        CurveShapeGPU sh = curveShapes[floatBitsToUint(it.param.x)];
        return vec4(sh.bbox.x - padLocal, sh.bbox.y - padLocal,
                    (sh.bbox.z - sh.bbox.x) + 2.0 * padLocal, (sh.bbox.w - sh.bbox.y) + 2.0 * padLocal);
    }
    return vec4(it.geom.x - padLocal, it.geom.y - padLocal, it.geom.z + 2.0 * padLocal, it.geom.w + 2.0 * padLocal);
}

void main() {
    uint raw = visAllIds[gl_InstanceIndex];
    uint itemIdx = raw & 0xFFFFFu;
    Item it = items[itemIdx];
    TransformGPU xf = xforms[it.xfFlags & 0xFFFFu];
    vec4 bb = item_bbox(it, raw >> 20u, xf, 1.5 * xf.invScaleMax / max(u.scale, 1e-4));
    vec2 c = vec2(float(gl_VertexIndex & 1u), float(gl_VertexIndex >> 1u));
    vec3 w;
    bool axisClipped = false;
    if ((u.sceneFlags & SCENE_FLAG_HAS_AXIS_CLIP) != 0u && it.clipIdx >= 0 && xf.isAxisAligned != 0u && xf.isPersp == 0u &&
        clips[it.clipIdx].parentIdx < 0 && (clips[it.clipIdx].flags & CLIP_FLAG_AXIS_RECT) != 0u) {
        axisClipped = true;
        vec3 p0 = xform_fwd(xf, bb.xy), p1 = xform_fwd(xf, bb.xy + bb.zw);
        vec4 cr = clips[it.clipIdx].rect;
        vec2 w0 = max(min(p0.xy, p1.xy), cr.xy), w1 = min(max(p0.xy, p1.xy), cr.xy + cr.zw);
        if (w1.x <= w0.x || w1.y <= w0.y) {
            v_rawId = raw;
            gl_Position = vec4(-2.0, -2.0, 1.0, 1.0);
            return;
        }
        w = vec3(mix(w0, w1, c), p0.z);
    } else {
        w = xform_fwd(xf, bb.xy + c * bb.zw);
    }
    float zB = (1.0 - (float(itemIdx) + 1.0) / float(u.itemCount + 2u)) * w.z;
    v_rawId = raw | (axisClipped ? 0x80000000u : 0u);
    gl_Position = vec4(dip_to_ndc_xy(w.xy, w.z, u), zB, w.z);
}
